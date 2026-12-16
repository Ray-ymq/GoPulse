package hot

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
	Build(ctx context.Context, token string) ([]Candidate, bool, error)
}

// WorkerOptions 是构造热榜定时 worker 的依赖。
type WorkerOptions struct {
	Builder  Materializer
	Cache    RefreshCache
	Interval time.Duration
	Timeout  time.Duration
	Logger   *zap.Logger
}

// Worker 周期性地将 MySQL 热榜快照物化到 Redis。
type Worker struct {
	builder  Materializer
	cache    RefreshCache
	interval time.Duration
	timeout  time.Duration
	logger   *zap.Logger
}

// NewWorker 创建热榜定时 worker。
func NewWorker(opts WorkerOptions) *Worker {
	interval := opts.Interval
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	logger := opts.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Worker{
		builder:  opts.Builder,
		cache:    opts.Cache,
		interval: interval,
		timeout:  timeout,
		logger:   logger,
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

// nextDelay 按尝试开始时间安排下一次触发；一次构建跨过下一个触发点时跳过该次触发，不补跑。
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
			w.logger.Warn("获取热榜刷新锁失败", zap.Error(err))
		}
		return
	}
	if !acquired {
		return
	}
	buildCtx, cancel := context.WithTimeout(ctx, w.timeout)
	candidates, published, err := w.builder.Build(buildCtx, token)
	cancel()
	if err != nil || !published {
		if ctx.Err() == nil {
			if err != nil {
				w.logger.Warn("热榜定时物化失败", zap.Error(err))
			} else {
				w.logger.Debug("热榜定时物化未发布：锁已失效或临时榜单条目数不符")
			}
			w.releaseLock(ctx, token)
		}
		return
	}
	w.logger.Info("热榜定时物化完成", zap.Int("count", len(candidates)))
}

func (w *Worker) releaseLock(ctx context.Context, token string) {
	if ctx.Err() != nil {
		return
	}
	releaseCtx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	if err := w.cache.ReleaseLock(releaseCtx, token); err != nil {
		w.logger.Warn("释放热榜刷新锁失败，等待 TTL 回收", zap.Error(err))
	}
}
