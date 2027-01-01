package router

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/bwmarrin/snowflake"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/health"
	"gopulse/internal/infra/mysql"
	"gopulse/internal/modules/account"
)

func newAccountEngine(t *testing.T) (*gin.Engine, *sql.DB, *redis.Client, *config.Config) {
	t.Helper()
	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	cfg.MySQL.PingTimeout = time.Second
	cfg.Auth.JWTSecret = strings.Repeat("s", config.MinJWTSecretBytes)
	cfg.Auth.JWTIssuer = "gopulse-test"
	cfg.Auth.TokenTTL = time.Hour
	cfg.Auth.Email.Enabled = true
	cfg.Auth.Email.Secret = strings.Repeat("e", 32)
	cfg.Auth.Email.SMTP.Host = "127.0.0.1"
	cfg.Auth.Email.SMTP.Port = 1025
	cfg.Auth.Email.SMTP.From = "no-reply@gopulse.local"
	cfg.Auth.QR.Enabled = true

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	db, err := mysql.Open(ctx, cfg.MySQL)
	if err != nil {
		t.Skipf("MySQL 不可用，跳过账号扩展路由测试: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	node, err := snowflake.NewNode(1)
	if err != nil {
		t.Fatal(err)
	}
	signer := auth.NewSigner(cfg.Auth)
	sessions := auth.NewSessionStore(client)
	limiter := auth.NewRateLimiter(client, cfg.Auth.RateLimit.Window)
	acctSvc, err := account.NewService(account.Options{
		Repo:       account.NewRepository(db),
		IDs:        node,
		Signer:     signer,
		Sessions:   sessions,
		Limiter:    limiter,
		Config:     cfg,
		Redis:      client,
		BcryptCost: bcrypt.MinCost,
	})
	if err != nil {
		t.Fatalf("创建账号扩展服务失败: %v", err)
	}
	engine, err := New(Deps{
		Config:   cfg,
		Logger:   zap.NewNop(),
		Health:   health.NewChecker(time.Second),
		IDs:      node,
		DB:       db,
		Redis:    client,
		Signer:   signer,
		Sessions: sessions,
		Limiter:  limiter,
		Account:  acctSvc,
	})
	if err != nil {
		t.Fatalf("创建引擎失败: %v", err)
	}
	return engine, db, client, cfg
}

func insertExtensionUser(t *testing.T, db *sql.DB, password string) (int64, string) {
	t.Helper()
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatal(err)
	}
	id := time.Now().UnixNano()
	now := time.Now().UTC().Truncate(time.Millisecond)
	email := "ext_" + hex.EncodeToString(buf[:]) + "@example.com"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, email, email_verified_at, status, created_at, updated_at)
		VALUES (?, ?, ?, '扩展测试', ?, ?, 0, ?, ?)`,
		id, "ex_"+hex.EncodeToString(buf[:]), string(hash), email, now, now, now,
	)
	if err != nil {
		t.Fatalf("写入测试用户失败: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM follows WHERE follower_id = ? OR followee_id = ?", id, id)
		_, _ = db.Exec("DELETE FROM post_likes WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM post_collects WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM comments WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM notifications WHERE receiver_id = ? OR actor_id = ?", id, id)
		_, _ = db.Exec("DELETE FROM posts WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM user_oauth_identities WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM email_tasks WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM users WHERE id = ?", id)
	})
	return id, email
}

func responseData(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var env struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &env); err != nil {
		t.Fatalf("解析响应失败: %v body=%s", err, recorder.Body.String())
	}
	if env.Code != 0 {
		t.Fatalf("业务失败: %s", recorder.Body.String())
	}
	return env.Data
}

func TestCodeLoginAndPasswordReset(t *testing.T) {
	engine, db, client, cfg := newAccountEngine(t)
	ctx := context.Background()
	userID, email := insertExtensionUser(t, db, "oldpassword")
	cm, err := account.NewCodeManager(client, []byte(cfg.Auth.Email.Secret),
		cfg.Auth.Email.CodeTTL, cfg.Auth.Email.ResendInterval, 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := cm.Issue(ctx, account.SceneLogin, email, userID, 0, "123456"); err != nil {
		t.Fatal(err)
	}
	recorder, code := callWithToken(engine, http.MethodPost, "/api/v1/auth/login/code/verify", "",
		`{"email":"`+email+`","code":"123456"}`)
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("验证码登录失败: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	data := responseData(t, recorder)
	oldToken, _ := data["access_token"].(string)
	if oldToken == "" {
		t.Fatal("验证码登录未返回 token")
	}
	if err := cm.Issue(ctx, account.ScenePasswordReset, email, userID, 0, "654321"); err != nil {
		t.Fatal(err)
	}
	recorder, code = callWithToken(engine, http.MethodPost, "/api/v1/auth/password-reset", "",
		`{"email":"`+email+`","code":"654321","new_password":"newpassword"}`)
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("重置密码失败: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	recorder, code = callWithToken(engine, http.MethodGet, "/api/v1/users/me", oldToken, "")
	if recorder.Code != http.StatusUnauthorized || code != 40101 {
		t.Fatalf("重置后旧 Token 应失效: status=%d code=%d", recorder.Code, code)
	}
	recorder, code = callWithToken(engine, http.MethodPost, "/api/v1/auth/login", "",
		`{"username":"`+usernameFromDB(t, db, userID)+`","password":"newpassword"}`)
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("新密码登录失败: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func usernameFromDB(t *testing.T, db *sql.DB, id int64) string {
	t.Helper()
	var username string
	if err := db.QueryRow("SELECT username FROM users WHERE id = ?", id).Scan(&username); err != nil {
		t.Fatal(err)
	}
	return username
}

func TestQRLoginFlow(t *testing.T) {
	engine, db, _, _ := newAccountEngine(t)
	userID, _ := insertExtensionUser(t, db, "password123")
	username := usernameFromDB(t, db, userID)
	// 使用密码登录获取扫码设备已有的登录态。
	recorder, code := callWithToken(engine, http.MethodPost, "/api/v1/auth/login", "",
		`{"username":"`+username+`","password":"password123"}`)
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("登录失败: %s", recorder.Body.String())
	}
	scanTokenLogin := responseData(t, recorder)["access_token"].(string)
	recorder, code = callWithToken(engine, http.MethodPost, "/api/v1/auth/qr", "", "")
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("创建二维码失败: %s", recorder.Body.String())
	}
	created := responseData(t, recorder)
	qrID := created["qr_id"].(string)
	pollToken := created["poll_token"].(string)
	qrURL := created["qr_url"].(string)
	fragment := qrURL[strings.Index(qrURL, "#")+1:]
	parts := strings.SplitN(fragment, ".", 2)
	if len(parts) != 2 {
		t.Fatalf("二维码内容异常: %s", qrURL)
	}
	scanToken := parts[1]
	recorder, code = callWithToken(engine, http.MethodPost, "/api/v1/auth/qr/"+qrID+"/scan", scanTokenLogin,
		`{"scan_token":"`+scanToken+`"}`)
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("扫码登记失败: %s", recorder.Body.String())
	}
	recorder, code = callWithToken(engine, http.MethodPost, "/api/v1/auth/qr/"+qrID+"/confirm", scanTokenLogin,
		`{"scan_token":"`+scanToken+`","action":"confirm"}`)
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("扫码确认失败: %s", recorder.Body.String())
	}
	recorder, code = callWithToken(engine, http.MethodPost, "/api/v1/auth/qr/"+qrID+"/poll", "",
		`{"poll_token":"`+pollToken+`"}`)
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("扫码轮询失败: %s", recorder.Body.String())
	}
	data := responseData(t, recorder)
	if data["status"] != "confirmed" {
		t.Fatalf("轮询状态 = %v", data["status"])
	}
	login, _ := data["login"].(map[string]any)
	if login == nil || login["access_token"] == "" {
		t.Fatalf("轮询未返回登录数据: %v", data)
	}
	recorder, _ = callWithToken(engine, http.MethodPost, "/api/v1/auth/qr/"+qrID+"/poll", "",
		`{"poll_token":"`+pollToken+`"}`)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("消费后的票据应返回 404: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestDeleteAccountWithPasswordInvalidatesToken(t *testing.T) {
	engine, db, _, _ := newAccountEngine(t)
	userID, _ := insertExtensionUser(t, db, "password123")
	username := usernameFromDB(t, db, userID)
	recorder, code := callWithToken(engine, http.MethodPost, "/api/v1/auth/login", "",
		`{"username":"`+username+`","password":"password123"}`)
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("登录失败: %s", recorder.Body.String())
	}
	token := responseData(t, recorder)["access_token"].(string)
	recorder, code = callWithToken(engine, http.MethodPost, "/api/v1/users/me/deletion", token,
		`{"password":"password123"}`)
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("注销失败: %s", recorder.Body.String())
	}
	recorder, code = callWithToken(engine, http.MethodGet, "/api/v1/users/me", token, "")
	if recorder.Code != http.StatusUnauthorized || code != 40101 {
		t.Fatalf("注销后 Token 应失效: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestBindEmailVerifiesCodeAndInvalidatesSession(t *testing.T) {
	engine, db, client, cfg := newAccountEngine(t)
	ctx := context.Background()
	userID, _ := insertExtensionUser(t, db, "password123")
	username := usernameFromDB(t, db, userID)
	recorder, code := callWithToken(engine, http.MethodPost, "/api/v1/auth/login", "",
		`{"username":"`+username+`","password":"password123"}`)
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("登录失败: %s", recorder.Body.String())
	}
	token := responseData(t, recorder)["access_token"].(string)
	cm, err := account.NewCodeManager(client, []byte(cfg.Auth.Email.Secret),
		cfg.Auth.Email.CodeTTL, cfg.Auth.Email.ResendInterval, 5)
	if err != nil {
		t.Fatal(err)
	}
	newEmail := "new_" + username + "@example.com"
	if err := cm.Issue(ctx, account.SceneEmailBind, newEmail, userID, 0, "222222"); err != nil {
		t.Fatal(err)
	}
	recorder, code = callWithToken(engine, http.MethodPut, "/api/v1/users/me/email", token,
		`{"email":"`+newEmail+`","code":"222222"}`)
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("绑定邮箱失败: %s", recorder.Body.String())
	}
	recorder, code = callWithToken(engine, http.MethodGet, "/api/v1/users/me/security", token, "")
	if recorder.Code != http.StatusUnauthorized || code != 40101 {
		t.Fatalf("邮箱变更后旧 Token 应失效: %d %s", recorder.Code, recorder.Body.String())
	}
	recorder, code = callWithToken(engine, http.MethodPost, "/api/v1/auth/login", "",
		`{"username":"`+username+`","password":"password123"}`)
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("重新登录失败: %s", recorder.Body.String())
	}
	token = responseData(t, recorder)["access_token"].(string)
	recorder, code = callWithToken(engine, http.MethodGet, "/api/v1/users/me/security", token, "")
	if recorder.Code != http.StatusOK || code != 0 {
		t.Fatalf("安全概览失败: %s", recorder.Body.String())
	}
	security := responseData(t, recorder)
	if security["email"] != newEmail || security["has_password"] != true {
		t.Fatalf("安全概览字段异常: %v", security)
	}
}
