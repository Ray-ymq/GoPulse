package middleware

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"gopulse/internal/response"
)

// BodyLimit 在读取请求体前设置字节上限，并一次性有界读取到 EOF。
// 读取后的内容会写回请求体，供后续处理器复用；超过上限的请求返回 413，
// 不会继续访问 MySQL、执行 bcrypt 或创建 session。
func BodyLimit(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body == nil {
			response.Abort(c, response.ErrBadRequest)
			return
		}

		// 不依赖 Content-Length：长度未知或 chunked 传输同样受上限约束。
		limited := http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		body, err := io.ReadAll(limited)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				response.Abort(c, response.ErrTooLarge)
				return
			}
			response.Abort(c, response.ErrBadRequest.WithCause(fmt.Errorf("读取请求体: %w", err)))
			return
		}

		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		c.Next()
	}
}
