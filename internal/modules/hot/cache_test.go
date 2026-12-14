package hot

import (
	"context"
	"errors"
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

func TestReadSnapshotMissAndEmptySnapshot(t *testing.T) {
	cache, server, client := newTestCache(t)
	ctx := context.Background()

	ready, candidates, err := cache.ReadSnapshot(ctx)
	if err != nil || ready || len(candidates) != 0 {
		t.Fatalf("未初始化时 ready=%v candidates=%v err=%v", ready, candidates, err)
	}

	state, token, err := cache.AcquireMissLock(ctx)
	if err != nil || state != MissLockAcquired || token == "" {
		t.Fatalf("获取锁 state=%v token=%q err=%v", state, token, err)
	}
	published, err := cache.Publish(ctx, token, 0)
	if err != nil || !published {
		t.Fatalf("发布空榜单 published=%v err=%v", published, err)
	}
	if server.Exists(RankKey()) {
		t.Fatal("空快照不应创建正式榜单")
	}
	if !server.Exists(ReadyKey()) {
		t.Fatal("空快照应设置就绪标记")
	}
	if server.Exists(LockKey()) {
		t.Fatal("发布成功后锁应被删除")
	}
	if ttl := server.TTL(ReadyKey()); ttl <= 0 || ttl > 30*time.Minute {
		t.Fatalf("就绪标记 TTL = %s, 应在 (0, 30m] 内", ttl)
	}

	ready, candidates, err = cache.ReadSnapshot(ctx)
	if err != nil || !ready || len(candidates) != 0 {
		t.Fatalf("空榜单命中 ready=%v candidates=%v err=%v", ready, candidates, err)
	}
	// 读取不续期。
	before := server.TTL(ReadyKey())
	server.FastForward(time.Minute)
	after := server.TTL(ReadyKey())
	if after >= before {
		t.Fatalf("读取不应续期: before=%s after=%s", before, after)
	}
	_ = client
}

func TestPublishSnapshotReplacesAndSetsTTL(t *testing.T) {
	cache, server, client := newTestCache(t)
	ctx := context.Background()

	state, token, err := cache.AcquireMissLock(ctx)
	if err != nil || state != MissLockAcquired {
		t.Fatalf("获取锁 state=%v err=%v", state, err)
	}
	candidates := []Candidate{
		{PostID: 11, Score: 1.5},
		{PostID: 12, Score: 3.25},
		{PostID: 10, Score: 3.25},
	}
	if err := cache.WriteTemp(ctx, token, candidates); err != nil {
		t.Fatalf("写临时榜单失败: %v", err)
	}
	if ttl := server.TTL(TempKey(token)); ttl <= 0 || ttl > 30*time.Minute {
		t.Fatalf("临时榜单 TTL = %s", ttl)
	}
	published, err := cache.Publish(ctx, token, len(candidates))
	if err != nil || !published {
		t.Fatalf("发布失败 published=%v err=%v", published, err)
	}
	if server.Exists(TempKey(token)) {
		t.Fatal("发布后临时 Key 应被 RENAME 消耗")
	}
	if server.Exists(LockKey()) {
		t.Fatal("发布后锁应被删除")
	}
	if !server.Exists(RankKey()) || !server.Exists(ReadyKey()) {
		t.Fatal("正式榜单与就绪标记应存在")
	}
	for _, key := range []string{RankKey(), ReadyKey()} {
		if ttl := server.TTL(key); ttl <= 0 || ttl > 30*time.Minute {
			t.Fatalf("%s TTL = %s", key, ttl)
		}
	}

	ready, got, err := cache.ReadSnapshot(ctx)
	if err != nil || !ready {
		t.Fatalf("读取快照 ready=%v err=%v", ready, err)
	}
	// score 倒序，同分按 member 字典序倒序（帖子 ID 12 大于 10）。
	want := []Candidate{{PostID: 12, Score: 3.25}, {PostID: 10, Score: 3.25}, {PostID: 11, Score: 1.5}}
	if len(got) != len(want) {
		t.Fatalf("候选数 = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("候选[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if score, err := client.ZScore(ctx, RankKey(), FormatMember(12)).Result(); err != nil || score != 3.25 {
		t.Fatalf("score = %v err=%v", score, err)
	}
}

func TestPublishWrongTokenDoesNotModifySnapshot(t *testing.T) {
	cache, server, _ := newTestCache(t)
	ctx := context.Background()

	// 先发布一份正式快照。
	_, token, err := cache.AcquireMissLock(ctx)
	if err != nil {
		t.Fatalf("获取锁失败: %v", err)
	}
	if err := cache.WriteTemp(ctx, token, []Candidate{{PostID: 1, Score: 1}}); err != nil {
		t.Fatalf("写临时榜单失败: %v", err)
	}
	if ok, err := cache.Publish(ctx, token, 1); err != nil || !ok {
		t.Fatalf("初始发布 ok=%v err=%v", ok, err)
	}

	// 定时刷新持有新锁，但旧 token 发布必须失败。
	refreshToken, acquired, err := cache.AcquireRefreshLock(ctx)
	if err != nil || !acquired {
		t.Fatalf("获取刷新锁 err=%v acquired=%v", err, acquired)
	}
	if err := cache.WriteTemp(ctx, "old-token", []Candidate{{PostID: 999, Score: 99}}); err != nil {
		t.Fatalf("写旧临时榜单失败: %v", err)
	}
	published, err := cache.Publish(ctx, "old-token", 1)
	if err != nil || published {
		t.Fatalf("错误 token 不应发布: published=%v err=%v", published, err)
	}
	ready, got, err := cache.ReadSnapshot(ctx)
	if err != nil || !ready || len(got) != 1 || got[0].PostID != 1 {
		t.Fatalf("错误 token 改写了榜单: ready=%v got=%+v err=%v", ready, got, err)
	}
	if lock, _ := server.Get(LockKey()); lock != refreshToken {
		t.Fatalf("错误 token 不应删除他人锁: lock=%q want=%q", lock, refreshToken)
	}
	// 错 token 的临时 Key 由构建者清理。
	if err := cache.DeleteTemp(ctx, "old-token"); err != nil {
		t.Fatalf("清理临时榜单失败: %v", err)
	}
	if server.Exists(TempKey("old-token")) {
		t.Fatal("临时 Key 应被清理")
	}
}

func TestAcquireMissLockStatesAndRelease(t *testing.T) {
	cache, server, _ := newTestCache(t)
	ctx := context.Background()

	_, token, err := cache.AcquireMissLock(ctx)
	if err != nil {
		t.Fatalf("获取锁失败: %v", err)
	}
	if state, _, err := cache.AcquireMissLock(ctx); err != nil || state != MissLockBusy {
		t.Fatalf("锁被占用时 state=%v err=%v, want Busy", state, err)
	}
	// 只删除匹配的 token。
	if err := cache.ReleaseLock(ctx, "wrong"); err != nil {
		t.Fatalf("释放错误 token 失败: %v", err)
	}
	if !server.Exists(LockKey()) {
		t.Fatal("错误 token 不应删除锁")
	}
	if err := cache.ReleaseLock(ctx, token); err != nil {
		t.Fatalf("释放锁失败: %v", err)
	}
	if server.Exists(LockKey()) {
		t.Fatal("匹配 token 应删除锁")
	}

	// 就绪标记存在时返回 Ready，不获取锁。
	if _, _, err := cache.AcquireRefreshLock(ctx); err != nil {
		t.Fatalf("获取刷新锁失败: %v", err)
	}
	// 直接设置就绪标记模拟其他构建者刚发布。
	if err := server.Set(ReadyKey(), "1"); err != nil {
		t.Fatalf("设置就绪标记失败: %v", err)
	}
	state, _, err := cache.AcquireMissLock(ctx)
	if err != nil || state != MissLockReady {
		t.Fatalf("已就绪时 state=%v err=%v, want Ready", state, err)
	}
}

func TestRefreshLockIgnoreReadyAndBusy(t *testing.T) {
	cache, server, _ := newTestCache(t)
	ctx := context.Background()

	if err := server.Set(ReadyKey(), "1"); err != nil {
		t.Fatalf("设置就绪标记失败: %v", err)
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
	if err := cache.ReleaseLock(ctx, token); err != nil {
		t.Fatalf("释放锁失败: %v", err)
	}
	if _, acquired, err := cache.AcquireRefreshLock(ctx); err != nil || !acquired {
		t.Fatalf("释放后应可重新获取: acquired=%v err=%v", acquired, err)
	}
}

func TestEmptyRefreshPublishDeletesRank(t *testing.T) {
	cache, server, _ := newTestCache(t)
	ctx := context.Background()

	token, acquired, err := cache.AcquireRefreshLock(ctx)
	if err != nil || !acquired {
		t.Fatalf("获取刷新锁失败: token=%q err=%v", token, err)
	}
	if err := cache.WriteTemp(ctx, token, []Candidate{{PostID: 5, Score: 2}}); err != nil {
		t.Fatalf("写临时榜单失败: %v", err)
	}
	if ok, err := cache.Publish(ctx, token, 1); err != nil || !ok {
		t.Fatalf("发布非空榜单失败: ok=%v err=%v", ok, err)
	}
	// 再次刷新得到空快照：不写临时 Key，发布应删除旧榜单但保留就绪标记。
	token, acquired, err = cache.AcquireRefreshLock(ctx)
	if err != nil || !acquired {
		t.Fatalf("获取刷新锁失败: token=%q err=%v", token, err)
	}
	if ok, err := cache.Publish(ctx, token, 0); err != nil || !ok {
		t.Fatalf("发布空榜单失败: ok=%v err=%v", ok, err)
	}
	if server.Exists(RankKey()) {
		t.Fatal("空快照应删除旧榜单")
	}
	if !server.Exists(ReadyKey()) {
		t.Fatal("空快照应保留就绪标记")
	}
	ready, got, err := cache.ReadSnapshot(ctx)
	if err != nil || !ready || len(got) != 0 {
		t.Fatalf("删除后读取 ready=%v got=%+v err=%v", ready, got, err)
	}
}

func TestPublishExpiredTempDoesNotPublishEmptySnapshot(t *testing.T) {
	_, server, client := newTestCache(t)
	cache := NewCache(client, 2*time.Second, 10*time.Second)
	ctx := context.Background()
	_, token, err := cache.AcquireMissLock(ctx)
	if err != nil {
		t.Fatalf("获取锁失败: %v", err)
	}
	candidates := []Candidate{{PostID: 1, Score: 1}}
	if err := cache.WriteTemp(ctx, token, candidates); err != nil {
		t.Fatalf("写临时榜单失败: %v", err)
	}
	server.FastForward(2 * time.Second)
	if server.Exists(TempKey(token)) || !server.Exists(LockKey()) {
		t.Fatal("临时榜单应已过期，构建锁应仍有效")
	}
	published, err := cache.Publish(ctx, token, 1)
	if err != nil || published {
		t.Fatalf("临时榜单过期后不应发布: published=%v err=%v", published, err)
	}
	if server.Exists(RankKey()) || server.Exists(ReadyKey()) {
		t.Fatal("发布失败不应创建正式榜单或就绪标记")
	}
	if lock, _ := server.Get(LockKey()); lock != token {
		t.Fatalf("发布失败不应删除构建锁: lock=%q want=%q", lock, token)
	}
}

func TestPublishIncompleteTempDoesNotModifySnapshot(t *testing.T) {
	for _, removeAll := range []bool{true, false} {
		name := "条目不足"
		if removeAll {
			name = "临时榜单缺失"
		}
		t.Run(name, func(t *testing.T) {
			cache, server, client := newTestCache(t)
			ctx := context.Background()
			original := []Candidate{{PostID: 1, Score: 1}}
			_, token, err := cache.AcquireMissLock(ctx)
			if err != nil {
				t.Fatalf("获取锁失败: %v", err)
			}
			if err := cache.WriteTemp(ctx, token, original); err != nil {
				t.Fatalf("写原始榜单失败: %v", err)
			}
			if ok, err := cache.Publish(ctx, token, len(original)); err != nil || !ok {
				t.Fatalf("发布原始榜单失败: published=%v err=%v", ok, err)
			}
			token, acquired, err := cache.AcquireRefreshLock(ctx)
			if err != nil || !acquired {
				t.Fatalf("获取刷新锁失败: acquired=%v err=%v", acquired, err)
			}
			candidates := []Candidate{{PostID: 2, Score: 2}, {PostID: 3, Score: 3}}
			if err := cache.WriteTemp(ctx, token, candidates); err != nil {
				t.Fatalf("写临时榜单失败: %v", err)
			}
			if removeAll {
				server.Del(TempKey(token))
			} else if err := client.ZRem(ctx, TempKey(token), FormatMember(3)).Err(); err != nil {
				t.Fatalf("移除临时条目失败: %v", err)
			}
			rankTTL, readyTTL := server.TTL(RankKey()), server.TTL(ReadyKey())
			if ok, err := cache.Publish(ctx, token, len(candidates)); err != nil || ok {
				t.Fatalf("临时榜单不完整时不应发布: published=%v err=%v", ok, err)
			}
			ready, got, err := cache.ReadSnapshot(ctx)
			if err != nil || !ready || len(got) != 1 || got[0] != original[0] {
				t.Fatalf("发布失败不应修改旧快照: ready=%v candidates=%v err=%v", ready, got, err)
			}
			if server.TTL(RankKey()) != rankTTL || server.TTL(ReadyKey()) != readyTTL {
				t.Fatal("发布失败不应修改正式榜单或就绪标记的 TTL")
			}
			if lock, _ := server.Get(LockKey()); lock != token {
				t.Fatalf("发布失败不应删除构建锁: lock=%q want=%q", lock, token)
			}
		})
	}
}

func TestReadSnapshotSkipsInvalidMembers(t *testing.T) {
	cache, server, client := newTestCache(t)
	ctx := context.Background()

	if err := server.Set(ReadyKey(), "1"); err != nil {
		t.Fatalf("设置就绪标记失败: %v", err)
	}
	if err := client.ZAdd(ctx, RankKey(),
		redis.Z{Score: 2, Member: "bad"},
		redis.Z{Score: 1, Member: FormatMember(7)},
	).Err(); err != nil {
		t.Fatalf("写入测试榜单失败: %v", err)
	}
	ready, got, err := cache.ReadSnapshot(ctx)
	if err != nil || !ready {
		t.Fatalf("读取快照 ready=%v err=%v", ready, err)
	}
	if len(got) != 1 || got[0].PostID != 7 || got[0].Score != 1 {
		t.Fatalf("候选 = %+v, want 只保留合法 member", got)
	}
}

func TestCacheResponseErrors(t *testing.T) {
	// 关闭 Redis 后读取应返回依赖错误，而不是空命中。
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	cache := NewCache(client, 30*time.Minute, 10*time.Second)
	server.Close()
	ctx := context.Background()
	if _, _, err := cache.ReadSnapshot(ctx); err == nil {
		t.Fatal("Redis 不可用时应返回错误")
	}
	if err := client.Close(); err != nil && !errors.Is(err, redis.ErrClosed) {
		t.Fatalf("关闭客户端失败: %v", err)
	}
}
