package search

import (
	"context"
	"time"

	"go.uber.org/zap"
)

// RefreshCache 是定时 worker 依赖的锁能力。
type RefreshCache interface {
	AcquireRefreshLock(ctx context.Context) (string, bool, error)
	ReleaseLock(ctx context.Context, token string) error
}

// Materializer 是定时 worker 依赖的构建能力。
type Materializer interface {
	Build(ctx context.Context, token string) ([]HotTerm, bool, error)
}

// BucketCleaner 是过期小时桶清理能力。
type BucketCleaner interface {
	DeleteExpiredBuckets(ctx context.Context, cutoff time.Time, batch int) (int, error)
}

// WorkerOptions 是构造热搜词定时 worker 的依赖。
type WorkerOptions struct {
	Builder  Materializer
	Cache    RefreshCache
	Cleaner  BucketCleaner
	Interval time.Duration
	Timeout  time.Duration
	// Retention 是小时桶保留时间，当前小时桶起点减去该值即过期边界。
	Retention time.Duration
	// CleanupTimeout 是单轮过期桶清理的总期限。
	CleanupTimeout time.Duration
	Now            func() time.Time
	Logger         *zap.Logger
}

// Worker 周期性地将 MySQL 热搜词快照物化到 Redis，并清理过期小时桶。
type Worker struct {
	builder        Materializer
	cache          RefreshCache
	cleaner        BucketCleaner
	interval       time.Duration
	timeout        time.Duration
	retention      time.Duration
	cleanupTimeout time.Duration
	now            func() time.Time
	logger         *zap.Logger
}

// NewWorker 创建热搜词定时 worker。
func NewWorker(opts WorkerOptions) *Worker {
	interval := opts.Interval
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	retention := opts.Retention
	if retention <= 0 {
		retention = 168 * time.Hour
	}
	cleanupTimeout := opts.CleanupTimeout
	if cleanupTimeout <= 0 {
		cleanupTimeout = 5 * time.Second
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	logger := opts.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Worker{
		builder:        opts.Builder,
		cache:          opts.Cache,
		cleaner:        opts.Cleaner,
		interval:       interval,
		timeout:        timeout,
		retention:      retention,
		cleanupTimeout: cleanupTimeout,
		now:            now,
		logger:         logger,
	}
}

// Run 启动后立即尝试一次物化，之后按 interval 周期尝试，直到 ctx 取消。
func (w *Worker) Run(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	started := time.Now()
	w.attempt(ctx)
	if ctx.Err() != nil {
		return
	}
	timer := time.NewTimer(nextDelay(w.interval, time.Since(started)))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		started = time.Now()
		w.attempt(ctx)
		if ctx.Err() != nil {
			return
		}
		timer.Reset(nextDelay(w.interval, time.Since(started)))
	}
}

func nextDelay(interval, elapsed time.Duration) time.Duration {
	if elapsed >= interval {
		return interval
	}
	return interval - elapsed
}

func (w *Worker) attempt(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	token, acquired, err := w.cache.AcquireRefreshLock(ctx)
	if err != nil {
		if ctx.Err() == nil {
			w.logger.Warn("获取热搜词刷新锁失败", zap.Error(err))
		}
		return
	}
	if !acquired {
		return
	}
	buildCtx, cancel := context.WithTimeout(ctx, w.timeout)
	terms, published, err := w.builder.Build(buildCtx, token)
	cancel()
	if err != nil || !published {
		if ctx.Err() == nil {
			if err != nil {
				w.logger.Warn("热搜词定时物化失败", zap.Error(err))
			} else {
				w.logger.Debug("热搜词定时物化未发布：锁已失效或临时榜单条目数不符")
			}
		}
	} else {
		w.logger.Info("热搜词定时物化完成", zap.Int("count", len(terms)))
	}
	w.cleanupExpired(ctx)
	if err != nil || !published {
		w.releaseLock(ctx, token)
	}
}

func (w *Worker) cleanupExpired(ctx context.Context) {
	if w.cleaner == nil || ctx.Err() != nil {
		return
	}
	cutoff := w.now().UTC().Truncate(time.Hour).Add(-w.retention)
	cleanupCtx, cancel := context.WithTimeout(ctx, w.cleanupTimeout)
	defer cancel()
	total := 0
	for {
		if cleanupCtx.Err() != nil {
			w.logger.Warn("清理过期搜索词小时桶超时", zap.Int("deleted", total))
			return
		}
		deleted, err := w.cleaner.DeleteExpiredBuckets(cleanupCtx, cutoff, hotDeleteBatch)
		if err != nil {
			if cleanupCtx.Err() == nil {
				w.logger.Warn("清理过期搜索词小时桶失败", zap.Int("deleted", total), zap.Error(err))
			}
			return
		}
		total += deleted
		if deleted < hotDeleteBatch {
			if total > 0 {
				w.logger.Info("清理过期搜索词小时桶完成", zap.Int("deleted", total))
			}
			return
		}
	}
}

func (w *Worker) releaseLock(ctx context.Context, token string) {
	if ctx.Err() != nil {
		return
	}
	releaseCtx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	if err := w.cache.ReleaseLock(releaseCtx, token); err != nil {
		w.logger.Warn("释放热搜词刷新锁失败，等待 TTL 回收", zap.Error(err))
	}
}
