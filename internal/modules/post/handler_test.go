package post

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bwmarrin/snowflake"
	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/middleware"
)

// testBodyLimit 是处理器测试使用的发帖请求体上限，便于精确构造边界请求。
const testBodyLimit = 1000

func init() {
	gin.SetMode(gin.TestMode)
}

// newHandlerEngine 组装与生产路由一致的测试引擎。
// actorID 为 0 时不注入身份，用于验证未登录请求。
func newHandlerEngine(t *testing.T, store Store, actorID int64, bodyLimit int64) *gin.Engine {
	t.Helper()

	node, err := snowflake.NewNode(1)
	if err != nil {
		t.Fatalf("创建雪花节点失败: %v", err)
	}
	handler := NewHandler(NewService(Options{
		Repo: store,
		IDs:  node,
		Page: config.PostPageConfig{DefaultLimit: 20, MaxLimit: 50},
	}))

	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if actorID != 0 {
			ctx := auth.WithIdentity(c.Request.Context(), auth.Identity{UserID: actorID, JTI: "test"})
			c.Request = c.Request.WithContext(ctx)
		}
		c.Next()
	})

	v1 := engine.Group("/api/v1")
	// 与 router/v1.go 保持同一中间件顺序：请求体上限在鉴权之前。
	v1.POST("/posts", middleware.BodyLimit(bodyLimit), handler.Create)
	v1.PATCH("/posts/:postId", middleware.BodyLimit(bodyLimit), handler.Update)
	v1.DELETE("/posts/:postId", handler.Delete)
	v1.GET("/posts", handler.List)
	v1.GET("/posts/:postId", handler.Get)
	v1.GET("/users/:userId/posts", handler.ListByAuthor)
	return engine
}

type envelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func doJSON(t *testing.T, engine *gin.Engine, method, path, body string) (*httptest.ResponseRecorder, envelope) {
	t.Helper()

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)

	var env envelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &env); err != nil {
		t.Fatalf("解析响应失败: %v, body=%s", err, recorder.Body.String())
	}
	return recorder, env
}

func TestCreatePostRequiresIdentity(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodPost, "/api/v1/posts", `{"content":"hi"}`)

	if recorder.Code != http.StatusUnauthorized || env.Code != 40101 {
		t.Fatalf("状态码 = %d, code = %d, want 401/40101", recorder.Code, env.Code)
	}
	if store.createCalls != 0 {
		t.Error("未登录请求不应写入帖子")
	}
}

func TestCreatePostRejectsOversizedBodyBeforeAuth(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	// 未携带身份且请求体超限：应先返回 413，不进入鉴权与业务处理。
	body := `{"content":"` + strings.Repeat("a", testBodyLimit) + `"}`
	recorder, env := doJSON(t, engine, http.MethodPost, "/api/v1/posts", body)

	if recorder.Code != http.StatusRequestEntityTooLarge || env.Code != 41301 {
		t.Fatalf("状态码 = %d, code = %d, want 413/41301", recorder.Code, env.Code)
	}
	if store.createCalls != 0 {
		t.Error("超限请求不应访问存储")
	}
}

func TestCreatePostAcceptsBodyExactlyAtLimit(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = Author{ID: 7, Username: "alice"}
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	// `{"content":"` 占 12 字节，结尾 `"}` 占 2 字节。
	content := strings.Repeat("a", testBodyLimit-14)
	body := `{"content":"` + content + `"}`
	if len(body) != testBodyLimit {
		t.Fatalf("请求体长度 = %d, want %d", len(body), testBodyLimit)
	}

	recorder, env := doJSON(t, engine, http.MethodPost, "/api/v1/posts", body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("恰好达到上限的请求应可处理: 状态码 = %d, body=%s", recorder.Code, recorder.Body.String())
	}

	// 再多一个字节即超限。
	recorder, env = doJSON(t, engine, http.MethodPost, "/api/v1/posts", body[:len(body)-2]+`a"}`)
	if recorder.Code != http.StatusRequestEntityTooLarge || env.Code != 41301 {
		t.Fatalf("超过上限应返回 413: 状态码 = %d, code = %d", recorder.Code, env.Code)
	}
}

func TestCreatePostAcceptsEscapedEmojiAtDefaultLimit(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = Author{ID: 7, Username: "alice"}
	engine := newHandlerEngine(t, store, 7, 32768)

	// 2000 个非 BMP 字符全部使用 JSON Unicode 转义：每个码点 12 字节，共 24014 字节。
	body := `{"content":"` + strings.Repeat(`\ud83d\ude00`, 2000) + `"}`
	if len(body) != 24014 {
		t.Fatalf("请求体长度 = %d, want 24014", len(body))
	}

	recorder, _ := doJSON(t, engine, http.MethodPost, "/api/v1/posts", body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200, body=%s", recorder.Code, recorder.Body.String())
	}
	if store.createCalls != 1 {
		t.Fatalf("写入次数 = %d, want 1", store.createCalls)
	}
	for _, item := range store.items {
		if got := len([]rune(item.Post.Content)); got != 2000 {
			t.Errorf("正文码点数 = %d, want 2000", got)
		}
	}
}

