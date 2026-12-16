package middleware

import (
	"net/http"
	"runtime/debug"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"gopulse/internal/response"
)

// Recovery 捕获 panic，记录堆栈并返回统一错误响应。
func Recovery(log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			// net/http 约定该值用于中断处理，不应被当作异常吞掉。
			if rec == http.ErrAbortHandler {
				panic(rec)
			}
			log.Error("panic 已恢复",
				zap.Any("panic", rec),
				zap.String("request_id", response.RequestID(c)),
				zap.String("method", c.Request.Method),
				zap.String("path", c.Request.URL.Path),
				zap.ByteString("stack", debug.Stack()),
			)
			response.Abort(c, response.ErrInternal)
		}()

		c.Next()
	}
}
