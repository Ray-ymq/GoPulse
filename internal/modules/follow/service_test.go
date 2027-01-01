package follow

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/snowflake"

	"gopulse/internal/outbox"
)

// fakeStore 是 Store 的内存实现，用于隔离 MySQL。
type fakeStore struct {
	mu       sync.Mutex
	statuses map[int64]Status
	follows  map[[2]int64]Follow
	events   []outbox.Event

	createErr  error
	deleteErr  error
	statusErr  error
	existsErr  error
	blockedErr error
	blocked    map[[2]int64]bool

	createCalls int
	deleteCalls int
	existsCalls int
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		statuses: map[int64]Status{},
		follows:  map[[2]int64]Follow{},
	}
}

func (f *fakeStore) Create(_ context.Context, fo *Follow, ev outbox.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls++
	if f.createErr != nil {
		return f.createErr
	}
	key := [2]int64{fo.FollowerID, fo.FolloweeID}
	if _, ok := f.follows[key]; ok {
		// 与 uk_pair 一致：冲突时事务回滚，不写入关系与事件。
		return ErrAlreadyFollowing
	}
	f.follows[key] = *fo
	f.events = append(f.events, ev)
	return nil
}

func (f *fakeStore) Delete(_ context.Context, followerID, followeeID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleteCalls++
	if f.deleteErr != nil {
		return f.deleteErr
	}
	delete(f.follows, [2]int64{followerID, followeeID})
	return nil
}

func (f *fakeStore) TargetStatus(_ context.Context, userID int64) (Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statusErr != nil {
		return 0, f.statusErr
	}
	status, ok := f.statuses[userID]
	if !ok {
		return 0, ErrNotFound
	}
	return status, nil
}

func (f *fakeStore) Exists(_ context.Context, followerID, followeeID int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.existsCalls++
	if f.existsErr != nil {
		return false, f.existsErr
	}
	_, ok := f.follows[[2]int64{followerID, followeeID}]
	return ok, nil
}

func (f *fakeStore) Blocked(_ context.Context, a, b int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.blockedErr != nil {
		return false, f.blockedErr
	}
	if f.blocked == nil {
		return false, nil
	}
	return f.blocked[[2]int64{a, b}], nil
}

func newTestService(t *testing.T, mutate ...func(*fakeStore)) (*Service, *fakeStore) {
	t.Helper()

	node, err := snowflake.NewNode(1)
	if err != nil {
		t.Fatalf("创建雪花节点失败: %v", err)
	}
	store := newFakeStore()
	store.statuses[7] = StatusActive
	store.statuses[8] = StatusActive
	store.statuses[9] = StatusDisabled

	for _, fn := range mutate {
		fn(store)
	}

	return NewService(Options{Repo: store, IDs: node}), store
}

func TestFollowWritesRelationAndEvent(t *testing.T) {
	svc, store := newTestService(t)

	if err := svc.Follow(context.Background(), 7, 8); err != nil {
		t.Fatalf("关注失败: %v", err)
	}

	relation, ok := store.follows[[2]int64{7, 8}]
	if !ok {
		t.Fatal("关注关系未写入")
	}
	if relation.ID <= 0 {
		t.Errorf("关系 ID = %d，应为雪花 ID", relation.ID)
	}
	if relation.CreatedAt.IsZero() || relation.CreatedAt.Location() != time.UTC {
		t.Errorf("created_at = %s，应显式写入 UTC 时间", relation.CreatedAt)
	}

	if len(store.events) != 1 {
		t.Fatalf("事件数 = %d, want 1", len(store.events))
	}
	event := store.events[0]
	if event.Type != outbox.TypeFollowCreated {
		t.Errorf("事件类型 = %q, want follow_created", event.Type)
	}
	if event.ID == relation.ID {
		t.Error("事件 ID 不得复用关系 ID")
	}
	payload, ok := event.Payload.(outbox.FollowCreated)
	if !ok {
		t.Fatalf("payload 类型 = %T, want outbox.FollowCreated", event.Payload)
	}
	// actor_id 是关注者，receiver_id 是被关注者。
	if payload.ActorID != "7" || payload.ReceiverID != "8" {
		t.Errorf("payload = %+v, want actor_id=7 receiver_id=8", payload)
	}
	if !event.CreatedAt.Equal(relation.CreatedAt) {
		t.Errorf("事件 created_at = %s, 应与关系一致", event.CreatedAt)
	}
}

