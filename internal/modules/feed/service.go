package feed

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
	"gopulse/internal/modules/post"
)

// Store 是 Feed service 依赖的 MySQL 能力。
type Store interface {
	// RebuildCandidates 返回当前关注关系内最新的候选。
	RebuildCandidates(ctx context.Context, followerID int64, limit int) ([]Candidate, error)
	// VisiblePosts 按候选 ID 批量补全可见帖子。
	VisiblePosts(ctx context.Context, followerID int64, ids []int64) ([]post.Item, error)
	// FallbackPage 在收件箱未就绪时直接从 MySQL 取一页。
	FallbackPage(ctx context.Context, followerID int64, cursor *Cursor, limit int) ([]post.Item, error)
}

// ReadCache 是 Feed service 依赖的 Redis 能力。
type ReadCache interface {
	IsReady(ctx context.Context, userID int64) (bool, error)
	// AcquireLock 在未就绪时原子获取锁并清除旧候选，保留此后的并发扇出。
	AcquireLock(ctx context.Context, userID int64) (token string, acquired bool, err error)
	ReleaseLock(ctx context.Context, userID int64, token string) error
	PublishRebuild(ctx context.Context, userID int64, token string, candidates []Candidate) (bool, error)
	ScanAfter(ctx context.Context, userID int64, upper *Cursor, count int) ([]Candidate, error)
}

// Options 是构造 Service 所需的依赖。
type Options struct {
	Repo           Store
	Cache          ReadCache
	Page           config.FeedPageConfig
	ReadTimeout    time.Duration
	RebuildTimeout time.Duration
	Logger         *zap.Logger
}

// Service 实现 Feed 读取、懒重建与分页。
type Service struct {
	repo           Store
	cache          ReadCache
	page           config.FeedPageConfig
	readTimeout    time.Duration
	rebuildTimeout time.Duration
	log            *zap.Logger
}

// NewService 创建 Feed 服务。
func NewService(opts Options) *Service {
	readTimeout := opts.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = 10 * time.Second
	}
	rebuildTimeout := opts.RebuildTimeout
	if rebuildTimeout <= 0 {
		rebuildTimeout = 5 * time.Second
	}
	log := opts.Logger
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{
		repo:           opts.Repo,
		cache:          opts.Cache,
		page:           opts.Page,
		readTimeout:    readTimeout,
		rebuildTimeout: rebuildTimeout,
		log:            log,
	}
}

// List 返回当前用户的关注 Feed。
// 读取总期限在参数校验后开始，覆盖就绪检查、重建、扫描、补全与降级。
func (s *Service) List(ctx context.Context, userID int64, in ListInput) (*Page, error) {
	query, err := parsePage(in, s.page)
	if err != nil {
		return nil, err
	}

	readCtx, cancel := context.WithTimeout(ctx, s.readTimeout)
	defer cancel()
	return s.read(readCtx, userID, query)
}

func (s *Service) read(ctx context.Context, userID int64, query PageQuery) (*Page, error) {
	ready, err := s.cache.IsReady(ctx, userID)
	if err != nil {
		return nil, unavailable(err)
	}
	if ready {
		return s.readCachePage(ctx, userID, query)
	}
	return s.readUnready(ctx, userID, query)
}

func (s *Service) readUnready(ctx context.Context, userID int64, query PageQuery) (*Page, error) {
	token, acquired, err := s.cache.AcquireLock(ctx, userID)
	if err != nil {
		return nil, unavailable(err)
	}
	if !acquired {
		return s.fallback(ctx, userID, query)
	}

	released := false
	release := func() {
		if released {
			return
		}
		released = true
		s.releaseLock(ctx, userID, token)
	}
	defer func() {
		if !released {
			s.releaseLock(ctx, userID, token)
		}
	}()

	// 获得锁后复查：另一个请求可能刚完成重建并释放了锁。
	ready, err := s.cache.IsReady(ctx, userID)
	if err != nil {
		release()
		return nil, unavailable(err)
	}
	if ready {
		release()
		return s.readCachePage(ctx, userID, query)
	}

	rebuildCtx, cancel := context.WithTimeout(ctx, s.rebuildTimeout)
	candidates, err := s.repo.RebuildCandidates(rebuildCtx, userID, maxCandidates)
	if err != nil {
		cancel()
		return nil, unavailable(err)
	}
	published, err := s.cache.PublishRebuild(rebuildCtx, userID, token, candidates)
	cancel()
	if err != nil || !published {
		if err != nil {
			s.log.Warn("发布 Feed 重建结果失败，改用数据库分页",
				zap.Int64("user_id", userID), zap.Error(err))
		}
		release()
		return s.fallback(ctx, userID, query)
	}
	// 发布脚本成功时已经删除锁，无需再释放。
	released = true
	return s.readCachePage(ctx, userID, query)
}

