package config

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func missingConfigPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "missing.yaml")
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载默认配置失败: %v", err)
	}

	cases := []struct {
		name string
		got  any
		want any
	}{
		{"app.env", cfg.App.Env, EnvDevelopment},
		{"app.port", cfg.App.Port, 8080},
		{"app.shutdown_timeout", cfg.App.ShutdownTimeout, 10 * time.Second},
		{"log.format", cfg.Log.Format, "console"},
		{"health.timeout", cfg.Health.Timeout, 2 * time.Second},
		{"mysql.port", cfg.MySQL.Port, 3306},
		{"mysql.database", cfg.MySQL.Database, "gopulse"},
		{"redis.addr", cfg.Redis.Addr, "127.0.0.1:6379"},
		{"rabbitmq.url", cfg.RabbitMQ.URL, "amqp://gopulse:gopulse123456@127.0.0.1:5672/gopulse"},
		{"snowflake.node_id", cfg.Snowflake.NodeID, int64(1)},
		{"post.max_body_bytes", cfg.Post.MaxBodyBytes, int64(32768)},
		{"post.page.default_limit", cfg.Post.Page.DefaultLimit, 20},
		{"post.page.max_limit", cfg.Post.Page.MaxLimit, 50},
		{"interaction.max_body_bytes", cfg.Interaction.MaxBodyBytes, int64(16384)},
		{"interaction.page.default_limit", cfg.Interaction.Page.DefaultLimit, 20},
		{"interaction.page.max_limit", cfg.Interaction.Page.MaxLimit, 50},
		{"hot.page.default_limit", cfg.Hot.Page.DefaultLimit, 20},
		{"hot.page.max_limit", cfg.Hot.Page.MaxLimit, 50},
		{"hot.read.timeout", cfg.Hot.Read.Timeout, 10 * time.Second},
		{"hot.materialize.interval", cfg.Hot.Materialize.Interval, 5 * time.Minute},
		{"hot.materialize.timeout", cfg.Hot.Materialize.Timeout, 5 * time.Second},
		{"hot.materialize.lock_ttl", cfg.Hot.Materialize.LockTTL, 10 * time.Second},
		{"hot.rank_ttl", cfg.Hot.RankTTL, 30 * time.Minute},
		{"hot.score.like_weight", cfg.Hot.Score.LikeWeight, 1.0},
		{"hot.score.comment_weight", cfg.Hot.Score.CommentWeight, 3.0},
		{"hot.score.collect_weight", cfg.Hot.Score.CollectWeight, 2.0},
		{"hot.score.smoothing_hours", cfg.Hot.Score.SmoothingHours, 2.0},
		{"hot.score.exponent", cfg.Hot.Score.Exponent, 1.2},
		{"relay.poll_interval", cfg.Relay.PollInterval, time.Second},
		{"relay.max_backoff", cfg.Relay.MaxBackoff, 30 * time.Second},
		{"relay.batch_size", cfg.Relay.BatchSize, 100},
		{"relay.publish_timeout", cfg.Relay.PublishTimeout, 5 * time.Second},
		{"relay.db_timeout", cfg.Relay.DBTimeout, 5 * time.Second},
		{"notification.page.default_limit", cfg.Notification.Page.DefaultLimit, 20},
		{"notification.page.max_limit", cfg.Notification.Page.MaxLimit, 50},
		{"notification.consumer.prefetch", cfg.Notification.Consumer.Prefetch, 10},
		{"notification.consumer.amqp_timeout", cfg.Notification.Consumer.AMQPTimeout, 5 * time.Second},
		{"notification.consumer.db_timeout", cfg.Notification.Consumer.DBTimeout, 5 * time.Second},
		{"notification.consumer.retry_backoff", cfg.Notification.Consumer.RetryBackoff, time.Second},
		{"notification.consumer.max_retry_backoff", cfg.Notification.Consumer.MaxRetryBackoff, 30 * time.Second},
		{"feed.page.default_limit", cfg.Feed.Page.DefaultLimit, 20},
		{"feed.page.max_limit", cfg.Feed.Page.MaxLimit, 50},
		{"feed.read.timeout", cfg.Feed.Read.Timeout, 10 * time.Second},
		{"feed.rebuild.lock_ttl", cfg.Feed.Rebuild.LockTTL, 10 * time.Second},
		{"feed.rebuild.timeout", cfg.Feed.Rebuild.Timeout, 5 * time.Second},
		{"feed.consumer.prefetch", cfg.Feed.Consumer.Prefetch, 10},
		{"feed.consumer.amqp_timeout", cfg.Feed.Consumer.AMQPTimeout, 5 * time.Second},
		{"feed.consumer.db_timeout", cfg.Feed.Consumer.DBTimeout, 5 * time.Second},
		{"feed.consumer.redis_timeout", cfg.Feed.Consumer.RedisTimeout, 5 * time.Second},
		{"feed.consumer.retry_backoff", cfg.Feed.Consumer.RetryBackoff, time.Second},
		{"feed.consumer.max_retry_backoff", cfg.Feed.Consumer.MaxRetryBackoff, 30 * time.Second},
		{"search.read_timeout", cfg.Search.ReadTimeout, 5 * time.Second},
		{"search.page.default_limit", cfg.Search.Page.DefaultLimit, 20},
		{"search.page.max_limit", cfg.Search.Page.MaxLimit, 50},
		{"search.rate_limit.window", cfg.Search.RateLimit.Window, time.Minute},
		{"search.rate_limit.ip_limit", cfg.Search.RateLimit.IPLimit, 60},
		{"search.term_dedupe_ttl", cfg.Search.TermDedupeTTL, 10 * time.Minute},
		{"search.hot.page.default_limit", cfg.Search.Hot.Page.DefaultLimit, 10},
		{"search.hot.page.max_limit", cfg.Search.Hot.Page.MaxLimit, 20},
		{"search.hot.read.timeout", cfg.Search.Hot.Read.Timeout, 10 * time.Second},
		{"search.hot.materialize.interval", cfg.Search.Hot.Materialize.Interval, 5 * time.Minute},
		{"search.hot.materialize.timeout", cfg.Search.Hot.Materialize.Timeout, 5 * time.Second},
		{"search.hot.materialize.lock_ttl", cfg.Search.Hot.Materialize.LockTTL, 10 * time.Second},
		{"search.hot.rank_ttl", cfg.Search.Hot.RankTTL, 30 * time.Minute},
		{"search.hot.window", cfg.Search.Hot.Window, 24 * time.Hour},
		{"search.hot.retention", cfg.Search.Hot.Retention, 168 * time.Hour},
		{"discover.page.default_limit", cfg.Discover.Page.DefaultLimit, 20},
		{"discover.page.max_limit", cfg.Discover.Page.MaxLimit, 50},
		{"discover.read.timeout", cfg.Discover.Read.Timeout, 10 * time.Second},
		{"discover.materialize.interval", cfg.Discover.Materialize.Interval, 5 * time.Minute},
		{"discover.materialize.timeout", cfg.Discover.Materialize.Timeout, 5 * time.Second},
		{"discover.materialize.lock_ttl", cfg.Discover.Materialize.LockTTL, 10 * time.Second},
		{"discover.rank_ttl", cfg.Discover.RankTTL, 30 * time.Minute},
		{"discover.window", cfg.Discover.Window, 72 * time.Hour},
		{"discover.max_per_author", cfg.Discover.MaxPerAuthor, 2},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %v, want %v", tc.name, tc.got, tc.want)
		}
	}
}

func TestLoadFromFileMergesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := []byte("app:\n  port: 9090\nmysql:\n  password: custom\n  max_idle_conns: 5\n")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("写入临时配置失败: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.App.Port != 9090 {
		t.Errorf("app.port = %d, want 9090", cfg.App.Port)
	}
	if cfg.MySQL.Password != "custom" {
		t.Errorf("mysql.password = %q, want custom", cfg.MySQL.Password)
	}
	if cfg.MySQL.MaxIdleConns != 5 {
		t.Errorf("mysql.max_idle_conns = %d, want 5", cfg.MySQL.MaxIdleConns)
	}
	if cfg.MySQL.Port != 3306 {
		t.Errorf("未覆盖的 mysql.port 应保留默认值 3306，实际为 %d", cfg.MySQL.Port)
	}
}

func TestLoadEnvOverride(t *testing.T) {
	t.Setenv("GOPULSE_APP_PORT", "9999")
	t.Setenv("GOPULSE_APP_READ_TIMEOUT", "3s")
	t.Setenv("GOPULSE_MYSQL_PASSWORD", "from-env")

	cfg, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.App.Port != 9999 {
		t.Errorf("app.port = %d, want 9999", cfg.App.Port)
	}
	if cfg.App.ReadTimeout != 3*time.Second {
		t.Errorf("app.read_timeout = %s, want 3s", cfg.App.ReadTimeout)
	}
	if cfg.MySQL.Password != "from-env" {
		t.Errorf("mysql.password = %q, want from-env", cfg.MySQL.Password)
	}
}

