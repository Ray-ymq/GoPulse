package hot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"gopulse/internal/modules/post"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func newTestEngine(cache ReadCache, store ReadStore, builder SnapshotBuilder) *gin.Engine {
	engine := gin.New()
	svc := testHotService(cache, store, builder)
	handler := NewHandler(svc)
	engine.GET("/api/v1/hot", handler.List)
	return engine
}

func doHotRequest(t *testing.T, engine *gin.Engine, query string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/hot"+query, nil)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	return recorder
}

func TestHandlerSuccessAndEmptyArray(t *testing.T) {
	cache := &stubReadCache{ready: true, snapshot: []Candidate{{PostID: 1, Score: 1}}}
	store := &stubReadStore{
		visible: func(context.Context, []int64) ([]post.Item, error) {
			return []post.Item{makeHotItem(1)}, nil
		},
	}
	engine := newTestEngine(cache, store, &stubBuilder{})
	recorder := doHotRequest(t, engine, "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	var body struct {
		Code int `json:"code"`
		Data struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if body.Code != 0 || len(body.Data.Items) != 1 || body.Data.Items[0].ID != "1" {
		t.Fatalf("响应异常: %s", recorder.Body.String())
	}

	// 空榜单返回 [] 而不是 null。
	cache2 := &stubReadCache{ready: true}
	engine2 := newTestEngine(cache2, &stubReadStore{}, &stubBuilder{})
	recorder = doHotRequest(t, engine2, "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("空榜单状态码 = %d", recorder.Code)
	}
	var raw map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &raw); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	data, _ := raw["data"].(map[string]any)
	items, ok := data["items"].([]any)
	if !ok || len(items) != 0 {
		t.Fatalf("空榜单 items 应为 []: %s", recorder.Body.String())
	}
}

func TestHandlerInvalidLimit(t *testing.T) {
	cache := &stubReadCache{}
	store := &stubReadStore{}
	engine := newTestEngine(cache, store, &stubBuilder{})
	for _, query := range []string{"?limit=0", "?limit=51", "?limit=abc", "?limit=01"} {
		recorder := doHotRequest(t, engine, query)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s 状态码 = %d, want 400", query, recorder.Code)
		}
		var body struct {
			Code int `json:"code"`
		}
		_ = json.Unmarshal(recorder.Body.Bytes(), &body)
		if body.Code != 40001 {
			t.Fatalf("%s code = %d, want 40001", query, body.Code)
		}
	}
	if cache.reads != 0 || store.visibleCalls != 0 {
		t.Fatal("非法参数不应访问依赖")
	}
}

func TestHandlerDependencyUnavailable(t *testing.T) {
	cache := &stubReadCache{readErr: errors.New("redis down")}
	engine := newTestEngine(cache, &stubReadStore{}, &stubBuilder{})
	recorder := doHotRequest(t, engine, "")
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d, want 503", recorder.Code)
	}
	var body struct {
		Code int `json:"code"`
	}
	_ = json.Unmarshal(recorder.Body.Bytes(), &body)
	if body.Code != 50301 {
		t.Fatalf("code = %d, want 50301", body.Code)
	}
}
