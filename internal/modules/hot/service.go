package hot

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
	"gopulse/internal/modules/post"
)

// ReadStore 是读取服务依赖的 MySQL 能力。
type ReadStore interface {
	VisiblePosts(ctx context.Context, ids []int64) ([]post.Item, error)
	FallbackTop(ctx context.Context, reference time.Time, limit int) ([]post.Item, error)
}

// ReadCache 是读取服务依赖的 Redis 能力。
type ReadCache interface {
	ReadSnapshot(ctx context.Context) (ready bool, candidates []Candidate, err error)
	AcquireMissLock(ctx context.Context) (MissLockState, string, error)
	ReleaseLock(ctx context.Context, token string) error
}

// SnapshotBuilder 是读取服务依赖的构建能力。
type SnapshotBuilder interface {
	Build(ctx context.Context, token string) ([]Candidate, bool, error)
}

// Options 是构造热榜读取服务的依赖。
type Options struct {
	Repo               ReadStore
	Cache              ReadCache
	Builder            SnapshotBuilder
	Page               config.HotPageConfig
	ReadTimeout        time.Duration
	MaterializeTimeout time.Duration
	Now                func() time.Time
	Logger             *zap.Logger
}

// Service 实现热榜读取、miss 回源与降级。
type Service struct {
	repo               ReadStore
	cache              ReadCache
	builder            SnapshotBuilder
	page               config.HotPageConfig
	readTimeout        time.Duration
	materializeTimeout time.Duration
	now                func() time.Time
	logger             *zap.Logger
}

// NewService 创建热榜读取服务。
func NewService(opts Options) *Service {
	readTimeout := opts.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = 10 * time.Second
	}
	materializeTimeout := opts.MaterializeTimeout
	if materializeTimeout <= 0 {
		materializeTimeout = 5 * time.Second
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
		now:                now,
		logger:             logger,
	}
}

// List 返回当前热榜前 limit 条可见帖子。
func (s *Service) List(ctx context.Context, in ListInput) (*Page, error) {
	limit, err := parseLimit(in, s.page)
	if err != nil {
		return nil, err
	}
	readCtx, cancel := context.WithTimeout(ctx, s.readTimeout)
	defer cancel()
	return s.read(readCtx, limit)
}

func (s *Service) read(ctx context.Context, limit int) (*Page, error) {
	ready, candidates, err := s.cache.ReadSnapshot(ctx)
	if err != nil {
		return nil, unavailable(err)
	}
	if ready {
		return s.hydrate(ctx, candidates, limit)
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
			return s.fallback(ctx, limit)
		}
		return s.hydrate(ctx, candidates, limit)

	case MissLockBusy:
		return s.fallback(ctx, limit)

	case MissLockAcquired:
		buildCtx, cancel := context.WithTimeout(ctx, s.materializeTimeout)
		built, published, buildErr := s.builder.Build(buildCtx, token)
		cancel()
		if buildErr != nil || !published {
			if ctx.Err() != nil {
				return nil, unavailable(ctx.Err())
			}
			if buildErr != nil {
				s.logger.Warn("读取回源构建热榜失败，降级直接查询",
					zap.Error(buildErr))
			} else {
				s.logger.Warn("读取回源热榜未发布：锁已失效或临时榜单条目数不符，降级直接查询")
			}
			s.releaseLock(ctx, token)
			return s.fallback(ctx, limit)
		}
		if len(built) == 0 {
			return &Page{Items: []post.Item{}}, nil
		}
		return s.hydrate(ctx, built, limit)

	default:
		return nil, unavailable(fmt.Errorf("未知的热榜锁状态"))
	}
}

func (s *Service) hydrate(ctx context.Context, candidates []Candidate, limit int) (*Page, error) {
	if len(candidates) > topN {
		candidates = candidates[:topN]
	}
	if len(candidates) == 0 {
		return &Page{Items: []post.Item{}}, nil
	}
	ids := make([]int64, 0, len(candidates))
	for _, candidate := range candidates {
		ids = append(ids, candidate.PostID)
	}
	items, err := s.repo.VisiblePosts(ctx, ids)
	if err != nil {
		return nil, unavailable(err)
	}
	byID := make(map[int64]post.Item, len(items))
	for _, item := range items {
		byID[item.Post.ID] = item
	}
	page := &Page{Items: make([]post.Item, 0, limit)}
	for _, candidate := range candidates {
		item, ok := byID[candidate.PostID]
		if !ok {
			continue
		}
		page.Items = append(page.Items, item)
		if len(page.Items) == limit {
			break
		}
	}
	return page, nil
}

func (s *Service) fallback(ctx context.Context, limit int) (*Page, error) {
	if err := ctx.Err(); err != nil {
		return nil, unavailable(err)
	}
	items, err := s.repo.FallbackTop(ctx, s.now().UTC(), limit)
	if err != nil {
		return nil, unavailable(err)
	}
	if items == nil {
		items = []post.Item{}
	}
	return &Page{Items: items}, nil
}

func (s *Service) releaseLock(ctx context.Context, token string) {
	if ctx.Err() != nil {
		return
	}
	if err := s.cache.ReleaseLock(ctx, token); err != nil {
		s.logger.Warn("释放热榜构建锁失败，等待 TTL 回收", zap.Error(err))
	}
}

func unavailable(err error) error {
	if errors.Is(err, ErrUnavailable) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}