func TestValidateRejectsInvalidConfig(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Config)
		wantMsg string
	}{
		{"未知环境", func(c *Config) { c.App.Env = "staging" }, "app.env"},
		{"端口越界", func(c *Config) { c.App.Port = 70000 }, "app.port"},
		{"超时为负", func(c *Config) { c.App.ShutdownTimeout = 0 }, "app.shutdown_timeout"},
		{"日志级别非法", func(c *Config) { c.Log.Level = "trace" }, "log.level"},
		{"日志格式非法", func(c *Config) { c.Log.Format = "xml" }, "log.format"},
		{"缺少数据库名", func(c *Config) { c.MySQL.Database = "" }, "mysql.database"},
		{"空闲连接超过上限", func(c *Config) { c.MySQL.MaxIdleConns = 99 }, "mysql.max_idle_conns"},
		{"Redis 地址为空", func(c *Config) { c.Redis.Addr = "" }, "redis.addr"},
		{"MQ 协议错误", func(c *Config) { c.RabbitMQ.URL = "http://127.0.0.1:5672" }, "rabbitmq.url"},
		{"MQ 缺少主机", func(c *Config) { c.RabbitMQ.URL = "amqp:///gopulse" }, "rabbitmq.url"},
		{"节点号越界", func(c *Config) { c.Snowflake.NodeID = 2048 }, "snowflake.node_id"},
		{"发帖请求体上限非正", func(c *Config) { c.Post.MaxBodyBytes = 0 }, "post.max_body_bytes"},
		{"默认分页条数非正", func(c *Config) { c.Post.Page.DefaultLimit = 0 }, "post.page.default_limit"},
		{"分页上限小于默认值", func(c *Config) {
			c.Post.Page.DefaultLimit = 20
			c.Post.Page.MaxLimit = 19
		}, "post.page.max_limit"},
		{"分页上限超过硬上限", func(c *Config) { c.Post.Page.MaxLimit = MaxPostPageLimit + 1 }, "post.page.max_limit"},
		{"评论请求体上限非正", func(c *Config) { c.Interaction.MaxBodyBytes = 0 }, "interaction.max_body_bytes"},
		{"互动默认分页非正", func(c *Config) { c.Interaction.Page.DefaultLimit = 0 }, "interaction.page.default_limit"},
		{"互动分页上限小于默认值", func(c *Config) {
			c.Interaction.Page.DefaultLimit = 20
			c.Interaction.Page.MaxLimit = 19
		}, "interaction.page.max_limit"},
		{"互动分页上限超过硬上限", func(c *Config) {
			c.Interaction.Page.MaxLimit = MaxInteractionPageLimit + 1
		}, "interaction.page.max_limit"},
		{"轮询间隔过短", func(c *Config) { c.Relay.PollInterval = 50 * time.Millisecond }, "relay.poll_interval"},
		{"退避上限小于轮询间隔", func(c *Config) {
			c.Relay.PollInterval = time.Second
			c.Relay.MaxBackoff = 500 * time.Millisecond
		}, "relay.max_backoff"},
		{"批量大小为零", func(c *Config) { c.Relay.BatchSize = 0 }, "relay.batch_size"},
		{"批量大小超过上限", func(c *Config) { c.Relay.BatchSize = MaxRelayBatchSize + 1 }, "relay.batch_size"},
		{"发布超时为零", func(c *Config) { c.Relay.PublishTimeout = 0 }, "relay.publish_timeout"},
		{"relay 数据库超时为零", func(c *Config) { c.Relay.DBTimeout = 0 }, "relay.db_timeout"},
		{"通知默认分页非正", func(c *Config) { c.Notification.Page.DefaultLimit = 0 }, "notification.page.default_limit"},
		{"通知分页上限小于默认值", func(c *Config) {
			c.Notification.Page.DefaultLimit = 20
			c.Notification.Page.MaxLimit = 19
		}, "notification.page.max_limit"},
		{"通知分页上限超过硬上限", func(c *Config) {
			c.Notification.Page.MaxLimit = MaxNotificationPageLimit + 1
		}, "notification.page.max_limit"},
		{"预取为零", func(c *Config) { c.Notification.Consumer.Prefetch = 0 }, "notification.consumer.prefetch"},
		{"预取超过上限", func(c *Config) {
			c.Notification.Consumer.Prefetch = MaxConsumerPrefetch + 1
		}, "notification.consumer.prefetch"},
		{"消费 AMQP 超时为零", func(c *Config) { c.Notification.Consumer.AMQPTimeout = 0 }, "notification.consumer.amqp_timeout"},
		{"消费数据库超时为零", func(c *Config) { c.Notification.Consumer.DBTimeout = 0 }, "notification.consumer.db_timeout"},
		{"消费退避过短", func(c *Config) {
			c.Notification.Consumer.RetryBackoff = 10 * time.Millisecond
		}, "notification.consumer.retry_backoff"},
		{"消费退避上限小于起点", func(c *Config) {
			c.Notification.Consumer.RetryBackoff = time.Second
			c.Notification.Consumer.MaxRetryBackoff = 500 * time.Millisecond
		}, "notification.consumer.max_retry_backoff"},
		{"Feed 默认分页非正", func(c *Config) { c.Feed.Page.DefaultLimit = 0 }, "feed.page.default_limit"},
		{"Feed 分页上限小于默认值", func(c *Config) {
			c.Feed.Page.DefaultLimit = 20
			c.Feed.Page.MaxLimit = 19
		}, "feed.page.max_limit"},
		{"Feed 分页上限超过硬上限", func(c *Config) {
			c.Feed.Page.MaxLimit = MaxFeedPageLimit + 1
		}, "feed.page.max_limit"},
		{"Feed 读取期限非正", func(c *Config) { c.Feed.Read.Timeout = 0 }, "feed.read.timeout"},
		{"Feed 读取期限不大于重建期限", func(c *Config) {
			c.Feed.Read.Timeout = 5 * time.Second
			c.Feed.Rebuild.Timeout = 5 * time.Second
		}, "feed.read.timeout"},
		{"Feed 重建期限非正", func(c *Config) { c.Feed.Rebuild.Timeout = 0 }, "feed.rebuild.timeout"},
		{"Feed 重建锁 TTL 非正", func(c *Config) { c.Feed.Rebuild.LockTTL = 0 }, "feed.rebuild.lock_ttl"},
		{"Feed 重建锁 TTL 小于重建期限", func(c *Config) {
			c.Feed.Rebuild.Timeout = 6 * time.Second
			c.Feed.Rebuild.LockTTL = 5 * time.Second
		}, "feed.rebuild.lock_ttl"},
		{"Feed 预取为零", func(c *Config) { c.Feed.Consumer.Prefetch = 0 }, "feed.consumer.prefetch"},
		{"Feed 预取超过上限", func(c *Config) {
			c.Feed.Consumer.Prefetch = MaxConsumerPrefetch + 1
		}, "feed.consumer.prefetch"},
		{"Feed AMQP 超时为零", func(c *Config) { c.Feed.Consumer.AMQPTimeout = 0 }, "feed.consumer.amqp_timeout"},
		{"Feed 数据库超时为零", func(c *Config) { c.Feed.Consumer.DBTimeout = 0 }, "feed.consumer.db_timeout"},
		{"Feed Redis 超时为零", func(c *Config) { c.Feed.Consumer.RedisTimeout = 0 }, "feed.consumer.redis_timeout"},
		{"Feed 消费退避过短", func(c *Config) {
			c.Feed.Consumer.RetryBackoff = 10 * time.Millisecond
		}, "feed.consumer.retry_backoff"},
		{"Feed 消费退避上限小于起点", func(c *Config) {
			c.Feed.Consumer.RetryBackoff = time.Second
			c.Feed.Consumer.MaxRetryBackoff = 500 * time.Millisecond
		}, "feed.consumer.max_retry_backoff"},
		{"热榜默认分页非正", func(c *Config) { c.Hot.Page.DefaultLimit = 0 }, "hot.page.default_limit"},
		{"热榜分页上限小于默认值", func(c *Config) {
			c.Hot.Page.DefaultLimit = 20
			c.Hot.Page.MaxLimit = 19
		}, "hot.page.max_limit"},
		{"热榜分页上限超过硬上限", func(c *Config) {
			c.Hot.Page.MaxLimit = MaxHotPageLimit + 1
		}, "hot.page.max_limit"},
		{"热榜读取期限非正", func(c *Config) { c.Hot.Read.Timeout = 0 }, "hot.read.timeout"},
		{"热榜读取期限不大于构建期限", func(c *Config) {
			c.Hot.Read.Timeout = 5 * time.Second
			c.Hot.Materialize.Timeout = 5 * time.Second
		}, "hot.read.timeout"},
		{"热榜构建期限非正", func(c *Config) { c.Hot.Materialize.Timeout = 0 }, "hot.materialize.timeout"},
		{"热榜构建锁 TTL 非正", func(c *Config) { c.Hot.Materialize.LockTTL = 0 }, "hot.materialize.lock_ttl"},
		{"热榜构建锁 TTL 小于构建期限", func(c *Config) {
			c.Hot.Materialize.Timeout = 6 * time.Second
			c.Hot.Materialize.LockTTL = 5 * time.Second
		}, "hot.materialize.lock_ttl"},
		{"热榜刷新间隔过短", func(c *Config) {
			c.Hot.Materialize.Interval = 500 * time.Millisecond
		}, "hot.materialize.interval"},
		{"热榜 TTL 非正", func(c *Config) { c.Hot.RankTTL = 0 }, "hot.rank_ttl"},
		{"热榜 TTL 不大于刷新间隔", func(c *Config) {
			c.Hot.RankTTL = 5 * time.Minute
			c.Hot.Materialize.Interval = 5 * time.Minute
		}, "hot.rank_ttl"},
		{"热榜点赞权重为负", func(c *Config) { c.Hot.Score.LikeWeight = -1 }, "hot.score.like_weight"},
		{"热榜权重全为零", func(c *Config) {
			c.Hot.Score.LikeWeight = 0
			c.Hot.Score.CommentWeight = 0
			c.Hot.Score.CollectWeight = 0
		}, "hot.score"},
		{"热榜平滑项为零", func(c *Config) { c.Hot.Score.SmoothingHours = 0 }, "hot.score.smoothing_hours"},
		{"热榜指数为负", func(c *Config) { c.Hot.Score.Exponent = -1 }, "hot.score.exponent"},
		{"热榜权重为 NaN", func(c *Config) { c.Hot.Score.LikeWeight = math.NaN() }, "hot.score.like_weight"},
		{"热榜权重为 Inf", func(c *Config) { c.Hot.Score.CommentWeight = math.Inf(1) }, "hot.score.comment_weight"},
		{"热榜平滑项为 NaN", func(c *Config) { c.Hot.Score.SmoothingHours = math.NaN() }, "hot.score.smoothing_hours"},
		{"热榜指数为 Inf", func(c *Config) { c.Hot.Score.Exponent = math.Inf(1) }, "hot.score.exponent"},
		{"热榜指数导致 POW 溢出", func(c *Config) { c.Hot.Score.Exponent = 1000 }, "hot.score.exponent"},
		{"热榜点赞权重超过上限", func(c *Config) {
			c.Hot.Score.LikeWeight = math.Nextafter(MaxHotScoreWeight, math.Inf(1))
		}, "hot.score.like_weight"},
		{"热榜评论权重导致乘法溢出", func(c *Config) {
			c.Hot.Score.CommentWeight = math.MaxFloat64
		}, "hot.score.comment_weight"},
		{"热榜收藏权重超过上限", func(c *Config) {
			c.Hot.Score.CollectWeight = math.Nextafter(MaxHotScoreWeight, math.Inf(1))
		}, "hot.score.collect_weight"},
		{"热榜平滑项低于下限", func(c *Config) {
			c.Hot.Score.SmoothingHours = math.Nextafter(MinHotScoreSmoothingHours, 0)
		}, "hot.score.smoothing_hours"},
		{"热榜平滑项导致分母下溢", func(c *Config) {
			c.Hot.Score.SmoothingHours = math.SmallestNonzeroFloat64
		}, "hot.score.smoothing_hours"},
		{"热榜平滑项超过上限", func(c *Config) {
			c.Hot.Score.SmoothingHours = math.Nextafter(MaxHotScoreSmoothingHours, math.Inf(1))
		}, "hot.score.smoothing_hours"},
		{"热榜平滑项导致 POW 溢出", func(c *Config) {
			c.Hot.Score.SmoothingHours = math.MaxFloat64
		}, "hot.score.smoothing_hours"},
		{"热榜指数超过上限", func(c *Config) {
			c.Hot.Score.Exponent = math.Nextafter(MaxHotScoreExponent, math.Inf(1))
		}, "hot.score.exponent"},
		{"搜索默认分页非正", func(c *Config) { c.Search.Page.DefaultLimit = 0 }, "search.page.default_limit"},
		{"搜索分页上限超过硬上限", func(c *Config) {
			c.Search.Page.DefaultLimit = 20
			c.Search.Page.MaxLimit = MaxSearchPageLimit + 1
		}, "search.page.max_limit"},
		{"搜索读取期限非正", func(c *Config) { c.Search.ReadTimeout = 0 }, "search.read_timeout"},
		{"搜索限流窗口过短", func(c *Config) { c.Search.RateLimit.Window = 500 * time.Millisecond }, "search.rate_limit.window"},
		{"搜索限流配额非正", func(c *Config) { c.Search.RateLimit.IPLimit = 0 }, "search.rate_limit.ip_limit"},
		{"搜索去重窗口非正", func(c *Config) { c.Search.TermDedupeTTL = 0 }, "search.term_dedupe_ttl"},
		{"热搜词默认分页非正", func(c *Config) { c.Search.Hot.Page.DefaultLimit = 0 }, "search.hot.page.default_limit"},
		{"热搜词分页上限超过硬上限", func(c *Config) {
			c.Search.Hot.Page.DefaultLimit = 10
			c.Search.Hot.Page.MaxLimit = MaxHotSearchPageLimit + 1
		}, "search.hot.page.max_limit"},
		{"热搜词读取期限非正", func(c *Config) { c.Search.Hot.Read.Timeout = 0 }, "search.hot.read.timeout"},
		{"热搜词读取期限不大于构建期限", func(c *Config) {
			c.Search.Hot.Read.Timeout = 5 * time.Second
			c.Search.Hot.Materialize.Timeout = 5 * time.Second
		}, "search.hot.read.timeout"},
		{"热搜词构建锁 TTL 小于构建期限", func(c *Config) {
			c.Search.Hot.Materialize.Timeout = 6 * time.Second
			c.Search.Hot.Materialize.LockTTL = 5 * time.Second
		}, "search.hot.materialize.lock_ttl"},
		{"热搜词刷新间隔过短", func(c *Config) {
			c.Search.Hot.Materialize.Interval = 500 * time.Millisecond
		}, "search.hot.materialize.interval"},
		{"热搜词 TTL 不大于刷新间隔", func(c *Config) {
			c.Search.Hot.RankTTL = 5 * time.Minute
			c.Search.Hot.Materialize.Interval = 5 * time.Minute
		}, "search.hot.rank_ttl"},
		{"热搜词窗口非整小时", func(c *Config) {
			c.Search.Hot.Window = 90 * time.Minute
		}, "search.hot.window"},
		{"热搜词窗口过短", func(c *Config) {
			c.Search.Hot.Window = 0
		}, "search.hot.window"},
		{"热搜词保留时间小于窗口", func(c *Config) {
			c.Search.Hot.Window = 24 * time.Hour
			c.Search.Hot.Retention = 23 * time.Hour
		}, "search.hot.retention"},
		{"发现默认分页非正", func(c *Config) { c.Discover.Page.DefaultLimit = 0 }, "discover.page.default_limit"},
		{"发现分页上限小于默认值", func(c *Config) {
			c.Discover.Page.DefaultLimit = 20
			c.Discover.Page.MaxLimit = 19
		}, "discover.page.max_limit"},
		{"发现分页上限超过硬上限", func(c *Config) {
			c.Discover.Page.DefaultLimit = 20
			c.Discover.Page.MaxLimit = MaxDiscoverPageLimit + 1
		}, "discover.page.max_limit"},
		{"发现读取期限非正", func(c *Config) { c.Discover.Read.Timeout = 0 }, "discover.read.timeout"},
		{"发现读取期限不大于构建期限", func(c *Config) {
			c.Discover.Read.Timeout = 5 * time.Second
			c.Discover.Materialize.Timeout = 5 * time.Second
		}, "discover.read.timeout"},
		{"发现构建锁 TTL 小于构建期限", func(c *Config) {
			c.Discover.Materialize.Timeout = 6 * time.Second
			c.Discover.Materialize.LockTTL = 5 * time.Second
		}, "discover.materialize.lock_ttl"},
		{"发现刷新间隔过短", func(c *Config) {
			c.Discover.Materialize.Interval = 500 * time.Millisecond
		}, "discover.materialize.interval"},
		{"发现 TTL 不大于刷新间隔", func(c *Config) {
			c.Discover.RankTTL = 5 * time.Minute
			c.Discover.Materialize.Interval = 5 * time.Minute
		}, "discover.rank_ttl"},
		{"发现窗口过短", func(c *Config) { c.Discover.Window = 30 * time.Minute }, "discover.window"},
		{"发现窗口过长", func(c *Config) { c.Discover.Window = 721 * time.Hour }, "discover.window"},
		{"发现每作者上限过小", func(c *Config) { c.Discover.MaxPerAuthor = 0 }, "discover.max_per_author"},
		{"发现每作者上限过大", func(c *Config) { c.Discover.MaxPerAuthor = 11 }, "discover.max_per_author"},
	}

	base, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载默认配置失败: %v", err)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := *base
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil {
				t.Fatal("期望校验失败，实际通过")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("错误信息 %q 未包含 %q", err.Error(), tc.wantMsg)
			}
		})
	}
}

