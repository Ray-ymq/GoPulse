package auth

import (
	"context"
	"testing"
	"time"
)

func TestRateLimiterAllowsUpToLimit(t *testing.T) {
	server, client := newTestRedis(t)
	limiter := NewRateLimiter(client, time.Minute)
	ctx := context.Background()
	key := RegisterIPKey("203.0.113.7")

	for i := 1; i <= 3; i++ {
		decision, err := limiter.Allow(ctx, key, 3)
		if err != nil {
			t.Fatalf("第 %d 次计数失败: %v", i, err)
		}
		if !decision.Allowed {
			t.Fatalf("第 %d 次请求不应被限流", i)
		}
		if decision.RetryAfter <= 0 || decision.RetryAfter > time.Minute {
			t.Fatalf("第 %d 次剩余窗口 = %s，应在 (0, 1m] 内", i, decision.RetryAfter)
		}
	}

	decision, err := limiter.Allow(ctx, key, 3)
	if err != nil {
		t.Fatalf("第 4 次计数失败: %v", err)
	}
	if decision.Allowed {
		t.Fatal("超过配额应被限流")
	}
	if decision.RetryAfter <= 0 || decision.RetryAfter > time.Minute {
		t.Fatalf("超限时剩余窗口 = %s，应在 (0, 1m] 内", decision.RetryAfter)
	}
	if got, err := server.Get(key); err != nil || got != "4" {
		t.Errorf("计数 = %q, err = %v, want 4", got, err)
	}
}

func TestRateLimiterWindowDoesNotExtend(t *testing.T) {
	server, client := newTestRedis(t)
	limiter := NewRateLimiter(client, time.Minute)
	ctx := context.Background()
	key := LoginIPKey("198.51.100.9")

	if _, err := limiter.Allow(ctx, key, 10); err != nil {
		t.Fatalf("计数失败: %v", err)
	}
	if ttl := server.TTL(key); ttl != time.Minute {
		t.Fatalf("首次计数 TTL = %s, want 1m", ttl)
	}

	server.FastForward(40 * time.Second)
	decision, err := limiter.Allow(ctx, key, 10)
	if err != nil {
		t.Fatalf("计数失败: %v", err)
	}
	if ttl := server.TTL(key); ttl != 20*time.Second {
		t.Fatalf("后续计数不应延长窗口，TTL = %s, want 20s", ttl)
	}
	if decision.RetryAfter > 20*time.Second {
		t.Errorf("RetryAfter = %s，不应超过窗口剩余时间", decision.RetryAfter)
	}
}

func TestRateLimiterResetsAfterWindow(t *testing.T) {
	server, client := newTestRedis(t)
	limiter := NewRateLimiter(client, time.Minute)
	ctx := context.Background()
	key := LoginUsernameKey("alice")

	if _, err := limiter.Allow(ctx, key, 1); err != nil {
		t.Fatalf("计数失败: %v", err)
	}
	decision, err := limiter.Allow(ctx, key, 1)
	if err != nil {
		t.Fatalf("计数失败: %v", err)
	}
	if decision.Allowed {
		t.Fatal("超过配额应被限流")
	}

	server.FastForward(time.Minute)
	decision, err = limiter.Allow(ctx, key, 1)
	if err != nil {
		t.Fatalf("计数失败: %v", err)
	}
	if !decision.Allowed {
		t.Fatal("窗口到期后应重新计数并放行")
	}
}

func TestRateLimiterIsolatesDimensions(t *testing.T) {
	_, client := newTestRedis(t)
	limiter := NewRateLimiter(client, time.Minute)
	ctx := context.Background()

	if _, err := limiter.Allow(ctx, LoginUsernameKey("bob"), 1); err != nil {
		t.Fatalf("计数失败: %v", err)
	}
	// 不同 IP、不同用户名各自计数。
	for _, key := range []string{LoginIPKey("10.0.0.1"), LoginIPKey("10.0.0.2"), LoginUsernameKey("carol")} {
		decision, err := limiter.Allow(ctx, key, 1)
		if err != nil {
			t.Fatalf("计数失败: %v", err)
		}
		if !decision.Allowed {
			t.Fatalf("%s 不应受其他维度影响", key)
		}
	}
}

func TestRateLimiterRejectsInvalidLimit(t *testing.T) {
	_, client := newTestRedis(t)
	limiter := NewRateLimiter(client, time.Minute)
	if _, err := limiter.Allow(context.Background(), LoginIPKey("10.0.0.1"), 0); err == nil {
		t.Fatal("上限为 0 时应返回错误")
	}
}

func TestRateLimiterReportsRedisFailure(t *testing.T) {
	_, client := newTestRedis(t)
	limiter := NewRateLimiter(client, time.Minute)
	_ = client.Close()

	if _, err := limiter.Allow(context.Background(), LoginIPKey("10.0.0.1"), 5); err == nil {
		t.Fatal("Redis 不可用时应返回错误，不能跳过限流")
	}
}
