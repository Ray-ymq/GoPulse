// Package router 负责组装 HTTP 路由与中间件。
package router

import (
	"github.com/bwmarrin/snowflake"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"gopulse/internal/config"
	"gopulse/internal/health"
	"gopulse/internal/middleware"
	"gopulse/internal/response"
)

// Deps 是路由层可用的依赖集合，后续业务模块从 here 取用。
type Deps struct {
	Config *config.Config
	Logger *zap.Logger
	Health *health.Checker
	IDs    *snowflake.Node
}

// New 创建并配置 Gin 引擎。
func New(deps Deps) *gin.Engine {
	if deps.Config.IsProduction() {
		gin.SetMode(gin.ReleaseMode)
	}

	engine := gin.New()
	engine.HandleMethodNotAllowed = true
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
	return engine
}
