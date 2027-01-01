package search

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"
)

// SnapshotStore 是热搜词构建器依赖的 MySQL 快照能力。
type SnapshotStore interface {
	HotTerms(ctx context.Context, from, to time.Time, limit int) ([]HotTerm, error)
}

// BuildCache 是热搜词构建器依赖的 Redis 写入与发布能力。
type BuildCache interface {
	WriteTemp(ctx context.Context, token string, terms []HotTerm) error
	DeleteTemp(ctx context.Context, token string) error
	Publish(ctx context.Context, token string, expectedCount int) (bool, error)
}

// BuilderOptions 是构造热搜词构建器的依赖。
type BuilderOptions struct {
	Store  SnapshotStore
	Cache  BuildCache
	Window time.Duration
	Now    func() time.Time
	Logger *zap.Logger
}

// Builder 执行一次完整的热搜词快照构建：查询 Top100、写临时 Key、校验 token 发布。
type Builder struct {
	store  SnapshotStore
	cache  BuildCache
	window time.Duration
	now    func() time.Time
	logger *zap.Logger
}

// NewBuilder 创建热搜词构建器。
func NewBuilder(opts BuilderOptions) *Builder {
	window := opts.Window
	if window < time.Hour {
		window = 24 * time.Hour
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	logger := opts.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Builder{store: opts.Store, cache: opts.Cache, window: window, now: now, logger: logger}
}

// Build 在当前 ctx 期限内构建并发布快照。
func (b *Builder) Build(ctx context.Context, token string) ([]HotTerm, bool, error) {
	if token == "" {
		return nil, false, fmt.Errorf("构建热搜词快照: token 为空")
	}
	hour := b.now().UTC().Truncate(time.Hour)
	from := hour.Add(-b.window + time.Hour)
	terms, err := b.store.HotTerms(ctx, from, hour, hotTopN)
	if err != nil {
		return nil, false, err
	}
	if err := validateTerms(terms); err != nil {
		return nil, false, err
	}
	if len(terms) > 0 {
		if err := b.cache.WriteTemp(ctx, token, terms); err != nil {
			b.cleanupTemp(ctx, token)
			return nil, false, err
		}
	}
	published, err := b.cache.Publish(ctx, token, len(terms))
	if err != nil {
		b.cleanupTemp(ctx, token)
		return nil, false, err
	}
	if !published {
		b.cleanupTemp(ctx, token)
		return terms, false, nil
	}
	return terms, true, nil
}

func validateTerms(terms []HotTerm) error {
	if len(terms) > hotTopN {
		return fmt.Errorf("热搜词快照超过 %d 条", hotTopN)
	}
	seen := make(map[string]struct{}, len(terms))
	for _, term := range terms {
		if term.Keyword == "" || utf8.RuneCountInString(term.Keyword) > keywordMaxRunes {
			return fmt.Errorf("热搜词快照包含非法关键词")
		}
		if _, ok := seen[term.Keyword]; ok {
			return fmt.Errorf("热搜词快照包含重复关键词")
		}
		seen[term.Keyword] = struct{}{}
		if term.SearchCount <= 0 || term.SearchCount > maxSafeInteger {
			return fmt.Errorf("热搜词快照包含非法计数")
		}
	}
	return nil
}

func (b *Builder) cleanupTemp(ctx context.Context, token string) {
	if ctx.Err() != nil {
		return
	}
	if err := b.cache.DeleteTemp(ctx, token); err != nil {
		b.logger.Warn("清理热搜词临时榜单失败，等待 TTL 回收",
			zap.String("key", TempKey(token)), zap.Error(err))
	}
}
