package search

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/modules/post"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func newTestEngine(store ReadStore, deduper TermDeduper, cache HotReadCache, builder SnapshotBuilder) *gin.Engine {
	engine := gin.New()
	svc := NewService(Options{
		Repo: store, Cache: deduper, HotCache: cache, Builder: builder,
		Page:    config.SearchPageConfig{DefaultLimit: 20, MaxLimit: 50},
		HotPage: config.SearchHotPageConfig{DefaultLimit: 10, MaxLimit: 20},
	})
	handler := NewHandler(svc)
	engine.GET("/api/v1/search/posts", handler.SearchPosts)
	engine.GET("/api/v1/search/users", handler.SearchUsers)
	engine.GET("/api/v1/search/hot", handler.HotTerms)
	return engine
}

func doSearchRequest(t *testing.T, engine *gin.Engine, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	return recorder
}

func TestHandlerValidationErrors(t *testing.T) {
	store := &stubStore{}
	deduper := &stubDeduper{}
	cache := &stubHotCache{}
	engine := newTestEngine(store, deduper, cache, &stubHotBuilder{})
	for _, path := range []string{
		"/api/v1/search/posts",
		"/api/v1/search/posts?q=%20%20",
		"/api/v1/search/posts?q=go&limit=0",
		"/api/v1/search/posts?q=go&limit=51",
		"/api/v1/search/posts?q=go&cursor=01",
		"/api/v1/search/users?q=go&limit=abc",
		"/api/v1/search/hot?limit=0",
		"/api/v1/search/hot?limit=21",
	} {
		recorder := doSearchRequest(t, engine, path)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s 状态码 = %d, body=%s", path, recorder.Code, recorder.Body.String())
		}
		var body struct {
			Code int `json:"code"`
		}
		_ = json.Unmarshal(recorder.Body.Bytes(), &body)
		if body.Code != 40001 {
			t.Fatalf("%s code = %d, want 40001", path, body.Code)
		}
	}
	if store.postCalls != 0 || store.userCalls != 0 || cache.reads != 0 {
		t.Fatal("非法参数不应访问依赖")
	}
}

func TestHandlerSearchPostsResponse(t *testing.T) {
	store := &stubStore{
		searchPosts: func(context.Context, string, int64, int) ([]post.Item, error) {
			return []post.Item{makeSearchItem(2131807509009141760), makeSearchItem(2131807509009141700)}, nil
		},
	}
	engine := newTestEngine(store, &stubDeduper{acquired: true}, &stubHotCache{}, &stubHotBuilder{})
	recorder := doSearchRequest(t, engine, "/api/v1/search/posts?q=go&limit=1")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	var body struct {
		Code int `json:"code"`
		Data struct {
			Items []struct {
				ID      string `json:"id"`
				Content string `json:"content"`
				Author  struct {
					ID       string `json:"id"`
					Username string `json:"username"`
				} `json:"author"`
				Images []any `json:"images"`
			} `json:"items"`
			NextCursor *string `json:"next_cursor"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if body.Code != 0 || len(body.Data.Items) != 1 {
		t.Fatalf("响应异常: %s", recorder.Body.String())
	}
	if body.Data.Items[0].ID != "2131807509009141760" || body.Data.Items[0].Images == nil {
		t.Fatalf("帖子字段异常: %+v", body.Data.Items[0])
	}
	if body.Data.NextCursor == nil || *body.Data.NextCursor != "2131807509009141760" {
		t.Fatalf("next_cursor = %v", body.Data.NextCursor)
	}
}

func TestHandlerSearchUsersResponse(t *testing.T) {
	store := &stubStore{
		searchUsers: func(context.Context, string, int64, int) ([]UserItem, error) {
			return []UserItem{{ID: 7, Username: "alice_01", Nickname: "Alice", Bio: "hello"}}, nil
		},
	}
	engine := newTestEngine(store, &stubDeduper{}, &stubHotCache{}, &stubHotBuilder{})
	recorder := doSearchRequest(t, engine, "/api/v1/search/users?q=alice")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &raw); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	data := raw["data"].(map[string]any)
	items := data["items"].([]any)
	item := items[0].(map[string]any)
	if item["id"] != "7" || item["username"] != "alice_01" || item["bio"] != "hello" {
		t.Fatalf("用户字段异常: %v", item)
	}
	if v, ok := data["next_cursor"]; !ok || v != nil {
		t.Fatalf("next_cursor 应为 null: %v", data)
	}
}

func TestHandlerHotTermsResponseAndEmptyArray(t *testing.T) {
	cache := &stubHotCache{
		ready: true,
		terms: []HotTerm{{Keyword: "golang", SearchCount: 42}},
	}
	engine := newTestEngine(&stubStore{}, &stubDeduper{}, cache, &stubHotBuilder{})
	recorder := doSearchRequest(t, engine, "/api/v1/search/hot")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d", recorder.Code)
	}
	var body struct {
		Data struct {
			Items []struct {
				Keyword     string `json:"keyword"`
				SearchCount int64  `json:"search_count"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if len(body.Data.Items) != 1 || body.Data.Items[0].Keyword != "golang" ||
		body.Data.Items[0].SearchCount != 42 {
		t.Fatalf("热搜词响应异常: %s", recorder.Body.String())
	}

	empty := newTestEngine(&stubStore{}, &stubDeduper{}, &stubHotCache{ready: true}, &stubHotBuilder{})
	recorder = doSearchRequest(t, empty, "/api/v1/search/hot")
	var raw map[string]any
	_ = json.Unmarshal(recorder.Body.Bytes(), &raw)
	data := raw["data"].(map[string]any)
	if items, ok := data["items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("空热搜词 items 应为 []: %s", recorder.Body.String())
	}
}

func TestHandlerUnavailableAndSubjectFromIdentity(t *testing.T) {
	store := &stubStore{
		searchPosts: func(context.Context, string, int64, int) ([]post.Item, error) {
			return nil, errors.New("mysql down")
		},
	}
	deduper := &stubDeduper{acquired: true}
	engine := newTestEngine(store, deduper, &stubHotCache{}, &stubHotBuilder{})
	recorder := doSearchRequest(t, engine, "/api/v1/search/posts?q=go")
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d, want 503", recorder.Code)
	}
	if code := decodeCodeForTest(t, recorder); code != 50301 {
		t.Fatalf("code = %d, want 50301", code)
	}

	// 携带鉴权身份时按用户去重；未携带时按来源 IP。
	store.searchPosts = func(context.Context, string, int64, int) ([]post.Item, error) {
		return []post.Item{}, nil
	}
	engine2 := gin.New()
	handler := NewHandler(NewService(Options{
		Repo: store, Cache: deduper, HotCache: &stubHotCache{}, Builder: &stubHotBuilder{},
		Page: config.SearchPageConfig{DefaultLimit: 20, MaxLimit: 50},
	}))
	engine2.GET("/api/v1/search/posts", func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithIdentity(c.Request.Context(), auth.Identity{UserID: 88}))
		c.Next()
	}, handler.SearchPosts)
	recorder = doSearchRequest(t, engine2, "/api/v1/search/posts?q=go")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d", recorder.Code)
	}
	if deduper.lastScope != "user:88" {
		t.Fatalf("去重 scope = %q, want user:88", deduper.lastScope)
	}
}

func decodeCodeForTest(t *testing.T, recorder *httptest.ResponseRecorder) int {
	t.Helper()
	var body struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	return body.Code
}
