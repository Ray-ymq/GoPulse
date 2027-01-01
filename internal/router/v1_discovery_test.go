package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/health"
	"gopulse/internal/modules/discover"
	"gopulse/internal/modules/search"
)

// newDiscoveryEngine 组装只依赖 miniredis 的路由引擎；不注入 DB，用于验证中间件顺序与公开读取。
func newDiscoveryEngine(t *testing.T, readyHot, readyDiscover bool) (*ginEngineWrapper, *redis.Client) {
	t.Helper()
	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	server := miniredis.RunT(t)
	if readyHot {
		if err := server.Set(search.ReadyKey(), "1"); err != nil {
			t.Fatalf("写入热搜词就绪标记失败: %v", err)
		}
	}
	if readyDiscover {
		if err := server.Set(discover.ReadyKey(), "1"); err != nil {
			t.Fatalf("写入推荐就绪标记失败: %v", err)
		}
	}
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	engine, err := New(Deps{
		Config:   cfg,
		Logger:   zap.NewNop(),
		Health:   health.NewChecker(time.Second),
		Redis:    client,
		Signer:   auth.NewSigner(cfg.Auth),
		Sessions: auth.NewSessionStore(client),
	})
	if err != nil {
		t.Fatalf("创建引擎失败: %v", err)
	}
	return &ginEngineWrapper{engine: engine, server: server}, client
}

func TestDiscoveryRoutesPublicAndEmptySnapshots(t *testing.T) {
	w, _ := newDiscoveryEngine(t, true, true)
	for _, tc := range []struct {
		path string
		key  string
	}{
		{"/api/v1/search/hot", "items"},
		{"/api/v1/discover", "items"},
	} {
		recorder := doBody(w.engine, http.MethodGet, tc.path, "")
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s 状态码 = %d, body=%s", tc.path, recorder.Code, recorder.Body.String())
		}
		var body struct {
			Code int            `json:"code"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Fatalf("解析 %s 响应失败: %v", tc.path, err)
		}
		items, ok := body.Data[tc.key].([]any)
		if body.Code != 0 || !ok || len(items) != 0 {
			t.Fatalf("%s 空快照响应异常: %s", tc.path, recorder.Body.String())
		}
	}
}

func TestSearchRoutesRateLimitBeforeValidationAndAuth(t *testing.T) {
	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	cfg.Search.RateLimit.IPLimit = 2
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	engine, err := New(Deps{
		Config:   cfg,
		Logger:   zap.NewNop(),
		Health:   health.NewChecker(time.Second),
		Redis:    client,
		Signer:   auth.NewSigner(cfg.Auth),
		Sessions: auth.NewSessionStore(client),
	})
	if err != nil {
		t.Fatalf("创建引擎失败: %v", err)
	}
	// 前两次请求参数非法也计数，返回 400。
	for i := 0; i < 2; i++ {
		recorder := doBody(engine, http.MethodGet, "/api/v1/search/posts", "")
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("第 %d 次状态码 = %d, want 400", i+1, recorder.Code)
		}
	}
	// 第三次超限，返回 429 与 Retry-After，且在鉴权/参数校验之前。
	recorder := doBody(engine, http.MethodGet, "/api/v1/search/users?q=go", "")
	if recorder.Code != http.StatusTooManyRequests {
		t.Fatalf("超限状态码 = %d, want 429, body=%s", recorder.Code, recorder.Body.String())
	}
	if code := decodeCode(t, recorder); code != 42901 {
		t.Fatalf("超限 code = %d, want 42901", code)
	}
	if recorder.Header().Get("Retry-After") == "" {
		t.Fatal("429 响应应带 Retry-After")
	}
}

func TestSearchRateLimitRedisUnavailable(t *testing.T) {
	w, _ := newDiscoveryEngine(t, true, true)
	w.server.Close()
	for _, path := range []string{"/api/v1/search/posts?q=go", "/api/v1/search/users?q=go"} {
		recorder := doBody(w.engine, http.MethodGet, path, "")
		if recorder.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s Redis 不可用时状态码 = %d, want 503", path, recorder.Code)
		}
		if code := decodeCode(t, recorder); code != 50301 {
			t.Fatalf("%s code = %d, want 50301", path, code)
		}
	}
}

func TestSearchInvalidParamsAfterRateLimit(t *testing.T) {
	w, _ := newDiscoveryEngine(t, true, true)
	for _, path := range []string{
		"/api/v1/search/posts?q=",
		"/api/v1/search/posts?q=" + strings.Repeat("a", 51),
		"/api/v1/search/users?q=go&cursor=01",
		"/api/v1/search/users?q=go&limit=51",
		"/api/v1/discover?limit=0",
		"/api/v1/discover?cursor=1:0",
		"/api/v1/search/hot?limit=21",
	} {
		recorder := doBody(w.engine, http.MethodGet, path, "")
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s 状态码 = %d, want 400", path, recorder.Code)
		}
	}
}

func TestDiscoveryInvalidTokenTreatedAsAnonymous(t *testing.T) {
	w, _ := newDiscoveryEngine(t, true, true)
	for _, path := range []string{"/api/v1/search/hot", "/api/v1/discover"} {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
		if err != nil {
			t.Fatalf("构造请求失败: %v", err)
		}
		req.Header.Set("Authorization", "Bearer invalid-token")
		recorder := httptest.NewRecorder()
		w.engine.ServeHTTP(recorder, req)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s 携带无效 Token 应静默匿名并返回 200，实际 %d: %s",
				path, recorder.Code, recorder.Body.String())
		}
	}
}
