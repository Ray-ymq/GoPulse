package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/modules/user"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func newSigner() *auth.Signer {
	return auth.NewSigner(config.AuthConfig{JWTSecret: testSecret, JWTIssuer: "gopulse-test", TokenTTL: time.Hour})
}

func newRedisClient(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return server, client
}

// fakeAccounts 是 AccountLookup 的测试替身。
type fakeAccounts struct {
	status  user.Status
	version uint64
	err     error
	called  int
}

func (f *fakeAccounts) AccountState(context.Context, int64) (user.AccountState, error) {
	f.called++
	return user.AccountState{Status: f.status, AuthVersion: f.version}, f.err
}

// authEngine 组装一个使用鉴权中间件的引擎，处理器返回调用者身份。
func authEngine(signer *auth.Signer, sessions *auth.SessionStore, accounts AccountLookup) (*gin.Engine, *bool) {
	called := false
	engine := gin.New()
	engine.GET("/me", Authenticate(signer, sessions, accounts), func(c *gin.Context) {
		called = true
		identity, ok := auth.IdentityFromContext(c.Request.Context())
		if !ok {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.JSON(http.StatusOK, gin.H{"id": identity.UserID, "jti": identity.JTI})
	})
	return engine, &called
}

func TestAuthenticateRejectsBadAuthorizationHeader(t *testing.T) {
	signer := newSigner()
	_, client := newRedisClient(t)
	accounts := &fakeAccounts{status: user.StatusActive}

	cases := map[string]string{
		"缺少请求头":     "",
		"缺少 scheme": "abcdef",
		"错误 scheme": "Basic abcdef",
		"空 token":   "Bearer ",
		"多段 token":  "Bearer a b",
	}
	for name, header := range cases {
		t.Run(name, func(t *testing.T) {
			engine, called := authEngine(signer, auth.NewSessionStore(client), accounts)
			recorder := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/me", nil)
			if header != "" {
				req.Header.Set("Authorization", header)
			}
			engine.ServeHTTP(recorder, req)

			if recorder.Code != http.StatusUnauthorized {
				t.Fatalf("状态码 = %d, want 401", recorder.Code)
			}
			if *called {
				t.Fatal("鉴权失败时不应执行处理器")
			}
		})
	}
}

func TestAuthenticateRejectsTamperedToken(t *testing.T) {
	signer := newSigner()
	token, err := signer.Issue(5, 0)
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}
	_, client := newRedisClient(t)
	engine, called := authEngine(signer, auth.NewSessionStore(client), &fakeAccounts{status: user.StatusActive})

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer "+token.Value[:len(token.Value)-2]+"xy")
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("状态码 = %d, want 401", recorder.Code)
	}
	if *called {
		t.Fatal("签名无效时不应执行处理器")
	}
}

func TestAuthenticateRequiresSession(t *testing.T) {
	signer := newSigner()
	token, err := signer.Issue(5, 0)
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}
	_, client := newRedisClient(t)
	engine, called := authEngine(signer, auth.NewSessionStore(client), &fakeAccounts{status: user.StatusActive})

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer "+token.Value)
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("状态码 = %d, want 401", recorder.Code)
	}
	if *called {
		t.Fatal("session 缺失时不应执行处理器")
	}
	if got := client.Exists(context.Background(), auth.SessionKey(5, token.JTI)).Val(); got != 0 {
		t.Error("鉴权失败不应重建 session")
	}
}

func TestAuthenticatePassesWithSession(t *testing.T) {
	signer := newSigner()
	token, err := signer.Issue(5, 0)
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}
	server, client := newRedisClient(t)
	sessions := auth.NewSessionStore(client)
	if err := sessions.Create(context.Background(), 5, token.JTI, token.ExpiresAt); err != nil {
		t.Fatalf("写入 session 失败: %v", err)
	}
	accounts := &fakeAccounts{status: user.StatusActive}
	engine, called := authEngine(signer, sessions, accounts)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer "+token.Value)
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200，body=%s", recorder.Code, recorder.Body.String())
	}
	if !*called {
		t.Fatal("鉴权通过后应执行处理器")
	}
	if !strings.Contains(recorder.Body.String(), `"id":5`) {
		t.Errorf("处理器未读到鉴权身份: %s", recorder.Body.String())
	}

	// 访问接口不应延长 session TTL。
	before := server.TTL(auth.SessionKey(5, token.JTI))
	engine.ServeHTTP(httptest.NewRecorder(), req)
	if after := server.TTL(auth.SessionKey(5, token.JTI)); after != before {
		t.Errorf("访问后 TTL 由 %s 变为 %s，不应续期", before, after)
	}
}