func TestValidateAcceptsHotScoreBounds(t *testing.T) {
	base, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载默认配置失败: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*HotScoreConfig)
	}{
		{"权重和指数上限、平滑项下限", func(s *HotScoreConfig) {
			s.LikeWeight, s.CommentWeight, s.CollectWeight = MaxHotScoreWeight, MaxHotScoreWeight, MaxHotScoreWeight
			s.SmoothingHours, s.Exponent = MinHotScoreSmoothingHours, MaxHotScoreExponent
		}},
		{"权重、指数和平滑项上限", func(s *HotScoreConfig) {
			s.LikeWeight, s.CommentWeight, s.CollectWeight = MaxHotScoreWeight, MaxHotScoreWeight, MaxHotScoreWeight
			s.SmoothingHours, s.Exponent = MaxHotScoreSmoothingHours, MaxHotScoreExponent
		}},
		{"仅一个正权重", func(s *HotScoreConfig) {
			s.LikeWeight, s.CommentWeight, s.CollectWeight = 0, 0, 1
		}},
		{"指数接近零", func(s *HotScoreConfig) {
			s.Exponent = math.SmallestNonzeroFloat64
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := *base
			tc.mutate(&cfg.Hot.Score)
			if err := cfg.Validate(); err != nil {
				t.Fatalf("合法边界参数不应报错: %v", err)
			}
		})
	}
}

