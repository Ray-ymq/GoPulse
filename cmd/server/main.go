// Command server 是 GoPulse 后端启动入口。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/health"
	"gopulse/internal/infra/logger"
	"gopulse/internal/infra/mysql"
	"gopulse/internal/infra/rabbitmq"
	"gopulse/internal/infra/redis"
	ids "gopulse/internal/infra/snowflake"
	"gopulse/internal/router"
)

// initTimeout 是启动阶段连接各依赖的总超时。
const initTimeout = 20 * time.Second

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "启动失败: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "", "配置文件路径，默认读取 "+config.DefaultConfigPath)
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	// 认证配置在连接依赖与监听端口之前校验：缺少 JWT 密钥时立即失败。
	if err := cfg.ValidateAuth(); err != nil {
		return fmt.Errorf("认证配置校验失败: %w", err)
	}

	log, err := logger.New(cfg.Log)
	if err != nil {
		return err
	}
	defer func() { _ = log.Sync() }()
	zap.ReplaceGlobals(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Info("正在启动 GoPulse",
		zap.String("env", cfg.App.Env),
		zap.Int("port", cfg.App.Port),
	)

	initCtx, cancelInit := context.WithTimeout(ctx, initTimeout)
	defer cancelInit()

	// 依赖按注册顺序的逆序释放，并与 HTTP 优雅退出共享同一退出预算。
	release := newReleaser(log, cfg.App.ShutdownTimeout)
	defer release.closeAll()

	db, err := mysql.Open(initCtx, cfg.MySQL)
	if err != nil {
		return err
	}
	release.add("MySQL", func(time.Time) error { return db.Close() })

	cache, err := redis.Open(initCtx, cfg.Redis)
	if err != nil {
		return err
	}
	release.add("Redis", func(time.Time) error { return cache.Close() })

	queue, err := rabbitmq.Open(initCtx, log, cfg.RabbitMQ)
	if err != nil {
		return err
	}
	release.add("RabbitMQ", queue.CloseDeadline)

	node, err := ids.New(cfg.Snowflake.NodeID)
	if err != nil {
		return err
	}

	signer := auth.NewSigner(cfg.Auth)
	sessions := auth.NewSessionStore(cache)
	limiter := auth.NewRateLimiter(cache, cfg.Auth.RateLimit.Window)

	checker := health.NewChecker(cfg.Health.Timeout,
		mysql.NewProber(db),
		redis.NewProber(cache),
		rabbitmq.NewProber(queue),
	)

	engine, err := router.New(router.Deps{
		Config:   cfg,
		Logger:   log,
		Health:   checker,
		IDs:      node,
		DB:       db,
		Redis:    cache,
		Signer:   signer,
		Sessions: sessions,
		Limiter:  limiter,
	})
	if err != nil {
		return err
	}

	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.App.Port),
		Handler:           engine,
		ReadTimeout:       cfg.App.ReadTimeout,
		WriteTimeout:      cfg.App.WriteTimeout,
		IdleTimeout:       cfg.App.IdleTimeout,
		ReadHeaderTimeout: cfg.App.ReadTimeout,
	}

	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return fmt.Errorf("监听 %s: %w", server.Addr, err)
	}
	log.Info("HTTP 服务已启动", zap.String("addr", listener.Addr().String()))

	serveErr := make(chan error, 1)
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
	}()

	select {
	case err := <-serveErr:
		return fmt.Errorf("HTTP 服务异常退出: %w", err)
	case <-ctx.Done():
		log.Info("收到退出信号，开始优雅退出")
	}

	// 退出预算由 HTTP 优雅退出与依赖清理共享：连接释放使用同一截止时间，
	// 因此任一环节阻塞都不会把进程拖过 app.shutdown_timeout。
	shutdownDeadline := time.Now().Add(cfg.App.ShutdownTimeout)
	release.setDeadline(shutdownDeadline)

	shutdownCtx, cancelShutdown := context.WithDeadline(context.Background(), shutdownDeadline)
	defer cancelShutdown()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("关闭 HTTP 服务: %w", err)
	}

	log.Info("HTTP 服务已停止，正在释放依赖连接")
	return nil
}

// releaser 在退出时逆序释放依赖连接，所有步骤共享同一截止时间。
type releaser struct {
	log    *zap.Logger
	budget time.Duration

	mu       sync.Mutex
	steps    []releaseStep
	deadline time.Time
	closed   bool
}

type releaseStep struct {
	name    string
	closeFn func(deadline time.Time) error
}

func newReleaser(log *zap.Logger, budget time.Duration) *releaser {
	return &releaser{log: log, budget: budget}
}

// add 注册一个释放步骤，实际执行顺序与注册顺序相反。
func (r *releaser) add(name string, closeFn func(deadline time.Time) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.steps = append(r.steps, releaseStep{name: name, closeFn: closeFn})
}

// setDeadline 固定退出预算的终点，供依赖清理与 HTTP 优雅退出共享。
func (r *releaser) setDeadline(deadline time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deadline = deadline
}

// closeAll 逆序释放全部依赖，重复调用只执行一次。
// 未设置截止时间时按完整预算重新计算，保证启动中途失败也能正常释放。
func (r *releaser) closeAll() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	steps, deadline := r.steps, r.deadline
	r.mu.Unlock()

	if deadline.IsZero() {
		deadline = time.Now().Add(r.budget)
	}
	for i := len(steps) - 1; i >= 0; i-- {
		if err := steps[i].closeFn(deadline); err != nil {
			r.log.Warn("释放连接失败",
				zap.String("dependency", steps[i].name),
				zap.Error(err),
			)
		}
	}
}
