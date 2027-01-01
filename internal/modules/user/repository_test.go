package user

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"gopulse/internal/config"
	"gopulse/internal/infra/mysql"
)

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

func testUsername(t *testing.T) string {
	t.Helper()
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("生成随机用户名失败: %v", err)
	}
	return "it_" + hex.EncodeToString(buf[:])
}

// newTestUser 构造待写入的账号，并注册清理逻辑。
func newTestUser(t *testing.T, db *sql.DB) (*Repository, *User) {
	t.Helper()

	repo := NewRepository(db)
	now := time.Now().UTC().Truncate(time.Millisecond)
	u := &User{
		ID:        time.Now().UnixNano(),
		Username:  testUsername(t),
		Nickname:  "集成测试",
		Status:    StatusActive,
		CreatedAt: now,
		UpdatedAt: now,
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DELETE FROM users WHERE id = ?", u.ID); err != nil {
			t.Logf("清理测试账号失败: %v", err)
		}
	})
	return repo, u
}

func TestRepositoryCreateAndFind(t *testing.T) {
	db := openTestDB(t)
	repo, u := newTestUser(t, db)
	ctx := context.Background()

	if err := repo.Create(ctx, u, "$2a$10$abcdefghijklmnopqrstuv"); err != nil {
		t.Fatalf("写入账号失败: %v", err)
	}

	found, hash, err := repo.FindByUsername(ctx, u.Username)
	if err != nil {
		t.Fatalf("按用户名查询失败: %v", err)
	}
	if found.ID != u.ID || found.Username != u.Username || found.Nickname != u.Nickname {
		t.Errorf("查询结果与写入不一致: %+v", found)
	}
	if found.Status != StatusActive {
		t.Errorf("status = %d, want %d", found.Status, StatusActive)
	}
	if hash != "$2a$10$abcdefghijklmnopqrstuv" {
		t.Errorf("password_hash = %q", hash)
	}
	if found.CreatedAt.Location() != time.UTC {
		t.Errorf("created_at 时区 = %s, want UTC", found.CreatedAt.Location())
	}
	if !found.CreatedAt.Equal(u.CreatedAt) {
		t.Errorf("created_at = %s, want %s", found.CreatedAt, u.CreatedAt)
	}

	byID, err := repo.FindByID(ctx, u.ID)
	if err != nil {
		t.Fatalf("按 ID 查询失败: %v", err)
	}
	if byID.Username != u.Username {
		t.Errorf("按 ID 查询到 %q, want %q", byID.Username, u.Username)
	}

	status, err := repo.AccountStatus(ctx, u.ID)
	if err != nil {
		t.Fatalf("查询账号状态失败: %v", err)
	}
	if status != StatusActive {
		t.Errorf("status = %d, want %d", status, StatusActive)
	}
}

func TestRepositoryCreateRejectsDuplicateUsername(t *testing.T) {
	db := openTestDB(t)
	repo, u := newTestUser(t, db)
	ctx := context.Background()

	if err := repo.Create(ctx, u, "hash"); err != nil {
		t.Fatalf("首次写入失败: %v", err)
	}

	duplicate := *u
	duplicate.ID = u.ID + 1
	duplicate.CreatedAt = u.CreatedAt
	duplicate.UpdatedAt = u.UpdatedAt
	err := repo.Create(ctx, &duplicate, "hash")
	if !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("重复用户名应返回 ErrUsernameTaken，实际为 %v", err)
	}
}

