package router

import (
	"github.com/gin-gonic/gin"

	"gopulse/internal/health"
	"gopulse/internal/response"
)

// liveness 是存活检查，只要进程能处理请求就返回成功。
func liveness(c *gin.Context) {
	response.OK(c, gin.H{"status": string(health.StatusOK), "service": "gopulse"})
}

// readiness 是依赖检查，任一依赖不可用即返回 503。
func readiness(checker *health.Checker) gin.HandlerFunc {
	return func(c *gin.Context) {
		report := checker.Check(c.Request.Context())
		if report.Status != health.StatusOK {
			response.Fail(c, response.ErrUnavailable.WithData(report))
			return
		}
		response.OK(c, report)
	}
}
