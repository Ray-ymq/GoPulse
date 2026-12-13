package relay

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/snowflake"

	"gopulse/internal/config"
	"gopulse/internal/infra/mysql"
	"gopulse/internal/outbox"
)

var (
	nodeOnce sync.Once
	sharedID *snowflake.Node
	nodeErr  error
)

// testNode 返回包内共享的雪花节点。
// relay 测试使用节点 1003，与 post（1000）、follow（1001）、notification（1002）区分。
func testNode(t *testing.T) *snowflake.Node {
	t.Helper()
	nodeOnce.Do(func() { sharedID, nodeErr = snowflake.NewNode(1003) })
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

// newPendingEvent 写入一条待发送事件并注册清理逻辑。
func newPendingEvent(t *testing.T, db *sql.DB) int64 {
	t.Helper()

	id := testNode(t).Generate().Int64()
	now := time.Now().UTC().Truncate(time.Millisecond)
	payload, err := json.Marshal(outbox.NewFollowCreated(1, 2))
	if err != nil {
		t.Fatalf("序列化 payload 失败: %v", err)
	}
	if _, err := db.Exec(`
		INSERT INTO outbox_events (id, type, payload, status, created_at, sent_at)
		VALUES (?, 'follow_created', ?, 0, ?, NULL)`,
		id, payload, now,
	); err != nil {
		t.Fatalf("写入测试事件失败: %v", err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DELETE FROM outbox_events WHERE id = ?", id); err != nil {
			t.Logf("清理测试事件失败: %v", err)
		}
	})
	return id
}

// eventStatus 返回事件的 status 与 sent_at。
func eventStatus(t *testing.T, db *sql.DB, id int64) (uint8, sql.NullTime) {
	t.Helper()

	var (
		status uint8
		sentAt sql.NullTime
	)
	if err := db.QueryRow(
		"SELECT status, sent_at FROM outbox_events WHERE id = ?", id,
	).Scan(&status, &sentAt); err != nil {
		t.Fatalf("读取事件状态失败: %v", err)
	}
	return status, sentAt
}

func TestMySQLStorePendingReturnsAscending(t *testing.T) {
	db := openTestDB(t)
	store := NewMySQLStore(db)
	first := newPendingEvent(t, db)
	second := newPendingEvent(t, db)
	ctx := context.Background()

	events, err := store.Pending(ctx, 1000)
	if err != nil {
		t.Fatalf("查询待发送事件失败: %v", err)
	}

	// 结果按 ID 升序，且包含刚写入的两条。
	var seen []int64
	for _, ev := range events {
		if ev.ID == first || ev.ID == second {
			seen = append(seen, ev.ID)
		}
	}
	if len(seen) != 2 {
		t.Fatalf("待发送事件中未找到测试事件: %v", seen)
	}
	if seen[0] >= seen[1] {
		t.Errorf("事件未按 ID 升序返回: %v", seen)
	}

	for _, ev := range events {
		if ev.ID != first {
			continue
		}
		if ev.Type != outbox.TypeFollowCreated {
			t.Errorf("type = %q", ev.Type)
		}
		if string(ev.Payload) == "" {
			t.Error("payload 不应为空")
		}
		var payload outbox.FollowCreated
		if err := json.Unmarshal(ev.Payload, &payload); err != nil {
			t.Fatalf("payload 不是合法 JSON: %v", err)
		}
		if payload.ActorID != "1" || payload.ReceiverID != "2" {
			t.Errorf("payload = %+v", payload)
		}
		if ev.CreatedAt.IsZero() {
			t.Error("created_at 不应为零值")
		}
	}
}

func TestMySQLStorePendingRespectsLimit(t *testing.T) {
	db := openTestDB(t)
	store := NewMySQLStore(db)
	newPendingEvent(t, db)
	newPendingEvent(t, db)

	events, err := store.Pending(context.Background(), 1)
	if err != nil {
		t.Fatalf("查询待发送事件失败: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("返回条数 = %d, want 1", len(events))
	}
}

func TestMySQLStoreMarkSent(t *testing.T) {
	db := openTestDB(t)
	store := NewMySQLStore(db)
	id := newPendingEvent(t, db)
	ctx := context.Background()

	sentAt := time.Now().UTC().Truncate(time.Millisecond)
	if err := store.MarkSent(ctx, []int64{id}, sentAt); err != nil {
		t.Fatalf("标记已发送失败: %v", err)
	}

	status, stored := eventStatus(t, db, id)
	if status != 1 {
		t.Errorf("status = %d, want 1", status)
	}
	if !stored.Valid {
		t.Fatal("sent_at 不应为 NULL")
	}
	if diff := stored.Time.Sub(sentAt); diff > time.Second || diff < -time.Second {
		t.Errorf("sent_at = %v, want ≈ %v", stored.Time, sentAt)
	}

	// 已发送的事件不再出现在待发送列表。
	events, err := store.Pending(ctx, 1000)
	if err != nil {
		t.Fatalf("查询待发送事件失败: %v", err)
	}
	for _, ev := range events {
		if ev.ID == id {
			t.Fatal("已发送事件不应再次返回")
		}
	}

	// 重复标记不报错，也不改写 sent_at。
	if err := store.MarkSent(ctx, []int64{id}, sentAt.Add(time.Hour)); err != nil {
		t.Fatalf("重复标记应成功: %v", err)
	}
	_, again := eventStatus(t, db, id)
	if !again.Valid || again.Time.Sub(sentAt) > time.Second || again.Time.Sub(sentAt) < -time.Second {
		t.Errorf("重复标记改写了 sent_at: %v", again.Time)
	}
}

func TestMySQLStoreMarkSentSkipsUnknownIDs(t *testing.T) {
	db := openTestDB(t)
	store := NewMySQLStore(db)
	id := newPendingEvent(t, db)

	// 不存在的 ID 不产生错误，也不影响同批其他事件。
	if err := store.MarkSent(context.Background(), []int64{id, testNode(t).Generate().Int64()},
		time.Now().UTC()); err != nil {
		t.Fatalf("标记已发送失败: %v", err)
	}
	if status, _ := eventStatus(t, db, id); status != 1 {
		t.Errorf("status = %d, want 1", status)
	}
}

func TestMySQLStoreMarkSentEmptyIsNoop(t *testing.T) {
	store := NewMySQLStore(openTestDB(t))
	if err := store.MarkSent(context.Background(), nil, time.Now()); err != nil {
		t.Fatalf("空切片不应执行 SQL: %v", err)
	}
}