func TestRepositoryNotFound(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()

	if _, _, err := repo.FindByUsername(ctx, "it_missing_user"); !errors.Is(err, ErrNotFound) {
		t.Errorf("FindByUsername 应返回 ErrNotFound，实际为 %v", err)
	}
	if _, err := repo.FindByID(ctx, -1); !errors.Is(err, ErrNotFound) {
		t.Errorf("FindByID 应返回 ErrNotFound，实际为 %v", err)
	}
	if _, err := repo.AccountStatus(ctx, -1); !errors.Is(err, ErrNotFound) {
		t.Errorf("AccountStatus 应返回 ErrNotFound，实际为 %v", err)
	}
	if _, err := repo.UpdateProfile(ctx, -1, ProfilePatch{Nickname: strPtr("x")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateProfile 应返回 ErrNotFound，实际为 %v", err)
	}
}

func TestRepositoryUpdateProfile(t *testing.T) {
	db := openTestDB(t)
	repo, u := newTestUser(t, db)
	ctx := context.Background()

	if err := repo.Create(ctx, u, "hash"); err != nil {
		t.Fatalf("写入账号失败: %v", err)
	}

	// 只更新提供的字段。
	updated, err := repo.UpdateProfile(ctx, u.ID, ProfilePatch{Nickname: strPtr("新昵称")})
	if err != nil {
		t.Fatalf("更新昵称失败: %v", err)
	}
	if updated.Nickname != "新昵称" {
		t.Errorf("昵称 = %q, want 新昵称", updated.Nickname)
	}
	if updated.AvatarURL != "" || updated.Bio != "" {
		t.Errorf("未提供的字段应保持原值: %+v", updated)
	}

	updated, err = repo.UpdateProfile(ctx, u.ID, ProfilePatch{
		AvatarURL: strPtr("https://example.com/a.png"),
		Bio:       strPtr("简介"),
	})
	if err != nil {
		t.Fatalf("更新头像与简介失败: %v", err)
	}
	if updated.Nickname != "新昵称" {
		t.Errorf("昵称应保持不变，实际为 %q", updated.Nickname)
	}
	if updated.AvatarURL != "https://example.com/a.png" || updated.Bio != "简介" {
		t.Errorf("资料未更新: %+v", updated)
	}

	// 清空头像与简介。
	updated, err = repo.UpdateProfile(ctx, u.ID, ProfilePatch{
		AvatarURL: strPtr(""),
		Bio:       strPtr(""),
	})
	if err != nil {
		t.Fatalf("清空失败: %v", err)
	}
	if updated.AvatarURL != "" || updated.Bio != "" {
		t.Errorf("头像与简介应被清空: %+v", updated)
	}

	// 提交与原值相同的资料也应成功。
	if _, err := repo.UpdateProfile(ctx, u.ID, ProfilePatch{Nickname: strPtr("新昵称")}); err != nil {
		t.Fatalf("提交原值应成功: %v", err)
	}
}

func TestRepositoryFindPublicByID(t *testing.T) {
	db := openTestDB(t)
	repo, u := newTestUser(t, db)
	otherRepo, other := newTestUser(t, db)
	ctx := context.Background()

	if err := repo.Create(ctx, u, "hash"); err != nil {
		t.Fatalf("写入账号失败: %v", err)
	}
	if err := otherRepo.Create(ctx, other, "hash"); err != nil {
		t.Fatalf("写入另一个账号失败: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	postID := now.UnixNano()
	deletedID := postID + 1
	followID := postID + 2
	followBackID := postID + 3
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM posts WHERE id IN (?, ?)", postID, deletedID)
		_, _ = db.Exec("DELETE FROM follows WHERE id IN (?, ?)", followID, followBackID)
	})

	// 一条可见帖子与一条已删除帖子；帖子计数只包含可见帖子。
	if _, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, status, created_at, updated_at)
		VALUES (?, ?, '公开主页测试', 0, ?, ?), (?, ?, '已删除', 1, ?, ?)`,
		postID, u.ID, now, now, deletedID, u.ID, now, now,
	); err != nil {
		t.Fatalf("写入测试帖子失败: %v", err)
	}
	// u 关注 other，other 回关 u：关注数与粉丝数各为 1。
	if _, err := db.Exec(`
		INSERT INTO follows (id, follower_id, followee_id, created_at)
		VALUES (?, ?, ?, ?), (?, ?, ?, ?)`,
		followID, u.ID, other.ID, now, followBackID, other.ID, u.ID, now,
	); err != nil {
		t.Fatalf("写入测试关注失败: %v", err)
	}

	p, err := repo.FindPublicByID(ctx, u.ID)
	if err != nil {
		t.Fatalf("查询公开资料失败: %v", err)
	}
	if p.Username != u.Username || p.Nickname != u.Nickname {
		t.Errorf("公开资料与写入不一致: %+v", p)
	}
	if p.PostCount != 1 || p.FollowingCount != 1 || p.FollowerCount != 1 {
		t.Errorf("统计 = %d/%d/%d, want 1/1/1", p.PostCount, p.FollowingCount, p.FollowerCount)
	}
	if _, err := repo.FindPublicByID(ctx, -1); !errors.Is(err, ErrNotFound) {
		t.Errorf("不存在的账号应返回 ErrNotFound，实际为 %v", err)
	}
}