func TestLoadAuthDefaults(t *testing.T) {
	cfg, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载默认配置失败: %v", err)
	}

	if cfg.Auth.JWTSecret != "" {
		t.Errorf("auth.jwt_secret 不应有默认值，实际为 %q", cfg.Auth.JWTSecret)
	}
	if cfg.Auth.JWTIssuer != "gopulse" {
		t.Errorf("auth.jwt_issuer = %q, want gopulse", cfg.Auth.JWTIssuer)
	}
	if cfg.Auth.TokenTTL != 24*time.Hour {
		t.Errorf("auth.token_ttl = %s, want 24h", cfg.Auth.TokenTTL)
	}
	if cfg.Auth.MaxBodyBytes != 16384 {
		t.Errorf("auth.max_body_bytes = %d, want 16384", cfg.Auth.MaxBodyBytes)
	}
	if cfg.Auth.RateLimit.Window != time.Minute {
		t.Errorf("auth.rate_limit.window = %s, want 1m", cfg.Auth.RateLimit.Window)
	}
	if cfg.Auth.RateLimit.RegisterIPLimit != 5 ||
		cfg.Auth.RateLimit.LoginIPLimit != 30 ||
		cfg.Auth.RateLimit.LoginUsernameLimit != 10 {
		t.Errorf("限流默认值异常: %+v", cfg.Auth.RateLimit)
	}
	if len(cfg.App.TrustedProxies) != 0 {
		t.Errorf("app.trusted_proxies 默认为空，实际为 %v", cfg.App.TrustedProxies)
	}
}

