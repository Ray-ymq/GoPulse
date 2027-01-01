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
	"gopulse/internal/modules/account"
	"gopulse/internal/modules/discover"
	"gopulse/internal/modules/feed"
	"gopulse/internal/modules/hot"
	"gopulse/internal/modules/media"
	"gopulse/internal/modules/notification"
	"gopulse/internal/modules/search"
	"gopulse/internal/outbox"
	"gopulse/internal/relay"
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

	// 后台任务在依赖释放之前停止：后注册的 defer 先执行，避免 worker 使用已关闭的连接。
	background := newWorkers(log, cfg.App.ShutdownTimeout)
	defer background.stop()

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

	mediaStore := media.NewFSStore(cfg.Media.Root)
	if err := mediaStore.Ensure(); err != nil {
		return fmt.Errorf("初始化媒体存储: %w", err)
	}
	mediaService := media.NewService(media.Options{
		Repo:      media.NewRepository(db),
		Store:     mediaStore,
		Processor: media.NewProcessor(cfg.Media),
		IDs:       node,
		Config:    cfg.Media,
	})
	mediaWorker := media.NewCleanupWorker(db, mediaStore, cfg.Media, log)
	release.add("媒体目录扫描", func(time.Time) error { return mediaWorker.Close() })
	mediaLimiter := auth.NewRateLimiter(cache, cfg.Media.Upload.Window)

	signer := auth.NewSigner(cfg.Auth)
	sessions := auth.NewSessionStore(cache)
	limiter := auth.NewRateLimiter(cache, cfg.Auth.RateLimit.Window)
	accountRepo := account.NewRepository(db)
	accountService, err := account.NewService(account.Options{
		Repo:     accountRepo,
		IDs:      node,
		Signer:   signer,
		Sessions: sessions,
		Limiter:  limiter,
		Config:   cfg,
		Redis:    cache,
	})
	if err != nil {
		return fmt.Errorf("创建账号扩展服务: %w", err)
	}
	var emailWorker *account.EmailWorker
	if cfg.Auth.Email.Enabled {
		codes, err := account.NewCodeManager(cache, []byte(cfg.Auth.Email.Secret),
			cfg.Auth.Email.CodeTTL, cfg.Auth.Email.ResendInterval, 5)
		if err != nil {
			return fmt.Errorf("创建验证码组件: %w", err)
		}
		emailWorker, err = account.NewEmailWorker(accountRepo, account.NewSMTPMailer(cfg.Auth.Email.SMTP),
			codes, cfg.Auth.Email, log)
		if err != nil {
			return fmt.Errorf("创建邮件任务 worker: %w", err)
		}
	}
	deletionWorker := account.NewDeletionWorker(db, cfg.Account.Deletion, log)

	checker := health.NewChecker(cfg.Health.Timeout,
		mysql.NewProber(db),
		redis.NewProber(cache),
		rabbitmq.NewProber(queue),
	)

	// worker 使用独立会话（禁用库自动恢复）；依赖探测连接 queue 只用于 Ready 判断。
	workerSessions := rabbitmq.NewSessionFactory(cfg.RabbitMQ, "gopulse-worker")

	// 启动时先有期限地同步声明拓扑，声明失败则启动失败，不进入监听。
	declareCtx, cancelDeclare := context.WithTimeout(initCtx, cfg.Notification.Consumer.AMQPTimeout)
	declareErr := notification.DeclareTopology(declareCtx, workerSessions)
	cancelDeclare()
	if declareErr != nil {
		return fmt.Errorf("声明通知拓扑: %w", declareErr)
	}
	feedDeclareCtx, cancelFeedDeclare := context.WithTimeout(initCtx, cfg.Feed.Consumer.AMQPTimeout)
	feedDeclareErr := feed.DeclareTopology(feedDeclareCtx, workerSessions)
	cancelFeedDeclare()
	if feedDeclareErr != nil {
		return fmt.Errorf("声明 Feed 拓扑: %w", feedDeclareErr)
	}

	relayWorker := relay.New(relay.Options{
		Store:     relay.NewMySQLStore(db),
		Publisher: rabbitmq.NewPublisher(workerSessions, outbox.ExchangeName, queue),
		Logger:    log,
		Config:    cfg.Relay,
	})
	consumer := notification.NewConsumer(notification.ConsumerOptions{
		Store:   notification.NewRepository(db),
		Factory: workerSessions,
		Prober:  queue,
		Logger:  log,
		Config:  cfg.Notification.Consumer,
	})
	feedRepo := feed.NewRepository(db)
	feedCache := feed.NewCache(cache, cfg.Feed.Rebuild.LockTTL)
	feedCache.SetLogger(log)
	feedConsumer := feed.NewConsumer(feed.ConsumerOptions{
		Store:   feedRepo,
		Cache:   feedCache,
		Factory: workerSessions,
		Prober:  queue,
		Logger:  log,
		Config:  cfg.Feed.Consumer,
	})
	hotRepo := hot.NewRepository(db, hot.ScoreConfig{
		LikeWeight:     cfg.Hot.Score.LikeWeight,
		CommentWeight:  cfg.Hot.Score.CommentWeight,
		CollectWeight:  cfg.Hot.Score.CollectWeight,
		SmoothingHours: cfg.Hot.Score.SmoothingHours,
		Exponent:       cfg.Hot.Score.Exponent,
	})
	hotCache := hot.NewCache(cache, cfg.Hot.RankTTL, cfg.Hot.Materialize.LockTTL)
	hotCache.SetLogger(log)
	hotBuilder := hot.NewBuilder(hot.BuilderOptions{
		Store:  hotRepo,
		Cache:  hotCache,
		Logger: log,
	})
	hotWorker := hot.NewWorker(hot.WorkerOptions{
		Builder:  hotBuilder,
		Cache:    hotCache,
		Interval: cfg.Hot.Materialize.Interval,
		Timeout:  cfg.Hot.Materialize.Timeout,
		Logger:   log,
	})

	searchRepo := search.NewRepository(db)
	searchCache := search.NewCache(cache, cfg.Search.Hot.RankTTL, cfg.Search.Hot.Materialize.LockTTL)
	searchCache.SetLogger(log)
	searchBuilder := search.NewBuilder(search.BuilderOptions{
		Store:  searchRepo,
		Cache:  searchCache,
		Window: cfg.Search.Hot.Window,
		Logger: log,
	})
	searchWorker := search.NewWorker(search.WorkerOptions{
		Builder:        searchBuilder,
		Cache:          searchCache,
		Cleaner:        searchRepo,
		Interval:       cfg.Search.Hot.Materialize.Interval,
		Timeout:        cfg.Search.Hot.Materialize.Timeout,
		Retention:      cfg.Search.Hot.Retention,
		CleanupTimeout: cfg.Search.Hot.Materialize.Timeout,
		Logger:         log,
	})

	discoverRepo := discover.NewRepository(db, discover.ScoreConfig{
		LikeWeight:     cfg.Hot.Score.LikeWeight,
		CommentWeight:  cfg.Hot.Score.CommentWeight,
		CollectWeight:  cfg.Hot.Score.CollectWeight,
		SmoothingHours: cfg.Hot.Score.SmoothingHours,
		Exponent:       cfg.Hot.Score.Exponent,
	})
	discoverCache := discover.NewCache(cache, cfg.Discover.RankTTL, cfg.Discover.Materialize.LockTTL)
	discoverCache.SetLogger(log)
	discoverBuilder := discover.NewBuilder(discover.BuilderOptions{
		Store:        discoverRepo,
		Cache:        discoverCache,
		Window:       cfg.Discover.Window,
		MaxPerAuthor: cfg.Discover.MaxPerAuthor,
		Logger:       log,
	})
	discoverWorker := discover.NewWorker(discover.WorkerOptions{
		Builder:  discoverBuilder,
		Cache:    discoverCache,
		Interval: cfg.Discover.Materialize.Interval,
		Timeout:  cfg.Discover.Materialize.Timeout,
		Logger:   log,
	})

	engine, err := router.New(router.Deps{
		Config:       cfg,
		Logger:       log,
		Health:       checker,
		IDs:          node,
		DB:           db,
		Redis:        cache,
		Signer:       signer,
		Sessions:     sessions,
		Limiter:      limiter,
		MediaLimiter: mediaLimiter,
		Account:      accountService,
		Media:        mediaService,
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

	// 拓扑声明成功后才启动 worker：relay 与消费者共用 worker ctx，退出时统一取消。
	tasks := []namedWorker{
		namedWorker{name: "outbox-relay", run: relayWorker.Run},
		namedWorker{name: "notification-consumer", run: consumer.Run},
		namedWorker{name: "feed-consumer", run: feedConsumer.Run},
		namedWorker{name: "hot-materializer", run: hotWorker.Run},
		namedWorker{name: "hot-search-materializer", run: searchWorker.Run},
		namedWorker{name: "discover-materializer", run: discoverWorker.Run},
		namedWorker{name: "account-deletion", run: deletionWorker.Run},
		namedWorker{name: "media-cleanup", run: mediaWorker.Run},
	}
	if emailWorker != nil {
		tasks = append(tasks, namedWorker{name: "email-worker", run: emailWorker.Run})
	}
	background.start(ctx, tasks...)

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

	// 退出预算由 HTTP 优雅退出、后台任务停止与依赖清理共享：
	// 三者使用同一截止时间，任一环节阻塞都不会把进程拖过 app.shutdown_timeout。
	shutdownDeadline := time.Now().Add(cfg.App.ShutdownTimeout)
	release.setDeadline(shutdownDeadline)
	background.setDeadline(shutdownDeadline)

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

// namedWorker 是一个具名的后台任务，run 在 ctx 取消后返回。
type namedWorker struct {
	name string
	run  func(ctx context.Context)
}

// workers 管理后台任务的生命周期，停止时与 HTTP 优雅退出共享同一截止时间。
type workers struct {
	log    *zap.Logger
	budget time.Duration

	mu       sync.Mutex
	tasks    []namedWorker
	wg       sync.WaitGroup
	cancel   context.CancelFunc
	deadline time.Time
	started  bool
	stopped  bool
}

func newWorkers(log *zap.Logger, budget time.Duration) *workers {
	return &workers{log: log, budget: budget}
}

// start 启动全部后台任务。重复调用只启动一次。
func (w *workers) start(parent context.Context, tasks ...namedWorker) {
	w.mu.Lock()
	if w.started {
		w.mu.Unlock()
		return
	}
	w.started = true
	ctx, cancel := context.WithCancel(parent)
	w.tasks, w.cancel = tasks, cancel
	w.mu.Unlock()

	for _, task := range tasks {
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			task.run(ctx)
		}()
		w.log.Info("后台任务已启动", zap.String("worker", task.name))
	}
}

// setDeadline 固定退出预算的终点，供后台任务停止与依赖清理共享。
func (w *workers) setDeadline(deadline time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deadline = deadline
}

// stop 取消后台任务并等待其返回，重复调用只执行一次。
// 未设置截止时间时按完整预算重新计算，保证启动中途失败也能正常退出。
// 超过截止时间时记录错误并继续退出，不阻塞进程。
func (w *workers) stop() {
	w.mu.Lock()
	if w.stopped || !w.started {
		w.stopped = true
		w.mu.Unlock()
		return
	}
	w.stopped = true
	cancel, tasks, deadline := w.cancel, w.tasks, w.deadline
	w.mu.Unlock()

	if deadline.IsZero() {
		deadline = time.Now().Add(w.budget)
	}
	cancel()

	done := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		w.log.Info("后台任务已停止", zap.Int("count", len(tasks)))
	case <-time.After(time.Until(deadline)):
		w.log.Error("等待后台任务退出超时，继续退出", zap.Int("count", len(tasks)))
	}
}
