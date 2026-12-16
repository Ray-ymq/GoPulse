package auth

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return server, client
}

func TestSessionLifecycle(t *testing.T) {
	server, client := newTestRedis(t)
	store := NewSessionStore(client)
	ctx := context.Background()

	expiresAt := time.Now().Add(time.Hour).Truncate(time.Second)
	if err := store.Create(ctx, 12, "jti-1", expiresAt); err != nil {
		t.Fatalf("写入 session 失败: %v", err)
	}

	key := "session:12:jti-1"
	if got, err := server.Get(key); err != nil || got != "1" {
		t.Errorf("session 值 = %q, err = %v, want 1", got, err)
	}
	if ttl := server.TTL(key); ttl <= 0 || ttl > time.Hour {
		t.Errorf("session TTL = %s, 应在 (0, 1h] 内", ttl)
	}

	exists, err := store.Exists(ctx, 12, "jti-1")
	if err != nil {
		t.Fatalf("读取 session 失败: %v", err)
	}
	if !exists {
		t.Fatal("session 应存在")
	}

	// 读取不延长 TTL。
	server.FastForward(30 * time.Minute)
	before := server.TTL(key)
	if _, err := store.Exists(ctx, 12, "jti-1"); err != nil {
		t.Fatalf("读取 session 失败: %v", err)
	}
	if after := server.TTL(key); after != before {
		t.Errorf("读取后 TTL 由 %s 变为 %s，不应续期", before, after)
	}

	// 同一用户的不同 Token 互不影响。
	if err := store.Create(ctx, 12, "jti-2", expiresAt); err != nil {
		t.Fatalf("写入第二个 session 失败: %v", err)
	}
	if err := store.Delete(ctx, 12, "jti-1"); err != nil {
		t.Fatalf("删除 session 失败: %v", err)
	}
	exists, err = store.Exists(ctx, 12, "jti-1")
	if err != nil {
		t.Fatalf("读取 session 失败: %v", err)
	}
	if exists {
		t.Error("已删除的 session 仍存在")
	}
	exists, err = store.Exists(ctx, 12, "jti-2")
	if err != nil {
		t.Fatalf("读取 session 失败: %v", err)
	}
	if !exists {
		t.Error("其他 Token 的 session 不应被删除")
	}

	// Key 不存在时删除同样成功。
	if err := store.Delete(ctx, 12, "jti-1"); err != nil {
		t.Fatalf("重复删除应成功: %v", err)
	}
}

func TestSessionExpiresWithToken(t *testing.T) {
	server, client := newTestRedis(t)
	store := NewSessionStore(client)
	ctx := context.Background()

	if err := store.Create(ctx, 3, "jti", time.Now().Add(time.Minute).Truncate(time.Second)); err != nil {
		t.Fatalf("写入 session 失败: %v", err)
	}

	server.FastForward(2 * time.Minute)

	exists, err := store.Exists(ctx, 3, "jti")
	if err != nil {
		t.Fatalf("读取 session 失败: %v", err)
	}
	if exists {
		t.Error("过期后 session 应不存在")
	}
}

func TestSessionReportsRedisFailure(t *testing.T) {
	_, client := newTestRedis(t)
	store := NewSessionStore(client)
	ctx := context.Background()

	_ = client.Close()

	if _, err := store.Exists(ctx, 1, "jti"); err == nil {
		t.Error("Redis 不可用时读取 session 应返回错误")
	}
	if err := store.Create(ctx, 1, "jti", time.Now().Add(time.Minute)); err == nil {
		t.Error("Redis 不可用时写入 session 应返回错误")
	}
	if err := store.Delete(ctx, 1, "jti"); err == nil {
		t.Error("Redis 不可用时删除 session 应返回错误")
	}
}
