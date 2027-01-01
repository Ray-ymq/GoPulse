// Package config 负责配置文件的加载、默认值填充与合法性校验。
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net"
	"net/mail"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/viper"
)

const (
	// EnvConfigPath 是覆盖配置文件路径的环境变量名。
	EnvConfigPath = "GOPULSE_CONFIG"
	// DefaultConfigPath 是默认配置文件路径。
	DefaultConfigPath = "configs/config.yaml"

	envPrefix = "GOPULSE"

	EnvDevelopment = "development"
	EnvTest        = "test"
	EnvProduction  = "production"

	// MinJWTSecretBytes 是 JWT 签名密钥的最小字节数。
	MinJWTSecretBytes = 32

	// MaxPostPageLimit 是帖子列表单页条数的硬上限，避免一次扫描过多行。
	MaxPostPageLimit = 100
	// MaxNotificationPageLimit 是通知列表单页条数的硬上限。
	MaxNotificationPageLimit = 100
	// MaxInteractionPageLimit 是评论列表、我赞过与我收藏单页条数的硬上限。
	MaxInteractionPageLimit = 100
	// MaxRelationPageLimit 是关系扩展列表单页条数的硬上限。
	MaxRelationPageLimit = 100
	// MaxFeedPageLimit 是 Feed 列表单页条数的硬上限。
	MaxFeedPageLimit = 100
	// MaxHotPageLimit 是热榜列表单页条数的硬上限。
	MaxHotPageLimit = 100
	// MaxSearchPageLimit 是搜索接口单页条数的硬上限。
	MaxSearchPageLimit = 100
	// MaxHotSearchPageLimit 是热搜词接口单页条数的硬上限。
	MaxHotSearchPageLimit = 50
	// MaxDiscoverPageLimit 是推荐 Feed 单页条数的硬上限。
	MaxDiscoverPageLimit = 100
	// MaxMediaImagesPerPost 是单帖图片数量的硬上限，与 post_images.position 的约定一致。
	MaxMediaImagesPerPost = 9
	// MaxMediaFileBytes 是单张上传文件的硬上限，避免单请求占用过多内存。
	MaxMediaFileBytes = 20 << 20
	// MaxMediaEdge 是处理后的最长边上限。
	MaxMediaEdge = 4096
	// MaxMediaDecodeConcurrency 是同时解码/编码图片数的硬上限。
	MaxMediaDecodeConcurrency = 16
	// MaxMediaSourcePixels 与 MaxMediaSourceDimension 限制原图解码前的尺寸。
	MaxMediaSourcePixels    = 100_000_000
	MaxMediaSourceDimension = 32768
	// MaxHotScoreWeight 限制权重，避免与 INT UNSIGNED 计数相乘、求和时溢出。
	MaxHotScoreWeight = 1e6
	// MinHotScoreSmoothingHours 与 MaxHotScoreSmoothingHours 限制帖龄平滑项（小时）。
	MinHotScoreSmoothingHours = 1e-6
	MaxHotScoreSmoothingHours = 1e6
	// MaxHotScoreExponent 配合平滑项范围，使 0-24 小时帖龄的幂值在 [1e-60, 2e60) 内。
	MaxHotScoreExponent = 10
	// MaxRelayBatchSize 是 relay 单批事件数的硬上限。
	MaxRelayBatchSize = 1000
	// MaxConsumerPrefetch 是消费者未确认消息数的硬上限。
	MaxConsumerPrefetch = 100
	// MinPollInterval 是轮询与退避起点的下限，避免空转。
	MinPollInterval = 100 * time.Millisecond
)

// Config 是服务运行所需的全部配置。
type Config struct {
	App          AppConfig          `mapstructure:"app"`
	Log          LogConfig          `mapstructure:"log"`
	Health       HealthConfig       `mapstructure:"health"`
	MySQL        MySQLConfig        `mapstructure:"mysql"`
	Redis        RedisConfig        `mapstructure:"redis"`
	RabbitMQ     RabbitMQConfig     `mapstructure:"rabbitmq"`
	Snowflake    SnowflakeConfig    `mapstructure:"snowflake"`
	Auth         AuthConfig         `mapstructure:"auth"`
	Post         PostConfig         `mapstructure:"post"`
	Media        MediaConfig        `mapstructure:"media"`
	Interaction  InteractionConfig  `mapstructure:"interaction"`
	Relation     RelationConfig     `mapstructure:"relation"`
	Hot          HotConfig          `mapstructure:"hot"`
	Search       SearchConfig       `mapstructure:"search"`
	Discover     DiscoverConfig     `mapstructure:"discover"`
	Relay        RelayConfig        `mapstructure:"relay"`
	Notification NotificationConfig `mapstructure:"notification"`
	Feed         FeedConfig         `mapstructure:"feed"`
	Account      AccountConfig      `mapstructure:"account"`
}

// AppConfig 是 HTTP 服务的基础参数。
type AppConfig struct {
	Env             string        `mapstructure:"env"`
	Port            int           `mapstructure:"port"`
	ReadTimeout     time.Duration `mapstructure:"read_timeout"`
	WriteTimeout    time.Duration `mapstructure:"write_timeout"`
	IdleTimeout     time.Duration `mapstructure:"idle_timeout"`
	ShutdownTimeout time.Duration `mapstructure:"shutdown_timeout"`
	// TrustedProxies 是可信反向代理的 IP 或 CIDR 列表，为空时禁用可信代理。
	TrustedProxies []string `mapstructure:"trusted_proxies"`
}

// AuthConfig 是账号鉴权与注册登录防护参数。
type AuthConfig struct {
	// JWTSecret 是 HS256 签名密钥，必须由配置文件或环境变量注入，没有默认值。
	JWTSecret string `mapstructure:"jwt_secret"`
	JWTIssuer string `mapstructure:"jwt_issuer"`
	// TokenTTL 是登录态有效期，过期后需要重新登录。
	TokenTTL time.Duration `mapstructure:"token_ttl"`
	// MaxBodyBytes 是注册、登录和编辑资料共用的请求体字节上限。
	MaxBodyBytes int64           `mapstructure:"max_body_bytes"`
	RateLimit    RateLimitConfig `mapstructure:"rate_limit"`
	// WebBaseURL 是前端公开地址，用于扫码链接和 OAuth 前端回调。
	WebBaseURL string `mapstructure:"web_base_url"`
	// PublicAPIBaseURL 是后端公开地址，用于构造 OAuth 提供方回调地址。
	PublicAPIBaseURL string      `mapstructure:"public_api_base_url"`
	Email            EmailConfig `mapstructure:"email"`
	OAuth            OAuthConfig `mapstructure:"oauth"`
	QR               QRConfig    `mapstructure:"qr"`
}

// RateLimitConfig 是注册与登录的限流参数。
type RateLimitConfig struct {
	// Window 是各限流维度的计数窗口，从 Key 首次计数时开始。
	Window                time.Duration `mapstructure:"window"`
	RegisterIPLimit       int           `mapstructure:"register_ip_limit"`
	LoginIPLimit          int           `mapstructure:"login_ip_limit"`
	LoginUsernameLimit    int           `mapstructure:"login_username_limit"`
	CodeRequestIPLimit    int           `mapstructure:"code_request_ip_limit"`
	CodeRequestEmailLimit int           `mapstructure:"code_request_email_limit"`
	CodeVerifyIPLimit     int           `mapstructure:"code_verify_ip_limit"`
	CodeVerifyEmailLimit  int           `mapstructure:"code_verify_email_limit"`
	OAuthStartIPLimit     int           `mapstructure:"oauth_start_ip_limit"`
	OAuthCallbackIPLimit  int           `mapstructure:"oauth_callback_ip_limit"`
	OAuthExchangeIPLimit  int           `mapstructure:"oauth_exchange_ip_limit"`
	QRCreateIPLimit       int           `mapstructure:"qr_create_ip_limit"`
	QRPollIPLimit         int           `mapstructure:"qr_poll_ip_limit"`
	QRConfirmIPLimit      int           `mapstructure:"qr_confirm_ip_limit"`
}

// EmailConfig 是邮箱验证码与 SMTP 投递配置。
type EmailConfig struct {
	Enabled        bool              `mapstructure:"enabled"`
	Secret         string            `mapstructure:"secret"`
	CodeTTL        time.Duration     `mapstructure:"code_ttl"`
	ResendInterval time.Duration     `mapstructure:"resend_interval"`
	SMTP           SMTPConfig        `mapstructure:"smtp"`
	Worker         EmailWorkerConfig `mapstructure:"worker"`
}

// SMTPConfig 是 SMTP 服务连接与 TLS 配置。
type SMTPConfig struct {
	Host     string        `mapstructure:"host"`
	Port     int           `mapstructure:"port"`
	Username string        `mapstructure:"username"`
	Password string        `mapstructure:"password"`
	From     string        `mapstructure:"from"`
	TLSMode  string        `mapstructure:"tls_mode"`
	Timeout  time.Duration `mapstructure:"timeout"`
}

// EmailWorkerConfig 是邮件任务处理器的参数。
type EmailWorkerConfig struct {
	Interval        time.Duration `mapstructure:"interval"`
	BatchSize       int           `mapstructure:"batch_size"`
	RetryBackoff    time.Duration `mapstructure:"retry_backoff"`
	MaxRetryBackoff time.Duration `mapstructure:"max_retry_backoff"`
	Retention       time.Duration `mapstructure:"retention"`
}

