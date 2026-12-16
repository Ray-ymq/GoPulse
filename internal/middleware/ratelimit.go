package middleware

import (
	"net"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/response"
)

// IPRateLimit 按来源 IP 限流，必须在读取请求体前执行。
// key 决定计数维度的 Key，limit 为窗口内允许通过的请求数。
// 计数在 Redis 中原子完成，Redis 不可用时返回 503 而不跳过限流。
func IPRateLimit(limiter *auth.RateLimiter, key func(string) string, limit int) gin.HandlerFunc {
	return func(c *gin.Context) {
		clientIP := c.ClientIP()
		if ip := net.ParseIP(clientIP); ip != nil {
			clientIP = ip.String()
		}
		decision, err := limiter.Allow(c.Request.Context(), key(clientIP), limit)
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