func TestAuthenticateRejectsDisabledAccount(t *testing.T) {
	signer := newSigner()
	token, err := signer.Issue(5, 0)
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}
	_, client := newRedisClient(t)
	sessions := auth.NewSessionStore(client)
	if err := sessions.Create(context.Background(), 5, token.JTI, token.ExpiresAt); err != nil {
		t.Fatalf("写入 session 失败: %v", err)
	}
	engine, called := authEngine(signer, sessions, &fakeAccounts{status: user.StatusDisabled})

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer "+token.Value)
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusForbidden {
		t.Fatalf("状态码 = %d, want 403", recorder.Code)
	}
	if *called {
		t.Fatal("账号禁用时不应执行处理器")
	}
}

func TestAuthenticateRejectsMissingAccount(t *testing.T) {
	signer := newSigner()
	token, err := signer.Issue(5, 0)
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}
	_, client := newRedisClient(t)
	sessions := auth.NewSessionStore(client)
	if err := sessions.Create(context.Background(), 5, token.JTI, token.ExpiresAt); err != nil {
		t.Fatalf("写入 session 失败: %v", err)
	}
	engine, called := authEngine(signer, sessions, &fakeAccounts{err: user.ErrNotFound})

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer "+token.Value)
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("状态码 = %d, want 401", recorder.Code)
	}
	if *called {
		t.Fatal("账号不存在时不应执行处理器")
	}
}

func TestAuthenticateReportsUnavailableDependencies(t *testing.T) {
	signer := newSigner()
	token, err := signer.Issue(5, 0)
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}

	t.Run("Redis 不可用", func(t *testing.T) {
		_, client := newRedisClient(t)
		_ = client.Close()
		engine, called := authEngine(signer, auth.NewSessionStore(client), &fakeAccounts{status: user.StatusActive})

		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/me", nil)
		req.Header.Set("Authorization", "Bearer "+token.Value)
		engine.ServeHTTP(recorder, req)

		if recorder.Code != http.StatusServiceUnavailable {
			t.Fatalf("状态码 = %d, want 503", recorder.Code)
		}
		if *called {
			t.Fatal("Redis 不可用时不应执行处理器")
		}
	})

	t.Run("MySQL 不可用", func(t *testing.T) {
		_, client := newRedisClient(t)
		sessions := auth.NewSessionStore(client)
		if err := sessions.Create(context.Background(), 5, token.JTI, token.ExpiresAt); err != nil {
			t.Fatalf("写入 session 失败: %v", err)
		}
		engine, called := authEngine(signer, sessions, &fakeAccounts{err: user.ErrUnavailable})

		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/me", nil)
		req.Header.Set("Authorization", "Bearer "+token.Value)
		engine.ServeHTTP(recorder, req)

		if recorder.Code != http.StatusServiceUnavailable {
			t.Fatalf("状态码 = %d, want 503", recorder.Code)
		}
		if *called {
			t.Fatal("MySQL 不可用时不应执行处理器")
		}
	})
}

func TestRequireTokenOnlyChecksJWT(t *testing.T) {
	signer := newSigner()
	token, err := signer.Issue(5, 0)
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}

	called := false
	engine := gin.New()
	engine.POST("/logout", RequireToken(signer), func(c *gin.Context) {
		called = true
		identity, ok := auth.IdentityFromContext(c.Request.Context())
		if !ok || identity.UserID != 5 || identity.JTI != token.JTI {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Status(http.StatusOK)
	})

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/logout", nil)
	req.Header.Set("Authorization", "Bearer "+token.Value)
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK || !called {
		t.Fatalf("状态码 = %d, called = %t, want 200/true", recorder.Code, called)
	}

	recorder = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/logout", nil)
	req.Header.Set("Authorization", "Bearer invalid")
	engine.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("无效 Token 状态码 = %d, want 401", recorder.Code)
	}
}

func TestAuthenticateRejectsVersionMismatch(t *testing.T) {
	signer := newSigner()
	token, err := signer.Issue(5, 2)
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}
	_, client := newRedisClient(t)
	sessions := auth.NewSessionStore(client)
	if err := sessions.Create(context.Background(), 5, token.JTI, token.ExpiresAt); err != nil {
		t.Fatalf("写入 session 失败: %v", err)
	}
	engine, called := authEngine(signer, sessions, &fakeAccounts{status: user.StatusActive, version: 1})
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer "+token.Value)
	engine.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("状态码 = %d, want 401", recorder.Code)
	}
	if *called {
		t.Fatal("版本不一致时不应执行处理器")
	}
}
