package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 本文件只覆盖不需要 MySQL 的路由行为：中间件顺序、鉴权与参数校验。
// 业务读写由 post、follow 模块的处理器测试与仓储测试覆盖。

func doBody(engine http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	return recorder
}

func decodeCode(t *testing.T, recorder *httptest.ResponseRecorder) int {
	t.Helper()
	var body struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v, body=%s", err, recorder.Body.String())
	}
	return body.Code
}

func TestWriteRoutesRequireAuth(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"})

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/posts", `{"content":"hi"}`},
		{http.MethodPatch, "/api/v1/posts/2", `{"content":"hi"}`},
		{http.MethodDelete, "/api/v1/posts/2", ""},
		{http.MethodPut, "/api/v1/users/2/follow", ""},
		{http.MethodDelete, "/api/v1/users/2/follow", ""},
		{http.MethodGet, "/api/v1/users/2/follow", ""},
		{http.MethodPut, "/api/v1/posts/2/like", ""},
		{http.MethodDelete, "/api/v1/posts/2/like", ""},
		{http.MethodPut, "/api/v1/posts/2/collect", ""},
		{http.MethodDelete, "/api/v1/posts/2/collect", ""},
		{http.MethodPost, "/api/v1/posts/2/comments", `{"content":"hi"}`},
		{http.MethodPut, "/api/v1/comments/1/like", ""},
		{http.MethodDelete, "/api/v1/comments/1/like", ""},
		{http.MethodGet, "/api/v1/posts/2/interaction", ""},
		{http.MethodGet, "/api/v1/users/me/likes", ""},
		{http.MethodGet, "/api/v1/users/me/collects", ""},
		{http.MethodGet, "/api/v1/notifications", ""},
		{http.MethodGet, "/api/v1/notifications/unread-count", ""},
		{http.MethodPost, "/api/v1/notifications/read-all", ""},
		{http.MethodPost, "/api/v1/notifications/9001/read", ""},
	}
	for _, tc := range cases {
		recorder := doBody(engine, tc.method, tc.path, tc.body)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s 状态码 = %d, want 401", tc.method, tc.path, recorder.Code)
		}
		if code := decodeCode(t, recorder); code != 40101 {
			t.Errorf("%s %s code = %d, want 40101", tc.method, tc.path, code)
		}
	}
}

func TestCreatePostBodyLimitRunsBeforeAuth(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"})

	// 未登录但请求体超限：返回 413 而不是 401，说明请求体检查在鉴权之前。
	body := `{"content":"` + strings.Repeat("a", 32768) + `"}`
	recorder := doBody(engine, http.MethodPost, "/api/v1/posts", body)

	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("状态码 = %d, want 413", recorder.Code)
	}
	if code := decodeCode(t, recorder); code != 41301 {
		t.Errorf("code = %d, want 41301", code)
	}
}

func TestCreateCommentBodyLimitRunsBeforeAuth(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"})

	// 未登录但请求体超限：返回 413 而不是 401，说明请求体检查在鉴权之前。
	body := `{"content":"` + strings.Repeat("a", 16384) + `"}`
	recorder := doBody(engine, http.MethodPost, "/api/v1/posts/2/comments", body)

	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("状态码 = %d, want 413", recorder.Code)
	}
	if code := decodeCode(t, recorder); code != 41301 {
		t.Errorf("code = %d, want 41301", code)
	}
}

func TestReadRoutesValidatePathBeforeStore(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"})

	// 非法 ID 在访问 MySQL 之前返回 400；未注入数据库连接时也不会 panic。
	paths := []string{
		"/api/v1/posts/abc",
		"/api/v1/posts/0",
		"/api/v1/posts/01",
		"/api/v1/posts/abc/comments",
		"/api/v1/posts/0/comments",
		"/api/v1/posts/01/comments",
		"/api/v1/posts/1/comments/abc/replies",
		"/api/v1/posts/1/comments/0/replies",
		"/api/v1/posts/1/comments/01/replies",
		"/api/v1/users/abc/posts",
		"/api/v1/users/0/posts",
		"/api/v1/users/abc",
		"/api/v1/users/0",
		"/api/v1/users/01",
	}
	for _, path := range paths {
		recorder := doBody(engine, http.MethodGet, path, "")
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s 状态码 = %d, want 400", path, recorder.Code)
		}
		if code := decodeCode(t, recorder); code != 40001 {
			t.Errorf("%s code = %d, want 40001", path, code)
		}
	}
}

func TestListRepliesRejectsInvalidPagingBeforeStore(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"})

	for _, query := range []string{"?limit=0", "?limit=51", "?cursor=abc", "?cursor=01"} {
		recorder := doBody(engine, http.MethodGet, "/api/v1/posts/1/comments/2/replies"+query, "")
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s 状态码 = %d, want 400", query, recorder.Code)
		}
	}
}

func TestListPostsRejectsInvalidPagingBeforeStore(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"})

	for _, query := range []string{"?limit=0", "?limit=51", "?cursor=abc"} {
		recorder := doBody(engine, http.MethodGet, "/api/v1/posts"+query, "")
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s 状态码 = %d, want 400", query, recorder.Code)
		}
	}
}

func TestStaticUsersRouteTakesPrecedence(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"})

	// /users/me 仍由账号处理器处理（未登录返回 401），不会被 /:userId/posts 截获。
	recorder := doBody(engine, http.MethodGet, "/api/v1/users/me", "")
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("状态码 = %d, want 401", recorder.Code)
	}
}
