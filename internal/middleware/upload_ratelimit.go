package middleware

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/response"
)

// UserRateLimit 按已鉴权的用户 ID 计数，必须在 Authenticate 之后执行。
func UserRateLimit(limiter *auth.RateLimiter, key func(int64) string, limit int) gin.HandlerFunc {
	return func(c *gin.Context) {
		identity, ok := auth.IdentityFromContext(c.Request.Context())
		if !ok {
			response.Abort(c, response.ErrUnauthorized)
			return
		}
		decision, err := limiter.Allow(c.Request.Context(), key(identity.UserID), limit)
		if err != nil {
			response.Abort(c, response.ErrUnavailable.WithCause(err))
			return
		}
		if !decision.Allowed {
			response.SetRetryAfter(c, decision.RetryAfter)
			response.Abort(c, response.ErrTooMany)
			return
		}
		c.Next()
	}
}

// UploadTimeout 从请求上下文派生本次上传的超时上下文并写回请求，
// 同时把连接读写截止时间调整到该上下文的截止时间。
// 上游更早的截止时间继续生效；底层 ResponseWriter 不支持设置截止时间时忽略错误。
func UploadTimeout(timeout time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		if deadline, ok := ctx.Deadline(); ok {
			controller := http.NewResponseController(c.Writer)
			_ = controller.SetReadDeadline(deadline)
			_ = controller.SetWriteDeadline(deadline)
		}
		c.Next()
	}
}
