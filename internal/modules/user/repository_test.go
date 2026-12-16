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
