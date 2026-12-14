package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"gopulse/internal/config"
	"gopulse/internal/health"
	"gopulse/internal/middleware"
)

type fakeProber struct {
	name string
	err  error
}

func (f fakeProber) Name() string                  { return f.name }
func (f fakeProber) Probe(_ context.Context) error { return f.err }

func init() {
	gin.SetMode(gin.TestMode)
}

func newEngine(probers ...health.Prober) *gin.Engine {
	cfg := &config.Config{
		App: config.AppConfig{Env: config.EnvTest, Port: 8080},
		// 与默认配置一致，供发帖请求体上限与分页参数使用。
		Post: config.PostConfig{
			MaxBodyBytes: 32768,
			Page:         config.PostPageConfig{DefaultLimit: 20, MaxLimit: 50},
		},
		Interaction: config.InteractionConfig{
			MaxBodyBytes: 16384,
			Page:         config.InteractionPageConfig{DefaultLimit: 20, MaxLimit: 50},
		},
		Notification: config.NotificationConfig{
			Page: config.NotificationPageConfig{DefaultLimit: 20, MaxLimit: 50},
		},
		Hot: config.HotConfig{
			Page: config.HotPageConfig{DefaultLimit: 20, MaxLimit: 50},
			Read: config.HotReadConfig{Timeout: 10 * time.Second},
			Materialize: config.HotMaterializeConfig{
				Interval: 5 * time.Minute,
				Timeout:  5 * time.Second,
				LockTTL:  10 * time.Second,
			},
			RankTTL: 30 * time.Minute,
			Score: config.HotScoreConfig{
				LikeWeight: 1, CommentWeight: 3, CollectWeight: 2,
				SmoothingHours: 2, Exponent: 1.2,
			},
		},
		Feed: config.FeedConfig{
			Page: config.FeedPageConfig{DefaultLimit: 20, MaxLimit: 50},
			Read: config.FeedReadConfig{Timeout: 10 * time.Second},
			Rebuild: config.FeedRebuildConfig{
				LockTTL: 10 * time.Second,
				Timeout: 5 * time.Second,
			},
		},
	}
	engine, err := New(Deps{
		Config: cfg,
		Logger: zap.NewNop(),
		Health: health.NewChecker(time.Second, probers...),
	})
	if err != nil {
		panic(err)
	}
	return engine
}

func doRequest(t *testing.T, engine *gin.Engine, path string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	engine.ServeHTTP(recorder, req)

	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v, body=%s", err, recorder.Body.String())
	}
	return recorder, body
}

func TestHealthz(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"})

	recorder, body := doRequest(t, engine, "/healthz")

	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", recorder.Code)
	}
	if body["code"] != float64(0) {
		t.Errorf("code = %v, want 0", body["code"])
	}
	if recorder.Header().Get(middleware.HeaderRequestID) == "" {
		t.Error("响应缺少 X-Request-ID")
	}
}

func TestReadyzOK(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"}, fakeProber{name: "redis"})

	recorder, body := doRequest(t, engine, "/readyz")

	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", recorder.Code)
	}
	data, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("data 类型异常: %T", body["data"])
	}
	if data["status"] != string(health.StatusOK) {
		t.Errorf("data.status = %v, want ok", data["status"])
	}
}

func TestReadyzDependencyFailure(t *testing.T) {
	engine := newEngine(
		fakeProber{name: "mysql"},
		fakeProber{name: "redis", err: errors.New("connection refused")},
	)

	recorder, body := doRequest(t, engine, "/readyz")

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d, want 503", recorder.Code)
	}
	if body["code"] != float64(50301) {
		t.Errorf("code = %v, want 50301", body["code"])
	}
	data, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("data 类型异常: %T", body["data"])
	}
	checks := data["checks"].(map[string]any)
	redisCheck := checks["redis"].(map[string]any)
	if redisCheck["status"] != string(health.StatusFail) {
		t.Errorf("redis 状态 = %v, want fail", redisCheck["status"])
	}
}

func TestRequestIDPassthrough(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"})

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set(middleware.HeaderRequestID, "upstream-id")
	engine.ServeHTTP(recorder, req)

	if got := recorder.Header().Get(middleware.HeaderRequestID); got != "upstream-id" {
		t.Errorf("X-Request-ID = %q, want upstream-id", got)
	}
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if body["request_id"] != "upstream-id" {
		t.Errorf("request_id = %v, want upstream-id", body["request_id"])
	}
}

func TestNotFoundEnvelope(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"})

	recorder, body := doRequest(t, engine, "/api/v1/unknown")

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("状态码 = %d, want 404", recorder.Code)
	}
	if body["code"] != float64(40401) {
		t.Errorf("code = %v, want 40401", body["code"])
	}
}

func TestMethodNotAllowedEnvelope(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"})

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/healthz", nil)
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("状态码 = %d, want 405", recorder.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if body["code"] != float64(40501) {
		t.Errorf("code = %v, want 40501", body["code"])
	}
}
