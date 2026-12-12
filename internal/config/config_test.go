package config

import (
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
