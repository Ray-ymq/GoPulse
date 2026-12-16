package router

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"gopulse/internal/config"
	"gopulse/internal/health"
	"gopulse/internal/modules/hot"
)

func newHotEngine(t *testing.T, ready bool) *ginEngineWrapper {
	t.Helper()
	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	server := miniredis.RunT(t)
	if ready {
		if err := server.Set(hot.ReadyKey(), "1"); err != nil {
			t.Fatalf("写入热榜就绪标记失败: %v", err)
		}
	}
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	engine, err := New(Deps{
		Config: cfg,
		Logger: zap.NewNop(),
		Health: health.NewChecker(time.Second),
		Redis:  client,
	})
	if err != nil {
		t.Fatalf("创建引擎失败: %v", err)
	}
	return &ginEngineWrapper{engine: engine, server: server}
}

type ginEngineWrapper struct {
	engine http.Handler
	server *miniredis.Miniredis
}

func TestHotPublicEmptySnapshot(t *testing.T) {
	w := newHotEngine(t, true)
	recorder := doBody(w.engine, http.MethodGet, "/api/v1/hot", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("公开热榜状态码 = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	var body struct {
		Code int `json:"code"`
		Data struct {
			Items []any `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if body.Code != 0 || body.Data.Items == nil || len(body.Data.Items) != 0 {
		t.Fatalf("空热榜响应异常: %s", recorder.Body.String())
	}
}

func TestHotRejectsInvalidLimitBeforeDeps(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"})
	for _, query := range []string{"?limit=0", "?limit=51", "?limit=abc", "?limit=01"} {
		recorder := doBody(engine, http.MethodGet, "/api/v1/hot"+query, "")
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s 状态码 = %d, want 400", query, recorder.Code)
		}
		if code := decodeCode(t, recorder); code != 40001 {
			t.Fatalf("%s code = %d, want 40001", query, code)
		}
	}
}

func TestHotRedisUnavailable(t *testing.T) {
	w := newHotEngine(t, false)
	w.server.Close()
	recorder := doBody(w.engine, http.MethodGet, "/api/v1/hot", "")
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("Redis 不可用时状态码 = %d, want 503", recorder.Code)
	}
	if code := decodeCode(t, recorder); code != 50301 {
		t.Fatalf("code = %d, want 50301", code)
	}
}