// OAuthConfig 是第三方 OAuth 登录配置。
type OAuthConfig struct {
	StateTTL    time.Duration  `mapstructure:"state_ttl"`
	ExchangeTTL time.Duration  `mapstructure:"exchange_ttl"`
	Timeout     time.Duration  `mapstructure:"timeout"`
	GitHub      ProviderConfig `mapstructure:"github"`
	Google      ProviderConfig `mapstructure:"google"`
}

// ProviderConfig 是单个 OAuth 提供方的配置。
type ProviderConfig struct {
	Enabled      bool   `mapstructure:"enabled"`
	ClientID     string `mapstructure:"client_id"`
	ClientSecret string `mapstructure:"client_secret"`
}

// QRConfig 是扫码登录配置。
type QRConfig struct {
	Enabled bool          `mapstructure:"enabled"`
	TTL     time.Duration `mapstructure:"ttl"`
}

// AccountConfig 是账号后台任务的配置。
type AccountConfig struct {
	Deletion AccountDeletionConfig `mapstructure:"deletion"`
}

// AccountDeletionConfig 是注销数据清理 worker 的参数。
type AccountDeletionConfig struct {
	Interval  time.Duration `mapstructure:"interval"`
	BatchSize int           `mapstructure:"batch_size"`
}

// PostConfig 是帖子接口的参数。
type PostConfig struct {
	// MaxBodyBytes 是发帖请求体的字节上限，只用于 POST /posts。
	MaxBodyBytes int64          `mapstructure:"max_body_bytes"`
	Page         PostPageConfig `mapstructure:"page"`
}

// MediaConfig 是帖子图片上传、处理与清理的参数。
type MediaConfig struct {
	Root               string             `mapstructure:"root"`
	MaxFileBytes       int64              `mapstructure:"max_file_bytes"`
	MaxImagesPerPost   int                `mapstructure:"max_images_per_post"`
	MaxSourcePixels    int64              `mapstructure:"max_source_pixels"`
	MaxSourceDimension int                `mapstructure:"max_source_dimension"`
	MaxEdge            int                `mapstructure:"max_edge"`
	JPEGQuality        int                `mapstructure:"jpeg_quality"`
	DecodeConcurrency  int                `mapstructure:"decode_concurrency"`
	DraftTTL           time.Duration      `mapstructure:"draft_ttl"`
	UploadTimeout      time.Duration      `mapstructure:"upload_timeout"`
	Upload             MediaUploadConfig  `mapstructure:"upload"`
	Cleanup            MediaCleanupConfig `mapstructure:"cleanup"`
}

// MediaUploadConfig 是图片上传的固定窗口限流参数。
type MediaUploadConfig struct {
	Window    time.Duration `mapstructure:"window"`
	IPLimit   int           `mapstructure:"ip_limit"`
	UserLimit int           `mapstructure:"user_limit"`
}

// MediaCleanupConfig 是图片文件清理 worker 的参数。
type MediaCleanupConfig struct {
	Interval  time.Duration `mapstructure:"interval"`
	BatchSize int           `mapstructure:"batch_size"`
}

// PostPageConfig 是帖子列表的游标分页参数。
type PostPageConfig struct {
	// DefaultLimit 是省略 limit 时返回的条数。
	DefaultLimit int `mapstructure:"default_limit"`
	// MaxLimit 是客户端可请求的最大条数。
	MaxLimit int `mapstructure:"max_limit"`
}

// InteractionConfig 是互动接口的参数。
type InteractionConfig struct {
	// MaxBodyBytes 是发表评论请求体的字节上限，只用于 POST /posts/{postId}/comments。
	MaxBodyBytes int64                 `mapstructure:"max_body_bytes"`
	Page         InteractionPageConfig `mapstructure:"page"`
}

// InteractionPageConfig 是评论列表、我赞过与我收藏的游标分页参数。
type InteractionPageConfig struct {
	// DefaultLimit 是省略 limit 时返回的条数。
	DefaultLimit int `mapstructure:"default_limit"`
	// MaxLimit 是客户端可请求的最大条数。
	MaxLimit int `mapstructure:"max_limit"`
}

// RelationConfig 是关系扩展接口的参数。
type RelationConfig struct {
	Page RelationPageConfig `mapstructure:"page"`
}

// RelationPageConfig 是好友、好友分组、好友申请、拉黑与屏蔽列表的分页参数。
type RelationPageConfig struct {
	// DefaultLimit 是省略 limit 时返回的条数。
	DefaultLimit int `mapstructure:"default_limit"`
	// MaxLimit 是客户端可请求的最大条数。
	MaxLimit int `mapstructure:"max_limit"`
}

// HotConfig 是热榜模块的参数。
type HotConfig struct {
	Page        HotPageConfig        `mapstructure:"page"`
	Read        HotReadConfig        `mapstructure:"read"`
	Materialize HotMaterializeConfig `mapstructure:"materialize"`
	// RankTTL 是榜单与就绪标记成功发布后的 TTL。
	RankTTL time.Duration  `mapstructure:"rank_ttl"`
	Score   HotScoreConfig `mapstructure:"score"`
}

// HotPageConfig 是热榜列表的参数。
type HotPageConfig struct {
	// DefaultLimit 是省略 limit 时返回的条数。
	DefaultLimit int `mapstructure:"default_limit"`
	// MaxLimit 是客户端可请求的最大条数。
	MaxLimit int `mapstructure:"max_limit"`
}

// HotReadConfig 是热榜单次读取的参数。
type HotReadConfig struct {
	// Timeout 限制一次读取的缓存访问、回源构建与降级查询总期限。
	Timeout time.Duration `mapstructure:"timeout"`
}

// HotMaterializeConfig 是热榜定时物化与回源的参数。
type HotMaterializeConfig struct {
	// Interval 是定时刷新周期。
	Interval time.Duration `mapstructure:"interval"`
	// Timeout 限制一次构建的 MySQL 快照查询、临时写入与发布。
	Timeout time.Duration `mapstructure:"timeout"`
	// LockTTL 是构建锁与定时刷新锁的过期时间。
	LockTTL time.Duration `mapstructure:"lock_ttl"`
}

// HotScoreConfig 是热度计算公式的参数。
type HotScoreConfig struct {
	LikeWeight     float64 `mapstructure:"like_weight"`
	CommentWeight  float64 `mapstructure:"comment_weight"`
	CollectWeight  float64 `mapstructure:"collect_weight"`
	SmoothingHours float64 `mapstructure:"smoothing_hours"`
	Exponent       float64 `mapstructure:"exponent"`
}

// SearchConfig 是搜索与热搜词模块的参数。
type SearchConfig struct {
	// ReadTimeout 限制单次搜索查询的总期限。
	ReadTimeout time.Duration         `mapstructure:"read_timeout"`
	Page        SearchPageConfig      `mapstructure:"page"`
	RateLimit   SearchRateLimitConfig `mapstructure:"rate_limit"`
	// TermDedupeTTL 是同一主体+关键词的计数去重窗口。
	TermDedupeTTL time.Duration   `mapstructure:"term_dedupe_ttl"`
	Hot           SearchHotConfig `mapstructure:"hot"`
}

// SearchPageConfig 是搜索列表的参数。
type SearchPageConfig struct {
	DefaultLimit int `mapstructure:"default_limit"`
	MaxLimit     int `mapstructure:"max_limit"`
}

// SearchRateLimitConfig 是搜索 IP 限流的参数。
type SearchRateLimitConfig struct {
	Window  time.Duration `mapstructure:"window"`
	IPLimit int           `mapstructure:"ip_limit"`
}

// SearchHotConfig 是热搜词统计与物化的参数。
type SearchHotConfig struct {
	Page        SearchHotPageConfig  `mapstructure:"page"`
	Read        SearchHotReadConfig  `mapstructure:"read"`
	Materialize HotMaterializeConfig `mapstructure:"materialize"`
	RankTTL     time.Duration        `mapstructure:"rank_ttl"`
	Window      time.Duration        `mapstructure:"window"`
	Retention   time.Duration        `mapstructure:"retention"`
}

// SearchHotPageConfig 是热搜词列表的参数。
type SearchHotPageConfig struct {
	DefaultLimit int `mapstructure:"default_limit"`
	MaxLimit     int `mapstructure:"max_limit"`
}

// SearchHotReadConfig 是热搜词单次读取的参数。
type SearchHotReadConfig struct {
	Timeout time.Duration `mapstructure:"timeout"`
}

// DiscoverConfig 是推荐 Feed 模块的参数。
type DiscoverConfig struct {
	Page         DiscoverPageConfig   `mapstructure:"page"`
	Read         DiscoverReadConfig   `mapstructure:"read"`
	Materialize  HotMaterializeConfig `mapstructure:"materialize"`
	RankTTL      time.Duration        `mapstructure:"rank_ttl"`
	Window       time.Duration        `mapstructure:"window"`
	MaxPerAuthor int                  `mapstructure:"max_per_author"`
}

// DiscoverPageConfig 是推荐 Feed 列表的参数。
type DiscoverPageConfig struct {
	DefaultLimit int `mapstructure:"default_limit"`
	MaxLimit     int `mapstructure:"max_limit"`
}

