package discover

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
	"gopulse/internal/modules/post"
)

// ReadStore 是推荐服务依赖的 MySQL 能力。
type ReadStore interface {
	VisiblePosts(ctx context.Context, ids []int64) ([]post.Item, error)
	FallbackPage(
		ctx context.Context, reference time.Time, window time.Duration, maxPerAuthor int,
		cursor *Cursor, limit int,
	) ([]ScoredItem, error)
}

// ReadCache 是推荐服务依赖的 Redis 能力。
type ReadCache interface {
	ReadSnapshot(ctx context.Context) (ready bool, candidates []Candidate, err error)
	AcquireMissLock(ctx context.Context) (MissLockState, string, error)
	ReleaseLock(ctx context.Context, token string) error
}

// SnapshotBuilder 是读取服务依赖的构建能力。
type SnapshotBuilder interface {
	Build(ctx context.Context, token string) ([]Candidate, bool, error)
}

// Options 是构造推荐服务的依赖。
type Options struct {
	Repo               ReadStore
	Cache              ReadCache
	Builder            SnapshotBuilder
	Page               config.DiscoverPageConfig
	ReadTimeout        time.Duration
	MaterializeTimeout time.Duration
	Window             time.Duration
	MaxPerAuthor       int
	Now                func() time.Time
	Logger             *zap.Logger
}

// Service 实现推荐 Feed 读取、补全过滤、miss 回源与降级。
type Service struct {
	repo               ReadStore
	cache              ReadCache
	builder            SnapshotBuilder
	page               config.DiscoverPageConfig
	readTimeout        time.Duration
	materializeTimeout time.Duration
	window             time.Duration
	maxPerAuthor       int
	now                func() time.Time
	logger             *zap.Logger
}

// NewService 创建推荐服务。
func NewService(opts Options) *Service {
	readTimeout := opts.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = 10 * time.Second
	}
	materializeTimeout := opts.MaterializeTimeout
	if materializeTimeout <= 0 {
		materializeTimeout = 5 * time.Second
	}
	window := opts.Window
	if window <= 0 {
		window = 72 * time.Hour
	}
	maxPerAuthor := opts.MaxPerAuthor
	if maxPerAuthor <= 0 {
		maxPerAuthor = 2
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	logger := opts.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Service{
		repo:               opts.Repo,
		cache:              opts.Cache,
		builder:            opts.Builder,
		page:               opts.Page,
		readTimeout:        readTimeout,
		materializeTimeout: materializeTimeout,
		window:             window,
		maxPerAuthor:       maxPerAuthor,
		now:                now,
		logger:             logger,
	}
}

// List 返回推荐 Feed 一页。
func (s *Service) List(ctx context.Context, in ListInput) (*Page, error) {
	query, err := parsePage(in, s.page)
	if err != nil {
		return nil, err
	}
	readCtx, cancel := context.WithTimeout(ctx, s.readTimeout)
	defer cancel()
	return s.read(readCtx, query)
}

func (s *Service) read(ctx context.Context, query PageQuery) (*Page, error) {
	ready, candidates, err := s.cache.ReadSnapshot(ctx)
	if err != nil {
		return nil, unavailable(err)
	}
	if ready {
		return s.scanAndHydrate(ctx, candidates, query)
	}

	state, token, err := s.cache.AcquireMissLock(ctx)
	if err != nil {
		return nil, unavailable(err)
	}
	switch state {
	case MissLockReady:
		ready, candidates, err := s.cache.ReadSnapshot(ctx)
		if err != nil {
			return nil, unavailable(err)
		}
		if !ready {
			return s.fallback(ctx, query)
		}
		return s.scanAndHydrate(ctx, candidates, query)

	case MissLockBusy:
		return s.fallback(ctx, query)

	case MissLockAcquired:
		buildCtx, cancel := context.WithTimeout(ctx, s.materializeTimeout)
		built, published, buildErr := s.builder.Build(buildCtx, token)
		cancel()
		if buildErr != nil || !published {
			if ctx.Err() != nil {
				return nil, unavailable(ctx.Err())
			}
			if buildErr != nil {
				s.logger.Warn("读取回源构建推荐快照失败，降级直接查询", zap.Error(buildErr))
			} else {
				s.logger.Warn("读取回源推荐快照未发布：锁已失效或临时榜单条目数不符，降级直接查询")
			}
			s.releaseLock(ctx, token)
			return s.fallback(ctx, query)
		}
		return s.scanAndHydrate(ctx, built, query)

	default:
		return nil, unavailable(fmt.Errorf("未知的推荐锁状态"))
	}
}

