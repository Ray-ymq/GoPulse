package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestUploadTimeoutAppliesContextDeadlineBeforeHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	var (
		gotDeadline bool
		ctxErr      error
		elapsed     time.Duration
	)
	engine.POST("/images", UploadTimeout(40*time.Millisecond), func(c *gin.Context) {
		_, gotDeadline = c.Request.Context().Deadline()
		start := time.Now()
		<-c.Request.Context().Done()
		elapsed = time.Since(start)
		ctxErr = c.Request.Context().Err()
		c.Status(http.StatusServiceUnavailable)
	})
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/images", nil)
	engine.ServeHTTP(recorder, req)
	if !gotDeadline {
		t.Fatal("处理器上下文应带有上传截止时间")
	}
	if ctxErr != context.DeadlineExceeded {
		t.Fatalf("上下文到期错误 = %v，期望 DeadlineExceeded", ctxErr)
	}
	if elapsed > time.Second {
		t.Fatalf("上传上下文超时耗时 %s，过长", elapsed)
	}
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d, want 503", recorder.Code)
	}
}

func TestUploadTimeoutKeepsEarlierUpstreamDeadline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	var remaining time.Duration
	engine.POST("/images", UploadTimeout(time.Second), func(c *gin.Context) {
		deadline, ok := c.Request.Context().Deadline()
		if !ok {
			t.Fatal("上下文缺少截止时间")
		}
		remaining = time.Until(deadline)
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/images", nil)
	upstreamCtx, cancel := context.WithTimeout(req.Context(), 20*time.Millisecond)
	defer cancel()
	req = req.WithContext(upstreamCtx)
	engine.ServeHTTP(httptest.NewRecorder(), req)
	if remaining <= 0 || remaining > 500*time.Millisecond {
		t.Fatalf("应保留上游更早的截止时间，剩余 = %s", remaining)
	}
}
