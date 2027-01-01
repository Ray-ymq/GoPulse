package router

import (
	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/middleware"
	"gopulse/internal/modules/account"
	"gopulse/internal/modules/discover"
	"gopulse/internal/modules/feed"
	"gopulse/internal/modules/follow"
	"gopulse/internal/modules/hot"
	"gopulse/internal/modules/interaction"
	"gopulse/internal/modules/media"
	"gopulse/internal/modules/notification"
	"gopulse/internal/modules/post"
	"gopulse/internal/modules/relation"
	"gopulse/internal/modules/search"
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

	// auth 要求完整鉴权；optionalAuth 用于公开读接口，携带有效凭据时按当前浏览者过滤拉黑/屏蔽内容。
	requireAuth := middleware.Authenticate(deps.Signer, deps.Sessions, repo)
	optionalAuth := middleware.OptionalAuthenticate(deps.Signer, deps.Sessions, repo)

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
	// 关系扩展：拉黑、屏蔽、互关好友分组与好友申请。拉黑与接受好友申请会失效双方 Feed。
	relationHandler := relation.NewHandler(relation.NewService(relation.Options{
		Repo:        relation.NewRepository(deps.DB),
		IDs:         deps.IDs,
		Page:        cfg.Relation.Page,
		Invalidator: feedCache,
		Logger:      deps.Logger,
	}))

	posts := v1.Group("/posts")
	// 发帖先按 post.max_body_bytes 限制请求体，再进入鉴权：
	// 超限请求返回 413，不查 session、不访问 MySQL。
	posts.POST("",
		middleware.BodyLimit(cfg.Post.MaxBodyBytes),
		middleware.Authenticate(deps.Signer, deps.Sessions, repo),
		postHandler.Create,
	)
	posts.GET("", optionalAuth, postHandler.List)
	posts.GET("/:postId", optionalAuth, postHandler.Get)

	mediaLimiter := deps.MediaLimiter
	if deps.Media != nil && mediaLimiter == nil {
		mediaLimiter = auth.NewRateLimiter(deps.Redis, cfg.Media.Upload.Window)
	}
	mediaUploadIPKey := auth.MediaUploadIPKey
	mediaUploadUserKey := auth.MediaUploadUserKey

	// 互动写接口没有请求体，不接入 BodyLimit；评论与发帖一致，先限制请求体再鉴权。
	posts.PATCH("/:postId",
		middleware.BodyLimit(cfg.Post.MaxBodyBytes),
		requireAuth,
		postHandler.Update,
	)
	posts.DELETE("/:postId", requireAuth, postHandler.Delete)

	if deps.Media != nil {
		mediaHandler := media.NewHandler(deps.Media)
		images := v1.Group("/images")
		images.GET("/:imageId", optionalAuth, mediaHandler.Get)
		images.POST("",
			middleware.IPRateLimit(mediaLimiter, mediaUploadIPKey, cfg.Media.Upload.IPLimit),
			middleware.ExtendDeadline(cfg.Media.UploadTimeout),
			middleware.BodyLimit(cfg.Media.MaxFileBytes+64*1024),
			requireAuth,
			middleware.UserRateLimit(mediaLimiter, mediaUploadUserKey, cfg.Media.Upload.UserLimit),
			mediaHandler.Upload,
		)
	}
	posts.PUT("/:postId/like", requireAuth, interactionHandler.Like)
	posts.DELETE("/:postId/like", requireAuth, interactionHandler.Unlike)
	posts.PUT("/:postId/collect", requireAuth, interactionHandler.Collect)
	posts.DELETE("/:postId/collect", requireAuth, interactionHandler.Uncollect)
	posts.POST("/:postId/comments",
		middleware.BodyLimit(cfg.Interaction.MaxBodyBytes),
		requireAuth,
		interactionHandler.CreateComment,
	)
	// 评论列表与回复列表公开；互动状态只返回当前用户自己的点赞与收藏。
	posts.GET("/:postId/comments", optionalAuth, interactionHandler.ListComments)
	posts.GET("/:postId/comments/:commentId/replies", optionalAuth, interactionHandler.ListReplies)
	posts.GET("/:postId/interaction", requireAuth, interactionHandler.State)

	// 评论点赞没有请求体，不接入 BodyLimit，只要求完整鉴权。
	comments := v1.Group("/comments")
	comments.PUT("/:commentId/like", requireAuth, interactionHandler.LikeComment)
	comments.DELETE("/:commentId/like", requireAuth, interactionHandler.UnlikeComment)

	// 关系扩展静态段 /me 与参数段 /:userId 同级并存，Gin 优先匹配静态段。
	users.GET("/me/blocks", requireAuth, relationHandler.ListBlocks)
	users.GET("/me/mutes", requireAuth, relationHandler.ListMutes)
	users.GET("/me/friends", requireAuth, relationHandler.ListFriends)
	users.GET("/me/friend-groups", requireAuth, relationHandler.ListGroups)
	users.POST("/me/friend-groups",
		middleware.BodyLimit(cfg.Auth.MaxBodyBytes), requireAuth, relationHandler.CreateGroup)
	users.PATCH("/me/friend-groups/:groupId",
		middleware.BodyLimit(cfg.Auth.MaxBodyBytes), requireAuth, relationHandler.RenameGroup)
	users.DELETE("/me/friend-groups/:groupId", requireAuth, relationHandler.DeleteGroup)
	users.PUT("/me/friend-groups/:groupId/members/:userId", requireAuth, relationHandler.AssignGroupMember)
	users.DELETE("/me/friend-groups/:groupId/members/:userId", requireAuth, relationHandler.RemoveGroupMember)
	users.GET("/me/friend-requests", requireAuth, relationHandler.ListFriendRequests)
	users.POST("/me/friend-requests/:requestId/accept", requireAuth, relationHandler.AcceptFriendRequest)
	users.POST("/me/friend-requests/:requestId/reject", requireAuth, relationHandler.RejectFriendRequest)
	users.DELETE("/me/friend-requests/:requestId", requireAuth, relationHandler.CancelFriendRequest)

	// 静态段 /me 与参数段 /:userId/posts 同级并存，Gin 优先匹配静态段。
	users.GET("/:userId", optionalAuth, handler.Profile)
	users.GET("/:userId/posts", optionalAuth, postHandler.ListByAuthor)
	users.GET("/:userId/follow", requireAuth, followHandler.Following)
	users.PUT("/:userId/follow", requireAuth, followHandler.Follow)
	users.DELETE("/:userId/follow", requireAuth, followHandler.Unfollow)
	users.GET("/:userId/relation", requireAuth, relationHandler.Summary)
	users.PUT("/:userId/block", requireAuth, relationHandler.Block)
	users.DELETE("/:userId/block", requireAuth, relationHandler.Unblock)
	users.PUT("/:userId/mute", requireAuth, relationHandler.Mute)
	users.DELETE("/:userId/mute", requireAuth, relationHandler.Unmute)
	users.POST("/:userId/friend-requests", requireAuth, relationHandler.SendFriendRequest)
	// 我赞过与我收藏的游标是关系 ID，与帖子列表的帖子 ID 游标不同。
	users.GET("/me/likes", requireAuth, interactionHandler.LikedPosts)
	users.GET("/me/collects", requireAuth, interactionHandler.CollectedPosts)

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
	v1.GET("/hot", optionalAuth, hotHandler.List)

	// 搜索与发现接口公开读取；搜索先按 IP 限流，再进入可选鉴权。
	searchRepo := search.NewRepository(deps.DB)
	searchCache := search.NewCache(deps.Redis, cfg.Search.Hot.RankTTL, cfg.Search.Hot.Materialize.LockTTL)
	searchCache.SetLogger(deps.Logger)
	searchBuilder := search.NewBuilder(search.BuilderOptions{
		Store:  searchRepo,
		Cache:  searchCache,
		Window: cfg.Search.Hot.Window,
		Logger: deps.Logger,
	})
	searchHandler := search.NewHandler(search.NewService(search.Options{
		Repo:               searchRepo,
		Cache:              searchCache,
		HotCache:           searchCache,
		Builder:            searchBuilder,
		Page:               cfg.Search.Page,
		HotPage:            cfg.Search.Hot.Page,
		ReadTimeout:        cfg.Search.ReadTimeout,
		HotReadTimeout:     cfg.Search.Hot.Read.Timeout,
		MaterializeTimeout: cfg.Search.Hot.Materialize.Timeout,
		HotWindow:          cfg.Search.Hot.Window,
		TermDedupeTTL:      cfg.Search.TermDedupeTTL,
		Logger:             deps.Logger,
	}))
	searchLimiter := auth.NewRateLimiter(deps.Redis, cfg.Search.RateLimit.Window)
	searchGroup := v1.Group("/search")
	searchGroup.GET("/posts",
		middleware.IPRateLimit(searchLimiter, auth.SearchIPKey, cfg.Search.RateLimit.IPLimit),
		optionalAuth,
		searchHandler.SearchPosts,
	)
	searchGroup.GET("/users",
		middleware.IPRateLimit(searchLimiter, auth.SearchIPKey, cfg.Search.RateLimit.IPLimit),
		optionalAuth,
		searchHandler.SearchUsers,
	)
	searchGroup.GET("/hot", searchHandler.HotTerms)

	discoverRepo := discover.NewRepository(deps.DB, discover.ScoreConfig{
		LikeWeight:     cfg.Hot.Score.LikeWeight,
		CommentWeight:  cfg.Hot.Score.CommentWeight,
		CollectWeight:  cfg.Hot.Score.CollectWeight,
		SmoothingHours: cfg.Hot.Score.SmoothingHours,
		Exponent:       cfg.Hot.Score.Exponent,
	})
	discoverCache := discover.NewCache(deps.Redis, cfg.Discover.RankTTL, cfg.Discover.Materialize.LockTTL)
	discoverCache.SetLogger(deps.Logger)
	discoverBuilder := discover.NewBuilder(discover.BuilderOptions{
		Store:        discoverRepo,
		Cache:        discoverCache,
		Window:       cfg.Discover.Window,
		MaxPerAuthor: cfg.Discover.MaxPerAuthor,
		Logger:       deps.Logger,
	})
	discoverHandler := discover.NewHandler(discover.NewService(discover.Options{
		Repo:               discoverRepo,
		Cache:              discoverCache,
		Builder:            discoverBuilder,
		Page:               cfg.Discover.Page,
		ReadTimeout:        cfg.Discover.Read.Timeout,
		MaterializeTimeout: cfg.Discover.Materialize.Timeout,
		Window:             cfg.Discover.Window,
		MaxPerAuthor:       cfg.Discover.MaxPerAuthor,
		Logger:             deps.Logger,
	}))
	v1.GET("/discover", optionalAuth, discoverHandler.List)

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
	v1.GET("/feed", requireAuth, feedHandler.List)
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