func TestFollowRejectsSelf(t *testing.T) {
	svc, store := newTestService(t)

	var validation *ValidationError
	if err := svc.Follow(context.Background(), 7, 7); !errors.As(err, &validation) {
		t.Fatalf("关注自己应返回 ValidationError，实际为 %v", err)
	}
	if store.createCalls != 0 {
		t.Error("关注自己不应写入任何行")
	}
}

func TestFollowRequiresActiveTarget(t *testing.T) {
	svc, store := newTestService(t)

	// 目标不存在与已禁用统一返回 ErrNotFound。
	for _, targetID := range []int64{404, 9} {
		if err := svc.Follow(context.Background(), 7, targetID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("目标 %d 应返回 ErrNotFound，实际为 %v", targetID, err)
		}
	}
	if store.createCalls != 0 {
		t.Error("目标不可关注时不应写入关系与事件")
	}
}

func TestFollowingReadsRelation(t *testing.T) {
	svc, store := newTestService(t)
	ctx := context.Background()

	// 未关注返回 false。
	following, err := svc.Following(ctx, 7, 8)
	if err != nil || following {
		t.Fatalf("Following(7, 8) = %t, %v; want false, nil", following, err)
	}

	if err := svc.Follow(ctx, 7, 8); err != nil {
		t.Fatalf("关注失败: %v", err)
	}
	following, err = svc.Following(ctx, 7, 8)
	if err != nil || !following {
		t.Fatalf("关注后 Following(7, 8) = %t, %v; want true, nil", following, err)
	}

	// 取关后恢复 false。
	if err := svc.Unfollow(ctx, 7, 8); err != nil {
		t.Fatalf("取关失败: %v", err)
	}
	following, err = svc.Following(ctx, 7, 8)
	if err != nil || following {
		t.Fatalf("取关后 Following(7, 8) = %t, %v; want false, nil", following, err)
	}
	if store.existsCalls != 3 {
		t.Errorf("existsCalls = %d, want 3", store.existsCalls)
	}
}

func TestFollowingValidatesTarget(t *testing.T) {
	svc, store := newTestService(t)
	ctx := context.Background()

	var validation *ValidationError
	if _, err := svc.Following(ctx, 7, 7); !errors.As(err, &validation) {
		t.Fatalf("查询自己应返回 ValidationError，实际为 %v", err)
	}
	for _, targetID := range []int64{404, 9} {
		if _, err := svc.Following(ctx, 7, targetID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("目标 %d 应返回 ErrNotFound，实际为 %v", targetID, err)
		}
	}
	if store.existsCalls != 0 {
		t.Error("目标不可查询时不应读取关注关系")
	}
}

func TestFollowingMapsStoreFailure(t *testing.T) {
	svc, _ := newTestService(t, func(f *fakeStore) { f.existsErr = errors.New("connection refused") })

	if _, err := svc.Following(context.Background(), 7, 8); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("依赖失败应返回 ErrUnavailable，实际为 %v", err)
	}
}

func TestFollowingReportsUnavailableTargetStatus(t *testing.T) {
	svc, _ := newTestService(t, func(f *fakeStore) { f.statusErr = errors.New("connection refused") })

	if _, err := svc.Following(context.Background(), 7, 8); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("状态查询失败应返回 ErrUnavailable，实际为 %v", err)
	}
}

