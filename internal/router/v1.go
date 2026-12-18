package router

import (
	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/middleware"
	"gopulse/internal/modules/account"
	"gopulse/internal/modules/feed"
	"gopulse/internal/modules/follow"
	"gopulse/internal/modules/hot"
	"gopulse/internal/modules/interaction"
	"gopulse/internal/modules/media"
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

	if deps.Account != nil {
		registerAccountExtensions(v1, deps, repo)
	}
	// 编辑资料先完成请求体大小检查，再进入 JWT、session 与账号状态校验。
	users.PATCH("/me",
		middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
		middleware.Authenticate(deps.Signer, deps.Sessions, repo),
		handler.UpdateMe,
	)

	// 帖子与关注模块。读接口公开，写接口要求 JWT + session + 账号状态校验。
	postRepo := post.NewRepository(deps.DB)
	postHandler := post.NewHandler(post.NewService(post.Options{
		Repo:      postRepo,
		IDs:       deps.IDs,
		Page:      cfg.Post.Page,
		MaxImages: cfg.Media.MaxImagesPerPost,
	}))
	feedRepo := feed.NewRepository(deps.DB)
	feedCache := feed.NewCache(deps.Redis, cfg.Feed.Rebuild.LockTTL)
	feedCache.SetLogger(deps.Logger)
	followHandler := follow.NewHandler(follow.NewService(follow.Options{
		Repo:        follow.NewRepository(deps.DB),
		IDs:         deps.IDs,
		Invalidator: feedCache,
		Logger:      deps.Logger,
	}))
	// 互动模块：点赞、收藏、评论与互动列表。计数维护与事件写入都在其仓储事务内完成。
	interactionHandler := interaction.NewHandler(interaction.NewService(interaction.Options{
		Repo: interaction.NewRepository(deps.DB),
		IDs:  deps.IDs,
		Page: cfg.Interaction.Page,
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

	mediaLimiter := deps.MediaLimiter
	if deps.Media != nil && mediaLimiter == nil {
		mediaLimiter = auth.NewRateLimiter(deps.Redis, cfg.Media.Upload.Window)
	}
	mediaUploadIPKey := auth.MediaUploadIPKey
	mediaUploadUserKey := auth.MediaUploadUserKey

	// 互动写接口没有请求体，不接入 BodyLimit；评论与发帖一致，先限制请求体再鉴权。
	auth := middleware.Authenticate(deps.Signer, deps.Sessions, repo)
	posts.PATCH("/:postId",
		middleware.BodyLimit(cfg.Post.MaxBodyBytes),
		auth,
		postHandler.Update,
	)
	posts.DELETE("/:postId", auth, postHandler.Delete)

	if deps.Media != nil {
		mediaHandler := media.NewHandler(deps.Media)
		images := v1.Group("/images")
		images.GET("/:imageId", mediaHandler.Get)
		images.POST("",
			middleware.IPRateLimit(mediaLimiter, mediaUploadIPKey, cfg.Media.Upload.IPLimit),
			middleware.ExtendDeadline(cfg.Media.UploadTimeout),
			middleware.BodyLimit(cfg.Media.MaxFileBytes+64*1024),
			auth,
			middleware.UserRateLimit(mediaLimiter, mediaUploadUserKey, cfg.Media.Upload.UserLimit),
			mediaHandler.Upload,
		)
	}
	posts.PUT("/:postId/like", auth, interactionHandler.Like)
	posts.DELETE("/:postId/like", auth, interactionHandler.Unlike)
	posts.PUT("/:postId/collect", auth, interactionHandler.Collect)
	posts.DELETE("/:postId/collect", auth, interactionHandler.Uncollect)
	posts.POST("/:postId/comments",
		middleware.BodyLimit(cfg.Interaction.MaxBodyBytes),
		auth,
		interactionHandler.CreateComment,
	)
	// 评论列表公开；互动状态只返回当前用户自己的点赞与收藏。
	posts.GET("/:postId/comments", interactionHandler.ListComments)
	posts.GET("/:postId/interaction", auth, interactionHandler.State)

	// 静态段 /me 与参数段 /:userId/posts 同级并存，Gin 优先匹配静态段。
	users.GET("/:userId", handler.Profile)
	users.GET("/:userId/posts", postHandler.ListByAuthor)
	users.GET("/:userId/follow", auth, followHandler.Following)
	users.PUT("/:userId/follow", auth, followHandler.Follow)
	users.DELETE("/:userId/follow", auth, followHandler.Unfollow)
	// 我赞过与我收藏的游标是关系 ID，与帖子列表的帖子 ID 游标不同。
	users.GET("/me/likes", auth, interactionHandler.LikedPosts)
	users.GET("/me/collects", auth, interactionHandler.CollectedPosts)

	// 热榜接口公开读取；定时物化 worker 在 server 中启动，读 miss 时由 service 回源。
	hotRepo := hot.NewRepository(deps.DB, hot.ScoreConfig{
		LikeWeight:     cfg.Hot.Score.LikeWeight,
		CommentWeight:  cfg.Hot.Score.CommentWeight,
		CollectWeight:  cfg.Hot.Score.CollectWeight,
		SmoothingHours: cfg.Hot.Score.SmoothingHours,
		Exponent:       cfg.Hot.Score.Exponent,
	})
	hotCache := hot.NewCache(deps.Redis, cfg.Hot.RankTTL, cfg.Hot.Materialize.LockTTL)
	hotCache.SetLogger(deps.Logger)
	hotBuilder := hot.NewBuilder(hot.BuilderOptions{
		Store:  hotRepo,
		Cache:  hotCache,
		Logger: deps.Logger,
	})
	hotHandler := hot.NewHandler(hot.NewService(hot.Options{
		Repo:               hotRepo,
		Cache:              hotCache,
		Builder:            hotBuilder,
		Page:               cfg.Hot.Page,
		ReadTimeout:        cfg.Hot.Read.Timeout,
		MaterializeTimeout: cfg.Hot.Materialize.Timeout,
		Logger:             deps.Logger,
	}))
	v1.GET("/hot", hotHandler.List)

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

	// Feed 只读取当前用户自己的收件箱，始终要求 JWT + session + 账号状态校验。
	feedHandler := feed.NewHandler(feed.NewService(feed.Options{
		Repo:           feedRepo,
		Cache:          feedCache,
		Page:           cfg.Feed.Page,
		ReadTimeout:    cfg.Feed.Read.Timeout,
		RebuildTimeout: cfg.Feed.Rebuild.Timeout,
		Logger:         deps.Logger,
	}))
	v1.GET("/feed", auth, feedHandler.List)
}

// registerAccountExtensions 注册账号扩展路由，复用基线账号仓储与鉴权依赖。
func registerAccountExtensions(v1 *gin.RouterGroup, deps Deps, repo *user.Repository) {
	cfg := deps.Config
	svc := deps.Account
	handler := account.NewHandler(svc)
	authRequired := middleware.Authenticate(deps.Signer, deps.Sessions, repo)

	authGroup := v1.Group("/auth")
	authGroup.GET("/methods", handler.Methods)

	ipKey := func(key func(string, string) string, scene string) func(string) string {
		return func(ip string) string { return key(scene, ip) }
	}
	if cfg.Auth.Email.Enabled {
		authGroup.POST("/login/code",
			middleware.IPRateLimit(deps.Limiter, ipKey(auth.EmailCodeIPKey, account.SceneLogin), cfg.Auth.RateLimit.CodeRequestIPLimit),
			middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
			handler.RequestLoginCode,
		)
		authGroup.POST("/login/code/verify",
			middleware.IPRateLimit(deps.Limiter, ipKey(auth.EmailCodeVerifyIPKey, account.SceneLogin), cfg.Auth.RateLimit.CodeVerifyIPLimit),
			middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
			handler.VerifyLoginCode,
		)
		authGroup.POST("/password-reset/code",
			middleware.IPRateLimit(deps.Limiter, ipKey(auth.EmailCodeIPKey, account.ScenePasswordReset), cfg.Auth.RateLimit.CodeRequestIPLimit),
			middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
			handler.RequestPasswordResetCode,
		)
		authGroup.POST("/password-reset",
			middleware.IPRateLimit(deps.Limiter, ipKey(auth.EmailCodeVerifyIPKey, account.ScenePasswordReset), cfg.Auth.RateLimit.CodeVerifyIPLimit),
			middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
			handler.ResetPassword,
		)

		v1.GET("/users/me/security", authRequired, handler.Security)
		v1.POST("/users/me/email/code",
			middleware.IPRateLimit(deps.Limiter, ipKey(auth.EmailCodeIPKey, account.SceneEmailBind), cfg.Auth.RateLimit.CodeRequestIPLimit),
			middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
			authRequired,
			handler.RequestBindEmailCode,
		)
		v1.PUT("/users/me/email",
			middleware.IPRateLimit(deps.Limiter, ipKey(auth.EmailCodeVerifyIPKey, account.SceneEmailBind), cfg.Auth.RateLimit.CodeVerifyIPLimit),
			middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
			authRequired,
			handler.BindEmail,
		)
		v1.POST("/users/me/deletion/code",
			middleware.IPRateLimit(deps.Limiter, ipKey(auth.EmailCodeIPKey, account.SceneAccountDelete), cfg.Auth.RateLimit.CodeRequestIPLimit),
			authRequired,
			handler.RequestDeleteCode,
		)
		v1.POST("/users/me/deletion",
			middleware.IPRateLimit(deps.Limiter, ipKey(auth.EmailCodeVerifyIPKey, account.SceneAccountDelete), cfg.Auth.RateLimit.CodeVerifyIPLimit),
			middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
			authRequired,
			handler.DeleteAccount,
		)
		v1.DELETE("/users/me/identities/:provider", authRequired, handler.UnbindIdentity)
	} else if svc != nil {
		// 邮箱功能禁用时，仅保留安全概览与已有密码账号的注销能力。
		v1.GET("/users/me/security", authRequired, handler.Security)
		v1.POST("/users/me/deletion", middleware.BodyLimit(cfg.Auth.MaxBodyBytes), authRequired, handler.DeleteAccount)
		v1.DELETE("/users/me/identities/:provider", authRequired, handler.UnbindIdentity)
	}

	oauthEnabled := cfg.Auth.OAuth.GitHub.Enabled || cfg.Auth.OAuth.Google.Enabled
	if oauthEnabled {
		authGroup.POST("/oauth/:provider/start",
			middleware.IPRateLimit(deps.Limiter, auth.OAuthStartIPKey, cfg.Auth.RateLimit.OAuthStartIPLimit),
			handler.OAuthStart,
		)
		authGroup.POST("/oauth/:provider/bind",
			middleware.IPRateLimit(deps.Limiter, auth.OAuthStartIPKey, cfg.Auth.RateLimit.OAuthStartIPLimit),
			authRequired,
			handler.OAuthBindStart,
		)
		authGroup.GET("/oauth/:provider/callback",
			middleware.IPRateLimit(deps.Limiter, auth.OAuthCallbackIPKey, cfg.Auth.RateLimit.OAuthCallbackIPLimit),
			handler.OAuthCallback,
		)
		authGroup.POST("/oauth/exchange",
			middleware.IPRateLimit(deps.Limiter, auth.OAuthExchangeIPKey, cfg.Auth.RateLimit.OAuthExchangeIPLimit),
			middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
			handler.OAuthExchange,
		)
	}

	if cfg.Auth.QR.Enabled {
		authGroup.POST("/qr",
			middleware.IPRateLimit(deps.Limiter, auth.QRCreateIPKey, cfg.Auth.RateLimit.QRCreateIPLimit),
			handler.QRCreate,
		)
		authGroup.POST("/qr/:qrId/poll",
			middleware.IPRateLimit(deps.Limiter, auth.QRPollIPKey, cfg.Auth.RateLimit.QRPollIPLimit),
			middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
			handler.QRPoll,
		)
		authGroup.POST("/qr/:qrId/cancel",
			middleware.IPRateLimit(deps.Limiter, auth.QRPollIPKey, cfg.Auth.RateLimit.QRPollIPLimit),
			middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
			handler.QRCancel,
		)
		authGroup.POST("/qr/:qrId/scan",
			middleware.IPRateLimit(deps.Limiter, auth.QRConfirmIPKey, cfg.Auth.RateLimit.QRConfirmIPLimit),
			middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
			authRequired,
			handler.QRScan,
		)
		authGroup.POST("/qr/:qrId/confirm",
			middleware.IPRateLimit(deps.Limiter, auth.QRConfirmIPKey, cfg.Auth.RateLimit.QRConfirmIPLimit),
			middleware.BodyLimit(cfg.Auth.MaxBodyBytes),
			authRequired,
			handler.QRConfirm,
		)
	}
}
