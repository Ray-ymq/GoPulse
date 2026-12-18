// Package router 负责组装 HTTP 路由与中间件。
package router

import (
	"database/sql"
	"fmt"

	"github.com/bwmarrin/snowflake"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/health"
	"gopulse/internal/middleware"
	"gopulse/internal/modules/account"
	"gopulse/internal/modules/media"
	"gopulse/internal/response"
)

// Deps 是路由层可用的依赖集合，后续业务模块从 here 取用。
type Deps struct {
	Config       *config.Config
	Logger       *zap.Logger
	Health       *health.Checker
	IDs          *snowflake.Node
	DB           *sql.DB
	Redis        *redis.Client
	Signer       *auth.Signer
	Sessions     *auth.SessionStore
	Limiter      *auth.RateLimiter
	MediaLimiter *auth.RateLimiter
	Account      *account.Service
	Media        *media.Service
}

// New 创建并配置 Gin 引擎。
func New(deps Deps) (*gin.Engine, error) {
	if deps.Config.IsProduction() {
		gin.SetMode(gin.ReleaseMode)
	}

	engine := gin.New()
	engine.HandleMethodNotAllowed = true
	if err := configureTrustedProxies(engine, deps.Config.App.TrustedProxies); err != nil {
		return nil, err
	}
	engine.Use(
		middleware.RequestID(),
		middleware.AccessLog(deps.Logger),
		middleware.Recovery(deps.Logger),
	)

	engine.GET("/healthz", liveness)
	engine.GET("/readyz", readiness(deps.Health))

	engine.NoRoute(func(c *gin.Context) {
		response.Fail(c, response.ErrNotFound)
	})
	engine.NoMethod(func(c *gin.Context) {
		response.Fail(c, response.ErrMethod)
	})

	registerV1(engine.Group("/api/v1"), deps)
	return engine, nil
}

// configureTrustedProxies 决定是否信任反向代理提供的转发头。
// 默认禁用可信代理，只使用直接连接的对端 IP，避免伪造 X-Forwarded-For 绕过 IP 限流。
func configureTrustedProxies(engine *gin.Engine, proxies []string) error {
	if len(proxies) == 0 {
		if err := engine.SetTrustedProxies(nil); err != nil {
			return fmt.Errorf("禁用可信代理: %w", err)
		}
		return nil
	}
	if err := engine.SetTrustedProxies(proxies); err != nil {
		return fmt.Errorf("配置可信代理 %v: %w", proxies, err)
	}
	return nil
}