func TestFollowDuplicateIsIdempotent(t *testing.T) {
	svc, store := newTestService(t)
	ctx := context.Background()

	if err := svc.Follow(ctx, 7, 8); err != nil {
		t.Fatalf("首次关注失败: %v", err)
	}
	if err := svc.Follow(ctx, 7, 8); err != nil {
		t.Fatalf("重复关注应返回成功: %v", err)
	}
	if len(store.follows) != 1 {
		t.Errorf("关系数 = %d, want 1", len(store.follows))
	}
	if len(store.events) != 1 {
		t.Errorf("事件数 = %d, want 1（重复关注不写事件）", len(store.events))
	}
}

func TestFollowMapsStoreFailure(t *testing.T) {
	svc, _ := newTestService(t, func(f *fakeStore) { f.createErr = errors.New("connection refused") })

	if err := svc.Follow(context.Background(), 7, 8); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("依赖失败应返回 ErrUnavailable，实际为 %v", err)
	}
}

func TestFollowReportsUnavailableTargetStatus(t *testing.T) {
	svc, _ := newTestService(t, func(f *fakeStore) { f.statusErr = errors.New("connection refused") })

	if err := svc.Follow(context.Background(), 7, 8); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("状态查询失败应返回 ErrUnavailable，实际为 %v", err)
	}
}

func TestUnfollowDeletesWithoutTargetCheck(t *testing.T) {
	svc, store := newTestService(t)
	ctx := context.Background()

	if err := svc.Follow(ctx, 7, 8); err != nil {
		t.Fatalf("关注失败: %v", err)
	}
	// 目标随后被禁用：取关不查询目标状态，仍应删除关系。
	store.statuses[8] = StatusDisabled
	if err := svc.Unfollow(ctx, 7, 8); err != nil {
		t.Fatalf("取关失败: %v", err)
	}
	if _, ok := store.follows[[2]int64{7, 8}]; ok {
		t.Error("关注关系应被物理删除")
	}
	if len(store.events) != 1 {
		t.Errorf("事件数 = %d, want 1（取关不写事件）", len(store.events))
	}

	// 重复取关与目标不存在同样返回成功。
	if err := svc.Unfollow(ctx, 7, 8); err != nil {
		t.Fatalf("重复取关应成功: %v", err)
	}
	if err := svc.Unfollow(ctx, 7, 404); err != nil {
		t.Fatalf("目标不存在时取关应成功: %v", err)
	}
}

func TestUnfollowMapsStoreFailure(t *testing.T) {
	svc, _ := newTestService(t, func(f *fakeStore) { f.deleteErr = errors.New("connection refused") })

	if err := svc.Unfollow(context.Background(), 7, 8); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("依赖失败应返回 ErrUnavailable，实际为 %v", err)
	}
}

func TestParsePathID(t *testing.T) {
	if id, err := parsePathID("2131807509009141760"); err != nil || id != 2131807509009141760 {
		t.Fatalf("合法 ID 解析失败: id=%d err=%v", id, err)
	}
	for _, raw := range []string{"", "0", "-1", "+1", " 1", "1 ", "01", "abc"} {
		var validation *ValidationError
		if _, err := parsePathID(raw); !errors.As(err, &validation) {
			t.Fatalf("id=%q 应返回 ValidationError，实际为 %v", raw, err)
		}
	}
}

type fakeInvalidator struct {
	calls  []int64
	err    error
	onCall func(userID int64)
}

func (f *fakeInvalidator) Invalidate(_ context.Context, userID int64) error {
	f.calls = append(f.calls, userID)
	if f.onCall != nil {
		f.onCall(userID)
	}
	return f.err
}

func newTestServiceWithInvalidator(t *testing.T, invalidator FeedInvalidator) (*Service, *fakeStore) {
	t.Helper()
	node, err := snowflake.NewNode(1)
	if err != nil {
		t.Fatalf("创建雪花节点失败: %v", err)
	}
	store := newFakeStore()
	store.statuses[7] = StatusActive
	store.statuses[8] = StatusActive
	return NewService(Options{Repo: store, IDs: node, Invalidator: invalidator}), store
}

