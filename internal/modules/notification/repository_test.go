package notification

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

// testNode 返回包内共享的雪花节点。
// 通知测试使用节点 1002，与其他模块的测试节点区分，避免主键冲突。
func testNode(t *testing.T) *snowflake.Node {
	t.Helper()
	nodeOnce.Do(func() { sharedID, nodeErr = snowflake.NewNode(1002) })
	if nodeErr != nil {
		t.Fatalf("创建雪花节点失败: %v", nodeErr)
	}
	return sharedID
}

// openTestDB 连接本地 MySQL；不可用时跳过，保证无依赖环境下 `go test ./...` 仍可通过。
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

// newTestUser 写入一个测试账号并注册清理逻辑，返回账号 ID。
func newTestUser(t *testing.T, db *sql.DB) int64 {
	t.Helper()

	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("生成随机用户名失败: %v", err)
	}
	id := time.Now().UnixNano()
	now := time.Now().UTC().Truncate(time.Millisecond)

	_, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, status, created_at, updated_at)
		VALUES (?, ?, 'hash', '通知测试', 0, ?, ?)`,
		id, "nt_"+hex.EncodeToString(buf[:]), now, now,
	)
	if err != nil {
		t.Fatalf("写入测试账号失败: %v", err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DELETE FROM users WHERE id = ?", id); err != nil {
			t.Logf("清理测试账号失败: %v", err)
		}
	})
	return id
}

// newTestNotification 构造一条待写入的通知并注册清理逻辑。
func newTestNotification(t *testing.T, db *sql.DB, receiverID, actorID int64) *Notification {
	t.Helper()

	n := &Notification{
		ID:         testNode(t).Generate().Int64(),
		ReceiverID: receiverID,
		ActorID:    actorID,
		Type:       TypeFollow,
		CreatedAt:  time.Now().UTC().Truncate(time.Millisecond),
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DELETE FROM notifications WHERE id = ?", n.ID); err != nil {
			t.Logf("清理测试通知失败: %v", err)
		}
	})
	return n
}

// isRead 读取通知的已读状态。
func isRead(t *testing.T, db *sql.DB, id int64) bool {
	t.Helper()

	var read uint8
	if err := db.QueryRow("SELECT is_read FROM notifications WHERE id = ?", id).Scan(&read); err != nil {
		t.Fatalf("读取已读状态失败: %v", err)
	}
	return read == 1
}

func TestRepositoryInsertIsIdempotent(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	receiverID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	n := newTestNotification(t, db, receiverID, actorID)
	ctx := context.Background()

	if err := repo.Insert(ctx, n); err != nil {
		t.Fatalf("首次写入失败: %v", err)
	}
	if err := repo.MarkRead(ctx, n.ID, receiverID); err != nil {
		t.Fatalf("标记已读失败: %v", err)
	}

	// 重复投递同一事件：主键冲突，不修改任何列。
	if err := repo.Insert(ctx, n); err != nil {
		t.Fatalf("重复写入应成功: %v", err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM notifications WHERE id = ?", n.ID).Scan(&count); err != nil {
		t.Fatalf("统计通知失败: %v", err)
	}
	if count != 1 {
		t.Errorf("通知条数 = %d, want 1", count)
	}
	if !isRead(t, db, n.ID) {
		t.Error("重复写入不应把已读通知改回未读")
	}
}

func TestRepositoryInsertRejectsNonDuplicateError(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	receiverID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	n := newTestNotification(t, db, receiverID, actorID)
	ctx := context.Background()

	// 非主键冲突（receiver_id 超出 BIGINT UNSIGNED 范围）不能被当成重复投递吞掉。
	invalid := *n
	invalid.ReceiverID = -1
	if err := repo.Insert(ctx, &invalid); err == nil {
		t.Fatal("非法数据应返回写入错误")
	}
}

func TestRepositoryListCursor(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	receiverID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	otherID := newTestUser(t, db)
	ctx := context.Background()

	// 三条通知按 ID 升序写入，列表应按 ID 倒序返回。
	first := newTestNotification(t, db, receiverID, actorID)
	second := newTestNotification(t, db, receiverID, actorID)
	third := newTestNotification(t, db, receiverID, actorID)
	// 别人的通知不进入列表。
	foreign := newTestNotification(t, db, otherID, actorID)
	for _, n := range []*Notification{first, second, third, foreign} {
		if err := repo.Insert(ctx, n); err != nil {
			t.Fatalf("写入通知失败: %v", err)
		}
	}

	items, err := repo.List(ctx, ListParams{ReceiverID: receiverID, Limit: 10})
	if err != nil {
		t.Fatalf("查询列表失败: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("列表条数 = %d, want 3", len(items))
	}
	if items[0].Notification.ID != third.ID || items[2].Notification.ID != first.ID {
		t.Errorf("列表未按 ID 倒序: %d, %d, %d", items[0].Notification.ID, items[1].Notification.ID, items[2].Notification.ID)
	}
	if items[0].Actor.ID != actorID || items[0].Actor.Username == "" {
		t.Errorf("触发者信息缺失: %+v", items[0].Actor)
	}
	if items[0].Notification.Type != TypeFollow || items[0].Notification.PostID != 0 ||
		items[0].Notification.CommentID != 0 || items[0].Notification.IsRead {
		t.Errorf("通知字段不符: %+v", items[0].Notification)
	}

	// 游标 id < cursor 只返回更早的通知。
	items, err = repo.List(ctx, ListParams{ReceiverID: receiverID, Cursor: second.ID, Limit: 10})
	if err != nil {
		t.Fatalf("查询列表失败: %v", err)
	}
	if len(items) != 1 || items[0].Notification.ID != first.ID {
		t.Fatalf("游标分页结果不符: %d 条", len(items))
	}

	// 多取一条由 service 负责；仓储只按 Limit 返回。
	items, err = repo.List(ctx, ListParams{ReceiverID: receiverID, Limit: 2})
	if err != nil {
		t.Fatalf("查询列表失败: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("列表条数 = %d, want 2", len(items))
	}
}

func TestRepositoryInsertAndListRootID(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	receiverID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	ctx := context.Background()
	n := newTestNotification(t, db, receiverID, actorID)
	n.Type = TypeReply
	n.PostID = testNode(t).Generate().Int64()
	n.CommentID = testNode(t).Generate().Int64()
	n.RootID = testNode(t).Generate().Int64()
	if err := repo.Insert(ctx, n); err != nil {
		t.Fatalf("写入通知失败: %v", err)
	}
	items, err := repo.List(ctx, ListParams{ReceiverID: receiverID, Limit: 10})
	if err != nil || len(items) != 1 {
		t.Fatalf("List = %+v err=%v", items, err)
	}
	if items[0].Notification.RootID != n.RootID || items[0].Notification.Type != TypeReply {
		t.Errorf("root_id 未持久化: %+v", items[0].Notification)
	}
}

func TestRepositoryUnreadCount(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	receiverID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	ctx := context.Background()

	before, err := repo.UnreadCount(ctx, receiverID)
	if err != nil {
		t.Fatalf("统计未读数失败: %v", err)
	}

	first := newTestNotification(t, db, receiverID, actorID)
	second := newTestNotification(t, db, receiverID, actorID)
	for _, n := range []*Notification{first, second} {
		if err := repo.Insert(ctx, n); err != nil {
			t.Fatalf("写入通知失败: %v", err)
		}
	}

	after, err := repo.UnreadCount(ctx, receiverID)
	if err != nil {
		t.Fatalf("统计未读数失败: %v", err)
	}
	if after != before+2 {
		t.Errorf("未读数 = %d, want %d", after, before+2)
	}

	if err := repo.MarkRead(ctx, first.ID, receiverID); err != nil {
		t.Fatalf("标记已读失败: %v", err)
	}
	afterRead, err := repo.UnreadCount(ctx, receiverID)
	if err != nil {
		t.Fatalf("统计未读数失败: %v", err)
	}
	if afterRead != before+1 {
		t.Errorf("单条已读后未读数 = %d, want %d", afterRead, before+1)
	}
}

func TestRepositoryMarkReadOwnership(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	receiverID := newTestUser(t, db)
	otherID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	n := newTestNotification(t, db, receiverID, actorID)
	ctx := context.Background()

	if err := repo.Insert(ctx, n); err != nil {
		t.Fatalf("写入通知失败: %v", err)
	}

	// 他人的通知按不存在处理。
	if err := repo.MarkRead(ctx, n.ID, otherID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("他人通知应返回 ErrNotFound，实际为 %v", err)
	}
	if isRead(t, db, n.ID) {
		t.Error("他人通知不应被标记已读")
	}

	// 不存在的通知同样返回 ErrNotFound。
	if err := repo.MarkRead(ctx, testNode(t).Generate().Int64(), receiverID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在的通知应返回 ErrNotFound，实际为 %v", err)
	}

	// 首次与重复已读都成功。
	if err := repo.MarkRead(ctx, n.ID, receiverID); err != nil {
		t.Fatalf("标记已读失败: %v", err)
	}
	if err := repo.MarkRead(ctx, n.ID, receiverID); err != nil {
		t.Fatalf("重复已读应成功: %v", err)
	}
	if !isRead(t, db, n.ID) {
		t.Error("通知应为已读")
	}
}

func TestRepositoryMarkAllRead(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	receiverID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	otherID := newTestUser(t, db)
	ctx := context.Background()

	first := newTestNotification(t, db, receiverID, actorID)
	second := newTestNotification(t, db, receiverID, actorID)
	foreign := newTestNotification(t, db, otherID, actorID)
	for _, n := range []*Notification{first, second, foreign} {
		if err := repo.Insert(ctx, n); err != nil {
			t.Fatalf("写入通知失败: %v", err)
		}
	}

	updated, err := repo.MarkAllRead(ctx, receiverID)
	if err != nil {
		t.Fatalf("全部已读失败: %v", err)
	}
	if updated != 2 {
		t.Errorf("更新条数 = %d, want 2", updated)
	}
	if !isRead(t, db, first.ID) || !isRead(t, db, second.ID) {
		t.Error("当前用户的通知应全部已读")
	}
	if isRead(t, db, foreign.ID) {
		t.Error("他人的通知不应被标记已读")
	}

	// 幂等：没有未读时返回 0。
	updated, err = repo.MarkAllRead(ctx, receiverID)
	if err != nil {
		t.Fatalf("重复全部已读失败: %v", err)
	}
	if updated != 0 {
		t.Errorf("重复调用更新条数 = %d, want 0", updated)
	}
}