func TestCreatePostRejectsInvalidContent(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = Author{ID: 7, Username: "alice"}
	engine := newHandlerEngine(t, store, 7, 32768)

	cases := map[string]string{
		"null":    `{"content":null}`,
		"缺失字段":    `{}`,
		"空字符串":    `{"content":"   "}`,
		"含 NUL":   `{"content":"a\u0000b"}`,
		"未定义字段":   `{"content":"a","user_id":"9"}`,
		"非法 JSON": `{"content":`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			recorder, env := doJSON(t, engine, http.MethodPost, "/api/v1/posts", body)
			if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
				t.Fatalf("状态码 = %d, code = %d, want 400/40001", recorder.Code, env.Code)
			}
		})
	}
	if store.createCalls != 0 {
		t.Errorf("参数错误时不应写入，实际调用 %d 次", store.createCalls)
	}
}

func TestCreatePostMapsCommitUncertainTo503(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = Author{ID: 7, Username: "alice"}
	store.createErr = errors.Join(ErrCommitUncertain, errors.New("bad connection"))
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodPost, "/api/v1/posts", `{"content":"hi"}`)

	if recorder.Code != http.StatusServiceUnavailable || env.Code != 50301 {
		t.Fatalf("状态码 = %d, code = %d, want 503/50301", recorder.Code, env.Code)
	}
	if !strings.Contains(env.Message, "提交结果未知") {
		t.Errorf("message = %q，应提示提交结果未知", env.Message)
	}
}

func TestCreatePostMapsStoreFailureTo503(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = Author{ID: 7, Username: "alice"}
	store.createErr = errors.New("connection refused")
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodPost, "/api/v1/posts", `{"content":"hi"}`)
	if recorder.Code != http.StatusServiceUnavailable || env.Code != 50301 {
		t.Fatalf("状态码 = %d, code = %d, want 503/50301", recorder.Code, env.Code)
	}
}

func TestUpdatePostRequiresIdentityAndValidBody(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = Author{ID: 7, Username: "alice"}
	store.addPost(100, 7)

	engine := newHandlerEngine(t, store, 0, testBodyLimit)
	recorder, env := doJSON(t, engine, http.MethodPatch, "/api/v1/posts/100", `{"content":"hi"}`)
	if recorder.Code != http.StatusUnauthorized || env.Code != 40101 {
		t.Fatalf("未登录编辑状态码 = %d, code = %d", recorder.Code, env.Code)
	}

	engine = newHandlerEngine(t, store, 7, testBodyLimit)
	for _, body := range []string{`{}`, `{"content":null}`, `{"image_ids":null}`} {
		recorder, env = doJSON(t, engine, http.MethodPatch, "/api/v1/posts/100", body)
		if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
			t.Errorf("body=%s 状态码 = %d, code = %d，应拒绝", body, recorder.Code, env.Code)
		}
	}
}

func TestUpdatePostRejectsOversizedBodyBeforeAuth(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 0, testBodyLimit)
	body := `{"content":"` + strings.Repeat("a", testBodyLimit) + `"}`
	recorder, env := doJSON(t, engine, http.MethodPatch, "/api/v1/posts/100", body)
	if recorder.Code != http.StatusRequestEntityTooLarge || env.Code != 41301 {
		t.Fatalf("状态码 = %d, code = %d, want 413/41301", recorder.Code, env.Code)
	}
}

