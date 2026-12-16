package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// bodyEcho 记录处理器是否执行以及收到的请求体。
type bodyEcho struct {
	called bool
	body   string
}

func bodyLimitEngine(maxBytes int64) (*gin.Engine, *bodyEcho) {
	echo := &bodyEcho{}
	engine := gin.New()
	engine.POST("/echo", BodyLimit(maxBytes), func(c *gin.Context) {
		echo.called = true
		body, _ := io.ReadAll(c.Request.Body)
		echo.body = string(body)
		c.Status(http.StatusOK)
	})
	return engine, echo
}

func TestBodyLimitAcceptsExactLimit(t *testing.T) {
	payload := `{"username":"alice"}`
	engine, echo := bodyLimitEngine(int64(len(payload)))

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/echo", strings.NewReader(payload))
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200，body=%s", recorder.Code, recorder.Body.String())
	}
	if !echo.called {
		t.Fatal("恰好达到上限的请求应继续处理")
	}
	if echo.body != payload {
		t.Errorf("处理器读到的请求体 = %q, want %q", echo.body, payload)
	}
}

func TestBodyLimitRejectsOverLimit(t *testing.T) {
	payload := `{"username":"alice"}`
	engine, echo := bodyLimitEngine(int64(len(payload) - 1))

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/echo", strings.NewReader(payload))
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("状态码 = %d, want 413", recorder.Code)
	}
	if echo.called {
		t.Fatal("超限请求不应进入处理器")
	}
	if !strings.Contains(recorder.Body.String(), `"code":41301`) {
		t.Errorf("响应体缺少 41301: %s", recorder.Body.String())
	}
}

func TestBodyLimitRejectsOverLimitTrailingContent(t *testing.T) {
	// 合法 JSON 后附超限空白：解码器提前读出一个 JSON 值也不能接受。
	payload := `{"username":"alice"}` + strings.Repeat(" ", 64)
	engine, echo := bodyLimitEngine(int64(len(`{"username":"alice"}`)))

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/echo", strings.NewReader(payload))
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("状态码 = %d, want 413", recorder.Code)
	}
	if echo.called {
		t.Fatal("超限请求不应进入处理器")
	}
}

func TestBodyLimitAppliesToChunkedBody(t *testing.T) {
	payload := strings.Repeat("a", 128)
	engine, echo := bodyLimitEngine(32)

	recorder := httptest.NewRecorder()
	// io.MultiReader 不是 httptest 已知的长度类型，ContentLength 为 -1。
	req := httptest.NewRequest(http.MethodPost, "/echo", io.MultiReader(strings.NewReader(payload)))
	req.ContentLength = -1
	req.TransferEncoding = []string{"chunked"}
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("状态码 = %d, want 413", recorder.Code)
	}
	if echo.called {
		t.Fatal("超限请求不应进入处理器")
	}
}

func TestBodyLimitAllowsChunkedBodyWithinLimit(t *testing.T) {
	payload := `{"a":1}`
	engine, echo := bodyLimitEngine(int64(len(payload)))

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/echo", io.MultiReader(strings.NewReader(payload)))
	req.ContentLength = -1
	req.TransferEncoding = []string{"chunked"}
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", recorder.Code)
	}
	if echo.body != payload {
		t.Errorf("处理器读到的请求体 = %q, want %q", echo.body, payload)
	}
}
