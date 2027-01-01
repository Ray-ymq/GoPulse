package search

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
	"gopulse/internal/modules/post"
)

// recordTimeout 是热搜词记录（去重与 MySQL 计数）的独立短期限。
const recordTimeout = 2 * time.Second

// ReadStore 是搜索服务依赖的 MySQL 能力。
type ReadStore interface {
	SearchPosts(ctx context.Context, pattern string, cursor int64, limit int) ([]post.Item, error)
	SearchUsers(ctx context.Context, pattern string, cursor int64, limit int) ([]UserItem, error)
	RecordTerm(ctx context.Context, keyword string, now time.Time) error
	HotTerms(ctx context.Context, from, to time.Time, limit int) ([]HotTerm, error)
}

// TermDeduper 是搜索词去重能力。
type TermDeduper interface {
	AcquireDedupe(ctx context.Context, scope, keyword string, ttl time.Duration) (bool, error)
}

// HotReadCache 是热搜词读取依赖的 Redis 能力。
type HotReadCache interface {
	ReadSnapshot(ctx context.Context) (ready bool, terms []HotTerm, err error)
	AcquireMissLock(ctx context.Context) (MissLockState, string, error)
	ReleaseLock(ctx context.Context, token string) error
}

// SnapshotBuilder 是读取服务依赖的构建能力。
type SnapshotBuilder interface {
	Build(ctx context.Context, token string) ([]HotTerm, bool, error)
}

// Options 是构造搜索服务的依赖。
type Options struct {
	Repo               ReadStore
	Cache              TermDeduper
	HotCache           HotReadCache
	Builder            SnapshotBuilder
	Page               config.SearchPageConfig
	HotPage            config.SearchHotPageConfig
	ReadTimeout        time.Duration
	HotReadTimeout     time.Duration
	MaterializeTimeout time.Duration
	HotWindow          time.Duration
	TermDedupeTTL      time.Duration
	Now                func() time.Time
	Logger             *zap.Logger
}

// Service 实现帖子/用户搜索、热搜词记录与热搜词读取。
type Service struct {
	repo               ReadStore
	cache              TermDeduper
	hotCache           HotReadCache
	builder            SnapshotBuilder
	page               config.SearchPageConfig
	hotPage            config.SearchHotPageConfig
	readTimeout        time.Duration
	hotReadTimeout     time.Duration
	materializeTimeout time.Duration
	hotWindow          time.Duration
	termDedupeTTL      time.Duration
	now                func() time.Time
	logger             *zap.Logger
}

// NewService 创建搜索服务。
func NewService(opts Options) *Service {
	readTimeout := opts.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = 5 * time.Second
	}
	hotReadTimeout := opts.HotReadTimeout
	if hotReadTimeout <= 0 {
		hotReadTimeout = 10 * time.Second
	}
	materializeTimeout := opts.MaterializeTimeout
	if materializeTimeout <= 0 {
		materializeTimeout = 5 * time.Second
	}
	hotWindow := opts.HotWindow
	if hotWindow < time.Hour {
		hotWindow = 24 * time.Hour
	}
	dedupeTTL := opts.TermDedupeTTL
	if dedupeTTL <= 0 {
		dedupeTTL = 10 * time.Minute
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
		hotCache:           opts.HotCache,
		builder:            opts.Builder,
		page:               opts.Page,
		hotPage:            opts.HotPage,
		readTimeout:        readTimeout,
		hotReadTimeout:     hotReadTimeout,
		materializeTimeout: materializeTimeout,
		hotWindow:          hotWindow,
		termDedupeTTL:      dedupeTTL,
		now:                now,
		logger:             logger,
	}
}

// SearchPosts 搜索帖子正文并记录成功的第一页搜索词。
func (s *Service) SearchPosts(ctx context.Context, in SearchInput, subject SearchSubject) (*SearchPage, error) {
	query, err := parseSearchInput(in, s.page)
	if err != nil {
		return nil, err
	}
	readCtx, cancel := context.WithTimeout(ctx, s.readTimeout)
	defer cancel()
	items, err := s.repo.SearchPosts(readCtx, query.Pattern, query.Cursor, query.Limit+1)
	if err != nil {
		return nil, unavailable(err)
	}
	page := &SearchPage{Items: make([]post.Item, 0, min(len(items), query.Limit))}
	if len(items) > query.Limit {
		page.Items = append(page.Items, items[:query.Limit]...)
		last := items[query.Limit-1].Post.ID
		page.NextCursor = &last
	} else {
		page.Items = append(page.Items, items...)
	}
	if query.FirstPage() {
		s.recordTerm(ctx, query.Keyword, subject)
	}
	return page, nil
}

