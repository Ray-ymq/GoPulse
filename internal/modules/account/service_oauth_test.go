package account

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/bwmarrin/snowflake"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"gopulse/internal/auth"
	"gopulse/internal/config"
)

func newOAuthTestService(t *testing.T, repo *Repository) *Service {
	t.Helper()
	cfg := &config.Config{}
	cfg.Auth.JWTSecret = strings.Repeat("j", 32)
	cfg.Auth.JWTIssuer = "gopulse-test"
	cfg.Auth.TokenTTL = time.Hour
	cfg.Auth.WebBaseURL = "http://localhost:3000"
	cfg.Auth.PublicAPIBaseURL = "http://localhost:8080"
	cfg.Auth.OAuth.StateTTL = 10 * time.Minute
	cfg.Auth.OAuth.ExchangeTTL = time.Minute
	cfg.Auth.OAuth.Timeout = 5 * time.Second
	cfg.Auth.OAuth.GitHub = config.ProviderConfig{Enabled: true, ClientID: "client", ClientSecret: "secret"}
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	node, _ := snowflake.NewNode(1)
	svc, err := NewService(Options{
		Repo:     repo,
		IDs:      node,
		Signer:   auth.NewSigner(cfg.Auth),
		Sessions: auth.NewSessionStore(client),
		Limiter:  auth.NewRateLimiter(client, time.Minute),
		Config:   cfg,
		Redis:    client,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestStartOAuthCreatesAuthorizeURLAndSingleUseState(t *testing.T) {
	svc := newOAuthTestService(t, &Repository{})
	start, err := svc.StartOAuth(context.Background(), "github", nil)
	if err != nil {
		t.Fatal(err)
	}
	if start.CookieValue == "" || start.CookieMaxAge != 660 {
		t.Fatalf("cookie = %+v", start)
	}
	parsed, err := url.Parse(start.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	q := parsed.Query()
	if q.Get("client_id") != "client" || q.Get("state") == "" ||
		q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
		t.Fatalf("授权地址参数异常: %s", start.AuthorizeURL)
	}
	redirect, err := svc.HandleOAuthCallback(context.Background(), "github", "", "code", q.Get("state"), "wrong-cookie")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(redirect, "error=invalid_state") {
		t.Fatalf("错误 Cookie 应重定向 invalid_state: %s", redirect)
	}
	// state 已被消费，正确 Cookie 也不能重放。
	redirect, err = svc.HandleOAuthCallback(context.Background(), "github", "", "code", q.Get("state"), start.CookieValue)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(redirect, "error=invalid_state") {
		t.Fatalf("state 重放应失败: %s", redirect)
	}
}

type oauthTestTransport func(*http.Request) (*http.Response, error)

func (f oauthTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestOAuthCallbackExchangeRequiresOriginalBrowser(t *testing.T) {
	db := openAccountTestDB(t)
	repo := NewRepository(db)
	userID := insertAccountTestUser(t, db)
	subject := strconv.FormatInt(userID, 10)
	if err := repo.BindIdentity(context.Background(), userID, 0, "github", subject, userID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	svc := newOAuthTestService(t, repo)
	svc.httpClient.Transport = oauthTestTransport(func(req *http.Request) (*http.Response, error) {
		var body string
		switch req.URL.Host + req.URL.Path {
		case "github.com/login/oauth/access_token":
			body = `{"access_token":"provider-token"}`
		case "api.github.com/user":
			body = `{"id":` + subject + `,"login":"oauth-user"}`
		case "api.github.com/user/emails":
			body = `[]`
		default:
			t.Errorf("未预期的 OAuth 请求: %s", req.URL)
			body = `{}`
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	h := NewHandler(svc)
	engine := gin.New()
	engine.POST("/api/v1/auth/oauth/:provider/start", h.OAuthStart)
	engine.GET("/api/v1/auth/oauth/:provider/callback", h.OAuthCallback)
	engine.POST("/api/v1/auth/oauth/exchange", h.OAuthExchange)
	start := httptest.NewRecorder()
	engine.ServeHTTP(start, httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/github/start", nil))
	if start.Code != http.StatusOK {
		t.Fatalf("发起失败: %s", start.Body.String())
	}
	var payload struct {
		Data struct {
			AuthorizeURL string `json:"authorize_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(start.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	authorizeURL, err := url.Parse(payload.Data.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	cookies := start.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("浏览器绑定 Cookie 异常: %+v", cookies)
	}
	callback := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback?code=provider-code&state="+authorizeURL.Query().Get("state"), nil)
	req.AddCookie(cookies[0])
	engine.ServeHTTP(callback, req)
	if callback.Code != http.StatusFound {
		t.Fatalf("回调失败: %s", callback.Body.String())
	}
	for _, cookie := range callback.Result().Cookies() {
		if cookie.Name == oauthCookieName && cookie.MaxAge < 0 {
			t.Fatal("回调不得在兑换前删除绑定 Cookie")
		}
	}
	redirect, err := url.Parse(callback.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	code := redirect.Query().Get("code")
	if code == "" {
		t.Fatalf("回调缺少兑换码: %s", redirect)
	}
	for _, test := range []struct {
		cookie *http.Cookie
		status int
	}{
		{nil, http.StatusBadRequest},
		{&http.Cookie{Name: oauthCookieName, Value: "victim-browser"}, http.StatusBadRequest},
		{cookies[0], http.StatusOK},
		{cookies[0], http.StatusBadRequest},
	} {
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/exchange", strings.NewReader(`{"code":"`+code+`"}`))
		req.Header.Set("Content-Type", "application/json")
		if test.cookie != nil {
			req.AddCookie(test.cookie)
		}
		engine.ServeHTTP(recorder, req)
		if recorder.Code != test.status {
			t.Fatalf("兑换状态 = %d，预期 %d: %s", recorder.Code, test.status, recorder.Body.String())
		}
		if test.status == http.StatusOK {
			var login struct {
				Data loginData `json:"data"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &login); err != nil || login.Data.AccessToken == "" || login.Data.User.ID != subject {
				t.Fatalf("原浏览器兑换失败: %s %v", recorder.Body.String(), err)
			}
			cleared := recorder.Result().Cookies()
			if len(cleared) != 1 || cleared[0].MaxAge >= 0 {
				t.Fatal("兑换成功后应清除绑定 Cookie")
			}
		}
	}
}
