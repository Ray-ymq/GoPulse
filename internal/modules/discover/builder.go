package discover

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/zap"
)

// SnapshotStore 是构建器依赖的 MySQL 快照能力。
type SnapshotStore interface {
	Snapshot(ctx context.Context, reference time.Time, window time.Duration, maxPerAuthor int) ([]Candidate, error)
}

// BuildCache 是构建器依赖的 Redis 写入与发布能力。
type BuildCache interface {
	WriteTemp(ctx context.Context, token string, candidates []Candidate) error
	DeleteTemp(ctx context.Context, token string) error
	Publish(ctx context.Context, token string, expectedCount int) (bool, error)
}

// BuilderOptions 是构造推荐构建器的依赖。
type BuilderOptions struct {
	Store        SnapshotStore
	Cache        BuildCache
	Window       time.Duration
	MaxPerAuthor int
	Now          func() time.Time
	Logger       *zap.Logger
}

// Builder 执行一次完整的推荐快照构建：查询 Top500、写临时 Key、校验 token 发布。
type Builder struct {
	store        SnapshotStore
	cache        BuildCache
	window       time.Duration
	maxPerAuthor int
	now          func() time.Time
	logger       *zap.Logger
}

// NewBuilder 创建推荐构建器。
func NewBuilder(opts BuilderOptions) *Builder {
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
	return &Builder{
		store:        opts.Store,
		cache:        opts.Cache,
		window:       window,
		maxPerAuthor: maxPerAuthor,
		now:          now,
		logger:       logger,
	}
}

// Build 在当前 ctx 期限内构建并发布快照。
func (b *Builder) Build(ctx context.Context, token string) ([]Candidate, bool, error) {
	if token == "" {
		return nil, false, fmt.Errorf("构建推荐快照: token 为空")
	}
	reference := b.now().UTC()
	candidates, err := b.store.Snapshot(ctx, reference, b.window, b.maxPerAuthor)
	if err != nil {
		return nil, false, err
	}
	if err := validateCandidates(candidates); err != nil {
		return nil, false, err
	}
	if len(candidates) > 0 {
		if err := b.cache.WriteTemp(ctx, token, candidates); err != nil {
			b.cleanupTemp(ctx, token)
			return nil, false, err
		}
	}
	published, err := b.cache.Publish(ctx, token, len(candidates))
	if err != nil {
		b.cleanupTemp(ctx, token)
		return nil, false, err
	}
	if !published {
		b.cleanupTemp(ctx, token)
		return candidates, false, nil
	}
	return candidates, true, nil
}

func validateCandidates(candidates []Candidate) error {
	if len(candidates) > topN {
		return fmt.Errorf("推荐快照超过 %d 条", topN)
	}
	for _, candidate := range candidates {
		if candidate.PostID <= 0 {
			return fmt.Errorf("推荐快照包含非法帖子 ID")
		}
		if candidate.Score < 0 || candidate.Score > maxSafeInteger {
			return fmt.Errorf("推荐快照包含非法 score")
		}
	}
	return nil
}

func (b *Builder) cleanupTemp(ctx context.Context, token string) {
	if ctx.Err() != nil {
		return
	}
	if err := b.cache.DeleteTemp(ctx, token); err != nil {
		b.logger.Warn("清理推荐临时榜单失败，等待 TTL 回收",
			zap.String("key", TempKey(token)), zap.Error(err))
	}
}
