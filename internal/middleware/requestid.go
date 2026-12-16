// Package middleware 提供请求 ID、访问日志、异常恢复、请求体限制、限流与鉴权中间件。
package middleware

import (
	"crypto/rand"
	"encoding/hex"

	"github.com/gin-gonic/gin"

	"gopulse/internal/response"
)

// HeaderRequestID 是请求 ID 的传递头。
const HeaderRequestID = "X-Request-ID"

// RequestID 复用上游传入的请求 ID，缺失时生成新的并回写响应头。
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(HeaderRequestID)
		if id == "" {
			id = newRequestID()
		}
		response.SetRequestID(c, id)
		c.Header(HeaderRequestID, id)
		c.Next()
	}
}

func newRequestID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "unknown"
	}
	return hex.EncodeToString(buf[:])
}