func TestLoadAuthFromEnvOnly(t *testing.T) {
	// 未创建本地配置文件时，认证与限流配置必须能只靠环境变量生效。
	t.Setenv("GOPULSE_AUTH_JWT_SECRET", strings.Repeat("s", 32))
	t.Setenv("GOPULSE_AUTH_JWT_ISSUER", "custom")
	t.Setenv("GOPULSE_AUTH_TOKEN_TTL", "2h")
	t.Setenv("GOPULSE_AUTH_MAX_BODY_BYTES", "1024")
	t.Setenv("GOPULSE_AUTH_RATE_LIMIT_WINDOW", "30s")
	t.Setenv("GOPULSE_AUTH_RATE_LIMIT_REGISTER_IP_LIMIT", "1")
	t.Setenv("GOPULSE_AUTH_RATE_LIMIT_LOGIN_IP_LIMIT", "2")
	t.Setenv("GOPULSE_AUTH_RATE_LIMIT_LOGIN_USERNAME_LIMIT", "3")
	t.Setenv("GOPULSE_APP_TRUSTED_PROXIES", "10.0.0.1,192.168.0.0/16")

	cfg, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if err := cfg.ValidateAuth(); err != nil {
		t.Fatalf("环境变量应提供合法的认证配置: %v", err)
	}

	if cfg.Auth.JWTIssuer != "custom" || cfg.Auth.TokenTTL != 2*time.Hour || cfg.Auth.MaxBodyBytes != 1024 {
		t.Errorf("认证配置未从环境变量读取: %+v", cfg.Auth)
	}
	if cfg.Auth.RateLimit.Window != 30*time.Second ||
		cfg.Auth.RateLimit.RegisterIPLimit != 1 ||
		cfg.Auth.RateLimit.LoginIPLimit != 2 ||
		cfg.Auth.RateLimit.LoginUsernameLimit != 3 {
		t.Errorf("限流配置未从环境变量读取: %+v", cfg.Auth.RateLimit)
	}
	if got := strings.Join(cfg.App.TrustedProxies, ","); got != "10.0.0.1,192.168.0.0/16" {
		t.Errorf("app.trusted_proxies = %q", got)
	}
}

func TestLoadPostFromEnv(t *testing.T) {
	t.Setenv("GOPULSE_POST_MAX_BODY_BYTES", "4096")
	t.Setenv("GOPULSE_POST_PAGE_DEFAULT_LIMIT", "10")
	t.Setenv("GOPULSE_POST_PAGE_MAX_LIMIT", "100")

	cfg, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Post.MaxBodyBytes != 4096 {
		t.Errorf("post.max_body_bytes = %d, want 4096", cfg.Post.MaxBodyBytes)
	}
	if cfg.Post.Page.DefaultLimit != 10 || cfg.Post.Page.MaxLimit != 100 {
		t.Errorf("分页配置未从环境变量读取: %+v", cfg.Post.Page)
	}
	// 迁移命令只做共享配置校验，必须接受合法的分页上限边界值。
	if err := cfg.Validate(); err != nil {
		t.Fatalf("合法配置不应报错: %v", err)
	}
}

func TestLoadRelayAndNotificationFromEnv(t *testing.T) {
	t.Setenv("GOPULSE_RELAY_POLL_INTERVAL", "200ms")
	t.Setenv("GOPULSE_RELAY_MAX_BACKOFF", "5s")
	t.Setenv("GOPULSE_RELAY_BATCH_SIZE", "7")
	t.Setenv("GOPULSE_RELAY_PUBLISH_TIMEOUT", "3s")
	t.Setenv("GOPULSE_RELAY_DB_TIMEOUT", "2s")
	t.Setenv("GOPULSE_NOTIFICATION_PAGE_DEFAULT_LIMIT", "5")
	t.Setenv("GOPULSE_NOTIFICATION_PAGE_MAX_LIMIT", "100")
	t.Setenv("GOPULSE_NOTIFICATION_CONSUMER_PREFETCH", "3")
	t.Setenv("GOPULSE_NOTIFICATION_CONSUMER_AMQP_TIMEOUT", "4s")
	t.Setenv("GOPULSE_NOTIFICATION_CONSUMER_DB_TIMEOUT", "2s")
	t.Setenv("GOPULSE_NOTIFICATION_CONSUMER_RETRY_BACKOFF", "150ms")
	t.Setenv("GOPULSE_NOTIFICATION_CONSUMER_MAX_RETRY_BACKOFF", "9s")

	cfg, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Relay.PollInterval != 200*time.Millisecond || cfg.Relay.MaxBackoff != 5*time.Second ||
		cfg.Relay.BatchSize != 7 || cfg.Relay.PublishTimeout != 3*time.Second ||
		cfg.Relay.DBTimeout != 2*time.Second {
		t.Errorf("relay 配置未从环境变量读取: %+v", cfg.Relay)
	}
	if cfg.Notification.Page.DefaultLimit != 5 || cfg.Notification.Page.MaxLimit != 100 {
		t.Errorf("通知分页配置未从环境变量读取: %+v", cfg.Notification.Page)
	}
	if cfg.Notification.Consumer.Prefetch != 3 ||
		cfg.Notification.Consumer.AMQPTimeout != 4*time.Second ||
		cfg.Notification.Consumer.DBTimeout != 2*time.Second ||
		cfg.Notification.Consumer.RetryBackoff != 150*time.Millisecond ||
		cfg.Notification.Consumer.MaxRetryBackoff != 9*time.Second {
		t.Errorf("消费者配置未从环境变量读取: %+v", cfg.Notification.Consumer)
	}
	// 迁移命令只做共享配置校验，必须接受合法的边界值。
	if err := cfg.Validate(); err != nil {
		t.Fatalf("合法配置不应报错: %v", err)
	}
}

