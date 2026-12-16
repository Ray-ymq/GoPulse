package feed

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
	return NewCache(client, 10*time.Second), server, client
}

func ZEntry(score int64, postID int64) redis.Z {
	return redis.Z{Score: float64(score), Member: FormatMember(postID)}
}

func TestFanoutCreatesCandidatesButNotReadyMarker(t *testing.T) {
	cache, server, client := newTestCache(t)
	ctx := context.Background()

	if err := cache.Fanout(ctx, []int64{7}, 11, 1000); err != nil {
		t.Fatalf("扇出失败: %v", err)
	}
	members, err := client.ZRange(ctx, FeedKey(7), 0, -1).Result()
	if err != nil {
		t.Fatalf("读取候选失败: %v", err)
	}
	if len(members) != 1 || members[0] != FormatMember(11) {
		t.Fatalf("候选 = %v, want [%s]", members, FormatMember(11))
	}
	score, err := client.ZScore(ctx, FeedKey(7), FormatMember(11)).Result()
	if err != nil || score != 1000 {
		t.Fatalf("score = %v, err = %v, want 1000", score, err)
	}
	if server.Exists(ReadyKey(7)) {
		t.Fatal("扇出不得创建就绪标记")
	}
	if ttl := server.TTL(FeedKey(7)); ttl <= 0 || ttl > candidateTTL {
		t.Fatalf("候选 TTL = %s, 应在 (0, %s] 内", ttl, candidateTTL)
	}

	// 重复投递只更新相同 member，不产生重复候选。
	if err := cache.Fanout(ctx, []int64{7}, 11, 1000); err != nil {
		t.Fatalf("重复扇出失败: %v", err)
	}
	if n, err := client.ZCard(ctx, FeedKey(7)).Result(); err != nil || n != 1 {
		t.Fatalf("重复扇出后候选数 = %d, err = %v, want 1", n, err)
	}
}

func TestFanoutTrimsToMaxCandidates(t *testing.T) {
	cache, _, client := newTestCache(t)
	ctx := context.Background()

	entries := make([]redis.Z, 0, maxCandidates-1)
	for i := 1; i <= maxCandidates-1; i++ {
		entries = append(entries, ZEntry(int64(i), int64(i)))
	}
	if err := client.ZAdd(ctx, FeedKey(9), entries...).Err(); err != nil {
		t.Fatalf("预置候选失败: %v", err)
	}
	for i := maxCandidates; i <= maxCandidates+1; i++ {
		if err := cache.Fanout(ctx, []int64{9}, int64(i), int64(i)); err != nil {
			t.Fatalf("扇出第 %d 条失败: %v", i, err)
		}
	}
	n, err := client.ZCard(ctx, FeedKey(9)).Result()
	if err != nil || n != maxCandidates {
		t.Fatalf("候选数 = %d, err = %v, want %d", n, err, maxCandidates)
	}
	if _, err := client.ZScore(ctx, FeedKey(9), FormatMember(1)).Result(); !errors.Is(err, redis.Nil) {
		t.Fatalf("最旧候选应被裁剪，ZScore err = %v", err)
	}
	if _, err := client.ZScore(ctx, FeedKey(9), FormatMember(maxCandidates+1)).Result(); err != nil {
		t.Fatalf("最新候选应保留: %v", err)
	}
}

