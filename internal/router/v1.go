package router

import (
	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/middleware"
	"gopulse/internal/modules/follow"
	"gopulse/internal/modules/notification"
	"gopulse/internal/modules/post"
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

	// 帖子与关注模块。读接口公开，写接口要求 JWT + session + 账号状态校验。
	postRepo := post.NewRepository(deps.DB)
	postHandler := post.NewHandler(post.NewService(post.Options{
		Repo: postRepo,
		IDs:  deps.IDs,
		Page: cfg.Post.Page,
	}))
	followHandler := follow.NewHandler(follow.NewService(follow.Options{
		Repo: follow.NewRepository(deps.DB),
		IDs:  deps.IDs,
	}))

	posts := v1.Group("/posts")
	// 发帖先按 post.max_body_bytes 限制请求体，再进入鉴权：
	// 超限请求返回 413，不查 session、不访问 MySQL。
	posts.POST("",
		middleware.BodyLimit(cfg.Post.MaxBodyBytes),
		middleware.Authenticate(deps.Signer, deps.Sessions, repo),
		postHandler.Create,
	)
	posts.GET("", postHandler.List)
	posts.GET("/:postId", postHandler.Get)

	// 静态段 /me 与参数段 /:userId/posts 同级并存，Gin 优先匹配静态段。
	users.GET("/:userId/posts", postHandler.ListByAuthor)
	users.PUT("/:userId/follow", middleware.Authenticate(deps.Signer, deps.Sessions, repo), followHandler.Follow)
	users.DELETE("/:userId/follow", middleware.Authenticate(deps.Signer, deps.Sessions, repo), followHandler.Unfollow)

	// 通知接口全部要求 JWT + session + 账号状态校验；接收者 ID 只来自鉴权上下文。
	notificationHandler := notification.NewHandler(notification.NewService(notification.Options{
		Repo: notification.NewRepository(deps.DB),
		Page: cfg.Notification.Page,
	}))

	notifications := v1.Group("/notifications",
		middleware.Authenticate(deps.Signer, deps.Sessions, repo),
	)
	// 静态段 unread-count、read-all 与参数段 :notificationId 同级：先注册静态路由。
	notifications.GET("", notificationHandler.List)
	notifications.GET("/unread-count", notificationHandler.UnreadCount)
	notifications.POST("/read-all", notificationHandler.MarkAllRead)
	notifications.POST("/:notificationId/read", notificationHandler.MarkRead)
}
