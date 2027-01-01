package discover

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

func TestSnapshotMissEmptyAndPublish(t *testing.T) {
	cache, server, _ := newTestCache(t)
	ctx := context.Background()

	ready, candidates, err := cache.ReadSnapshot(ctx)
	if err != nil || ready || len(candidates) != 0 {
		t.Fatalf("未初始化时 ready=%v candidates=%v err=%v", ready, candidates, err)
	}
	state, token, err := cache.AcquireMissLock(ctx)
	if err != nil || state != MissLockAcquired || token == "" {
		t.Fatalf("获取锁 state=%v token=%q err=%v", state, token, err)
	}
	if ok, err := cache.Publish(ctx, token, 0); err != nil || !ok {
		t.Fatalf("发布空快照 ok=%v err=%v", ok, err)
	}
	if server.Exists(RankKey()) || !server.Exists(ReadyKey()) || server.Exists(LockKey()) {
		t.Fatal("空快照应删除榜单、设置就绪标记并删除锁")
	}
	ready, candidates, err = cache.ReadSnapshot(ctx)
	if err != nil || !ready || len(candidates) != 0 {
		t.Fatalf("空榜单命中 ready=%v candidates=%v err=%v", ready, candidates, err)
	}
	before := server.TTL(ReadyKey())
	server.FastForward(time.Minute)
	if after := server.TTL(ReadyKey()); after >= before {
		t.Fatalf("读取不应续期: before=%s after=%s", before, after)
	}

	// 非空发布，包含 score=0 与同分按帖子 ID 倒序。
	refToken, acquired, err := cache.AcquireRefreshLock(ctx)
	if err != nil || !acquired || refToken == "" {
		t.Fatalf("获取刷新锁失败: %v", err)
	}
	token = refToken
	input := []Candidate{
		{PostID: 11, Score: 0},
		{PostID: 12, Score: 5},
		{PostID: 10, Score: 5},
	}
	if err := cache.WriteTemp(ctx, token, input); err != nil {
		t.Fatalf("写临时榜单失败: %v", err)
	}
	if ttl := server.TTL(TempKey(token)); ttl <= 0 || ttl > 30*time.Minute {
		t.Fatalf("临时榜单 TTL = %s", ttl)
	}
	if ok, err := cache.Publish(ctx, token, len(input)); err != nil || !ok {
		t.Fatalf("发布失败 ok=%v err=%v", ok, err)
	}
	if server.Exists(TempKey(token)) || server.Exists(LockKey()) {
		t.Fatal("发布后临时 Key 与锁应被删除")
	}
	ready, candidates, err = cache.ReadSnapshot(ctx)
	if err != nil || !ready || len(candidates) != 3 {
		t.Fatalf("读取快照 ready=%v candidates=%+v err=%v", ready, candidates, err)
	}
	want := []Candidate{{PostID: 12, Score: 5}, {PostID: 10, Score: 5}, {PostID: 11, Score: 0}}
	for i := range want {
		if candidates[i] != want[i] {
			t.Fatalf("候选[%d] = %+v, want %+v", i, candidates[i], want[i])
		}
	}
	for _, key := range []string{RankKey(), ReadyKey()} {
		if ttl := server.TTL(key); ttl <= 0 || ttl > 30*time.Minute {
			t.Fatalf("%s TTL = %s", key, ttl)
		}
	}
}