func TestFanoutOnlyExtendsCandidateTTL(t *testing.T) {
	cache, server, _ := newTestCache(t)
	ctx := context.Background()
	userID := int64(12)

	token, ok, err := cache.AcquireLock(ctx, userID)
	if err != nil || !ok {
		t.Fatalf("获取锁失败: ok=%v err=%v", ok, err)
	}
	published, err := cache.PublishRebuild(ctx, userID, token,
		[]Candidate{{PostID: 100, PublishedAtMS: 1000}})
	if err != nil || !published {
		t.Fatalf("发布重建失败: published=%v err=%v", published, err)
	}

	server.FastForward(24 * time.Hour)
	readyBefore := server.TTL(ReadyKey(userID))
	feedBefore := server.TTL(FeedKey(userID))
	if readyBefore <= 0 || readyBefore >= readyTTL {
		t.Fatalf("前进一天后 ready TTL = %s", readyBefore)
	}

	if err := cache.Fanout(ctx, []int64{userID}, 101, 2000); err != nil {
		t.Fatalf("扇出失败: %v", err)
	}
	readyAfter := server.TTL(ReadyKey(userID))
	feedAfter := server.TTL(FeedKey(userID))
	if readyAfter != readyBefore {
		t.Fatalf("扇出不应续期就绪标记: before=%s after=%s", readyBefore, readyAfter)
	}
	if feedBefore >= candidateTTL || feedAfter < candidateTTL-2*time.Second {
		t.Fatalf("扇出应重置候选 TTL: before=%s after=%s", feedBefore, feedAfter)
	}
	if server.Exists(FeedKey(userID)) != true {
		t.Fatal("候选收件箱应仍存在")
	}
}

func TestPublishRebuildRequiresTokenAndMergesCandidates(t *testing.T) {
	cache, server, client := newTestCache(t)
	ctx := context.Background()
	userID := int64(21)

	token, ok, err := cache.AcquireLock(ctx, userID)
	if err != nil || !ok {
		t.Fatalf("获取锁失败: ok=%v err=%v", ok, err)
	}
	// 获取锁后扇出一条并发新帖，再校验锁 token 并合并快照。
	if err := cache.Fanout(ctx, []int64{userID}, 2, 2000); err != nil {
		t.Fatalf("并发扇出失败: %v", err)
	}
	if published, err := cache.PublishRebuild(ctx, userID, "wrong-token",
		[]Candidate{{PostID: 1, PublishedAtMS: 1000}}); err != nil || published {
		t.Fatalf("错误 token 不应发布: published=%v err=%v", published, err)
	}
	if members, _ := client.ZRange(ctx, FeedKey(userID), 0, -1).Result(); len(members) != 1 ||
		members[0] != FormatMember(2) {
		t.Fatalf("错误 token 改写了候选: %v", members)
	}
	if server.Exists(ReadyKey(userID)) {
		t.Fatal("错误 token 不应设置就绪标记")
	}

	published, err := cache.PublishRebuild(ctx, userID, token,
		[]Candidate{{PostID: 1, PublishedAtMS: 1000}, {PostID: 3, PublishedAtMS: 3000}})
	if err != nil || !published {
		t.Fatalf("发布重建失败: published=%v err=%v", published, err)
	}
	members, err := client.ZRange(ctx, FeedKey(userID), 0, -1).Result()
	if err != nil {
		t.Fatalf("读取候选失败: %v", err)
	}
	if len(members) != 3 {
		t.Fatalf("合并后的候选 = %v, want 3 条（快照 2 条 + 并发扇出 1 条）", members)
	}
	if !server.Exists(ReadyKey(userID)) {
		t.Fatal("发布成功后应设置就绪标记")
	}
	if server.Exists(LockKey(userID)) {
		t.Fatal("发布成功后应删除锁")
	}
}