func TestLoadFeedFromEnv(t *testing.T) {
	t.Setenv("GOPULSE_FEED_PAGE_DEFAULT_LIMIT", "10")
	t.Setenv("GOPULSE_FEED_PAGE_MAX_LIMIT", "60")
	t.Setenv("GOPULSE_FEED_READ_TIMEOUT", "9s")
	t.Setenv("GOPULSE_FEED_REBUILD_LOCK_TTL", "12s")
	t.Setenv("GOPULSE_FEED_REBUILD_TIMEOUT", "4s")
	t.Setenv("GOPULSE_FEED_CONSUMER_PREFETCH", "4")
	t.Setenv("GOPULSE_FEED_CONSUMER_AMQP_TIMEOUT", "6s")
	t.Setenv("GOPULSE_FEED_CONSUMER_DB_TIMEOUT", "3s")
	t.Setenv("GOPULSE_FEED_CONSUMER_REDIS_TIMEOUT", "2s")
	t.Setenv("GOPULSE_FEED_CONSUMER_RETRY_BACKOFF", "200ms")
	t.Setenv("GOPULSE_FEED_CONSUMER_MAX_RETRY_BACKOFF", "8s")

	cfg, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Feed.Page.DefaultLimit != 10 || cfg.Feed.Page.MaxLimit != 60 {
		t.Errorf("Feed 分页配置未从环境变量读取: %+v", cfg.Feed.Page)
	}
	if cfg.Feed.Read.Timeout != 9*time.Second ||
		cfg.Feed.Rebuild.LockTTL != 12*time.Second ||
		cfg.Feed.Rebuild.Timeout != 4*time.Second {
		t.Errorf("Feed 读取/重建配置未从环境变量读取: %+v", cfg.Feed)
	}
	if cfg.Feed.Consumer.Prefetch != 4 ||
		cfg.Feed.Consumer.AMQPTimeout != 6*time.Second ||
		cfg.Feed.Consumer.DBTimeout != 3*time.Second ||
		cfg.Feed.Consumer.RedisTimeout != 2*time.Second ||
		cfg.Feed.Consumer.RetryBackoff != 200*time.Millisecond ||
		cfg.Feed.Consumer.MaxRetryBackoff != 8*time.Second {
		t.Errorf("Feed 消费者配置未从环境变量读取: %+v", cfg.Feed.Consumer)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("合法配置不应报错: %v", err)
	}
}

func TestLoadHotFromEnv(t *testing.T) {
	t.Setenv("GOPULSE_HOT_PAGE_DEFAULT_LIMIT", "10")
	t.Setenv("GOPULSE_HOT_PAGE_MAX_LIMIT", "80")
	t.Setenv("GOPULSE_HOT_READ_TIMEOUT", "9s")
	t.Setenv("GOPULSE_HOT_MATERIALIZE_INTERVAL", "2m")
	t.Setenv("GOPULSE_HOT_MATERIALIZE_TIMEOUT", "4s")
	t.Setenv("GOPULSE_HOT_MATERIALIZE_LOCK_TTL", "12s")
	t.Setenv("GOPULSE_HOT_RANK_TTL", "20m")
	t.Setenv("GOPULSE_HOT_SCORE_LIKE_WEIGHT", "2.5")
	t.Setenv("GOPULSE_HOT_SCORE_COMMENT_WEIGHT", "4")
	t.Setenv("GOPULSE_HOT_SCORE_COLLECT_WEIGHT", "1.5")
	t.Setenv("GOPULSE_HOT_SCORE_SMOOTHING_HOURS", "3.5")
	t.Setenv("GOPULSE_HOT_SCORE_EXPONENT", "1.1")

	cfg, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Hot.Page.DefaultLimit != 10 || cfg.Hot.Page.MaxLimit != 80 {
		t.Errorf("热榜分页配置未从环境变量读取: %+v", cfg.Hot.Page)
	}
	if cfg.Hot.Read.Timeout != 9*time.Second ||
		cfg.Hot.Materialize.Interval != 2*time.Minute ||
		cfg.Hot.Materialize.Timeout != 4*time.Second ||
		cfg.Hot.Materialize.LockTTL != 12*time.Second ||
		cfg.Hot.RankTTL != 20*time.Minute {
		t.Errorf("热榜时间配置未从环境变量读取: %+v", cfg.Hot)
	}
	if cfg.Hot.Score.LikeWeight != 2.5 || cfg.Hot.Score.CommentWeight != 4 ||
		cfg.Hot.Score.CollectWeight != 1.5 || cfg.Hot.Score.SmoothingHours != 3.5 ||
		cfg.Hot.Score.Exponent != 1.1 {
		t.Errorf("热榜公式配置未从环境变量读取: %+v", cfg.Hot.Score)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("合法配置不应报错: %v", err)
	}
}

func TestValidateAuthRejectsInvalidConfig(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Config)
		wantMsg string
	}{
		{"缺少密钥", func(c *Config) { c.Auth.JWTSecret = "" }, "auth.jwt_secret"},
		{"密钥过短", func(c *Config) { c.Auth.JWTSecret = strings.Repeat("s", 31) }, "auth.jwt_secret"},
		{"签发方为空", func(c *Config) { c.Auth.JWTIssuer = " " }, "auth.jwt_issuer"},
		{"有效期过短", func(c *Config) { c.Auth.TokenTTL = 0 }, "auth.token_ttl"},
		{"请求体上限非正", func(c *Config) { c.Auth.MaxBodyBytes = 0 }, "auth.max_body_bytes"},
		{"窗口过短", func(c *Config) { c.Auth.RateLimit.Window = 0 }, "auth.rate_limit.window"},
		{"注册配额非正", func(c *Config) { c.Auth.RateLimit.RegisterIPLimit = 0 }, "auth.rate_limit.register_ip_limit"},
		{"登录 IP 配额非正", func(c *Config) { c.Auth.RateLimit.LoginIPLimit = 0 }, "auth.rate_limit.login_ip_limit"},
		{"登录用户名配额非正", func(c *Config) { c.Auth.RateLimit.LoginUsernameLimit = 0 }, "auth.rate_limit.login_username_limit"},
	}

	base, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载默认配置失败: %v", err)
	}
	base.Auth.JWTSecret = strings.Repeat("s", 32)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := *base
			tc.mutate(&cfg)
			err := cfg.ValidateAuth()
			if err == nil {
				t.Fatal("期望校验失败，实际通过")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("错误信息 %q 未包含 %q", err.Error(), tc.wantMsg)
			}
		})
	}
}

