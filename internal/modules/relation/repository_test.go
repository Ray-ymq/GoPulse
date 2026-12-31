package relation

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/snowflake"

	"gopulse/internal/config"
	"gopulse/internal/infra/mysql"
)

var (
	nodeOnce sync.Once
	sharedID *snowflake.Node
	nodeErr  error
)

func testNode(t *testing.T) *snowflake.Node {
	t.Helper()
	nodeOnce.Do(func() { sharedID, nodeErr = snowflake.NewNode(1004) })
	if nodeErr != nil {
		t.Fatalf("创建雪花节点失败: %v", nodeErr)
	}
	return sharedID
}

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	cfg.MySQL.PingTimeout = time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	db, err := mysql.Open(ctx, cfg.MySQL)
	if err != nil {
		t.Skipf("MySQL 不可用，跳过仓储测试: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func newTestUser(t *testing.T, db *sql.DB, status uint8) int64 {
	t.Helper()
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("生成随机用户名失败: %v", err)
	}
	id := testNode(t).Generate().Int64()
	now := time.Now().UTC().Truncate(time.Millisecond)
	_, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, status, created_at, updated_at)
		VALUES (?, ?, 'hash', '关系测试', ?, ?, ?)`,
		id, "rt_"+hex.EncodeToString(buf[:]), status, now, now)
	if err != nil {
		t.Fatalf("写入测试账号失败: %v", err)
	}
	t.Cleanup(func() {
		failed := false
		for _, stmt := range []struct {
			query string
			args  []any
		}{
			{"DELETE FROM follows WHERE follower_id = ? OR followee_id = ?", []any{id, id}},
			{"DELETE FROM friend_group_members WHERE user_id = ? OR friend_id = ?", []any{id, id}},
			{"DELETE FROM friend_groups WHERE user_id = ?", []any{id}},
			{"DELETE FROM friend_requests WHERE from_user_id = ? OR to_user_id = ?", []any{id, id}},
			{"DELETE FROM user_blocks WHERE blocker_id = ? OR blocked_id = ?", []any{id, id}},
			{"DELETE FROM user_mutes WHERE muter_id = ? OR muted_id = ?", []any{id, id}},
			{"DELETE FROM notifications WHERE receiver_id = ? OR actor_id = ?", []any{id, id}},
			{`DELETE FROM outbox_events WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.actor_id')) = ?`, []any{formatID(id)}},
		} {
			if _, err := db.Exec(stmt.query, stmt.args...); err != nil {
				t.Errorf("清理测试账号 %d 的关联数据失败，语句 %q: %v", id, stmt.query, err)
				failed = true
			}
		}
		if failed {
			return
		}
		if _, err := db.Exec("DELETE FROM users WHERE id = ?", id); err != nil {
			t.Errorf("删除测试账号 %d 失败: %v", id, err)
		}
	})
	return id
}

func addFollow(t *testing.T, db *sql.DB, follower, followee int64) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Millisecond)
	if _, err := db.Exec(
		"INSERT INTO follows (id, follower_id, followee_id, created_at) VALUES (?, ?, ?, ?)",
		testNode(t).Generate().Int64(), follower, followee, now); err != nil {
		t.Fatalf("写入关注失败: %v", err)
	}
}