// SearchUsers 搜索用户并记录成功的第一页搜索词。
func (s *Service) SearchUsers(ctx context.Context, in SearchInput, subject SearchSubject) (*UserPage, error) {
	query, err := parseSearchInput(in, s.page)
	if err != nil {
		return nil, err
	}
	readCtx, cancel := context.WithTimeout(ctx, s.readTimeout)
	defer cancel()
	items, err := s.repo.SearchUsers(readCtx, query.Pattern, query.Cursor, query.Limit+1)
	if err != nil {
		return nil, unavailable(err)
	}
	page := &UserPage{Items: make([]UserItem, 0, min(len(items), query.Limit))}
	if len(items) > query.Limit {
		page.Items = append(page.Items, items[:query.Limit]...)
		last := items[query.Limit-1].ID
		page.NextCursor = &last
	} else {
		page.Items = append(page.Items, items...)
	}
	if query.FirstPage() {
		s.recordTerm(ctx, query.Keyword, subject)
	}
	return page, nil
}

// recordTerm 在搜索成功后尽力记录热搜词：先 Redis 去重，再 MySQL 小时桶加一。
func (s *Service) recordTerm(ctx context.Context, keyword string, subject SearchSubject) {
	scope := "ip:" + subject.ClientIP
	if subject.UserID > 0 {
		scope = "user:" + strconv.FormatInt(subject.UserID, 10)
	}
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	acquired, err := s.cache.AcquireDedupe(recordCtx, scope, keyword, s.termDedupeTTL)
	if err != nil {
		s.logger.Warn("搜索词去重失败，跳过本次记录",
			zap.String("keyword", keyword), zap.String("scope", scope), zap.Error(err))
		return
	}
	if !acquired {
		return
	}
	if err := s.repo.RecordTerm(recordCtx, keyword, s.now()); err != nil {
		s.logger.Warn("记录搜索词小时桶失败",
			zap.String("keyword", keyword), zap.String("scope", scope), zap.Error(err))
	}
}

// HotTerms 返回热搜词前 limit 条，读取状态机与热榜一致。
func (s *Service) HotTerms(ctx context.Context, in HotTermsInput) (*HotTermList, error) {
	limit, err := parseHotLimit(in, s.hotPage)
	if err != nil {
		return nil, err
	}
	readCtx, cancel := context.WithTimeout(ctx, s.hotReadTimeout)
	defer cancel()
	return s.readHot(readCtx, limit)
}

func (s *Service) readHot(ctx context.Context, limit int) (*HotTermList, error) {
	ready, terms, err := s.hotCache.ReadSnapshot(ctx)
	if err != nil {
		return nil, unavailable(err)
	}
	if ready {
		return buildHotList(terms, limit), nil
	}

	state, token, err := s.hotCache.AcquireMissLock(ctx)
	if err != nil {
		return nil, unavailable(err)
	}
	switch state {
	case MissLockReady:
		ready, terms, err := s.hotCache.ReadSnapshot(ctx)
		if err != nil {
			return nil, unavailable(err)
		}
		if !ready {
			return s.fallbackHot(ctx, limit)
		}
		return buildHotList(terms, limit), nil

	case MissLockBusy:
		return s.fallbackHot(ctx, limit)

	case MissLockAcquired:
		buildCtx, cancel := context.WithTimeout(ctx, s.materializeTimeout)
		built, published, buildErr := s.builder.Build(buildCtx, token)
		cancel()
		if buildErr != nil || !published {
			if ctx.Err() != nil {
				return nil, unavailable(ctx.Err())
			}
			if buildErr != nil {
				s.logger.Warn("读取回源构建热搜词失败，降级直接查询", zap.Error(buildErr))
			} else {
				s.logger.Warn("读取回源热搜词未发布：锁已失效或临时榜单条目数不符，降级直接查询")
			}
			s.releaseLock(ctx, token)
			return s.fallbackHot(ctx, limit)
		}
		return buildHotList(built, limit), nil

	default:
		return nil, unavailable(fmt.Errorf("未知的热搜词锁状态"))
	}
}

// buildHotList 在内存中按 (search_count DESC, keyword ASC) 排序并截取前 limit 条。
func buildHotList(terms []HotTerm, limit int) *HotTermList {
	sorted := append([]HotTerm(nil), terms...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].SearchCount != sorted[j].SearchCount {
			return sorted[i].SearchCount > sorted[j].SearchCount
		}
		return sorted[i].Keyword < sorted[j].Keyword
	})
	if len(sorted) > limit {
		sorted = sorted[:limit]
	}
	if sorted == nil {
		sorted = []HotTerm{}
	}
	return &HotTermList{Items: sorted}
}

func (s *Service) fallbackHot(ctx context.Context, limit int) (*HotTermList, error) {
	if err := ctx.Err(); err != nil {
		return nil, unavailable(err)
	}
	hour := s.now().UTC().Truncate(time.Hour)
	from := hour.Add(-s.hotWindow + time.Hour)
	terms, err := s.repo.HotTerms(ctx, from, hour, limit)
	if err != nil {
		return nil, unavailable(err)
	}
	if terms == nil {
		terms = []HotTerm{}
	}
	return &HotTermList{Items: terms}, nil
}

func (s *Service) releaseLock(ctx context.Context, token string) {
	if ctx.Err() != nil {
		return
	}
	if err := s.hotCache.ReleaseLock(ctx, token); err != nil {
		s.logger.Warn("释放热搜词构建锁失败，等待 TTL 回收", zap.Error(err))
	}
}

func unavailable(err error) error {
	if errors.Is(err, ErrUnavailable) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}
