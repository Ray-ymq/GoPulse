package middleware

import (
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

// ExtendDeadline 为本次请求延长读写截止时间，供图片上传等耗时接口使用。
// 底层 ResponseWriter 不支持设置截止时间（例如测试记录器）时忽略错误。
func ExtendDeadline(timeout time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		deadline := time.Now().Add(timeout)
		controller := http.NewResponseController(c.Writer)
		_ = controller.SetReadDeadline(deadline)
		_ = controller.SetWriteDeadline(deadline)
		c.Next()
	}
}