func TestPublishValidationWrongTokenAndCount(t *testing.T) {
	cache, server, _ := newTestCache(t)
	ctx := context.Background()

	_, token, err := cache.AcquireMissLock(ctx)
	if err != nil {
		t.Fatalf("获取锁失败: %v", err)
	}
	if err := cache.WriteTemp(ctx, token, []Candidate{{PostID: 1, Score: 1}, {PostID: 2, Score: 2}}); err != nil {
		t.Fatalf("写临时榜单失败: %v", err)
	}
	if ok, err := cache.Publish(ctx, "wrong", 2); err != nil || ok {
		t.Fatalf("错误 token 不应发布: ok=%v err=%v", ok, err)
	}
	if ok, err := cache.Publish(ctx, token, 3); err != nil || ok {
		t.Fatalf("条目数不符不应发布: ok=%v err=%v", ok, err)
	}
	if server.Exists(RankKey()) || server.Exists(ReadyKey()) {
		t.Fatal("发布失败不应创建正式 Key")
	}
	if lock, _ := server.Get(LockKey()); lock != token {
		t.Fatalf("发布失败不应删除锁: %q", lock)
	}
	if err := cache.ReleaseLock(ctx, token); err != nil || server.Exists(LockKey()) {
		t.Fatalf("释放锁失败: %v", err)
	}
	// 空快照刷新删除旧榜单。
	refToken, acquired, err := cache.AcquireRefreshLock(ctx)
	if err != nil || !acquired {
		t.Fatalf("获取刷新锁失败: %v", err)
	}
	if err := cache.WriteTemp(ctx, refToken, []Candidate{{PostID: 5, Score: 2}}); err != nil {
		t.Fatalf("写临时榜单失败: %v", err)
	}
	if ok, err := cache.Publish(ctx, refToken, 1); err != nil || !ok {
		t.Fatalf("发布非空榜单失败: ok=%v err=%v", ok, err)
	}
	refToken, acquired, err = cache.AcquireRefreshLock(ctx)
	if err != nil || !acquired {
		t.Fatalf("获取刷新锁失败: %v", err)
	}
	if ok, err := cache.Publish(ctx, refToken, 0); err != nil || !ok {
		t.Fatalf("发布空榜单失败: ok=%v err=%v", ok, err)
	}
	if server.Exists(RankKey()) || !server.Exists(ReadyKey()) {
		t.Fatal("空快照应删除旧榜单并保留就绪标记")
	}
}

func TestReadSnapshotSkipsInvalidMembersAndScores(t *testing.T) {
	cache, server, client := newTestCache(t)
	ctx := context.Background()
	if err := server.Set(ReadyKey(), "1"); err != nil {
		t.Fatalf("设置就绪标记失败: %v", err)
	}
	if err := client.ZAdd(ctx, RankKey(),
		redis.Z{Score: 5, Member: "bad"},
		redis.Z{Score: 1.5, Member: FormatMember(8)},
		redis.Z{Score: -1, Member: FormatMember(9)},
		redis.Z{Score: 3, Member: FormatMember(7)},
	).Err(); err != nil {
		t.Fatalf("写入测试榜单失败: %v", err)
	}
	ready, got, err := cache.ReadSnapshot(ctx)
	if err != nil || !ready || len(got) != 1 || got[0] != (Candidate{PostID: 7, Score: 3}) {
		t.Fatalf("非法成员过滤异常: ready=%v got=%+v err=%v", ready, got, err)
	}
}

func TestAcquireLockStatesAndRefreshLock(t *testing.T) {
	cache, server, _ := newTestCache(t)
	ctx := context.Background()

	if err := server.Set(ReadyKey(), "1"); err != nil {
		t.Fatalf("设置就绪标记失败: %v", err)
	}
	if state, _, err := cache.AcquireMissLock(ctx); err != nil || state != MissLockReady {
		t.Fatalf("已就绪时 state=%v err=%v", state, err)
	}
	token, acquired, err := cache.AcquireRefreshLock(ctx)
	if err != nil || !acquired || token == "" {
		t.Fatalf("刷新锁应忽略就绪标记: token=%q acquired=%v err=%v", token, acquired, err)
	}
	if _, acquired, err := cache.AcquireRefreshLock(ctx); err != nil || acquired {
		t.Fatalf("锁占用时第二次获取应失败: acquired=%v err=%v", acquired, err)
	}
	if ttl := server.TTL(LockKey()); ttl <= 0 || ttl > 10*time.Second {
		t.Fatalf("锁 TTL = %s", ttl)
	}
	if err := cache.ReleaseLock(ctx, "wrong"); err != nil || !server.Exists(LockKey()) {
		t.Fatalf("错误 token 不应删除锁: %v", err)
	}
	if err := cache.ReleaseLock(ctx, token); err != nil || server.Exists(LockKey()) {
		t.Fatalf("释放锁失败: %v", err)
	}
	// 未就绪时抢锁成功，第二次 Busy。
	server.Del(ReadyKey())
	state, _, err := cache.AcquireMissLock(ctx)
	if err != nil || state != MissLockAcquired {
		t.Fatalf("抢锁失败: state=%v err=%v", state, err)
	}
	if state, _, err := cache.AcquireMissLock(ctx); err != nil || state != MissLockBusy {
		t.Fatalf("锁占用时应 Busy: state=%v err=%v", state, err)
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
