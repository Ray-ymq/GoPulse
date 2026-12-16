package response

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func newContext() (*gin.Context, *httptest.ResponseRecorder) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/test", nil)
	return c, recorder
}

func decode(t *testing.T, recorder *httptest.ResponseRecorder) Envelope {
	t.Helper()
	var envelope Envelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("解析响应失败: %v, body=%s", err, recorder.Body.String())
	}
	return envelope
}

func TestOK(t *testing.T) {
	c, recorder := newContext()
	SetRequestID(c, "req-1")

	OK(c, map[string]string{"status": "ok"})

	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", recorder.Code)
	}
	envelope := decode(t, recorder)
	if envelope.Code != CodeOK || envelope.Message != "ok" {
		t.Errorf("响应 = %+v", envelope)
	}
	if envelope.RequestID != "req-1" {
		t.Errorf("request_id = %q", envelope.RequestID)
	}
	if envelope.Data == nil {
		t.Error("data 不应为空")
	}
}

func TestFailBusinessError(t *testing.T) {
	c, recorder := newContext()

	Fail(c, ErrBadRequest)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("状态码 = %d, want 400", recorder.Code)
	}
	if envelope := decode(t, recorder); envelope.Code != CodeBadRequest {
		t.Errorf("业务码 = %d, want %d", envelope.Code, CodeBadRequest)
	}
}

func TestFailUnknownErrorBecomesInternal(t *testing.T) {
	c, recorder := newContext()

	Fail(c, errors.New("db exploded"))

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d, want 500", recorder.Code)
	}
	envelope := decode(t, recorder)
	if envelope.Code != CodeInternal {
		t.Errorf("业务码 = %d, want %d", envelope.Code, CodeInternal)
	}
	if envelope.Message != ErrInternal.Message {
		t.Errorf("不应把内部错误细节暴露给客户端，实际 message=%q", envelope.Message)
	}
}

func TestWithDataDoesNotMutateOriginal(t *testing.T) {
	c, recorder := newContext()

	Fail(c, ErrUnavailable.WithData(map[string]string{"mysql": "fail"}))

	if ErrUnavailable.Data != nil {
		t.Error("WithData 不应修改共享错误实例")
	}
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d, want 503", recorder.Code)
	}
	if envelope := decode(t, recorder); envelope.Data == nil {
		t.Error("data 应携带探测结果")
	}
}

func TestWithMessageDoesNotMutateOriginal(t *testing.T) {
	c, recorder := newContext()

	Fail(c, ErrConflict.WithMessage("用户名已存在"))

	if ErrConflict.Message == "用户名已存在" {
		t.Error("WithMessage 不应修改共享错误实例")
	}
	if recorder.Code != http.StatusConflict {
		t.Fatalf("状态码 = %d, want 409", recorder.Code)
	}
	envelope := decode(t, recorder)
	if envelope.Code != CodeConflict {
		t.Errorf("业务码 = %d, want %d", envelope.Code, CodeConflict)
	}
	if envelope.Message != "用户名已存在" {
		t.Errorf("message = %q, want 用户名已存在", envelope.Message)
	}
}

func TestRetryAfterRoundsUp(t *testing.T) {
	c, _ := newContext()

	SetRetryAfter(c, 1500*time.Millisecond)

	if got := c.Writer.Header().Get(HeaderRetryAfter); got != "2" {
		t.Errorf("Retry-After = %q, want 2", got)
	}

	c, _ = newContext()
	SetRetryAfter(c, 100*time.Millisecond)
	if got := c.Writer.Header().Get(HeaderRetryAfter); got != "1" {
		t.Errorf("不足 1 秒时 Retry-After = %q, want 1", got)
	}
}