func TestRepositoryBlockFlow(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	a := newTestUser(t, db, 0)
	b := newTestUser(t, db, 0)
	addFollow(t, db, a, b)
	addFollow(t, db, b, a)

	now := time.Now().UTC().Truncate(time.Millisecond)
	group := &Group{ID: testNode(t).Generate().Int64(), UserID: a, Name: "好友", CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateGroup(ctx, a, 0, group); err != nil {
		t.Fatalf("创建分组失败: %v", err)
	}
	if _, err := repo.AssignFriendGroup(ctx, a, 0, group.ID, b, now); err != nil {
		t.Fatalf("设置分组失败: %v", err)
	}
	req, err := repo.SendRequest(ctx, &FriendRequest{
		ID: testNode(t).Generate().Int64(), FromUserID: b, ToUserID: a,
		Status: RequestPending, CreatedAt: now, UpdatedAt: now,
	}, 0)
	if err == nil {
		t.Fatalf("互关状态下发送好友申请应失败，实际返回 %+v", req)
	}
	if !errors.Is(err, ErrAlreadyFriends) {
		t.Fatalf("互关发送申请错误 = %v, want ErrAlreadyFriends", err)
	}

	block := &Block{ID: testNode(t).Generate().Int64(), BlockerID: a, BlockedID: b, CreatedAt: now}
	changed, err := repo.Block(ctx, a, 0, block)
	if err != nil || !changed {
		t.Fatalf("拉黑失败: changed=%v err=%v", changed, err)
	}
	changed, err = repo.Block(ctx, a, 0, &Block{ID: testNode(t).Generate().Int64(), BlockerID: a, BlockedID: b, CreatedAt: now})
	if err != nil || changed {
		t.Fatalf("重复拉黑应幂等: changed=%v err=%v", changed, err)
	}
	var follows, members int
	if err := db.QueryRow("SELECT COUNT(*) FROM follows WHERE (follower_id = ? AND followee_id = ?) OR (follower_id = ? AND followee_id = ?)", a, b, b, a).Scan(&follows); err != nil {
		t.Fatalf("统计关注失败: %v", err)
	}
	if follows != 0 {
		t.Errorf("拉黑后关注关系数 = %d, want 0", follows)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM friend_group_members WHERE user_id = ? AND friend_id = ?", a, b).Scan(&members); err != nil {
		t.Fatalf("统计分组归属失败: %v", err)
	}
	if members != 0 {
		t.Errorf("拉黑后分组归属数 = %d, want 0", members)
	}
	if _, err := repo.Summary(ctx, a, b); !errors.Is(err, ErrNotFound) {
		t.Errorf("拉黑后摘要错误 = %v, want ErrNotFound", err)
	}
	entries, err := repo.ListBlocks(ctx, a, 0, 10)
	if err != nil || len(entries) != 1 || entries[0].User.ID != b {
		t.Fatalf("拉黑列表 = %+v, err=%v", entries, err)
	}
	if err := repo.Unblock(ctx, a, 0, b); err != nil {
		t.Fatalf("解除拉黑失败: %v", err)
	}
	if err := repo.Unblock(ctx, a, 0, b); err != nil {
		t.Fatalf("重复解除拉黑应幂等: %v", err)
	}

	if _, err := repo.Mute(ctx, a, 0, &Mute{ID: testNode(t).Generate().Int64(), MuterID: a, MutedID: b, CreatedAt: now}); err != nil {
		t.Fatalf("屏蔽失败: %v", err)
	}
	summary, err := repo.Summary(ctx, a, b)
	if err != nil || !summary.Muted {
		t.Fatalf("屏蔽后摘要 = %+v, err=%v", summary, err)
	}
	mutes, err := repo.ListMutes(ctx, a, 0, 10)
	if err != nil || len(mutes) != 1 {
		t.Fatalf("屏蔽列表 = %+v, err=%v", mutes, err)
	}
	if err := repo.Unmute(ctx, a, 0, b); err != nil {
		t.Fatalf("解除屏蔽失败: %v", err)
	}
}

func TestRepositoryFriendRequestAndGroups(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	a := newTestUser(t, db, 0)
	b := newTestUser(t, db, 0)
	c := newTestUser(t, db, 0)
	now := time.Now().UTC().Truncate(time.Millisecond)

	// A → B 待处理；A 重复发送幂等；B 反向发送冲突。
	first, err := repo.SendRequest(ctx, &FriendRequest{
		ID: testNode(t).Generate().Int64(), FromUserID: a, ToUserID: b,
		Status: RequestPending, CreatedAt: now, UpdatedAt: now,
	}, 0)
	if err != nil {
		t.Fatalf("发送好友申请失败: %v", err)
	}
	same, err := repo.SendRequest(ctx, &FriendRequest{
		ID: testNode(t).Generate().Int64(), FromUserID: a, ToUserID: b,
		Status: RequestPending, CreatedAt: now, UpdatedAt: now,
	}, 0)
	if err != nil || same.ID != first.ID {
		t.Fatalf("重复申请应幂等: same=%+v err=%v", same, err)
	}
	if _, err := repo.SendRequest(ctx, &FriendRequest{
		ID: testNode(t).Generate().Int64(), FromUserID: b, ToUserID: a,
		Status: RequestPending, CreatedAt: now, UpdatedAt: now,
	}, 0); !errors.Is(err, ErrRequestPending) {
		t.Fatalf("反向申请错误 = %v, want ErrRequestPending", err)
	}
	incoming, err := repo.ListRequests(ctx, b, RequestPageQuery{Limit: 10, Direction: "incoming"})
	if err != nil || len(incoming) != 1 || incoming[0].Other.ID != a {
		t.Fatalf("收到申请列表 = %+v, err=%v", incoming, err)
	}
	// B 不能撤回 A 的申请；只有申请人可撤回。
	if err := repo.CancelRequest(ctx, b, 0, first.ID, now); !errors.Is(err, ErrForbidden) {
		t.Fatalf("接收人撤回错误 = %v, want ErrForbidden", err)
	}
	// B 接受申请：补齐双向关注并写入两条 follow_created 事件。
	accepted, err := repo.AcceptRequest(ctx, b, 0, first.ID, now,
		FollowSeed{FollowID: testNode(t).Generate().Int64(), EventID: testNode(t).Generate().Int64()},
		FollowSeed{FollowID: testNode(t).Generate().Int64(), EventID: testNode(t).Generate().Int64()},
	)
	if err != nil || accepted.Status != RequestAccepted {
		t.Fatalf("接受申请失败: req=%+v err=%v", accepted, err)
	}
	if _, err := repo.AcceptRequest(ctx, b, 0, first.ID, now, FollowSeed{}, FollowSeed{}); !errors.Is(err, ErrRequestHandled) {
		t.Fatalf("重复接受错误 = %v, want ErrRequestHandled", err)
	}
	var events int
	if err := db.QueryRow(`SELECT COUNT(*) FROM outbox_events WHERE type = 'follow_created' AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.actor_id')) IN (?, ?)`,
		formatID(a), formatID(b)).Scan(&events); err != nil {
		t.Fatalf("统计关注事件失败: %v", err)
	}
	if events != 2 {
		t.Errorf("接受申请后 follow_created 事件数 = %d, want 2", events)
	}
	summary, err := repo.Summary(ctx, a, b)
	if err != nil || !summary.Mutual || summary.FriendStatus != FriendStatusFriends {
		t.Fatalf("接受后摘要 = %+v, err=%v", summary, err)
	}

	// 分组：创建、重名、分配、移动、列表筛选、重命名、删除。
	groupA := &Group{ID: testNode(t).Generate().Int64(), UserID: a, Name: "同学", CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateGroup(ctx, a, 0, groupA); err != nil {
		t.Fatalf("创建分组失败: %v", err)
	}
	if err := repo.CreateGroup(ctx, a, 0, &Group{ID: testNode(t).Generate().Int64(), UserID: a, Name: "同学", CreatedAt: now, UpdatedAt: now}); !errors.Is(err, ErrGroupNameTaken) {
		t.Fatalf("重名分组错误 = %v, want ErrGroupNameTaken", err)
	}
	if _, err := repo.AssignFriendGroup(ctx, a, 0, groupA.ID, b, now); err != nil {
		t.Fatalf("分配好友分组失败: %v", err)
	}
	if _, err := repo.AssignFriendGroup(ctx, a, 0, groupA.ID, c, now); !errors.Is(err, ErrNotFriends) {
		t.Fatalf("非好友分配分组错误 = %v, want ErrNotFriends", err)
	}
	groups, ungrouped, err := repo.ListGroups(ctx, a)
	if err != nil || len(groups) != 1 || groups[0].MemberCount != 1 || ungrouped != 0 {
		t.Fatalf("分组列表 = %+v, ungrouped=%d, err=%v", groups, ungrouped, err)
	}
	friends, err := repo.ListFriends(ctx, a, FriendPageQuery{Limit: 10, GroupID: groupA.ID})
	if err != nil || len(friends) != 1 || friends[0].User.ID != b || friends[0].Group == nil {
		t.Fatalf("分组好友列表 = %+v, err=%v", friends, err)
	}
	if _, err := repo.RenameGroup(ctx, a, 0, groupA.ID, "同事", now); err != nil {
		t.Fatalf("重命名分组失败: %v", err)
	}
	if err := repo.RemoveFriendGroupMember(ctx, a, 0, groupA.ID, b); err != nil {
		t.Fatalf("移出分组失败: %v", err)
	}
	groups, ungrouped, err = repo.ListGroups(ctx, a)
	if err != nil || groups[0].MemberCount != 0 || ungrouped != 1 {
		t.Fatalf("移出后分组 = %+v, ungrouped=%d, err=%v", groups, ungrouped, err)
	}
	if err := repo.DeleteGroup(ctx, a, 0, groupA.ID); err != nil {
		t.Fatalf("删除分组失败: %v", err)
	}

	// C → A 申请，A 拒绝；C → A 再次申请后由 C 撤回。
	req2, err := repo.SendRequest(ctx, &FriendRequest{
		ID: testNode(t).Generate().Int64(), FromUserID: c, ToUserID: a,
		Status: RequestPending, CreatedAt: now, UpdatedAt: now,
	}, 0)
	if err != nil {
		t.Fatalf("C 发送申请失败: %v", err)
	}
	if err := repo.RejectRequest(ctx, a, 0, req2.ID, now); err != nil {
		t.Fatalf("拒绝申请失败: %v", err)
	}
	req3, err := repo.SendRequest(ctx, &FriendRequest{
		ID: testNode(t).Generate().Int64(), FromUserID: c, ToUserID: a,
		Status: RequestPending, CreatedAt: now, UpdatedAt: now,
	}, 0)
	if err != nil {
		t.Fatalf("拒绝后重新申请失败: %v", err)
	}
	if err := repo.CancelRequest(ctx, c, 0, req3.ID, now); err != nil {
		t.Fatalf("撤回申请失败: %v", err)
	}
	if err := repo.CancelRequest(ctx, c, 0, req3.ID, now); !errors.Is(err, ErrRequestHandled) {
		t.Fatalf("重复撤回错误 = %v, want ErrRequestHandled", err)
	}
}