func TestValidateAuthAcceptsValidConfig(t *testing.T) {
	cfg, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载默认配置失败: %v", err)
	}
	cfg.Auth.JWTSecret = strings.Repeat("s", MinJWTSecretBytes)
	if err := cfg.ValidateAuth(); err != nil {
		t.Fatalf("合法配置不应报错: %v", err)
	}

	// 共享配置校验不应要求 JWT 密钥，迁移命令依赖这一点。
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate 不应校验认证配置: %v", err)
	}
}

func TestValidateTrustedProxies(t *testing.T) {
	base, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载默认配置失败: %v", err)
	}

	valid := [][]string{
		{"10.0.0.1"},
		{"10.0.0.0/8", "192.168.1.0/24"},
		{"::1"},
		{"2001:db8::/32"},
	}
	for _, proxies := range valid {
		cfg := *base
		cfg.App.TrustedProxies = proxies
		if err := cfg.Validate(); err != nil {
			t.Errorf("%v 应被接受，实际报错: %v", proxies, err)
		}
	}

	invalid := [][]string{
		{"*"},
		{"0.0.0.0/0"},
		{"::/0"},
		{"not-an-ip"},
		{" 10.0.0.1"},
		{""},
	}
	for _, proxies := range invalid {
		cfg := *base
		cfg.App.TrustedProxies = proxies
		if err := cfg.Validate(); err == nil {
			t.Errorf("%v 应被拒绝", proxies)
		}
	}
}

func TestLoadAuthFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := []byte(`
auth:
  jwt_secret: "0123456789abcdef0123456789abcdef"
  token_ttl: 90m
  max_body_bytes: 2048
  rate_limit:
    window: 30s
    login_ip_limit: 7
app:
  trusted_proxies:
    - 10.0.0.0/8
    - 127.0.0.1
`)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("写入临时配置失败: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if err := cfg.ValidateAuth(); err != nil {
		t.Fatalf("配置应通过认证校验: %v", err)
	}
	if cfg.Auth.TokenTTL != 90*time.Minute {
		t.Errorf("auth.token_ttl = %s, want 90m", cfg.Auth.TokenTTL)
	}
	if cfg.Auth.MaxBodyBytes != 2048 {
		t.Errorf("auth.max_body_bytes = %d, want 2048", cfg.Auth.MaxBodyBytes)
	}
	if cfg.Auth.RateLimit.Window != 30*time.Second {
		t.Errorf("auth.rate_limit.window = %s, want 30s", cfg.Auth.RateLimit.Window)
	}
	if cfg.Auth.RateLimit.LoginIPLimit != 7 {
		t.Errorf("auth.rate_limit.login_ip_limit = %d, want 7", cfg.Auth.RateLimit.LoginIPLimit)
	}
	if cfg.Auth.JWTIssuer != "gopulse" {
		t.Errorf("未覆盖的 auth.jwt_issuer 应保留默认值，实际为 %q", cfg.Auth.JWTIssuer)
	}
	if got := strings.Join(cfg.App.TrustedProxies, ","); got != "10.0.0.0/8,127.0.0.1" {
		t.Errorf("app.trusted_proxies = %q", got)
	}
}

func TestMySQLDSN(t *testing.T) {
	cfg, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatalf("加载默认配置失败: %v", err)
	}

	dsn := cfg.MySQL.DSN(false)
	for _, want := range []string{
		"gopulse:gopulse123456@tcp(127.0.0.1:3306)/gopulse",
		"parseTime=true",
		"charset=utf8mb4",
	} {
		if !strings.Contains(dsn, want) {
			t.Errorf("DSN %q 缺少 %q", dsn, want)
		}
	}

	// loc 省略时驱动默认按 UTC 解析，这里用解析结果确认行为而非字符串。
	parsed, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("解析 DSN 失败: %v", err)
	}
	if !parsed.ParseTime || parsed.Loc != time.UTC {
		t.Errorf("时间解析应为 parseTime=true 且 UTC，实际 ParseTime=%t Loc=%v", parsed.ParseTime, parsed.Loc)
	}
	if parsed.MultiStatements {
		t.Error("业务连接不应开启 multiStatements")
	}

	migrateDSN, err := mysql.ParseDSN(cfg.MySQL.DSN(true))
	if err != nil {
		t.Fatalf("解析迁移 DSN 失败: %v", err)
	}
	if !migrateDSN.MultiStatements {
		t.Error("迁移连接应开启 multiStatements")
	}
}

func TestValidateAuthEmailAndOAuthConfig(t *testing.T) {
	cfg, err := Load(missingConfigPath(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Auth.JWTSecret = strings.Repeat("j", MinJWTSecretBytes)
	cfg.Auth.Email.Enabled = true
	cfg.Auth.Email.Secret = strings.Repeat("e", 32)
	if err := cfg.ValidateAuth(); err != nil {
		t.Fatalf("默认 SMTP 配置在开发环境应合法: %v", err)
	}
	cfg.Auth.Email.Secret = "short"
	if err := cfg.ValidateAuth(); err == nil || !strings.Contains(err.Error(), "auth.email.secret") {
		t.Fatalf("邮箱密钥过短应被拒绝: %v", err)
	}
	cfg.Auth.Email.Secret = strings.Repeat("e", 32)
	cfg.Auth.OAuth.GitHub.Enabled = true
	cfg.Auth.OAuth.GitHub.ClientID = "id"
	cfg.Auth.OAuth.GitHub.ClientSecret = "secret"
	if err := cfg.ValidateAuth(); err != nil {
		t.Fatalf("合法 OAuth 配置不应报错: %v", err)
	}
	cfg.Auth.Email.Enabled = false
	if err := cfg.ValidateAuth(); err == nil || !strings.Contains(err.Error(), "auth.email") {
		t.Fatalf("启用 OAuth 时应要求启用邮箱功能: %v", err)
	}
}

func TestLoadExampleConfigValidatesAuth(t *testing.T) {
	t.Setenv("GOPULSE_AUTH_JWT_SECRET", strings.Repeat("j", MinJWTSecretBytes))
	cfg, err := Load("../../configs/config.example.yaml")
	if err != nil {
		t.Fatalf("加载配置示例失败: %v", err)
	}
	if err := cfg.ValidateAuth(); err != nil {
		t.Fatalf("配置示例认证校验失败: %v", err)
	}
}