// DiscoverReadConfig 是推荐 Feed 单次读取的参数。
type DiscoverReadConfig struct {
	Timeout time.Duration `mapstructure:"timeout"`
}

// RelayConfig 是 outbox 投递器的参数。
type RelayConfig struct {
	// PollInterval 是空闲轮询间隔，也是失败退避的起点。
	PollInterval time.Duration `mapstructure:"poll_interval"`
	// MaxBackoff 是连续失败退避的上限。
	MaxBackoff time.Duration `mapstructure:"max_backoff"`
	// BatchSize 是单批取出的事件数。
	BatchSize int `mapstructure:"batch_size"`
	// PublishTimeout 限制单批 AMQP 会话从连接到关闭的总时长。
	PublishTimeout time.Duration `mapstructure:"publish_timeout"`
	// DBTimeout 是每次 outbox 查询或批量标记的超时。
	DBTimeout time.Duration `mapstructure:"db_timeout"`
}

// NotificationConfig 是通知模块的参数。
type NotificationConfig struct {
	Page     NotificationPageConfig     `mapstructure:"page"`
	Consumer NotificationConsumerConfig `mapstructure:"consumer"`
}

// NotificationPageConfig 是通知列表的游标分页参数。
type NotificationPageConfig struct {
	// DefaultLimit 是省略 limit 时返回的条数。
	DefaultLimit int `mapstructure:"default_limit"`
	// MaxLimit 是客户端可请求的最大条数。
	MaxLimit int `mapstructure:"max_limit"`
}

// NotificationConsumerConfig 是通知消费者的参数。
type NotificationConsumerConfig struct {
	// Prefetch 是未确认消息上限。
	Prefetch int `mapstructure:"prefetch"`
	// AMQPTimeout 限制每次订阅建立、确认与关闭操作。
	AMQPTimeout time.Duration `mapstructure:"amqp_timeout"`
	// DBTimeout 限制每条通知写入。
	DBTimeout time.Duration `mapstructure:"db_timeout"`
	// RetryBackoff 是暂时错误退避的起点。
	RetryBackoff time.Duration `mapstructure:"retry_backoff"`
	// MaxRetryBackoff 是暂时错误退避的上限。
	MaxRetryBackoff time.Duration `mapstructure:"max_retry_backoff"`
}

// FeedConfig 是 Feed 模块的参数。
type FeedConfig struct {
	Page     FeedPageConfig     `mapstructure:"page"`
	Read     FeedReadConfig     `mapstructure:"read"`
	Rebuild  FeedRebuildConfig  `mapstructure:"rebuild"`
	Consumer FeedConsumerConfig `mapstructure:"consumer"`
}

// FeedPageConfig 是 Feed 列表的游标分页参数。
type FeedPageConfig struct {
	// DefaultLimit 是省略 limit 时返回的条数。
	DefaultLimit int `mapstructure:"default_limit"`
	// MaxLimit 是客户端可请求的最大条数。
	MaxLimit int `mapstructure:"max_limit"`
}

// FeedReadConfig 是 Feed 单次读取的参数。
type FeedReadConfig struct {
	// Timeout 限制鉴权和参数校验后的整个 Feed 读取，包括重建与降级。
	Timeout time.Duration `mapstructure:"timeout"`
}

// FeedRebuildConfig 是 Feed 收件箱懒重建的参数。
type FeedRebuildConfig struct {
	// LockTTL 是重建锁的过期时间。
	LockTTL time.Duration `mapstructure:"lock_ttl"`
	// Timeout 限制一次重建的 MySQL 快照查询与 Redis 发布。
	Timeout time.Duration `mapstructure:"timeout"`
}

// FeedConsumerConfig 是 Feed 扇出消费者的参数。
type FeedConsumerConfig struct {
	// Prefetch 是未确认消息上限。
	Prefetch int `mapstructure:"prefetch"`
	// AMQPTimeout 限制每次订阅建立、确认、拒绝、nack 与关闭操作。
	AMQPTimeout time.Duration `mapstructure:"amqp_timeout"`
	// DBTimeout 限制每页粉丝查询。
	DBTimeout time.Duration `mapstructure:"db_timeout"`
	// RedisTimeout 限制每批 Redis 扇出脚本。
	RedisTimeout time.Duration `mapstructure:"redis_timeout"`
	// RetryBackoff 是暂时错误退避的起点。
	RetryBackoff time.Duration `mapstructure:"retry_backoff"`
	// MaxRetryBackoff 是暂时错误退避的上限。
	MaxRetryBackoff time.Duration `mapstructure:"max_retry_backoff"`
}

// LogConfig 是日志输出参数。
type LogConfig struct {
	Level  string `mapstructure:"level"`
	Format string `mapstructure:"format"`
}

// HealthConfig 是依赖探测参数。
type HealthConfig struct {
	Timeout time.Duration `mapstructure:"timeout"`
}

// MySQLConfig 是 MySQL 连接与连接池参数。
type MySQLConfig struct {
	Host            string        `mapstructure:"host"`
	Port            int           `mapstructure:"port"`
	User            string        `mapstructure:"user"`
	Password        string        `mapstructure:"password"`
	Database        string        `mapstructure:"database"`
	MaxOpenConns    int           `mapstructure:"max_open_conns"`
	MaxIdleConns    int           `mapstructure:"max_idle_conns"`
	ConnMaxLifetime time.Duration `mapstructure:"conn_max_lifetime"`
	PingTimeout     time.Duration `mapstructure:"ping_timeout"`
}

// DSN 生成 MySQL 连接串。multiStatements 仅供迁移工具执行多语句文件时开启。
func (c MySQLConfig) DSN(multiStatements bool) string {
	mc := mysql.NewConfig()
	mc.User = c.User
	mc.Passwd = c.Password
	mc.Net = "tcp"
	mc.Addr = net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	mc.DBName = c.Database
	mc.ParseTime = true
	mc.Loc = time.UTC
	mc.Timeout = c.PingTimeout
	mc.MultiStatements = multiStatements
	mc.Params = map[string]string{"charset": "utf8mb4"}
	return mc.FormatDSN()
}

// RedisConfig 是 Redis 连接参数。
type RedisConfig struct {
	Addr        string        `mapstructure:"addr"`
	Password    string        `mapstructure:"password"`
	DB          int           `mapstructure:"db"`
	DialTimeout time.Duration `mapstructure:"dial_timeout"`
	PingTimeout time.Duration `mapstructure:"ping_timeout"`
}

// RabbitMQConfig 是 RabbitMQ 连接参数。
type RabbitMQConfig struct {
	URL         string        `mapstructure:"url"`
	DialTimeout time.Duration `mapstructure:"dial_timeout"`
}

// SnowflakeConfig 是雪花 ID 生成器参数。
type SnowflakeConfig struct {
	NodeID int64 `mapstructure:"node_id"`
}

// IsProduction 判断是否运行在生产环境。
func (c *Config) IsProduction() bool {
	return c.App.Env == EnvProduction
}