func TestUpdateAndDeletePostOwnership(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = Author{ID: 7, Username: "alice"}
	store.addPost(100, 7)
	store.addPost(101, 8)
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodPatch, "/api/v1/posts/101", `{"content":"hi"}`)
	if recorder.Code != http.StatusForbidden || env.Code != 40301 {
		t.Fatalf("非作者编辑状态码 = %d, code = %d", recorder.Code, env.Code)
	}
	recorder, env = doJSON(t, engine, http.MethodPatch, "/api/v1/posts/100", `{"content":"  hi  "}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("编辑失败: %d %s", recorder.Code, recorder.Body.String())
	}
	var data map[string]any
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatal(err)
	}
	if data["content"] != "hi" || data["edited_at"] == nil {
		t.Errorf("编辑响应 = %v", data)
	}
	if images, ok := data["images"].([]any); !ok || len(images) != 0 {
		t.Errorf("images = %v, want []", data["images"])
	}

	recorder, env = doJSON(t, engine, http.MethodDelete, "/api/v1/posts/101", "")
	if recorder.Code != http.StatusForbidden || env.Code != 40301 {
		t.Fatalf("非作者删除状态码 = %d, code = %d", recorder.Code, env.Code)
	}
	recorder, env = doJSON(t, engine, http.MethodDelete, "/api/v1/posts/100", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("删除失败: %d %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(string(env.Data), `"deleted":true`) {
		t.Errorf("删除响应 = %s", env.Data)
	}
	recorder, env = doJSON(t, engine, http.MethodDelete, "/api/v1/posts/100", "")
	if recorder.Code != http.StatusNotFound || env.Code != 40401 {
		t.Fatalf("重复删除状态码 = %d, code = %d", recorder.Code, env.Code)
	}
}

func TestGetPostRejectsInvalidID(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	for _, id := range []string{"abc", "0", "01", "-1", "1.0"} {
		recorder, env := doJSON(t, engine, http.MethodGet, "/api/v1/posts/"+id, "")
		if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
			t.Fatalf("id=%q 状态码 = %d, code = %d, want 400/40001", id, recorder.Code, env.Code)
		}
	}
}

func TestGetPostReturnsAuthorAndCounts(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = Author{ID: 7, Username: "alice", Nickname: "爱丽丝", AvatarURL: "https://example.com/a.png"}
	store.addPost(100, 7)
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodGet, "/api/v1/posts/100", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200, body=%s", recorder.Code, recorder.Body.String())
	}

	var data map[string]any
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if data["id"] != "100" {
		t.Errorf("id = %v, want \"100\"（十进制字符串）", data["id"])
	}
	for _, field := range []string{"like_count", "comment_count", "collect_count"} {
		if data[field] != float64(0) {
			t.Errorf("%s = %v, want 0", field, data[field])
		}
	}
	if _, ok := data["status"]; ok {
		t.Error("响应不应包含 status")
	}
	author, ok := data["author"].(map[string]any)
	if !ok {
		t.Fatalf("author 类型异常: %T", data["author"])
	}
	if author["username"] != "alice" || author["nickname"] != "爱丽丝" || author["avatar_url"] != "https://example.com/a.png" {
		t.Errorf("author = %v", author)
	}
	if _, ok := data["created_at"].(string); !ok {
		t.Error("created_at 应为 RFC 3339 字符串")
	}
}

func TestGetPostReturnsNotFound(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodGet, "/api/v1/posts/999", "")
	if recorder.Code != http.StatusNotFound || env.Code != 40401 {
		t.Fatalf("状态码 = %d, code = %d, want 404/40401", recorder.Code, env.Code)
	}
}

func TestListPostsRejectsInvalidPaging(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	for _, query := range []string{"?limit=0", "?limit=51", "?limit=abc", "?cursor=0", "?cursor=abc", "?cursor=01"} {
		recorder, env := doJSON(t, engine, http.MethodGet, "/api/v1/posts"+query, "")
		if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
			t.Fatalf("%s 状态码 = %d, code = %d, want 400/40001", query, recorder.Code, env.Code)
		}
	}
}

func TestListPostsReturnsEmptyArrayAndCursor(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodGet, "/api/v1/posts", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", recorder.Code)
	}
	var data struct {
		Items      []json.RawMessage `json:"items"`
		NextCursor *string           `json:"next_cursor"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if data.Items == nil {
		t.Fatal("items 为空时应返回 []，不能是 null")
	}
	if len(data.Items) != 0 || data.NextCursor != nil {
		t.Errorf("空列表 = %+v", data)
	}

	// 有下一页时 next_cursor 是本页最后一条的十进制字符串。
	store.addPost(30, 0)
	store.addPost(20, 0)
	store.addPost(10, 0)
	_, env = doJSON(t, engine, http.MethodGet, "/api/v1/posts?limit=2", "")
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if len(data.Items) != 2 || data.NextCursor == nil || *data.NextCursor != "20" {
		t.Fatalf("第一页 = %+v, next_cursor = %v", data.Items, data.NextCursor)
	}
}

func TestListByAuthorRejectsInvalidID(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodGet, "/api/v1/users/abc/posts", "")
	if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
		t.Fatalf("状态码 = %d, code = %d, want 400/40001", recorder.Code, env.Code)
	}
}

func TestListByAuthorUnknownUser(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodGet, "/api/v1/users/999/posts", "")
	if recorder.Code != http.StatusNotFound || env.Code != 40401 {
		t.Fatalf("状态码 = %d, code = %d, want 404/40401", recorder.Code, env.Code)
	}
}
