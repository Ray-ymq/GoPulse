package discover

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

func newTestEngine(store ReadStore, cache ReadCache, builder SnapshotBuilder) *gin.Engine {
	engine := gin.New()
	handler := NewHandler(testService(store, cache, builder))
	engine.GET("/api/v1/discover", handler.List)
	return engine
}

func doDiscoverRequest(t *testing.T, engine *gin.Engine, query string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/discover"+query, nil)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	return recorder
}

func TestHandlerValidationErrors(t *testing.T) {
	store := &stubStore{}
	cache := &stubReadCache{}
	engine := newTestEngine(store, cache, &stubBuilder{})
	for _, query := range []string{"?limit=0", "?limit=51", "?limit=abc", "?limit=01", "?cursor=bad", "?cursor=1:0"} {
		recorder := doDiscoverRequest(t, engine, query)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s 状态码 = %d, body=%s", query, recorder.Code, recorder.Body.String())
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

func TestHandlerSuccessAndNextCursor(t *testing.T) {
	cache := &stubReadCache{
		ready: true,
		candidates: []Candidate{
			{PostID: 2131807509009141760, Score: 123456},
			{PostID: 2131807509009141700, Score: 100},
		},
	}
	store := &stubStore{
		visible: func(_ context.Context, ids []int64) ([]post.Item, error) {
			items := make([]post.Item, 0, len(ids))
			for _, id := range ids {
				items = append(items, makeDiscoverItem(id))
			}
			return items, nil
		},
	}
	engine := newTestEngine(store, cache, &stubBuilder{})
	recorder := doDiscoverRequest(t, engine, "?limit=1")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	var body struct {
		Code int `json:"code"`
		Data struct {
			Items []struct {
				ID     string `json:"id"`
				Images []any  `json:"images"`
			} `json:"items"`
			NextCursor *string `json:"next_cursor"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if body.Code != 0 || len(body.Data.Items) != 1 || body.Data.Items[0].ID != "2131807509009141760" {
		t.Fatalf("响应异常: %s", recorder.Body.String())
	}
	if body.Data.Items[0].Images == nil {
		t.Fatal("images 应为 []")
	}
	if body.Data.NextCursor == nil || *body.Data.NextCursor != "123456:2131807509009141760" {
		t.Fatalf("next_cursor = %v", body.Data.NextCursor)
	}
}

func TestHandlerEmptyResult(t *testing.T) {
	engine := newTestEngine(&stubStore{}, &stubReadCache{ready: true}, &stubBuilder{})
	recorder := doDiscoverRequest(t, engine, "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d", recorder.Code)
	}
	var raw map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &raw); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	data := raw["data"].(map[string]any)
	if items, ok := data["items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("空结果 items 应为 []: %s", recorder.Body.String())
	}
	if v, ok := data["next_cursor"]; !ok || v != nil {
		t.Fatalf("空结果 next_cursor 应为 null: %s", recorder.Body.String())
	}
}

func TestHandlerDependencyUnavailable(t *testing.T) {
	engine := newTestEngine(&stubStore{}, &stubReadCache{readErr: errors.New("redis down")}, &stubBuilder{})
	recorder := doDiscoverRequest(t, engine, "")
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