// Load 加载配置。path 为空时依次读取环境变量、默认路径，文件缺失则只使用默认值。
func Load(path string) (*Config, error) {
	v := viper.New()
	setDefaults(v)
	v.SetEnvPrefix(envPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	resolved := resolvePath(path)
	v.SetConfigFile(resolved)
	v.SetConfigType("yaml")

	if err := v.ReadInConfig(); err != nil && !isNotExist(err) {
		return nil, fmt.Errorf("读取配置文件 %s: %w", resolved, err)
	}

	var cfg Config
	if err := v.Unmarshal(&cfg, viper.DecodeHook(mapstructure.ComposeDecodeHookFunc(
		mapstructure.StringToTimeDurationHookFunc(),
		mapstructure.StringToSliceHookFunc(","),
	))); err != nil {
		return nil, fmt.Errorf("解析配置: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("配置校验失败: %w", err)
	}
	return &cfg, nil
}

func resolvePath(path string) string {
	if path != "" {
		return path
	}
	if env := os.Getenv(EnvConfigPath); env != "" {
		return env
	}
	return DefaultConfigPath
}

func isNotExist(err error) bool {
	var notFound viper.ConfigFileNotFoundError
	return errors.As(err, &notFound) || errors.Is(err, fs.ErrNotExist)
}

// Validate 汇总所有不合法配置项，便于一次改完。
func (c *Config) Validate() error {
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	switch c.App.Env {
	case EnvDevelopment, EnvTest, EnvProduction:
	default:
		add("app.env 必须是 %s、%s 或 %s，当前为 %q", EnvDevelopment, EnvTest, EnvProduction, c.App.Env)
	}
	if c.App.Port < 1 || c.App.Port > 65535 {
		add("app.port 必须在 1-65535 之间，当前为 %d", c.App.Port)
	}
	validatePositive(add, "app.read_timeout", c.App.ReadTimeout)
	validatePositive(add, "app.write_timeout", c.App.WriteTimeout)
	validatePositive(add, "app.idle_timeout", c.App.IdleTimeout)
	validatePositive(add, "app.shutdown_timeout", c.App.ShutdownTimeout)
	validatePositive(add, "health.timeout", c.Health.Timeout)

	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		add("log.level 必须是 debug、info、warn 或 error，当前为 %q", c.Log.Level)
	}
	switch c.Log.Format {
	case "console", "json":
	default:
		add("log.format 必须是 console 或 json，当前为 %q", c.Log.Format)
	}

	if c.MySQL.Host == "" {
		add("mysql.host 不能为空")
	}
	if c.MySQL.Port < 1 || c.MySQL.Port > 65535 {
		add("mysql.port 必须在 1-65535 之间，当前为 %d", c.MySQL.Port)
	}
	if c.MySQL.User == "" {
		add("mysql.user 不能为空")
	}
	if c.MySQL.Database == "" {
		add("mysql.database 不能为空")
	}
	if c.MySQL.MaxOpenConns < 1 {
		add("mysql.max_open_conns 必须大于 0，当前为 %d", c.MySQL.MaxOpenConns)
	}
	if c.MySQL.MaxIdleConns < 0 || c.MySQL.MaxIdleConns > c.MySQL.MaxOpenConns {
		add("mysql.max_idle_conns 必须在 0-%d 之间，当前为 %d", c.MySQL.MaxOpenConns, c.MySQL.MaxIdleConns)
	}
	validatePositive(add, "mysql.conn_max_lifetime", c.MySQL.ConnMaxLifetime)
	validatePositive(add, "mysql.ping_timeout", c.MySQL.PingTimeout)

	if c.Redis.Addr == "" {
		add("redis.addr 不能为空")
	}
	if c.Redis.DB < 0 {
		add("redis.db 不能为负数，当前为 %d", c.Redis.DB)
	}
	validatePositive(add, "redis.dial_timeout", c.Redis.DialTimeout)
	validatePositive(add, "redis.ping_timeout", c.Redis.PingTimeout)

	if c.RabbitMQ.URL == "" {
		add("rabbitmq.url 不能为空")
	} else if u, err := url.Parse(c.RabbitMQ.URL); err != nil {
		add("rabbitmq.url 解析失败: %v", err)
	} else if u.Scheme != "amqp" && u.Scheme != "amqps" {
		add("rabbitmq.url 协议必须是 amqp 或 amqps，当前为 %q", u.Scheme)
	} else if u.Host == "" {
		add("rabbitmq.url 缺少主机地址")
	}
	validatePositive(add, "rabbitmq.dial_timeout", c.RabbitMQ.DialTimeout)

	if c.Snowflake.NodeID < 0 || c.Snowflake.NodeID > 1023 {
		add("snowflake.node_id 必须在 0-1023 之间，当前为 %d", c.Snowflake.NodeID)
	}

	// 帖子参数不是密钥，迁移命令同样会校验；默认值合法，不影响迁移。
	if c.Post.MaxBodyBytes <= 0 {
		add("post.max_body_bytes 必须为正整数，当前为 %d", c.Post.MaxBodyBytes)
	}
	if c.Post.Page.DefaultLimit < 1 {
		add("post.page.default_limit 至少为 1，当前为 %d", c.Post.Page.DefaultLimit)
	}
	if c.Post.Page.MaxLimit < c.Post.Page.DefaultLimit {
		add("post.page.max_limit 不能小于 post.page.default_limit（%d），当前为 %d",
			c.Post.Page.DefaultLimit, c.Post.Page.MaxLimit)
	}
	if c.Post.Page.MaxLimit > MaxPostPageLimit {
		add("post.page.max_limit 不能超过 %d，当前为 %d", MaxPostPageLimit, c.Post.Page.MaxLimit)
	}

	// 媒体参数不是密钥，迁移命令同样会校验；默认值合法，不影响迁移。
	if strings.TrimSpace(c.Media.Root) == "" {
		add("media.root 不能为空")
	}
	if c.Media.MaxFileBytes <= 0 || c.Media.MaxFileBytes > MaxMediaFileBytes {
		add("media.max_file_bytes 必须在 1-%d 之间，当前为 %d", MaxMediaFileBytes, c.Media.MaxFileBytes)
	}
	if c.Media.MaxImagesPerPost < 1 || c.Media.MaxImagesPerPost > MaxMediaImagesPerPost {
		add("media.max_images_per_post 必须在 1-%d 之间，当前为 %d", MaxMediaImagesPerPost, c.Media.MaxImagesPerPost)
	}
	if c.Media.MaxSourcePixels <= 0 || c.Media.MaxSourcePixels > MaxMediaSourcePixels {
		add("media.max_source_pixels 必须在 1-%d 之间，当前为 %d", MaxMediaSourcePixels, c.Media.MaxSourcePixels)
	}
	if c.Media.MaxSourceDimension <= 0 || c.Media.MaxSourceDimension > MaxMediaSourceDimension {
		add("media.max_source_dimension 必须在 1-%d 之间，当前为 %d", MaxMediaSourceDimension, c.Media.MaxSourceDimension)
	}
	if c.Media.MaxEdge <= 0 || c.Media.MaxEdge > MaxMediaEdge {
		add("media.max_edge 必须在 1-%d 之间，当前为 %d", MaxMediaEdge, c.Media.MaxEdge)
	}
	if c.Media.JPEGQuality < 1 || c.Media.JPEGQuality > 100 {
		add("media.jpeg_quality 必须在 1-100 之间，当前为 %d", c.Media.JPEGQuality)
	}
	if c.Media.DecodeConcurrency < 1 || c.Media.DecodeConcurrency > MaxMediaDecodeConcurrency {
		add("media.decode_concurrency 必须在 1-%d 之间，当前为 %d", MaxMediaDecodeConcurrency, c.Media.DecodeConcurrency)
	}
	validatePositive(add, "media.draft_ttl", c.Media.DraftTTL)
	validatePositive(add, "media.upload_timeout", c.Media.UploadTimeout)
	if c.Media.UploadTimeout > 5*time.Minute {
		add("media.upload_timeout 不能超过 5m，当前为 %s", c.Media.UploadTimeout)
	}
	if c.Media.Upload.Window < time.Second {
		add("media.upload.window 至少为 1s，当前为 %s", c.Media.Upload.Window)
	}
	validatePositiveInt(add, "media.upload.ip_limit", c.Media.Upload.IPLimit)
	validatePositiveInt(add, "media.upload.user_limit", c.Media.Upload.UserLimit)
	validatePositive(add, "media.cleanup.interval", c.Media.Cleanup.Interval)
	if c.Media.Cleanup.BatchSize < 1 || c.Media.Cleanup.BatchSize > 1000 {
		add("media.cleanup.batch_size 必须在 1-1000 之间，当前为 %d", c.Media.Cleanup.BatchSize)
	}

	// 互动参数不是密钥，迁移命令同样会校验；默认值合法，不影响迁移。
	if c.Interaction.MaxBodyBytes <= 0 {
		add("interaction.max_body_bytes 必须为正整数，当前为 %d", c.Interaction.MaxBodyBytes)
	}
	if c.Interaction.Page.DefaultLimit < 1 {
		add("interaction.page.default_limit 至少为 1，当前为 %d", c.Interaction.Page.DefaultLimit)
	}
	if c.Interaction.Page.MaxLimit < c.Interaction.Page.DefaultLimit {
		add("interaction.page.max_limit 不能小于 interaction.page.default_limit（%d），当前为 %d",
			c.Interaction.Page.DefaultLimit, c.Interaction.Page.MaxLimit)
	}
	if c.Interaction.Page.MaxLimit > MaxInteractionPageLimit {
		add("interaction.page.max_limit 不能超过 %d，当前为 %d",
			MaxInteractionPageLimit, c.Interaction.Page.MaxLimit)
	}

	// 关系扩展参数不是密钥，迁移命令同样会校验；默认值合法，不影响迁移。
	if c.Relation.Page.DefaultLimit < 1 {
		add("relation.page.default_limit 至少为 1，当前为 %d", c.Relation.Page.DefaultLimit)
	}
	if c.Relation.Page.MaxLimit < c.Relation.Page.DefaultLimit {
		add("relation.page.max_limit 不能小于 relation.page.default_limit（%d），当前为 %d",
			c.Relation.Page.DefaultLimit, c.Relation.Page.MaxLimit)
	}
	if c.Relation.Page.MaxLimit > MaxRelationPageLimit {
		add("relation.page.max_limit 不能超过 %d，当前为 %d",
			MaxRelationPageLimit, c.Relation.Page.MaxLimit)
	}

	// 热榜参数不是密钥，迁移命令同样校验；默认值合法，不影响迁移。
	if c.Hot.Page.DefaultLimit < 1 {
		add("hot.page.default_limit 至少为 1，当前为 %d", c.Hot.Page.DefaultLimit)
	}
	if c.Hot.Page.MaxLimit < c.Hot.Page.DefaultLimit {
		add("hot.page.max_limit 不能小于 hot.page.default_limit（%d），当前为 %d",
			c.Hot.Page.DefaultLimit, c.Hot.Page.MaxLimit)
	}
	if c.Hot.Page.MaxLimit > MaxHotPageLimit {
		add("hot.page.max_limit 不能超过 %d，当前为 %d", MaxHotPageLimit, c.Hot.Page.MaxLimit)
	}
	if c.Hot.Materialize.Interval < time.Second {
		add("hot.materialize.interval 至少为 1s，当前为 %s", c.Hot.Materialize.Interval)
	}
	validatePositive(add, "hot.read.timeout", c.Hot.Read.Timeout)
	validatePositive(add, "hot.materialize.timeout", c.Hot.Materialize.Timeout)
	validatePositive(add, "hot.materialize.lock_ttl", c.Hot.Materialize.LockTTL)
	validatePositive(add, "hot.rank_ttl", c.Hot.RankTTL)
	if c.Hot.Read.Timeout > 0 && c.Hot.Materialize.Timeout > 0 &&
		c.Hot.Read.Timeout <= c.Hot.Materialize.Timeout {
		add("hot.read.timeout 必须大于 hot.materialize.timeout（%s），当前为 %s",
			c.Hot.Materialize.Timeout, c.Hot.Read.Timeout)
	}
	if c.Hot.Materialize.Timeout > 0 && c.Hot.Materialize.LockTTL > 0 &&
		c.Hot.Materialize.LockTTL < c.Hot.Materialize.Timeout {
		add("hot.materialize.lock_ttl 不能小于 hot.materialize.timeout（%s），当前为 %s",
			c.Hot.Materialize.Timeout, c.Hot.Materialize.LockTTL)
	}
	if c.Hot.Materialize.Interval > 0 && c.Hot.RankTTL > 0 &&
		c.Hot.RankTTL <= c.Hot.Materialize.Interval {
		add("hot.rank_ttl 必须大于 hot.materialize.interval（%s），当前为 %s",
			c.Hot.Materialize.Interval, c.Hot.RankTTL)
	}
	validateHotScore(add, c.Hot.Score)

	// 搜索与发现参数不是密钥，迁移命令同样校验；默认值合法，不影响迁移。
	if c.Search.Page.DefaultLimit < 1 {
		add("search.page.default_limit 至少为 1，当前为 %d", c.Search.Page.DefaultLimit)
	}
	if c.Search.Page.MaxLimit < c.Search.Page.DefaultLimit {
		add("search.page.max_limit 不能小于 search.page.default_limit（%d），当前为 %d",
			c.Search.Page.DefaultLimit, c.Search.Page.MaxLimit)
	}
	if c.Search.Page.MaxLimit > MaxSearchPageLimit {
		add("search.page.max_limit 不能超过 %d，当前为 %d",
			MaxSearchPageLimit, c.Search.Page.MaxLimit)
	}
	validatePositive(add, "search.read_timeout", c.Search.ReadTimeout)
	if c.Search.RateLimit.Window < time.Second {
		add("search.rate_limit.window 至少为 1s，当前为 %s", c.Search.RateLimit.Window)
	}
	validatePositiveInt(add, "search.rate_limit.ip_limit", c.Search.RateLimit.IPLimit)
	validatePositive(add, "search.term_dedupe_ttl", c.Search.TermDedupeTTL)
	if c.Search.Hot.Page.DefaultLimit < 1 {
		add("search.hot.page.default_limit 至少为 1，当前为 %d", c.Search.Hot.Page.DefaultLimit)
	}
	if c.Search.Hot.Page.MaxLimit < c.Search.Hot.Page.DefaultLimit {
		add("search.hot.page.max_limit 不能小于 search.hot.page.default_limit（%d），当前为 %d",
			c.Search.Hot.Page.DefaultLimit, c.Search.Hot.Page.MaxLimit)
	}
	if c.Search.Hot.Page.MaxLimit > MaxHotSearchPageLimit {
		add("search.hot.page.max_limit 不能超过 %d，当前为 %d",
			MaxHotSearchPageLimit, c.Search.Hot.Page.MaxLimit)
	}
	validatePositive(add, "search.hot.read.timeout", c.Search.Hot.Read.Timeout)
	if c.Search.Hot.Materialize.Interval < time.Second {
		add("search.hot.materialize.interval 至少为 1s，当前为 %s", c.Search.Hot.Materialize.Interval)
	}
	validatePositive(add, "search.hot.materialize.timeout", c.Search.Hot.Materialize.Timeout)
	validatePositive(add, "search.hot.materialize.lock_ttl", c.Search.Hot.Materialize.LockTTL)
	validatePositive(add, "search.hot.rank_ttl", c.Search.Hot.RankTTL)
	if c.Search.Hot.Read.Timeout > 0 && c.Search.Hot.Materialize.Timeout > 0 &&
		c.Search.Hot.Read.Timeout <= c.Search.Hot.Materialize.Timeout {
		add("search.hot.read.timeout 必须大于 search.hot.materialize.timeout（%s），当前为 %s",
			c.Search.Hot.Materialize.Timeout, c.Search.Hot.Read.Timeout)
	}
	if c.Search.Hot.Materialize.Timeout > 0 && c.Search.Hot.Materialize.LockTTL > 0 &&
		c.Search.Hot.Materialize.LockTTL < c.Search.Hot.Materialize.Timeout {
		add("search.hot.materialize.lock_ttl 不能小于 search.hot.materialize.timeout（%s），当前为 %s",
			c.Search.Hot.Materialize.Timeout, c.Search.Hot.Materialize.LockTTL)
	}
	if c.Search.Hot.Materialize.Interval > 0 && c.Search.Hot.RankTTL > 0 &&
		c.Search.Hot.RankTTL <= c.Search.Hot.Materialize.Interval {
		add("search.hot.rank_ttl 必须大于 search.hot.materialize.interval（%s），当前为 %s",
			c.Search.Hot.Materialize.Interval, c.Search.Hot.RankTTL)
	}
	if c.Search.Hot.Window <= 0 || c.Search.Hot.Window%time.Hour != 0 {
		add("search.hot.window 必须为整小时且大于 0，当前为 %s", c.Search.Hot.Window)
	}
	if c.Search.Hot.Window < time.Hour {
		add("search.hot.window 至少为 1h，当前为 %s", c.Search.Hot.Window)
	}
	if c.Search.Hot.Retention < c.Search.Hot.Window {
		add("search.hot.retention 不能小于 search.hot.window（%s），当前为 %s",
			c.Search.Hot.Window, c.Search.Hot.Retention)
	}

	if c.Discover.Page.DefaultLimit < 1 {
		add("discover.page.default_limit 至少为 1，当前为 %d", c.Discover.Page.DefaultLimit)
	}
	if c.Discover.Page.MaxLimit < c.Discover.Page.DefaultLimit {
		add("discover.page.max_limit 不能小于 discover.page.default_limit（%d），当前为 %d",
			c.Discover.Page.DefaultLimit, c.Discover.Page.MaxLimit)
	}
	if c.Discover.Page.MaxLimit > MaxDiscoverPageLimit {
		add("discover.page.max_limit 不能超过 %d，当前为 %d",
			MaxDiscoverPageLimit, c.Discover.Page.MaxLimit)
	}
	validatePositive(add, "discover.read.timeout", c.Discover.Read.Timeout)
	if c.Discover.Materialize.Interval < time.Second {
		add("discover.materialize.interval 至少为 1s，当前为 %s", c.Discover.Materialize.Interval)
	}
	validatePositive(add, "discover.materialize.timeout", c.Discover.Materialize.Timeout)
	validatePositive(add, "discover.materialize.lock_ttl", c.Discover.Materialize.LockTTL)
	validatePositive(add, "discover.rank_ttl", c.Discover.RankTTL)
	if c.Discover.Read.Timeout > 0 && c.Discover.Materialize.Timeout > 0 &&
		c.Discover.Read.Timeout <= c.Discover.Materialize.Timeout {
		add("discover.read.timeout 必须大于 discover.materialize.timeout（%s），当前为 %s",
			c.Discover.Materialize.Timeout, c.Discover.Read.Timeout)
	}
	if c.Discover.Materialize.Timeout > 0 && c.Discover.Materialize.LockTTL > 0 &&
		c.Discover.Materialize.LockTTL < c.Discover.Materialize.Timeout {
		add("discover.materialize.lock_ttl 不能小于 discover.materialize.timeout（%s），当前为 %s",
			c.Discover.Materialize.Timeout, c.Discover.Materialize.LockTTL)
	}
	if c.Discover.Materialize.Interval > 0 && c.Discover.RankTTL > 0 &&
		c.Discover.RankTTL <= c.Discover.Materialize.Interval {
		add("discover.rank_ttl 必须大于 discover.materialize.interval（%s），当前为 %s",
			c.Discover.Materialize.Interval, c.Discover.RankTTL)
	}
	if c.Discover.Window < time.Hour || c.Discover.Window > 720*time.Hour {
		add("discover.window 必须在 1h-720h 之间，当前为 %s", c.Discover.Window)
	}
	if c.Discover.MaxPerAuthor < 1 || c.Discover.MaxPerAuthor > 10 {
		add("discover.max_per_author 必须在 1-10 之间，当前为 %d", c.Discover.MaxPerAuthor)
	}

	// relay 与通知参数不是密钥，迁移命令同样校验；默认值合法，不影响迁移。
	if c.Relay.PollInterval < MinPollInterval {
		add("relay.poll_interval 至少为 %s，当前为 %s", MinPollInterval, c.Relay.PollInterval)
	}
	if c.Relay.MaxBackoff < c.Relay.PollInterval {
		add("relay.max_backoff 不能小于 relay.poll_interval（%s），当前为 %s",
			c.Relay.PollInterval, c.Relay.MaxBackoff)
	}
	if c.Relay.BatchSize < 1 || c.Relay.BatchSize > MaxRelayBatchSize {
		add("relay.batch_size 必须在 1-%d 之间，当前为 %d", MaxRelayBatchSize, c.Relay.BatchSize)
	}
	validatePositive(add, "relay.publish_timeout", c.Relay.PublishTimeout)
	validatePositive(add, "relay.db_timeout", c.Relay.DBTimeout)

	if c.Notification.Page.DefaultLimit < 1 {
		add("notification.page.default_limit 至少为 1，当前为 %d", c.Notification.Page.DefaultLimit)
	}
	if c.Notification.Page.MaxLimit < c.Notification.Page.DefaultLimit {
		add("notification.page.max_limit 不能小于 notification.page.default_limit（%d），当前为 %d",
			c.Notification.Page.DefaultLimit, c.Notification.Page.MaxLimit)
	}
	if c.Notification.Page.MaxLimit > MaxNotificationPageLimit {
		add("notification.page.max_limit 不能超过 %d，当前为 %d",
			MaxNotificationPageLimit, c.Notification.Page.MaxLimit)
	}
	if c.Notification.Consumer.Prefetch < 1 || c.Notification.Consumer.Prefetch > MaxConsumerPrefetch {
		add("notification.consumer.prefetch 必须在 1-%d 之间，当前为 %d",
			MaxConsumerPrefetch, c.Notification.Consumer.Prefetch)
	}
	validatePositive(add, "notification.consumer.amqp_timeout", c.Notification.Consumer.AMQPTimeout)
	validatePositive(add, "notification.consumer.db_timeout", c.Notification.Consumer.DBTimeout)
	if c.Notification.Consumer.RetryBackoff < MinPollInterval {
		add("notification.consumer.retry_backoff 至少为 %s，当前为 %s",
			MinPollInterval, c.Notification.Consumer.RetryBackoff)
	}
	if c.Notification.Consumer.MaxRetryBackoff < c.Notification.Consumer.RetryBackoff {
		add("notification.consumer.max_retry_backoff 不能小于 notification.consumer.retry_backoff（%s），当前为 %s",
			c.Notification.Consumer.RetryBackoff, c.Notification.Consumer.MaxRetryBackoff)
	}

	// Feed 参数不是密钥，迁移命令同样会校验；默认值合法，不影响迁移。
	if c.Feed.Page.DefaultLimit < 1 {
		add("feed.page.default_limit 至少为 1，当前为 %d", c.Feed.Page.DefaultLimit)
	}
	if c.Feed.Page.MaxLimit < c.Feed.Page.DefaultLimit {
		add("feed.page.max_limit 不能小于 feed.page.default_limit（%d），当前为 %d",
			c.Feed.Page.DefaultLimit, c.Feed.Page.MaxLimit)
	}
	if c.Feed.Page.MaxLimit > MaxFeedPageLimit {
		add("feed.page.max_limit 不能超过 %d，当前为 %d",
			MaxFeedPageLimit, c.Feed.Page.MaxLimit)
	}
	validatePositive(add, "feed.read.timeout", c.Feed.Read.Timeout)
	validatePositive(add, "feed.rebuild.timeout", c.Feed.Rebuild.Timeout)
	validatePositive(add, "feed.rebuild.lock_ttl", c.Feed.Rebuild.LockTTL)
	if c.Feed.Rebuild.Timeout > 0 && c.Feed.Read.Timeout > 0 &&
		c.Feed.Read.Timeout <= c.Feed.Rebuild.Timeout {
		add("feed.read.timeout 必须大于 feed.rebuild.timeout（%s），当前为 %s",
			c.Feed.Rebuild.Timeout, c.Feed.Read.Timeout)
	}
	if c.Feed.Rebuild.Timeout > 0 && c.Feed.Rebuild.LockTTL > 0 &&
		c.Feed.Rebuild.LockTTL < c.Feed.Rebuild.Timeout {
		add("feed.rebuild.lock_ttl 不能小于 feed.rebuild.timeout（%s），当前为 %s",
			c.Feed.Rebuild.Timeout, c.Feed.Rebuild.LockTTL)
	}
	if c.Feed.Consumer.Prefetch < 1 || c.Feed.Consumer.Prefetch > MaxConsumerPrefetch {
		add("feed.consumer.prefetch 必须在 1-%d 之间，当前为 %d",
			MaxConsumerPrefetch, c.Feed.Consumer.Prefetch)
	}
	validatePositive(add, "feed.consumer.amqp_timeout", c.Feed.Consumer.AMQPTimeout)
	validatePositive(add, "feed.consumer.db_timeout", c.Feed.Consumer.DBTimeout)
	validatePositive(add, "feed.consumer.redis_timeout", c.Feed.Consumer.RedisTimeout)
	if c.Feed.Consumer.RetryBackoff < MinPollInterval {
		add("feed.consumer.retry_backoff 至少为 %s，当前为 %s",
			MinPollInterval, c.Feed.Consumer.RetryBackoff)
	}
	if c.Feed.Consumer.MaxRetryBackoff < c.Feed.Consumer.RetryBackoff {
		add("feed.consumer.max_retry_backoff 不能小于 feed.consumer.retry_backoff（%s），当前为 %s",
			c.Feed.Consumer.RetryBackoff, c.Feed.Consumer.MaxRetryBackoff)
	}

	for _, proxy := range c.App.TrustedProxies {
		if err := validateTrustedProxy(proxy); err != nil {
			add("app.trusted_proxies 第 %q 项不合法: %v", proxy, err)
		}
	}

	return errors.Join(errs...)
}

// validateTrustedProxy 校验单个可信代理配置，只接受具体 IP 或 CIDR。
func validateTrustedProxy(proxy string) error {
	trimmed := strings.TrimSpace(proxy)
	if trimmed == "" {
		return errors.New("不能为空")
	}
	if trimmed != proxy {
		return errors.New("不能包含首尾空白")
	}
	if trimmed == "*" {
		return errors.New("不允许信任全部来源")
	}
	if ip := net.ParseIP(trimmed); ip != nil {
		return nil
	}
	_, network, err := net.ParseCIDR(trimmed)
	if err != nil {
		return errors.New("必须是 IP 或 CIDR")
	}
	if ones, bits := network.Mask.Size(); ones == 0 {
		return fmt.Errorf("不允许信任全部来源（%d 位网段掩码为 0）", bits)
	}
	return nil
}

// validateHotScore 校验热度公式参数的安全范围，且要求至少一个权重为正。
func validateHotScore(add func(string, ...any), score HotScoreConfig) {
	weights := []struct {
		name  string
		value float64
	}{
		{"hot.score.like_weight", score.LikeWeight},
		{"hot.score.comment_weight", score.CommentWeight},
		{"hot.score.collect_weight", score.CollectWeight},
	}
	positive := false
	for _, weight := range weights {
		if math.IsNaN(weight.value) || math.IsInf(weight.value, 0) {
			add("%s 必须是有限数，当前为 %v", weight.name, weight.value)
			continue
		}
		if weight.value < 0 || weight.value > MaxHotScoreWeight {
			add("%s 必须在 [0, %g] 内，当前为 %v", weight.name, MaxHotScoreWeight, weight.value)
			continue
		}
		if weight.value > 0 {
			positive = true
		}
	}
	if !positive {
		add("hot.score 至少需要一个正权重")
	}
	if math.IsNaN(score.SmoothingHours) || math.IsInf(score.SmoothingHours, 0) ||
		score.SmoothingHours < MinHotScoreSmoothingHours || score.SmoothingHours > MaxHotScoreSmoothingHours {
		add("hot.score.smoothing_hours 必须为 [%g, %g] 内的有限数，当前为 %v",
			MinHotScoreSmoothingHours, MaxHotScoreSmoothingHours, score.SmoothingHours)
	}
	if math.IsNaN(score.Exponent) || math.IsInf(score.Exponent, 0) ||
		score.Exponent <= 0 || score.Exponent > MaxHotScoreExponent {
		add("hot.score.exponent 必须为 (0, %g] 内的有限数，当前为 %v", MaxHotScoreExponent, score.Exponent)
	}
}

// ValidateAuth 校验 HTTP 服务特有的认证与限流配置。
// 与 Validate 分开，使不提供 JWT 密钥的迁移命令仍可执行。
func (c *Config) ValidateAuth() error {
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	if len(c.Auth.JWTSecret) < MinJWTSecretBytes {
		add("auth.jwt_secret 至少需要 %d 字节，当前为 %d 字节；可通过 GOPULSE_AUTH_JWT_SECRET 注入",
			MinJWTSecretBytes, len(c.Auth.JWTSecret))
	}
	if strings.TrimSpace(c.Auth.JWTIssuer) == "" {
		add("auth.jwt_issuer 不能为空")
	}
	if c.Auth.TokenTTL < time.Second {
		add("auth.token_ttl 至少为 1s，当前为 %s", c.Auth.TokenTTL)
	}
	if c.Auth.MaxBodyBytes <= 0 {
		add("auth.max_body_bytes 必须为正整数，当前为 %d", c.Auth.MaxBodyBytes)
	}
	if c.Auth.RateLimit.Window < time.Second {
		add("auth.rate_limit.window 至少为 1s，当前为 %s", c.Auth.RateLimit.Window)
	}
	validatePositiveInt(add, "auth.rate_limit.register_ip_limit", c.Auth.RateLimit.RegisterIPLimit)
	validatePositiveInt(add, "auth.rate_limit.login_ip_limit", c.Auth.RateLimit.LoginIPLimit)
	validatePositiveInt(add, "auth.rate_limit.login_username_limit", c.Auth.RateLimit.LoginUsernameLimit)
	validatePositiveInt(add, "auth.rate_limit.code_request_ip_limit", c.Auth.RateLimit.CodeRequestIPLimit)
	validatePositiveInt(add, "auth.rate_limit.code_request_email_limit", c.Auth.RateLimit.CodeRequestEmailLimit)
	validatePositiveInt(add, "auth.rate_limit.code_verify_ip_limit", c.Auth.RateLimit.CodeVerifyIPLimit)
	validatePositiveInt(add, "auth.rate_limit.code_verify_email_limit", c.Auth.RateLimit.CodeVerifyEmailLimit)
	validatePositiveInt(add, "auth.rate_limit.oauth_start_ip_limit", c.Auth.RateLimit.OAuthStartIPLimit)
	validatePositiveInt(add, "auth.rate_limit.oauth_callback_ip_limit", c.Auth.RateLimit.OAuthCallbackIPLimit)
	validatePositiveInt(add, "auth.rate_limit.oauth_exchange_ip_limit", c.Auth.RateLimit.OAuthExchangeIPLimit)
	validatePositiveInt(add, "auth.rate_limit.qr_create_ip_limit", c.Auth.RateLimit.QRCreateIPLimit)
	validatePositiveInt(add, "auth.rate_limit.qr_poll_ip_limit", c.Auth.RateLimit.QRPollIPLimit)
	validatePositiveInt(add, "auth.rate_limit.qr_confirm_ip_limit", c.Auth.RateLimit.QRConfirmIPLimit)

	oauthEnabled := c.Auth.OAuth.GitHub.Enabled || c.Auth.OAuth.Google.Enabled
	if c.Auth.QR.Enabled || oauthEnabled {
		validatePublicURL(add, "auth.web_base_url", c.Auth.WebBaseURL, c.IsProduction())
		validatePublicURL(add, "auth.public_api_base_url", c.Auth.PublicAPIBaseURL, c.IsProduction())
	}
	if c.Auth.QR.Enabled && c.Auth.QR.TTL < 30*time.Second {
		add("auth.qr.ttl 至少为 30s，当前为 %s", c.Auth.QR.TTL)
	}
	if oauthEnabled {
		if !c.Auth.Email.Enabled {
			add("启用 OAuth 提供方时必须启用 auth.email")
		}
		validatePositive(add, "auth.oauth.state_ttl", c.Auth.OAuth.StateTTL)
		validatePositive(add, "auth.oauth.exchange_ttl", c.Auth.OAuth.ExchangeTTL)
		validatePositive(add, "auth.oauth.timeout", c.Auth.OAuth.Timeout)
	}
	validateProvider := func(name string, p ProviderConfig) {
		if !p.Enabled {
			return
		}
		if strings.TrimSpace(p.ClientID) == "" {
			add("auth.oauth.%s.client_id 不能为空", name)
		}
		if strings.TrimSpace(p.ClientSecret) == "" {
			add("auth.oauth.%s.client_secret 不能为空", name)
		}
	}
	validateProvider("github", c.Auth.OAuth.GitHub)
	validateProvider("google", c.Auth.OAuth.Google)

	if c.Auth.Email.Enabled {
		if len(c.Auth.Email.Secret) < MinJWTSecretBytes {
			add("auth.email.secret 至少需要 %d 字节，当前为 %d 字节", MinJWTSecretBytes, len(c.Auth.Email.Secret))
		}
		if c.Auth.Email.CodeTTL <= 0 {
			add("auth.email.code_ttl 必须大于 0，当前为 %s", c.Auth.Email.CodeTTL)
		}
		if c.Auth.Email.ResendInterval <= 0 {
			add("auth.email.resend_interval 必须大于 0，当前为 %s", c.Auth.Email.ResendInterval)
		}
		if c.Auth.Email.CodeTTL > 0 && c.Auth.Email.ResendInterval > 0 && c.Auth.Email.CodeTTL <= c.Auth.Email.ResendInterval {
			add("auth.email.code_ttl 必须大于 auth.email.resend_interval")
		}
		if strings.TrimSpace(c.Auth.Email.SMTP.Host) == "" {
			add("auth.email.smtp.host 不能为空")
		}
		if c.Auth.Email.SMTP.Port < 1 || c.Auth.Email.SMTP.Port > 65535 {
			add("auth.email.smtp.port 必须在 1-65535 之间，当前为 %d", c.Auth.Email.SMTP.Port)
		}
		if _, err := mail.ParseAddress(c.Auth.Email.SMTP.From); err != nil {
			add("auth.email.smtp.from 不是合法邮箱地址: %v", err)
		}
		switch c.Auth.Email.SMTP.TLSMode {
		case "starttls", "tls":
		case "none":
			if c.IsProduction() {
				add("生产环境禁止 auth.email.smtp.tls_mode=none")
			}
		default:
			add("auth.email.smtp.tls_mode 必须是 starttls、tls 或 none，当前为 %q", c.Auth.Email.SMTP.TLSMode)
		}
		validatePositive(add, "auth.email.smtp.timeout", c.Auth.Email.SMTP.Timeout)
		validatePositive(add, "auth.email.worker.interval", c.Auth.Email.Worker.Interval)
		if c.Auth.Email.Worker.BatchSize < 1 || c.Auth.Email.Worker.BatchSize > 100 {
			add("auth.email.worker.batch_size 必须在 1-100 之间，当前为 %d", c.Auth.Email.Worker.BatchSize)
		}
		validatePositive(add, "auth.email.worker.retry_backoff", c.Auth.Email.Worker.RetryBackoff)
		validatePositive(add, "auth.email.worker.max_retry_backoff", c.Auth.Email.Worker.MaxRetryBackoff)
		if c.Auth.Email.Worker.MaxRetryBackoff < c.Auth.Email.Worker.RetryBackoff {
			add("auth.email.worker.max_retry_backoff 不能小于 auth.email.worker.retry_backoff")
		}
		validatePositive(add, "auth.email.worker.retention", c.Auth.Email.Worker.Retention)
	}
	validatePositive(add, "account.deletion.interval", c.Account.Deletion.Interval)
	if c.Account.Deletion.BatchSize < 1 || c.Account.Deletion.BatchSize > 1000 {
		add("account.deletion.batch_size 必须在 1-1000 之间，当前为 %d", c.Account.Deletion.BatchSize)
	}
	return errors.Join(errs...)
}

// validatePublicURL 校验公开地址必须是带主机名的绝对 HTTP(S) 地址，不含查询串与 fragment。
func validatePublicURL(add func(string, ...any), name, raw string, production bool) {
	if strings.TrimSpace(raw) == "" {
		add("%s 不能为空", name)
		return
	}
	u, err := url.Parse(raw)
	if err != nil {
		add("%s 解析失败: %v", name, err)
		return
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		add("%s 必须是 http 或 https 绝对地址", name)
		return
	}
	if u.Hostname() == "" {
		add("%s 缺少主机名", name)
		return
	}
	if u.RawQuery != "" || u.Fragment != "" {
		add("%s 不能包含查询串或 fragment", name)
	}
	if production && u.Scheme != "https" {
		host := u.Hostname()
		ip := net.ParseIP(host)
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			add("%s 在生产环境必须使用 https", name)
		}
	}
}

