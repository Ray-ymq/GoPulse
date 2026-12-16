package middleware

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/response"
)

func rateLimitEngine(limiter *auth.RateLimiter, key func(string) string, limit int) (*gin.Engine, *int) {
	called := 0
	engine := gin.New()
	// 与路由初始化一致：默认禁用可信代理，只使用直接连接的对端 IP。
	if err := engine.SetTrustedProxies(nil); err != nil {
		panic(err)
	}
	engine.GET("/login", IPRateLimit(limiter, key, limit), func(c *gin.Context) {
		called++
		c.Status(http.StatusOK)
	})
	return engine, &called
}

func TestIPRateLimitAllowsWithinQuota(t *testing.T) {
	_, client := newRedisClient(t)
	limiter := auth.NewRateLimiter(client, time.Minute)
	engine, called := rateLimitEngine(limiter, auth.LoginIPKey, 2)

	for i := 0; i < 2; i++ {
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/login", nil)
		req.RemoteAddr = "192.0.2.10:54321"
		engine.ServeHTTP(recorder, req)

		if recorder.Code != http.StatusOK {
			t.Fatalf("第 %d 次请求状态码 = %d, want 200", i+1, recorder.Code)
		}
	}
	if *called != 2 {
		t.Fatalf("处理器执行 %d 次, want 2", *called)
	}
}

func TestIPRateLimitRejectsOverQuota(t *testing.T) {
	_, client := newRedisClient(t)
	limiter := auth.NewRateLimiter(client, time.Minute)
	engine, called := rateLimitEngine(limiter, auth.RegisterIPKey, 1)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	req.RemoteAddr = "192.0.2.11:54321"
	engine.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("首次请求状态码 = %d, want 200", recorder.Code)
	}

	recorder = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/login", nil)
	req.RemoteAddr = "192.0.2.11:12345"
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusTooManyRequests {
		t.Fatalf("状态码 = %d, want 429", recorder.Code)
	}
	if *called != 1 {
		t.Fatalf("处理器执行 %d 次, want 1", *called)
	}

	header := recorder.Header().Get(response.HeaderRetryAfter)
	seconds, err := strconv.Atoi(header)
	if err != nil {
		t.Fatalf("Retry-After = %q，不是整数", header)
	}
	if seconds < 1 || seconds > 60 {
		t.Errorf("Retry-After = %d，应在 1-60 之间", seconds)
	}
}

func TestIPRateLimitIgnoresForwardedHeaders(t *testing.T) {
	_, client := newRedisClient(t)
	limiter := auth.NewRateLimiter(client, time.Minute)
	engine, called := rateLimitEngine(limiter, auth.LoginIPKey, 1)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	req.RemoteAddr = "192.0.2.12:54321"
	req.Header.Set("X-Forwarded-For", "203.0.113.1")
	req.Header.Set("X-Real-IP", "203.0.113.2")
	engine.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("首次请求状态码 = %d, want 200", recorder.Code)
	}

	// 伪造不同的转发头不能绕过同一对端 IP 的计数。
	recorder = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/login", nil)
	req.RemoteAddr = "192.0.2.12:54321"
	req.Header.Set("X-Forwarded-For", "203.0.113.99")
	req.Header.Set("X-Real-IP", "203.0.113.98")
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusTooManyRequests {
		t.Fatalf("状态码 = %d, want 429", recorder.Code)
	}
	if *called != 1 {
		t.Fatalf("处理器执行 %d 次, want 1", *called)
	}
}

func TestIPRateLimitNormalizesForwardedIPs(t *testing.T) {
	sources := []struct {
		name      string
		addresses []string
	}{
		{"IPv6", []string{"2001:db8::1", "2001:0db8:0:0:0:0:0:1", "2001:DB8::1"}},
		{"IPv4Mapped", []string{"203.0.113.1", "::ffff:203.0.113.1", "0:0:0:0:0:ffff:cb00:7101"}},
	}
	keys := map[string]func(string) string{
		"register": auth.RegisterIPKey,
		"login":    auth.LoginIPKey,
	}
	for name, key := range keys {
		for _, header := range []string{"X-Forwarded-For", "X-Real-IP"} {
			for _, source := range sources {
				t.Run(name+"/"+header+"/"+source.name, func(t *testing.T) {
					_, client := newRedisClient(t)
					limiter := auth.NewRateLimiter(client, time.Minute)
					engine, called := rateLimitEngine(limiter, key, 1)
					if err := engine.SetTrustedProxies([]string{"192.0.2.1"}); err != nil {
						t.Fatalf("设置可信代理失败: %v", err)
					}

					addresses := append(append([]string{}, source.addresses...), "203.0.113.2")
					for i, address := range addresses {
						recorder := httptest.NewRecorder()
						req := httptest.NewRequest(http.MethodGet, "/login", nil)
						req.RemoteAddr = "192.0.2.1:54321"
						req.Header.Set(header, address)
						engine.ServeHTTP(recorder, req)

						want := http.StatusTooManyRequests
						if i == 0 || i == len(addresses)-1 {
							want = http.StatusOK
						}
						if recorder.Code != want {
							t.Errorf("来源 IP %q 的状态码 = %d, want %d", address, recorder.Code, want)
						}
					}
					if *called != 2 {
						t.Fatalf("处理器执行 %d 次, want 2", *called)
					}
				})
			}
		}
	}
}

func TestIPRateLimitReportsRedisFailure(t *testing.T) {
	_, client := newRedisClient(t)
	limiter := auth.NewRateLimiter(client, time.Minute)
	_ = client.Close()
	engine, called := rateLimitEngine(limiter, auth.LoginIPKey, 5)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	req.RemoteAddr = "192.0.2.13:54321"
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d, want 503", recorder.Code)
	}
	if *called != 0 {
		t.Fatal("Redis 不可用时不应继续处理，也不能跳过限流")
	}
}
