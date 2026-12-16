package feed

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/modules/post"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func newHandlerEngine(t *testing.T, cache ReadCache, store Store, userID int64) *gin.Engine {
	t.Helper()
	handler := NewHandler(NewService(Options{
		Repo: store, Cache: cache, Page: config.FeedPageConfig{DefaultLimit: 20, MaxLimit: 50},
		ReadTimeout: 2 * time.Second, RebuildTimeout: time.Second,
	}))
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if userID != 0 {
			ctx := auth.WithIdentity(c.Request.Context(), auth.Identity{UserID: userID, JTI: "test"})
			c.Request = c.Request.WithContext(ctx)
		}
		c.Next()
	})
	engine.GET("/api/v1/feed", handler.List)
	return engine
}

type testEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func doFeedRequest(t *testing.T, engine *gin.Engine, path string) (*httptest.ResponseRecorder, testEnvelope) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	var env testEnvelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &env); err != nil {
		t.Fatalf("解析响应失败: %v, body=%s", err, recorder.Body.String())
	}
	return recorder, env
}

func TestFeedListRequiresAuth(t *testing.T) {
	cache := &stubCache{}
	store := &stubStore{}
	engine := newHandlerEngine(t, cache, store, 0)

	recorder, env := doFeedRequest(t, engine, "/api/v1/feed?limit=1")
	if recorder.Code != http.StatusUnauthorized || env.Code != 40101 {
		t.Fatalf("状态码 = %d, code = %d, want 401/40101", recorder.Code, env.Code)
	}
	if store.visibleCalls != 0 || store.fallbackCalls != 0 || len(cache.releases) != 0 {
		t.Fatal("未鉴权请求不应访问存储或缓存")
	}
}

func TestFeedListReturnsPostItemsAndCursor(t *testing.T) {
	createdAtMS := int64(1797147882000)
	cache := &stubCache{
		isReady: func(context.Context, int64) (bool, error) { return true, nil },
		scan: func(_ context.Context, _ int64, upper *Cursor, _ int) ([]Candidate, error) {
			if upper != nil {
				return nil, nil
			}
			return []Candidate{
				{PostID: 2, PublishedAtMS: createdAtMS},
				{PostID: 1, PublishedAtMS: createdAtMS - 1000},
			}, nil
		},
	}
	store := &stubStore{
		visible: func(_ context.Context, _ int64, ids []int64) ([]post.Item, error) {
			items := []post.Item{makeItem(2, createdAtMS), makeItem(1, createdAtMS-1000)}
			return items[:len(ids)], nil
		},
	}
	engine := newHandlerEngine(t, cache, store, 7)

	recorder, env := doFeedRequest(t, engine, "/api/v1/feed?limit=1")
	if recorder.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("状态码 = %d, code = %d, body=%s", recorder.Code, env.Code, recorder.Body.String())
	}
	var page struct {
		Items []struct {
			ID        string `json:"id"`
			Content   string `json:"content"`
			CreatedAt string `json:"created_at"`
			Author    struct {
				ID       string `json:"id"`
				Username string `json:"username"`
			} `json:"author"`
		} `json:"items"`
		NextCursor *string `json:"next_cursor"`
	}
	if err := json.Unmarshal(env.Data, &page); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != "2" || page.Items[0].Content != "feed test" {
		t.Fatalf("items = %+v", page.Items)
	}
	if page.Items[0].Author.ID != "100" || page.Items[0].Author.Username != "alice" {
		t.Fatalf("author = %+v", page.Items[0].Author)
	}
	if page.Items[0].CreatedAt != "2026-12-13T07:44:42Z" {
		t.Fatalf("created_at = %q", page.Items[0].CreatedAt)
	}
	if page.NextCursor == nil || *page.NextCursor != "1797147882000:2" {
		t.Fatalf("next_cursor = %v, want 1797147882000:2", page.NextCursor)
	}
}

func TestFeedListEmptyIsArrayAndNullCursor(t *testing.T) {
	cache := &stubCache{
		isReady: func(context.Context, int64) (bool, error) { return true, nil },
	}
	store := &stubStore{}
	engine := newHandlerEngine(t, cache, store, 7)

	recorder, env := doFeedRequest(t, engine, "/api/v1/feed")
	if recorder.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("状态码 = %d, code = %d", recorder.Code, env.Code)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if string(data["items"]) != "[]" {
		t.Fatalf("items = %s, want []", data["items"])
	}
	if string(data["next_cursor"]) != "null" {
		t.Fatalf("next_cursor = %s, want null", data["next_cursor"])
	}
}

func TestFeedListRejectsInvalidParams(t *testing.T) {
	cache := &stubCache{}
	store := &stubStore{}
	engine := newHandlerEngine(t, cache, store, 7)

	for _, query := range []string{"?limit=0", "?limit=51", "?cursor=abc", "?cursor=1:2:3"} {
		recorder, env := doFeedRequest(t, engine, "/api/v1/feed"+query)
		if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
			t.Fatalf("%s 状态码 = %d, code = %d, want 400/40001", query, recorder.Code, env.Code)
		}
	}
	if len(cache.releases) != 0 || store.visibleCalls != 0 || store.fallbackCalls != 0 {
		t.Fatal("非法参数不应访问存储或缓存")
	}
}

func TestFeedListMapsDependencyFailureTo503(t *testing.T) {
	cache := &stubCache{
		isReady: func(context.Context, int64) (bool, error) {
			return false, errors.New("redis down")
		},
	}
	store := &stubStore{}
	engine := newHandlerEngine(t, cache, store, 7)

	recorder, env := doFeedRequest(t, engine, "/api/v1/feed")
	if recorder.Code != http.StatusServiceUnavailable || env.Code != 50301 {
		t.Fatalf("状态码 = %d, code = %d, want 503/50301", recorder.Code, env.Code)
	}
}
