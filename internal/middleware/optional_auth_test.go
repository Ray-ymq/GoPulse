package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/modules/user"
	"gopulse/internal/viewer"
)

func optionalEngine(signer *auth.Signer, sessions *auth.SessionStore, accounts AccountLookup) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/public", OptionalAuthenticate(signer, sessions, accounts), func(c *gin.Context) {
		identity, ok := auth.IdentityFromContext(c.Request.Context())
		c.JSON(http.StatusOK, gin.H{
			"viewer":   viewer.ID(c.Request.Context()),
			"identity": ok,
			"id":       identity.UserID,
		})
	})
	return engine
}

func TestOptionalAuthenticateAllowsAnonymousAndValidViewer(t *testing.T) {
	signer := newSigner()
	_, client := newRedisClient(t)
	sessions := auth.NewSessionStore(client)
	accounts := &fakeAccounts{status: user.StatusActive}
	engine := optionalEngine(signer, sessions, accounts)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/public", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("匿名状态码 = %d, want 200", rec.Code)
	}
	if accounts.called != 0 {
		t.Error("匿名请求不应查询账号")
	}

	token, err := signer.Issue(5, 0)
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}
	if err := sessions.Create(context.Background(), 5, token.JTI, token.ExpiresAt); err != nil {
		t.Fatalf("写入 session 失败: %v", err)
	}
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/public", nil)
	req.Header.Set("Authorization", "Bearer "+token.Value)
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("有效凭据状态码 = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !containsAll(body, `"viewer":5`, `"identity":true`, `"id":5`) {
		t.Fatalf("有效凭据响应 = %s", body)
	}
}

func TestOptionalAuthenticateFallsBackToAnonymous(t *testing.T) {
	signer := newSigner()
	token, err := signer.Issue(5, 0)
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}

	cases := []struct {
		name     string
		header   string
		setup    func(*auth.SessionStore)
		accounts AccountLookup
	}{
		{name: "无 Authorization", header: "", accounts: &fakeAccounts{status: user.StatusActive}},
		{name: "非 Bearer", header: "Basic abc", accounts: &fakeAccounts{status: user.StatusActive}},
		{name: "篡改 Token", header: "Bearer " + token.Value + "x", accounts: &fakeAccounts{status: user.StatusActive}},
		{
			name:     "session 缺失",
			header:   "Bearer " + token.Value,
			accounts: &fakeAccounts{status: user.StatusActive},
		},
		{
			name:   "账号禁用",
			header: "Bearer " + token.Value,
			setup: func(s *auth.SessionStore) {
				_ = s.Create(context.Background(), 5, token.JTI, token.ExpiresAt)
			},
			accounts: &fakeAccounts{status: user.StatusDisabled},
		},
		{
			name:   "账号状态查询失败",
			header: "Bearer " + token.Value,
			setup: func(s *auth.SessionStore) {
				_ = s.Create(context.Background(), 5, token.JTI, token.ExpiresAt)
			},
			accounts: &fakeAccounts{status: user.StatusActive, err: errors.New("mysql down")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, client := newRedisClient(t)
			sessions := auth.NewSessionStore(client)
			if tc.setup != nil {
				tc.setup(sessions)
			}
			engine := optionalEngine(signer, sessions, tc.accounts)
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/public", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			engine.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("状态码 = %d, want 200", rec.Code)
			}
			if body := rec.Body.String(); !containsAll(body, `"viewer":0`, `"identity":false`) {
				t.Fatalf("应回退匿名，实际 = %s", body)
			}
		})
	}
}

func containsAll(body string, parts ...string) bool {
	for _, part := range parts {
		if !contains(body, part) {
			return false
		}
	}
	return true
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
