package follow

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
	driver "github.com/go-sql-driver/mysql"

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
// 仓储测试使用节点 1001，与 post 包的 1000 区分，避免 outbox ID 冲突。
func testNode(t *testing.T) *snowflake.Node {
	t.Helper()
	nodeOnce.Do(func() { sharedID, nodeErr = snowflake.NewNode(1001) })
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
func newTestUser(t *testing.T, db *sql.DB, status uint8) int64 {
	t.Helper()

	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("生成随机用户名失败: %v", err)
	}
	id := time.Now().UnixNano()
	now := time.Now().UTC().Truncate(time.Millisecond)

	_, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, status, created_at, updated_at)
		VALUES (?, ?, 'hash', '关注测试', ?, ?, ?)`,
		id, "ft_"+hex.EncodeToString(buf[:]), status, now, now,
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

// newTestFollow 构造一条待写入的关注关系与事件，并注册清理逻辑。
func newTestFollow(t *testing.T, db *sql.DB, followerID, followeeID int64) (*Follow, outbox.Event) {
	t.Helper()

	now := time.Now().UTC().Truncate(time.Millisecond)
	f := &Follow{
		ID:         testNode(t).Generate().Int64(),
		FollowerID: followerID,
		FolloweeID: followeeID,
		CreatedAt:  now,
	}
	ev := outbox.Event{
		ID:        testNode(t).Generate().Int64(),
		Type:      outbox.TypeFollowCreated,
		Payload:   outbox.NewFollowCreated(followerID, followeeID),
		CreatedAt: now,
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM follows WHERE id = ?", f.ID)
		_, _ = db.Exec("DELETE FROM outbox_events WHERE id = ?", ev.ID)
	})
	return f, ev
}

// countPair 统计关注关系与事件行数。
func countPair(t *testing.T, db *sql.DB, followerID, followeeID int64) (relations int, events int) {
	t.Helper()

	if err := db.QueryRow(
		"SELECT COUNT(*) FROM follows WHERE follower_id = ? AND followee_id = ?",
		followerID, followeeID,
	).Scan(&relations); err != nil {
		t.Fatalf("统计关注关系失败: %v", err)
	}
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM outbox_events
		 WHERE type = 'follow_created'
		   AND JSON_EXTRACT(payload, '$.actor_id') = ?`,
		outbox.FormatID(followerID),
	).Scan(&events); err != nil {
		t.Fatalf("统计事件失败: %v", err)
	}
	return relations, events
}

func TestFollowRepositoryCreateAndDuplicate(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	followerID := newTestUser(t, db, 0)
	followeeID := newTestUser(t, db, 0)
	f, ev := newTestFollow(t, db, followerID, followeeID)
	ctx := context.Background()

	if err := repo.Create(ctx, f, ev); err != nil {
		t.Fatalf("首次关注失败: %v", err)
	}
	relations, events := countPair(t, db, followerID, followeeID)
	if relations != 1 || events != 1 {
		t.Fatalf("关系数 = %d, 事件数 = %d, want 1/1", relations, events)
	}

	// 重复关注：唯一索引冲突转换为哨兵错误，不写入新关系与事件。
	duplicate, duplicateEvent := newTestFollow(t, db, followerID, followeeID)
	if err := repo.Create(ctx, duplicate, duplicateEvent); !errors.Is(err, ErrAlreadyFollowing) {
		t.Fatalf("重复关注应返回 ErrAlreadyFollowing，实际为 %v", err)
	}
	relations, events = countPair(t, db, followerID, followeeID)
	if relations != 1 || events != 1 {
		t.Errorf("重复关注后关系数 = %d, 事件数 = %d, want 1/1", relations, events)
	}
}

func TestFollowRepositoryPrimaryKeyCollisionIsNotDuplicateFollow(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	followerID := newTestUser(t, db, 0)
	firstTargetID := newTestUser(t, db, 0)
	secondTargetID := newTestUser(t, db, 0)
	first, firstEvent := newTestFollow(t, db, followerID, firstTargetID)
	ctx := context.Background()

	if err := repo.Create(ctx, first, firstEvent); err != nil {
		t.Fatalf("首次关注失败: %v", err)
	}

	// 不同目标复用关系 ID，只触发主键冲突，不存在重复关注。
	second, secondEvent := newTestFollow(t, db, followerID, secondTargetID)
	second.ID = first.ID
	err := repo.Create(ctx, second, secondEvent)
	if err == nil || errors.Is(err, ErrAlreadyFollowing) {
		t.Fatalf("主键冲突应返回写入错误，实际为 %v", err)
	}
	var mysqlErr *driver.MySQLError
	if !errors.As(err, &mysqlErr) || mysqlErr.Number != erDupEntry {
		t.Fatalf("主键冲突应保留 MySQL 1062 错误，实际为 %v", err)
	}

	// 原有关系与事件保持不变，冲突请求不创建关系或新事件。
	relations, events := countPair(t, db, followerID, firstTargetID)
	if relations != 1 || events != 1 {
		t.Errorf("主键冲突后原有关系数 = %d, 事件数 = %d, want 1/1", relations, events)
	}
	relations, events = countPair(t, db, followerID, secondTargetID)
	if relations != 0 || events != 1 {
		t.Errorf("主键冲突后目标关系数 = %d, 事件数 = %d, want 0/1", relations, events)
	}
}