func TestRebuildAfterReadyExpiryReplacesOldCandidatesAndKeepsFanout(t *testing.T) {
	cache, server, _ := newTestCache(t)
	ctx := context.Background()
	userID := int64(25)

	old := make([]Candidate, maxCandidates)
	for i := range old {
		old[i] = Candidate{PostID: int64(100 + i), PublishedAtMS: int64(10000 + i)}
	}
	token, ok, err := cache.AcquireLock(ctx, userID)
	if err != nil || !ok {
		t.Fatalf("获取锁失败: ok=%v err=%v", ok, err)
	}
	if published, err := cache.PublishRebuild(ctx, userID, token, old); err != nil || !published {
		t.Fatalf("预置旧收件箱失败: published=%v err=%v", published, err)
	}

	// 模拟取关失效失败：旧候选占满收件箱，后续扇出只延长候选 TTL。
	server.FastForward(readyTTL - time.Hour)
	if err := cache.Fanout(ctx, []int64{userID}, 1000, 20000); err != nil {
		t.Fatalf("续期扇出失败: %v", err)
	}
	server.FastForward(2 * time.Hour)
	if server.Exists(ReadyKey(userID)) || !server.Exists(FeedKey(userID)) {
		t.Fatal("应当仅就绪标记到期，候选仍存在")
	}

	token, ok, err = cache.AcquireLock(ctx, userID)
	if err != nil || !ok {
		t.Fatalf("重新获取锁失败: ok=%v err=%v", ok, err)
	}
	// 延迟事件的发布时间也可以早于快照，必须按扇出时机保留。
	if err := cache.Fanout(ctx, []int64{userID}, 3, 500); err != nil {
		t.Fatalf("并发扇出失败: %v", err)
	}
	snapshot := []Candidate{
		{PostID: 1, PublishedAtMS: 1000},
		{PostID: 2, PublishedAtMS: 2000},
		{PostID: 1000, PublishedAtMS: 20000},
	}
	if published, err := cache.PublishRebuild(ctx, userID, token, snapshot); err != nil || !published {
		t.Fatalf("重新发布失败: published=%v err=%v", published, err)
	}
	got, err := cache.ScanAfter(ctx, userID, nil, maxCandidates)
	if err != nil {
		t.Fatalf("读取重建结果失败: %v", err)
	}
	want := []Candidate{snapshot[2], snapshot[1], snapshot[0], {PostID: 3, PublishedAtMS: 500}}
	if len(got) != len(want) {
		t.Fatalf("重建候选数 = %d, want %d；旧候选不应挤掉历史帖子", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("候选[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestAcquireLockPreservesReadyFeed(t *testing.T) {
	cache, server, client := newTestCache(t)
	ctx := context.Background()
	userID := int64(26)

	token, ok, err := cache.AcquireLock(ctx, userID)
	if err != nil || !ok {
		t.Fatalf("获取锁失败: ok=%v err=%v", ok, err)
	}
	if published, err := cache.PublishRebuild(ctx, userID, token,
		[]Candidate{{PostID: 1, PublishedAtMS: 1000}}); err != nil || !published {
		t.Fatalf("发布重建失败: published=%v err=%v", published, err)
	}
	// 另一个请求在就绪检查与获取锁之间完成重建时，不得清除已就绪收件箱。
	if _, ok, err := cache.AcquireLock(ctx, userID); err != nil || ok {
		t.Fatalf("就绪后不应获取重建锁: ok=%v err=%v", ok, err)
	}
	if score, err := client.ZScore(ctx, FeedKey(userID), FormatMember(1)).Result(); err != nil || score != 1000 {
		t.Fatalf("就绪候选被修改: score=%v err=%v", score, err)
	}
	if !server.Exists(ReadyKey(userID)) || server.Exists(LockKey(userID)) {
		t.Fatal("应保留就绪标记，且不留下锁")
	}
}

func TestExpiredRebuildCannotPublishOverNewOwner(t *testing.T) {
	cache, server, client := newTestCache(t)
	ctx := context.Background()
	userID := int64(27)

	oldToken, ok, err := cache.AcquireLock(ctx, userID)
	if err != nil || !ok {
		t.Fatalf("获取旧锁失败: ok=%v err=%v", ok, err)
	}
	if err := cache.Fanout(ctx, []int64{userID}, 1, 1000); err != nil {
		t.Fatalf("旧重建期间扇出失败: %v", err)
	}
	server.FastForward(cache.lockTTL + time.Second)
	newToken, ok, err := cache.AcquireLock(ctx, userID)
	if err != nil || !ok {
		t.Fatalf("获取新锁失败: ok=%v err=%v", ok, err)
	}
	if err := cache.Fanout(ctx, []int64{userID}, 2, 2000); err != nil {
		t.Fatalf("新重建期间扇出失败: %v", err)
	}
	if published, err := cache.PublishRebuild(ctx, userID, oldToken,
		[]Candidate{{PostID: 1, PublishedAtMS: 1000}}); err != nil || published {
		t.Fatalf("过期重建不得发布: published=%v err=%v", published, err)
	}
	if token, err := client.Get(ctx, LockKey(userID)).Result(); err != nil || token != newToken {
		t.Fatalf("新锁被修改: token=%q err=%v", token, err)
	}
	if published, err := cache.PublishRebuild(ctx, userID, newToken, nil); err != nil || !published {
		t.Fatalf("新重建发布失败: published=%v err=%v", published, err)
	}
	got, err := cache.ScanAfter(ctx, userID, nil, maxCandidates)
	if err != nil || len(got) != 1 || got[0].PostID != 2 {
		t.Fatalf("新重建结果 = %+v, err=%v, want 仅保留帖子 2", got, err)
	}
}

func TestPublishRebuildEmptyFeedSetsReadyMarker(t *testing.T) {
	cache, server, _ := newTestCache(t)
	ctx := context.Background()
	userID := int64(22)

	if err := cache.Fanout(ctx, []int64{userID}, 10, 1000); err != nil {
		t.Fatalf("预置旧候选失败: %v", err)
	}
	token, ok, err := cache.AcquireLock(ctx, userID)
	if err != nil || !ok {
		t.Fatalf("获取锁失败: ok=%v err=%v", ok, err)
	}
	published, err := cache.PublishRebuild(ctx, userID, token, nil)
	if err != nil || !published {
		t.Fatalf("发布空重建失败: published=%v err=%v", published, err)
	}
	if server.Exists(FeedKey(userID)) {
		t.Fatal("空快照不应留下空 ZSet")
	}
	if !server.Exists(ReadyKey(userID)) {
		t.Fatal("空重建必须设置就绪标记")
	}
	if ready, err := cache.IsReady(ctx, userID); err != nil || !ready {
		t.Fatalf("IsReady = %v, err = %v, want true", ready, err)
	}
	server.FastForward(readyTTL + time.Second)
	if server.Exists(ReadyKey(userID)) {
		t.Fatal("就绪标记应按固定 TTL 到期")
	}
}

func TestInvalidateCancelsRebuild(t *testing.T) {
	cache, server, client := newTestCache(t)
	ctx := context.Background()
	userID := int64(23)

	token, ok, err := cache.AcquireLock(ctx, userID)
	if err != nil || !ok {
		t.Fatalf("获取锁失败: ok=%v err=%v", ok, err)
	}
	if err := cache.Fanout(ctx, []int64{userID}, 10, 1000); err != nil {
		t.Fatalf("扇出失败: %v", err)
	}
	if err := cache.Invalidate(ctx, userID); err != nil {
		t.Fatalf("失效失败: %v", err)
	}
	for _, key := range []string{FeedKey(userID), ReadyKey(userID), LockKey(userID)} {
		if server.Exists(key) {
			t.Fatalf("失效后 %s 仍存在", key)
		}
	}
	published, err := cache.PublishRebuild(ctx, userID, token,
		[]Candidate{{PostID: 10, PublishedAtMS: 1000}})
	if err != nil || published {
		t.Fatalf("失效后的旧 token 不应发布: published=%v err=%v", published, err)
	}
	if n, _ := client.ZCard(ctx, FeedKey(userID)).Result(); n != 0 {
		t.Fatalf("失效后候选数 = %d, want 0", n)
	}
}

func TestLockReleaseOnlyDeletesOwnToken(t *testing.T) {
	cache, server, client := newTestCache(t)
	ctx := context.Background()
	userID := int64(24)

	token, ok, err := cache.AcquireLock(ctx, userID)
	if err != nil || !ok {
		t.Fatalf("获取锁失败: ok=%v err=%v", ok, err)
	}
	if err := cache.Fanout(ctx, []int64{userID}, 1, 1000); err != nil {
		t.Fatalf("锁持有期间扇出失败: %v", err)
	}
	if _, ok, err := cache.AcquireLock(ctx, userID); err != nil || ok {
		t.Fatalf("第二次获取锁应失败: ok=%v err=%v", ok, err)
	}
	if n, err := client.ZCard(ctx, FeedKey(userID)).Result(); err != nil || n != 1 {
		t.Fatalf("竞争锁时不得删除并发扇出: count=%d err=%v", n, err)
	}
	if err := cache.ReleaseLock(ctx, userID, "other"); err != nil {
		t.Fatalf("释放他人锁不应报错: %v", err)
	}
	if !server.Exists(LockKey(userID)) {
		t.Fatal("错误 token 不应删除锁")
	}
	if err := cache.ReleaseLock(ctx, userID, token); err != nil {
		t.Fatalf("释放锁失败: %v", err)
	}
	if server.Exists(LockKey(userID)) {
		t.Fatal("正确 token 应删除锁")
	}
}

func TestScanAfterUsesDualKeyCursor(t *testing.T) {
	cache, _, client := newTestCache(t)
	ctx := context.Background()
	userID := int64(31)

	entries := []redis.Z{
		ZEntry(2000, 4),
		ZEntry(1000, 3),
		ZEntry(1000, 2),
		ZEntry(1000, 1),
		ZEntry(500, 5),
	}
	if err := client.ZAdd(ctx, FeedKey(userID), entries...).Err(); err != nil {
		t.Fatalf("写入候选失败: %v", err)
	}
	// 损坏的 member 必须跳过，不能阻断后续有效候选。
	if err := client.ZAdd(ctx, FeedKey(userID), redis.Z{Score: 3000, Member: "bad-member"}).Err(); err != nil {
		t.Fatalf("写入损坏候选失败: %v", err)
	}

	first, err := cache.ScanAfter(ctx, userID, nil, 2)
	if err != nil {
		t.Fatalf("读取第一批失败: %v", err)
	}
	if len(first) != 2 || first[0].PostID != 4 || first[1].PostID != 3 {
		t.Fatalf("第一批 = %+v, want [(4,2000),(3,1000)]", first)
	}
	cursor := Cursor{PublishedAtMS: first[1].PublishedAtMS, PostID: first[1].PostID}
	second, err := cache.ScanAfter(ctx, userID, &cursor, 2)
	if err != nil {
		t.Fatalf("读取第二批失败: %v", err)
	}
	if len(second) != 2 || second[0].PostID != 2 || second[1].PostID != 1 {
		t.Fatalf("第二批 = %+v, want [(2,1000),(1,1000)]", second)
	}
	cursor = Cursor{PublishedAtMS: second[1].PublishedAtMS, PostID: second[1].PostID}
	third, err := cache.ScanAfter(ctx, userID, &cursor, 2)
	if err != nil {
		t.Fatalf("读取第三批失败: %v", err)
	}
	if len(third) != 1 || third[0].PostID != 5 {
		t.Fatalf("第三批 = %+v, want [(5,500)]", third)
	}
	cursor = Cursor{PublishedAtMS: third[0].PublishedAtMS, PostID: third[0].PostID}
	fourth, err := cache.ScanAfter(ctx, userID, &cursor, 2)
	if err != nil || len(fourth) != 0 {
		t.Fatalf("末批 = %+v, err = %v, want 空", fourth, err)
	}
}

func TestFanoutWrongTypeCleansCacheUser(t *testing.T) {
	cache, server, client := newTestCache(t)
	ctx := context.Background()
	userID := int64(32)

	// 构造错误的 Key 类型，模拟缓存损坏。
	if err := client.Set(ctx, FeedKey(userID), "not-a-zset", 0).Err(); err != nil {
		t.Fatalf("写入损坏 Key 失败: %v", err)
	}
	if err := cache.Fanout(ctx, []int64{userID}, 7, 7000); err == nil {
		t.Fatal("WRONGTYPE 应返回错误并等待重试")
	}
	if server.Exists(FeedKey(userID)) {
		t.Fatal("损坏的候选 Key 应被清理")
	}
	// 重试会重新创建候选。
	if err := cache.Fanout(ctx, []int64{userID}, 7, 7000); err != nil {
		t.Fatalf("清理后重新扇出失败: %v", err)
	}
	if n, _ := client.ZCard(ctx, FeedKey(userID)).Result(); n != 1 {
		t.Fatalf("清理后候选数 = %d, want 1", n)
	}
}