func (s *Service) releaseLock(ctx context.Context, userID int64, token string) {
	if ctx.Err() != nil {
		// 剩余预算已耗尽，交给锁 TTL 回收。
		return
	}
	if err := s.cache.ReleaseLock(ctx, userID, token); err != nil {
		s.log.Warn("释放 Feed 重建锁失败，等待 TTL 回收",
			zap.Int64("user_id", userID), zap.Error(err))
	}
}

type scoredItem struct {
	item   post.Item
	cursor Cursor
}

func (s *Service) readCachePage(ctx context.Context, userID int64, query PageQuery) (*Page, error) {
	scanCursor := query.Cursor
	collected := make([]scoredItem, 0, query.Limit+1)

	for len(collected) < query.Limit+1 {
		if err := ctx.Err(); err != nil {
			return nil, unavailable(err)
		}
		candidates, err := s.cache.ScanAfter(ctx, userID, scanCursor, scanBatchSize)
		if err != nil {
			return nil, unavailable(err)
		}
		if len(candidates) == 0 {
			break
		}

		for start := 0; start < len(candidates) && len(collected) < query.Limit+1; start += hydrateBatchSize {
			end := start + hydrateBatchSize
			if end > len(candidates) {
				end = len(candidates)
			}
			batch := candidates[start:end]

			if err := ctx.Err(); err != nil {
				return nil, unavailable(err)
			}
			ids := make([]int64, len(batch))
			for i, candidate := range batch {
				ids[i] = candidate.PostID
			}
			items, err := s.repo.VisiblePosts(ctx, userID, ids)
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
					item: item,
					cursor: Cursor{
						PublishedAtMS: candidate.PublishedAtMS,
						PostID:        candidate.PostID,
					},
				})
				if len(collected) == query.Limit+1 {
					break
				}
			}
		}

		last := candidates[len(candidates)-1]
		scanCursor = &Cursor{PublishedAtMS: last.PublishedAtMS, PostID: last.PostID}
	}

	page := &Page{Items: make([]post.Item, 0, len(collected))}
	if len(collected) > query.Limit {
		for _, entry := range collected[:query.Limit] {
			page.Items = append(page.Items, entry.item)
		}
		cursor := collected[query.Limit-1].cursor
		page.NextCursor = &cursor
		return page, nil
	}
	for _, entry := range collected {
		page.Items = append(page.Items, entry.item)
	}
	return page, nil
}

func (s *Service) fallback(ctx context.Context, userID int64, query PageQuery) (*Page, error) {
	if err := ctx.Err(); err != nil {
		return nil, unavailable(err)
	}
	items, err := s.repo.FallbackPage(ctx, userID, query.Cursor, query.Limit+1)
	if err != nil {
		return nil, unavailable(err)
	}

	page := &Page{Items: make([]post.Item, 0, len(items))}
	if len(items) > query.Limit {
		page.Items = append(page.Items, items[:query.Limit]...)
		last := items[query.Limit-1]
		cursor := Cursor{
			PublishedAtMS: last.Post.CreatedAt.UTC().UnixMilli(),
			PostID:        last.Post.ID,
		}
		page.NextCursor = &cursor
		return page, nil
	}
	page.Items = append(page.Items, items...)
	return page, nil
}

func unavailable(err error) error {
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}