type scoredItem struct {
	item   post.Item
	cursor Cursor
}

// scanAndHydrate 按候选顺序分批补全可见帖子，被过滤的候选不产生游标。
func (s *Service) scanAndHydrate(ctx context.Context, candidates []Candidate, query PageQuery) (*Page, error) {
	if len(candidates) > topN {
		candidates = candidates[:topN]
	}
	sorted := append([]Candidate(nil), candidates...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Score != sorted[j].Score {
			return sorted[i].Score > sorted[j].Score
		}
		return sorted[i].PostID > sorted[j].PostID
	})

	after := make([]Candidate, 0, len(sorted))
	for _, candidate := range sorted {
		if query.Cursor != nil {
			if candidate.Score > query.Cursor.Score {
				continue
			}
			if candidate.Score == query.Cursor.Score && candidate.PostID >= query.Cursor.PostID {
				continue
			}
		}
		after = append(after, candidate)
	}

	collected := make([]scoredItem, 0, query.Limit+1)
	for start := 0; start < len(after) && len(collected) < query.Limit+1; start += hydrateBatchSize {
		if err := ctx.Err(); err != nil {
			return nil, unavailable(err)
		}
		end := start + hydrateBatchSize
		if end > len(after) {
			end = len(after)
		}
		batch := after[start:end]
		ids := make([]int64, len(batch))
		for i, candidate := range batch {
			ids[i] = candidate.PostID
		}
		items, err := s.repo.VisiblePosts(ctx, ids)
		if err != nil {
			return nil, unavailable(err)
		}
		byID := make(map[int64]post.Item, len(items))
		for _, item := range items {
			byID[item.Post.ID] = item
		}
		for _, candidate := range batch {
			item, ok := byID[candidate.PostID]
			if !ok {
				continue
			}
			collected = append(collected, scoredItem{
				item:   item,
				cursor: Cursor{Score: candidate.Score, PostID: candidate.PostID},
			})
			if len(collected) == query.Limit+1 {
				break
			}
		}
	}
	return buildPage(collected, query.Limit), nil
}

func buildPage(collected []scoredItem, limit int) *Page {
	page := &Page{Items: make([]post.Item, 0, min(len(collected), limit))}
	if len(collected) > limit {
		for _, entry := range collected[:limit] {
			page.Items = append(page.Items, entry.item)
		}
		cursor := collected[limit-1].cursor
		page.NextCursor = &cursor
		return page
	}
	for _, entry := range collected {
		page.Items = append(page.Items, entry.item)
	}
	return page
}

func (s *Service) fallback(ctx context.Context, query PageQuery) (*Page, error) {
	if err := ctx.Err(); err != nil {
		return nil, unavailable(err)
	}
	entries, err := s.repo.FallbackPage(ctx, s.now().UTC(), s.window, s.maxPerAuthor,
		query.Cursor, query.Limit+1)
	if err != nil {
		return nil, unavailable(err)
	}
	collected := make([]scoredItem, 0, len(entries))
	for _, entry := range entries {
		collected = append(collected, scoredItem{
			item:   entry.Item,
			cursor: Cursor{Score: entry.Score, PostID: entry.Item.Post.ID},
		})
	}
	return buildPage(collected, query.Limit), nil
}

func (s *Service) releaseLock(ctx context.Context, token string) {
	if ctx.Err() != nil {
		return
	}
	if err := s.cache.ReleaseLock(ctx, token); err != nil {
		s.logger.Warn("释放推荐构建锁失败，等待 TTL 回收", zap.Error(err))
	}
}

func unavailable(err error) error {
	if errors.Is(err, ErrUnavailable) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}
