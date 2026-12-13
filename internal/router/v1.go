package router

import (
	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/middleware"
	"gopulse/internal/modules/user"
)

// registerV1 注册 /api/v1 下的业务路由。
// 业务模块按“用户、帖子、关注、互动、热榜、通知、Feed”顺序接入，
// 每个模块自行注册 handler 并复用 Deps 中的依赖。
func registerV1(v1 *gin.RouterGroup, deps Deps) {
	cfg := deps.Config

	repo := user.NewRepository(deps.DB)
	svc := user.NewService(user.Options{
		Repo:     repo,
		IDs:      deps.IDs,
		Signer:   deps.Signer,
		Sessions: deps.Sessions,
		Limiter:  deps.Limiter,
		Limits:   cfg.Auth.RateLimit,
	})
	handler := user.NewHandler(svc)

	// 注册与登录先按 IP 限流，再限制请求体大小，最后才进入业务处理。
	// 两层中间件都在访问 MySQL、执行 bcrypt 之前完成。
	authGroup := v1.Group("/auth")
	authGroup.POST("/register",
		middleware.IPRateLimit(deps.Limiter, auth.RegisterIPKey, cfg.Auth.RateLimit.RegisterIPLimit),
		middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
		handler.Register,
	)
	authGroup.POST("/login",
		middleware.IPRateLimit(deps.Limiter, auth.LoginIPKey, cfg.Auth.RateLimit.LoginIPLimit),
		middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
		handler.Login,
	)
	// 登出只校验 JWT：session 已不存在时仍需返回成功。
	authGroup.POST("/logout", middleware.RequireToken(deps.Signer), handler.Logout)

	users := v1.Group("/users")
	users.GET("/me", middleware.Authenticate(deps.Signer, deps.Sessions, repo), handler.Me)
	// 编辑资料先完成请求体大小检查，再进入 JWT、session 与账号状态校验。
	users.PATCH("/me",
		middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
		middleware.Authenticate(deps.Signer, deps.Sessions, repo),
		handler.UpdateMe,
	)
}