func validatePositiveInt(add func(string, ...any), name string, value int) {
	if value <= 0 {
		add("%s 必须为正整数，当前为 %d", name, value)
	}
}

func validatePositive(add func(string, ...any), name string, value time.Duration) {
	if value <= 0 {
		add("%s 必须大于 0，当前为 %s", name, value)
	}
}

func setDefaults(v *viper.Viper) {
	v.SetDefault("app.env", EnvDevelopment)
	v.SetDefault("app.port", 8080)
	v.SetDefault("app.read_timeout", 10*time.Second)
	v.SetDefault("app.write_timeout", 15*time.Second)
	v.SetDefault("app.idle_timeout", 60*time.Second)
	v.SetDefault("app.shutdown_timeout", 10*time.Second)
	v.SetDefault("app.trusted_proxies", []string{})

	v.SetDefault("log.level", "info")
	v.SetDefault("log.format", "console")

	v.SetDefault("health.timeout", 2*time.Second)

	v.SetDefault("mysql.host", "127.0.0.1")
	v.SetDefault("mysql.port", 3306)
	v.SetDefault("mysql.user", "gopulse")
	v.SetDefault("mysql.password", "gopulse123456")
	v.SetDefault("mysql.database", "gopulse")
	v.SetDefault("mysql.max_open_conns", 20)
	v.SetDefault("mysql.max_idle_conns", 10)
	v.SetDefault("mysql.conn_max_lifetime", 30*time.Minute)
	v.SetDefault("mysql.ping_timeout", 3*time.Second)

	v.SetDefault("redis.addr", "127.0.0.1:6379")
	v.SetDefault("redis.password", "")
	v.SetDefault("redis.db", 0)
	v.SetDefault("redis.dial_timeout", 3*time.Second)
	v.SetDefault("redis.ping_timeout", 3*time.Second)

	v.SetDefault("rabbitmq.url", "amqp://gopulse:gopulse123456@127.0.0.1:5672/gopulse")
	v.SetDefault("rabbitmq.dial_timeout", 5*time.Second)

	v.SetDefault("snowflake.node_id", 1)

	v.SetDefault("auth.jwt_secret", "")
	v.SetDefault("auth.jwt_issuer", "gopulse")
	v.SetDefault("auth.token_ttl", 24*time.Hour)
	v.SetDefault("auth.max_body_bytes", 16384)
	v.SetDefault("auth.rate_limit.window", time.Minute)
	v.SetDefault("auth.rate_limit.register_ip_limit", 5)
	v.SetDefault("auth.rate_limit.login_ip_limit", 30)
	v.SetDefault("auth.rate_limit.login_username_limit", 10)
	v.SetDefault("auth.rate_limit.code_request_ip_limit", 10)
	v.SetDefault("auth.rate_limit.code_request_email_limit", 3)
	v.SetDefault("auth.rate_limit.code_verify_ip_limit", 30)
	v.SetDefault("auth.rate_limit.code_verify_email_limit", 10)
	v.SetDefault("auth.rate_limit.oauth_start_ip_limit", 30)
	v.SetDefault("auth.rate_limit.oauth_callback_ip_limit", 60)
	v.SetDefault("auth.rate_limit.oauth_exchange_ip_limit", 60)
	v.SetDefault("auth.rate_limit.qr_create_ip_limit", 10)
	v.SetDefault("auth.rate_limit.qr_poll_ip_limit", 120)
	v.SetDefault("auth.rate_limit.qr_confirm_ip_limit", 60)
	v.SetDefault("auth.web_base_url", "http://localhost:3000")
	v.SetDefault("auth.public_api_base_url", "http://localhost:8080")
	v.SetDefault("auth.email.enabled", false)
	v.SetDefault("auth.email.secret", "")
	v.SetDefault("auth.email.code_ttl", 10*time.Minute)
	v.SetDefault("auth.email.resend_interval", time.Minute)
	v.SetDefault("auth.email.smtp.host", "127.0.0.1")
	v.SetDefault("auth.email.smtp.port", 1025)
	v.SetDefault("auth.email.smtp.username", "")
	v.SetDefault("auth.email.smtp.password", "")
	v.SetDefault("auth.email.smtp.from", "no-reply@gopulse.local")
	v.SetDefault("auth.email.smtp.tls_mode", "starttls")
	v.SetDefault("auth.email.smtp.timeout", 5*time.Second)
	v.SetDefault("auth.email.worker.interval", time.Second)
	v.SetDefault("auth.email.worker.batch_size", 20)
	v.SetDefault("auth.email.worker.retry_backoff", 5*time.Second)
	v.SetDefault("auth.email.worker.max_retry_backoff", 5*time.Minute)
	v.SetDefault("auth.email.worker.retention", 24*time.Hour)
	v.SetDefault("auth.oauth.state_ttl", 10*time.Minute)
	v.SetDefault("auth.oauth.exchange_ttl", time.Minute)
	v.SetDefault("auth.oauth.timeout", 5*time.Second)
	v.SetDefault("auth.oauth.github.enabled", false)
	v.SetDefault("auth.oauth.github.client_id", "")
	v.SetDefault("auth.oauth.github.client_secret", "")
	v.SetDefault("auth.oauth.google.enabled", false)
	v.SetDefault("auth.oauth.google.client_id", "")
	v.SetDefault("auth.oauth.google.client_secret", "")
	v.SetDefault("auth.qr.enabled", true)
	v.SetDefault("auth.qr.ttl", 2*time.Minute)

	v.SetDefault("account.deletion.interval", 5*time.Second)
	v.SetDefault("account.deletion.batch_size", 50)

	v.SetDefault("post.max_body_bytes", 32768)
	v.SetDefault("post.page.default_limit", 20)
	v.SetDefault("post.page.max_limit", 50)

	v.SetDefault("media.root", "data/media")
	v.SetDefault("media.max_file_bytes", 5<<20)
	v.SetDefault("media.max_images_per_post", 9)
	v.SetDefault("media.max_source_pixels", 25_000_000)
	v.SetDefault("media.max_source_dimension", 8192)
	v.SetDefault("media.max_edge", 2048)
	v.SetDefault("media.jpeg_quality", 85)
	v.SetDefault("media.decode_concurrency", 2)
	v.SetDefault("media.draft_ttl", 24*time.Hour)
	v.SetDefault("media.upload_timeout", 60*time.Second)
	v.SetDefault("media.upload.window", time.Minute)
	v.SetDefault("media.upload.ip_limit", 30)
	v.SetDefault("media.upload.user_limit", 30)
	v.SetDefault("media.cleanup.interval", 10*time.Minute)
	v.SetDefault("media.cleanup.batch_size", 100)

	v.SetDefault("interaction.max_body_bytes", 16384)
	v.SetDefault("interaction.page.default_limit", 20)
	v.SetDefault("interaction.page.max_limit", 50)

	v.SetDefault("relation.page.default_limit", 20)
	v.SetDefault("relation.page.max_limit", 50)

	v.SetDefault("hot.page.default_limit", 20)
	v.SetDefault("hot.page.max_limit", 50)
	v.SetDefault("hot.read.timeout", 10*time.Second)
	v.SetDefault("hot.materialize.interval", 5*time.Minute)
	v.SetDefault("hot.materialize.timeout", 5*time.Second)
	v.SetDefault("hot.materialize.lock_ttl", 10*time.Second)
	v.SetDefault("hot.rank_ttl", 30*time.Minute)
	v.SetDefault("hot.score.like_weight", 1.0)
	v.SetDefault("hot.score.comment_weight", 3.0)
	v.SetDefault("hot.score.collect_weight", 2.0)
	v.SetDefault("hot.score.smoothing_hours", 2.0)
	v.SetDefault("hot.score.exponent", 1.2)

	v.SetDefault("search.read_timeout", 5*time.Second)
	v.SetDefault("search.page.default_limit", 20)
	v.SetDefault("search.page.max_limit", 50)
	v.SetDefault("search.rate_limit.window", time.Minute)
	v.SetDefault("search.rate_limit.ip_limit", 60)
	v.SetDefault("search.term_dedupe_ttl", 10*time.Minute)
	v.SetDefault("search.hot.page.default_limit", 10)
	v.SetDefault("search.hot.page.max_limit", 20)
	v.SetDefault("search.hot.read.timeout", 10*time.Second)
	v.SetDefault("search.hot.materialize.interval", 5*time.Minute)
	v.SetDefault("search.hot.materialize.timeout", 5*time.Second)
	v.SetDefault("search.hot.materialize.lock_ttl", 10*time.Second)
	v.SetDefault("search.hot.rank_ttl", 30*time.Minute)
	v.SetDefault("search.hot.window", 24*time.Hour)
	v.SetDefault("search.hot.retention", 168*time.Hour)

	v.SetDefault("discover.page.default_limit", 20)
	v.SetDefault("discover.page.max_limit", 50)
	v.SetDefault("discover.read.timeout", 10*time.Second)
	v.SetDefault("discover.materialize.interval", 5*time.Minute)
	v.SetDefault("discover.materialize.timeout", 5*time.Second)
	v.SetDefault("discover.materialize.lock_ttl", 10*time.Second)
	v.SetDefault("discover.rank_ttl", 30*time.Minute)
	v.SetDefault("discover.window", 72*time.Hour)
	v.SetDefault("discover.max_per_author", 2)

	v.SetDefault("relay.poll_interval", time.Second)
	v.SetDefault("relay.max_backoff", 30*time.Second)
	v.SetDefault("relay.batch_size", 100)
	v.SetDefault("relay.publish_timeout", 5*time.Second)
	v.SetDefault("relay.db_timeout", 5*time.Second)

	v.SetDefault("notification.page.default_limit", 20)
	v.SetDefault("notification.page.max_limit", 50)
	v.SetDefault("notification.consumer.prefetch", 10)
	v.SetDefault("notification.consumer.amqp_timeout", 5*time.Second)
	v.SetDefault("notification.consumer.db_timeout", 5*time.Second)
	v.SetDefault("notification.consumer.retry_backoff", time.Second)
	v.SetDefault("notification.consumer.max_retry_backoff", 30*time.Second)

	v.SetDefault("feed.page.default_limit", 20)
	v.SetDefault("feed.page.max_limit", 50)
	v.SetDefault("feed.read.timeout", 10*time.Second)
	v.SetDefault("feed.rebuild.lock_ttl", 10*time.Second)
	v.SetDefault("feed.rebuild.timeout", 5*time.Second)
	v.SetDefault("feed.consumer.prefetch", 10)
	v.SetDefault("feed.consumer.amqp_timeout", 5*time.Second)
	v.SetDefault("feed.consumer.db_timeout", 5*time.Second)
	v.SetDefault("feed.consumer.redis_timeout", 5*time.Second)
	v.SetDefault("feed.consumer.retry_backoff", time.Second)
	v.SetDefault("feed.consumer.max_retry_backoff", 30*time.Second)
}