func TestFollowRepositoryConcurrentCreate(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	followerID := newTestUser(t, db, 0)
	followeeID := newTestUser(t, db, 0)
	ctx := context.Background()

	const workers = 8
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		success int
		dupes   int
		others  []error
	)

	for i := 0; i < workers; i++ {
		f, ev := newTestFollow(t, db, followerID, followeeID)
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := repo.Create(ctx, f, ev)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				success++
			case errors.Is(err, ErrAlreadyFollowing):
				dupes++
			default:
				others = append(others, err)
			}
		}()
	}
	wg.Wait()

	if len(others) > 0 {
		t.Fatalf("并发关注出现非预期错误: %v", others)
	}
	if success != 1 {
		t.Errorf("成功次数 = %d, want 1", success)
	}
	if dupes != workers-1 {
		t.Errorf("唯一索引冲突次数 = %d, want %d", dupes, workers-1)
	}

	// 并发关注只产生一条关系与一个事件。
	relations, events := countPair(t, db, followerID, followeeID)
	if relations != 1 || events != 1 {
		t.Errorf("关系数 = %d, 事件数 = %d, want 1/1", relations, events)
	}
}

func TestFollowRepositoryDeleteIsIdempotent(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	followerID := newTestUser(t, db, 0)
	followeeID := newTestUser(t, db, 0)
	f, ev := newTestFollow(t, db, followerID, followeeID)
	ctx := context.Background()

	if err := repo.Create(ctx, f, ev); err != nil {
		t.Fatalf("关注失败: %v", err)
	}
	if err := repo.Delete(ctx, followerID, followeeID); err != nil {
		t.Fatalf("取关失败: %v", err)
	}
	if relations, _ := countPair(t, db, followerID, followeeID); relations != 0 {
		t.Errorf("关系数 = %d, want 0", relations)
	}

	// 重复取关不报错。
	if err := repo.Delete(ctx, followerID, followeeID); err != nil {
		t.Fatalf("重复取关应成功: %v", err)
	}

	// 目标已禁用或不存在时仍可删除关系。
	disabledID := newTestUser(t, db, 1)
	disabled, disabledEvent := newTestFollow(t, db, followerID, disabledID)
	if err := repo.Create(ctx, disabled, disabledEvent); err != nil {
		t.Fatalf("关注失败: %v", err)
	}
	if err := repo.Delete(ctx, followerID, disabledID); err != nil {
		t.Fatalf("目标禁用时应仍可删除关系: %v", err)
	}
	if err := repo.Delete(ctx, followerID, testNode(t).Generate().Int64()); err != nil {
		t.Fatalf("目标不存在时应仍可删除: %v", err)
	}
}

func TestFollowRepositoryTargetStatus(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()

	activeID := newTestUser(t, db, 0)
	disabledID := newTestUser(t, db, 1)

	status, err := repo.TargetStatus(ctx, activeID)
	if err != nil || status != StatusActive {
		t.Fatalf("TargetStatus(active) = %d, %v", status, err)
	}
	status, err = repo.TargetStatus(ctx, disabledID)
	if err != nil || status != StatusDisabled {
		t.Fatalf("TargetStatus(disabled) = %d, %v", status, err)
	}
	if _, err := repo.TargetStatus(ctx, testNode(t).Generate().Int64()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在的账号应返回 ErrNotFound，实际为 %v", err)
	}
}

func TestFollowRepositoryExists(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	followerID := newTestUser(t, db, 0)
	followeeID := newTestUser(t, db, 0)
	f, ev := newTestFollow(t, db, followerID, followeeID)
	ctx := context.Background()

	following, err := repo.Exists(ctx, followerID, followeeID)
	if err != nil || following {
		t.Fatalf("未关注时 Exists = %t, %v; want false, nil", following, err)
	}

	if err := repo.Create(ctx, f, ev); err != nil {
		t.Fatalf("关注失败: %v", err)
	}
	following, err = repo.Exists(ctx, followerID, followeeID)
	if err != nil || !following {
		t.Fatalf("关注后 Exists = %t, %v; want true, nil", following, err)
	}

	if err := repo.Delete(ctx, followerID, followeeID); err != nil {
		t.Fatalf("取关失败: %v", err)
	}
	following, err = repo.Exists(ctx, followerID, followeeID)
	if err != nil || following {
		t.Fatalf("取关后 Exists = %t, %v; want false, nil", following, err)
	}
}
