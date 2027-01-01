package router

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/bwmarrin/snowflake"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/health"
	"gopulse/internal/infra/mysql"
)

// 本文件覆盖写接口的完整鉴权链（JWT → session → 账号状态）。
// 需要真实 MySQL：不可用时跳过，与仓储测试保持一致。

// newAuthEngine 组装使用真实 MySQL 与 miniredis 的引擎，返回签发票据所需依赖。
func newAuthEngine(t *testing.T) (*gin.Engine, *sql.DB, *auth.Signer, *auth.SessionStore) {
	t.Helper()

	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	cfg.MySQL.PingTimeout = time.Second
	cfg.Auth = config.AuthConfig{
		JWTSecret: strings.Repeat("s", config.MinJWTSecretBytes),
		JWTIssuer: "gopulse-test",
		TokenTTL:  time.Hour,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	db, err := mysql.Open(ctx, cfg.MySQL)
	if err != nil {
		t.Skipf("MySQL 不可用，跳过鉴权路由测试: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	node, err := snowflake.NewNode(1)
	if err != nil {
		t.Fatalf("创建雪花节点失败: %v", err)
	}
	signer := auth.NewSigner(cfg.Auth)
	sessions := auth.NewSessionStore(client)

	engine, err := New(Deps{
		Config:   cfg,
		Logger:   zap.NewNop(),
		Health:   health.NewChecker(time.Second),
		IDs:      node,
		DB:       db,
		Redis:    client,
		Signer:   signer,
		Sessions: sessions,
		Limiter:  auth.NewRateLimiter(client, time.Minute),
	})
	if err != nil {
		t.Fatalf("创建引擎失败: %v", err)
	}
	return engine, db, signer, sessions
}

// insertUser 写入一个测试账号并注册清理逻辑。
func insertUser(t *testing.T, db *sql.DB, status uint8) int64 {
	t.Helper()

	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("生成随机用户名失败: %v", err)
	}
	id := time.Now().UnixNano()
	now := time.Now().UTC().Truncate(time.Millisecond)

	_, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, status, created_at, updated_at)
		VALUES (?, ?, 'hash', '路由测试', ?, ?, ?)`,
		id, "rt_"+hex.EncodeToString(buf[:]), status, now, now,
	)
	if err != nil {
		t.Fatalf("写入测试账号失败: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM follows WHERE follower_id = ? OR followee_id = ?", id, id)
		_, _ = db.Exec("DELETE FROM post_likes WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM post_collects WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM comments WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM posts WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM users WHERE id = ?", id)
	})
	return id
}

func callWithToken(engine http.Handler, method, path, token, body string) (*httptest.ResponseRecorder, int) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)

	var envelope struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		return recorder, -1
	}
	return recorder, envelope.Code
}

func TestWriteRoutesRejectDisabledAccount(t *testing.T) {
	engine, db, signer, sessions := newAuthEngine(t)
	ctx := context.Background()

	disabledID := insertUser(t, db, 1)
	targetID := insertUser(t, db, 0)

	token, err := signer.Issue(disabledID, 0)
	if err != nil {
		t.Fatalf("签发 Token 失败: %v", err)
	}
	if err := sessions.Create(ctx, disabledID, token.JTI, token.ExpiresAt); err != nil {
		t.Fatalf("写入 session 失败: %v", err)
	}

	target := strconv.FormatInt(targetID, 10)
	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/posts", `{"content":"hi"}`},
		{http.MethodPut, "/api/v1/users/" + target + "/follow", ""},
		{http.MethodDelete, "/api/v1/users/" + target + "/follow", ""},
		{http.MethodGet, "/api/v1/users/" + target + "/follow", ""},
		{http.MethodPut, "/api/v1/posts/" + target + "/like", ""},
		{http.MethodDelete, "/api/v1/posts/" + target + "/like", ""},
		{http.MethodPut, "/api/v1/posts/" + target + "/collect", ""},
		{http.MethodDelete, "/api/v1/posts/" + target + "/collect", ""},
		{http.MethodPost, "/api/v1/posts/" + target + "/comments", `{"content":"hi"}`},
		{http.MethodGet, "/api/v1/posts/" + target + "/interaction", ""},
		{http.MethodGet, "/api/v1/users/me/likes", ""},
		{http.MethodGet, "/api/v1/users/me/collects", ""},
	}
	for _, tc := range cases {
		recorder, code := callWithToken(engine, tc.method, tc.path, token.Value, tc.body)
		if recorder.Code != http.StatusForbidden || code != 40301 {
			t.Fatalf("%s %s 状态码 = %d, code = %d, want 403/40301", tc.method, tc.path, recorder.Code, code)
		}
	}

	// 鉴权阶段拒绝的请求不写任何行。
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM posts WHERE user_id = ?", disabledID).Scan(&count); err != nil {
		t.Fatalf("统计帖子失败: %v", err)
	}
	if count != 0 {
		t.Errorf("禁用账号不应写入帖子，实际 %d 行", count)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM follows WHERE follower_id = ?", disabledID).Scan(&count); err != nil {
		t.Fatalf("统计关注失败: %v", err)
	}
	if count != 0 {
		t.Errorf("禁用账号不应写入关注关系，实际 %d 行", count)
	}
	// 互动写接口同样在鉴权阶段被拒绝，不写关系、计数与评论。
	for _, table := range []string{"post_likes", "post_collects", "comments"} {
		if err := db.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE user_id = ?", disabledID).Scan(&count); err != nil {
			t.Fatalf("统计 %s 失败: %v", table, err)
		}
		if count != 0 {
			t.Errorf("禁用账号不应写入 %s，实际 %d 行", table, count)
		}
	}
}

func TestWriteRoutesRejectMissingSession(t *testing.T) {
	engine, db, signer, _ := newAuthEngine(t)

	activeID := insertUser(t, db, 0)
	targetID := insertUser(t, db, 0)

	token, err := signer.Issue(activeID, 0)
	if err != nil {
		t.Fatalf("签发 Token 失败: %v", err)
	}

	// JWT 有效但 session 不存在：写接口一律 401。
	recorder, code := callWithToken(engine, http.MethodPut, "/api/v1/users/"+strconv.FormatInt(targetID, 10)+"/follow", token.Value, "")
	if recorder.Code != http.StatusUnauthorized || code != 40101 {
		t.Fatalf("状态码 = %d, code = %d, want 401/40101", recorder.Code, code)
	}
}
