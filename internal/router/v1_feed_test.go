package router

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func decodeFeedEnvelope(t *testing.T, body []byte) (code int, items []struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}, nextCursor *string) {
	t.Helper()
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			Items []struct {
				ID      string `json:"id"`
				Content string `json:"content"`
			} `json:"items"`
			NextCursor *string `json:"next_cursor"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("解析 Feed 响应失败: %v, body=%s", err, body)
	}
	return envelope.Code, envelope.Data.Items, envelope.Data.NextCursor
}

func TestFeedRequiresAuth(t *testing.T) {
	engine := newEngine(fakeProber{name: "mysql"})
	recorder, code := callWithToken(engine, http.MethodGet, "/api/v1/feed", "", "")
	if recorder.Code != http.StatusUnauthorized || code != 40101 {
		t.Fatalf("未登录 Feed 状态码 = %d, code = %d, want 401/40101", recorder.Code, code)
	}
}

func TestFeedFollowInvalidationAndEmptyState(t *testing.T) {
	engine, db, signer, sessions := newAuthEngine(t)
	ctx := context.Background()

	activeID := insertUser(t, db, 0)
	authorID := insertUser(t, db, 0)
	token, err := signer.Issue(activeID, 0)
	if err != nil {
		t.Fatalf("签发 Token 失败: %v", err)
	}
	if err := sessions.Create(ctx, activeID, token.JTI, token.ExpiresAt); err != nil {
		t.Fatalf("写入 session 失败: %v", err)
	}

	// 第一次读取空 Feed：服务端会建立并标记空收件箱。
	recorder, code := callWithToken(engine, http.MethodGet, "/api/v1/feed", token.Value, "")
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("空 Feed 状态码 = %d, code = %d", recorder.Code, code)
	}
	_, items, next := decodeFeedEnvelope(t, recorder.Body.Bytes())
	if len(items) != 0 || next != nil {
		t.Fatalf("空 Feed items=%v next=%v", items, next)
	}

	// 作者发帖后，关注接口成功会失效关注者的空收件箱；随后读取应重建并可见。
	postID := time.Now().Add(24 * time.Hour).UnixNano()
	now := time.Now().UTC().Truncate(time.Millisecond)
	if _, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, '路由 Feed 帖子', 0, 0, 0, 0, ?, ?)`,
		postID, authorID, now, now,
	); err != nil {
		t.Fatalf("写入测试帖子失败: %v", err)
	}

	target := "/api/v1/users/" + strconv.FormatInt(authorID, 10) + "/follow"
	if recorder, code = callWithToken(engine, http.MethodPut, target, token.Value, ""); recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("关注状态码 = %d, code = %d", recorder.Code, code)
	}

	recorder, code = callWithToken(engine, http.MethodGet, "/api/v1/feed", token.Value, "")
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("关注后 Feed 状态码 = %d, code = %d", recorder.Code, code)
	}
	_, items, next = decodeFeedEnvelope(t, recorder.Body.Bytes())
	if len(items) != 1 || items[0].Content != "路由 Feed 帖子" || items[0].ID != strconv.FormatInt(postID, 10) {
		t.Fatalf("关注后 Feed items=%+v", items)
	}
	if next != nil {
		t.Fatalf("只有一条帖子时 next_cursor 应为 null，实际 %v", *next)
	}

	// 取关后缓存被失效，读取不返回该作者帖子。
	if recorder, code = callWithToken(engine, http.MethodDelete, target, token.Value, ""); recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("取关状态码 = %d, code = %d", recorder.Code, code)
	}
	recorder, _ = callWithToken(engine, http.MethodGet, "/api/v1/feed", token.Value, "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("取关后 Feed 状态码 = %d", recorder.Code)
	}
	_, items, _ = decodeFeedEnvelope(t, recorder.Body.Bytes())
	if len(items) != 0 {
		t.Fatalf("取关后 Feed 应为空，实际 %+v", items)
	}

	// 参数错误返回 400，且不影响后续。
	recorder, code = callWithToken(engine, http.MethodGet, "/api/v1/feed?cursor=bad", token.Value, "")
	if recorder.Code != http.StatusBadRequest || code != 40001 {
		t.Fatalf("非法 cursor 状态码 = %d, code = %d, want 400/40001", recorder.Code, code)
	}
}

func TestFeedRejectsDisabledAccount(t *testing.T) {
	engine, db, signer, sessions := newAuthEngine(t)
	ctx := context.Background()
	disabledID := insertUser(t, db, 1)
	token, err := signer.Issue(disabledID, 0)
	if err != nil {
		t.Fatalf("签发 Token 失败: %v", err)
	}
	if err := sessions.Create(ctx, disabledID, token.JTI, token.ExpiresAt); err != nil {
		t.Fatalf("写入 session 失败: %v", err)
	}

	recorder, code := callWithToken(engine, http.MethodGet, "/api/v1/feed", token.Value, "")
	if recorder.Code != http.StatusForbidden || code != 40301 {
		t.Fatalf("禁用账号 Feed 状态码 = %d, code = %d, want 403/40301", recorder.Code, code)
	}
}