func TestFollowAndUnfollowInvalidateFollowerFeed(t *testing.T) {
	invalidator := &fakeInvalidator{}
	svc, store := newTestServiceWithInvalidator(t, invalidator)
	ctx := context.Background()

	if err := svc.Follow(ctx, 7, 8); err != nil {
		t.Fatalf("关注失败: %v", err)
	}
	if len(invalidator.calls) != 1 || invalidator.calls[0] != 7 {
		t.Fatalf("首次关注后应失效关注者 7 的缓存，实际 %v", invalidator.calls)
	}

	// 重复关注没有新增关系，不重复失效。
	if err := svc.Follow(ctx, 7, 8); err != nil {
		t.Fatalf("重复关注失败: %v", err)
	}
	if len(invalidator.calls) != 1 {
		t.Fatalf("重复关注不应再次失效，实际 %v", invalidator.calls)
	}

	if err := svc.Unfollow(ctx, 7, 8); err != nil {
		t.Fatalf("取关失败: %v", err)
	}
	if len(invalidator.calls) != 2 || invalidator.calls[1] != 7 {
		t.Fatalf("取关后应失效关注者缓存，实际 %v", invalidator.calls)
	}
	if len(store.follows) != 0 {
		t.Fatal("取关应删除关系")
	}
}

func TestInvalidationFailureDoesNotChangeFollowResult(t *testing.T) {
	invalidator := &fakeInvalidator{err: errors.New("redis down")}
	svc, _ := newTestServiceWithInvalidator(t, invalidator)
	ctx := context.Background()

	if err := svc.Follow(ctx, 7, 8); err != nil {
		t.Fatalf("缓存失效失败不应影响关注成功: %v", err)
	}
	if err := svc.Unfollow(ctx, 7, 8); err != nil {
		t.Fatalf("缓存失效失败不应影响取关成功: %v", err)
	}
	if len(invalidator.calls) != 2 {
		t.Fatalf("关注与取关都应尝试失效，实际 %v", invalidator.calls)
	}
}

func TestFailedFollowWriteDoesNotInvalidate(t *testing.T) {
	invalidator := &fakeInvalidator{}
	svc, store := newTestServiceWithInvalidator(t, invalidator)
	store.createErr = errors.New("mysql down")
	if err := svc.Follow(context.Background(), 7, 8); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if len(invalidator.calls) != 0 {
		t.Fatalf("写库失败不应清理缓存，实际 %v", invalidator.calls)
	}
}

func TestStateReportsMutualAndBlocked(t *testing.T) {
	svc, store := newTestService(t)
	ctx := context.Background()
	store.follows[[2]int64{7, 8}] = Follow{ID: 1, FollowerID: 7, FolloweeID: 8}
	store.follows[[2]int64{8, 7}] = Follow{ID: 2, FollowerID: 8, FolloweeID: 7}

	state, err := svc.State(ctx, 7, 8)
	if err != nil || !state.Following || !state.FollowedBy || !state.Mutual {
		t.Fatalf("State = %+v, err=%v; want mutual", state, err)
	}

	store.blocked = map[[2]int64]bool{{7, 8}: true}
	if _, err := svc.State(ctx, 7, 8); !errors.Is(err, ErrNotFound) {
		t.Fatalf("拉黑后 State 错误 = %v, want ErrNotFound", err)
	}
	if _, err := svc.Following(ctx, 7, 8); !errors.Is(err, ErrNotFound) {
		t.Fatalf("拉黑后 Following 错误 = %v, want ErrNotFound", err)
	}
	store.blocked = nil
	store.createErr = ErrBlocked
	if err := svc.Follow(ctx, 7, 8); !errors.Is(err, ErrBlocked) {
		t.Fatalf("拉黑后关注错误 = %v, want ErrBlocked", err)
	}
}
