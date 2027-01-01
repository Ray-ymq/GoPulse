package search

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestCache(t *testing.T) (*Cache, *miniredis.Miniredis, *redis.Client) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return NewCache(client, 30*time.Minute, 10*time.Second), server, client
}

func TestHotSnapshotMissEmptyAndPublish(t *testing.T) {
	cache, server, _ := newTestCache(t)
	ctx := context.Background()

	ready, terms, err := cache.ReadSnapshot(ctx)
	if err != nil || ready || len(terms) != 0 {
		t.Fatalf("未初始化时 ready=%v terms=%v err=%v", ready, terms, err)
	}
	state, token, err := cache.AcquireMissLock(ctx)
	if err != nil || state != MissLockAcquired || token == "" {
		t.Fatalf("获取锁 state=%v token=%q err=%v", state, token, err)
	}
	if ok, err := cache.Publish(ctx, token, 0); err != nil || !ok {
		t.Fatalf("发布空榜单 ok=%v err=%v", ok, err)
	}
	if server.Exists(RankKey()) || !server.Exists(ReadyKey()) || server.Exists(LockKey()) {
		t.Fatal("空快照应删除榜单、设置就绪标记并删除锁")
	}
	ready, terms, err = cache.ReadSnapshot(ctx)
	if err != nil || !ready || len(terms) != 0 {
		t.Fatalf("空榜单命中 ready=%v terms=%v err=%v", ready, terms, err)
	}
	before := server.TTL(ReadyKey())
	server.FastForward(time.Minute)
	if after := server.TTL(ReadyKey()); after >= before {
		t.Fatalf("读取不应续期: before=%s after=%s", before, after)
	}

	// 非空发布。
	refToken, acquired, err := cache.AcquireRefreshLock(ctx)
	if err != nil || !acquired || refToken == "" {
		t.Fatalf("获取刷新锁 err=%v", err)
	}
	token = refToken
	input := []HotTerm{{Keyword: "go", SearchCount: 5}, {Keyword: "rust", SearchCount: 3}}
	if err := cache.WriteTemp(ctx, token, input); err != nil {
		t.Fatalf("写临时榜单失败: %v", err)
	}
	if ok, err := cache.Publish(ctx, token, len(input)); err != nil || !ok {
		t.Fatalf("发布失败 ok=%v err=%v", ok, err)
	}
	if server.Exists(TempKey(token)) || server.Exists(LockKey()) {
		t.Fatal("发布后临时 Key 与锁应被删除")
	}
	ready, terms, err = cache.ReadSnapshot(ctx)
	if err != nil || !ready || len(terms) != 2 || terms[0].Keyword != "go" || terms[0].SearchCount != 5 {
		t.Fatalf("读取快照 ready=%v terms=%+v err=%v", ready, terms, err)
	}
}

func TestHotSnapshotPublishValidationAndLock(t *testing.T) {
	cache, server, client := newTestCache(t)
	ctx := context.Background()

	_, token, err := cache.AcquireMissLock(ctx)
	if err != nil {
		t.Fatalf("获取锁失败: %v", err)
	}
	if err := cache.WriteTemp(ctx, token, []HotTerm{{Keyword: "go", SearchCount: 2}, {Keyword: "rust", SearchCount: 1}}); err != nil {
		t.Fatalf("写临时榜单失败: %v", err)
	}
	if ok, err := cache.Publish(ctx, "wrong-token", 2); err != nil || ok {
		t.Fatalf("错误 token 不应发布: ok=%v err=%v", ok, err)
	}
	if ok, err := cache.Publish(ctx, token, 3); err != nil || ok {
		t.Fatalf("条目数不符不应发布: ok=%v err=%v", ok, err)
	}
	if server.Exists(RankKey()) || server.Exists(ReadyKey()) {
		t.Fatal("发布失败不应创建正式榜单或就绪标记")
	}
	if lock, _ := server.Get(LockKey()); lock != token {
		t.Fatalf("发布失败不应删除锁: %q", lock)
	}
	if err := cache.ReleaseLock(ctx, "wrong"); err != nil {
		t.Fatalf("释放错误 token 失败: %v", err)
	}
	if !server.Exists(LockKey()) {
		t.Fatal("错误 token 不应删除锁")
	}
	if err := cache.ReleaseLock(ctx, token); err != nil || server.Exists(LockKey()) {
		t.Fatalf("释放锁失败: %v", err)
	}
	if state, _, err := cache.AcquireMissLock(ctx); err != nil || state != MissLockAcquired {
		t.Fatalf("释放后可重新获取: state=%v err=%v", state, err)
	}
	// 就绪标记存在时返回 Ready。
	if err := server.Set(ReadyKey(), "1"); err != nil {
		t.Fatalf("设置就绪标记失败: %v", err)
	}
	if state, _, err := cache.AcquireMissLock(ctx); err != nil || state != MissLockReady {
		t.Fatalf("已就绪时 state=%v err=%v", state, err)
	}
	// 非法成员与分数被跳过。
	if err := client.ZAdd(ctx, RankKey(),
		redis.Z{Score: 5, Member: "ok"},
		redis.Z{Score: 0, Member: "zero"},
		redis.Z{Score: 2.5, Member: "float"},
		redis.Z{Score: 1, Member: ""},
	).Err(); err != nil {
		t.Fatalf("写入测试榜单失败: %v", err)
	}
	_, terms, err := cache.ReadSnapshot(ctx)
	if err != nil || len(terms) != 1 || terms[0].Keyword != "ok" || terms[0].SearchCount != 5 {
		t.Fatalf("非法成员过滤异常: terms=%+v err=%v", terms, err)
	}
}

func TestDedupeKeyAndSetNX(t *testing.T) {
	cache, server, _ := newTestCache(t)
	ctx := context.Background()
	key := DedupeKey("user:1", "gopulse")
	if key != "search:term:dedupe:user:1:"+KeywordHash("gopulse") {
		t.Fatalf("DedupeKey = %q", key)
	}
	acquired, err := cache.AcquireDedupe(ctx, "user:1", "gopulse", 10*time.Minute)
	if err != nil || !acquired {
		t.Fatalf("首次抢占 acquired=%v err=%v", acquired, err)
	}
	if ttl := server.TTL(key); ttl <= 0 || ttl > 10*time.Minute {
		t.Fatalf("去重 Key TTL = %s", ttl)
	}
	acquired, err = cache.AcquireDedupe(ctx, "user:1", "gopulse", 10*time.Minute)
	if err != nil || acquired {
		t.Fatalf("窗口内第二次应失败: acquired=%v err=%v", acquired, err)
	}
	acquired, err = cache.AcquireDedupe(ctx, "ip:1.2.3.4", "gopulse", 10*time.Minute)
	if err != nil || !acquired {
		t.Fatalf("不同主体应可抢占: acquired=%v err=%v", acquired, err)
	}
}

func TestCacheRedisError(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	cache := NewCache(client, 30*time.Minute, 10*time.Second)
	server.Close()
	if _, _, err := cache.ReadSnapshot(context.Background()); err == nil {
		t.Fatal("Redis 不可用时应返回错误")
	}
	_ = client.Close()
}
