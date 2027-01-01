package user

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	driver "github.com/go-sql-driver/mysql"

	"gopulse/internal/viewer"
)

// erDupEntry 是 MySQL 唯一索引冲突的错误号。
const erDupEntry = 1062

// userColumns 是查询账号资料时的固定列顺序。
const userColumns = "id, username, nickname, avatar_url, bio, status, auth_version, created_at, updated_at"

// Repository 读写 users 表，全部使用参数化 SQL 并传递请求上下文。
type Repository struct {
	db *sql.DB
}

// NewRepository 创建账号仓储。
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// Create 插入新账号。用户名冲突由唯一索引 uk_username 判定，返回 ErrUsernameTaken。
func (r *Repository) Create(ctx context.Context, u *User, passwordHash string) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO users (id, username, password_hash, nickname, avatar_url, bio, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.Username, passwordHash, u.Nickname, u.AvatarURL, u.Bio, uint8(u.Status), u.CreatedAt, u.UpdatedAt,
	)
	if err != nil {
		var mysqlErr *driver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == erDupEntry {
			return ErrUsernameTaken
		}
		return fmt.Errorf("插入用户: %w", err)
	}
	return nil
}

// FindByUsername 按用户名查询账号与密码哈希。账号不存在时返回 ErrNotFound。
func (r *Repository) FindByUsername(ctx context.Context, username string) (*User, string, error) {
	row := r.db.QueryRowContext(ctx, "SELECT "+userColumns+", password_hash FROM users WHERE username = ?", username)

	var (
		u    User
		hash string
	)
	if err := scanUser(row, &u, &hash); err != nil {
		return nil, "", err
	}
	return &u, hash, nil
}

// FindByID 按用户 ID 查询账号资料。账号不存在时返回 ErrNotFound。
func (r *Repository) FindByID(ctx context.Context, userID int64) (*User, error) {
	row := r.db.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE id = ?", userID)

	var u User
	if err := scanUser(row, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// publicProfileQuery 查询公开主页所需的账号资料与统计。
// 帖子只统计未删除的行；关注与粉丝按关系表当前行计数。
const publicProfileQuery = `
	SELECT u.id, u.username, u.nickname, u.avatar_url, u.bio, u.status, u.created_at, u.updated_at,
		(SELECT COUNT(*) FROM posts p WHERE p.user_id = u.id AND p.status = 0),
		(SELECT COUNT(*) FROM follows f WHERE f.follower_id = u.id),
		(SELECT COUNT(*) FROM follows f WHERE f.followee_id = u.id)
	FROM users u
	WHERE u.id = ?
	  AND NOT EXISTS (
		SELECT 1 FROM user_blocks b
		WHERE (b.blocker_id = ? AND b.blocked_id = u.id)
		   OR (b.blocker_id = u.id AND b.blocked_id = ?)
	  )`

// FindPublicByID 查询公开主页的资料与统计。账号不存在、已注销或与当前浏览者存在拉黑关系时返回 ErrNotFound。
func (r *Repository) FindPublicByID(ctx context.Context, userID int64) (*PublicProfile, error) {
	var p PublicProfile
	viewerID := viewer.ID(ctx)
	err := r.db.QueryRowContext(ctx, publicProfileQuery, userID, viewerID, viewerID).Scan(
		&p.ID, &p.Username, &p.Nickname, &p.AvatarURL, &p.Bio, &p.Status, &p.CreatedAt, &p.UpdatedAt,
		&p.PostCount, &p.FollowingCount, &p.FollowerCount,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("读取公开用户资料: %w", err)
	}
	return &p, nil
}

// AccountState 查询账号状态与登录态版本，供鉴权中间件使用。
func (r *Repository) AccountState(ctx context.Context, userID int64) (AccountState, error) {
	var state AccountState
	err := r.db.QueryRowContext(ctx,
		"SELECT status, auth_version FROM users WHERE id = ?", userID,
	).Scan(&state.Status, &state.AuthVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return AccountState{}, ErrNotFound
	}
	if err != nil {
		return AccountState{}, fmt.Errorf("查询账号状态: %w", err)
	}
	return state, nil
}

// AccountStatus 只查询账号状态，保留用于兼容调用方。
func (r *Repository) AccountStatus(ctx context.Context, userID int64) (Status, error) {
	state, err := r.AccountState(ctx, userID)
	if err != nil {
		return 0, err
	}
	return state.Status, nil
}

// UpdateProfile 更新允许编辑的资料字段并返回更新后的账号。
// 提交与原值相同的资料也算成功：结果以重新查询到的行为准，不看受影响行数。
func (r *Repository) UpdateProfile(ctx context.Context, userID int64, patch ProfilePatch) (*User, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("开启更新事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	sets := make([]string, 0, 3)
	args := make([]any, 0, 4)
	if patch.Nickname != nil {
		sets = append(sets, "nickname = ?")
		args = append(args, *patch.Nickname)
	}
	if patch.AvatarURL != nil {
		sets = append(sets, "avatar_url = ?")
		args = append(args, *patch.AvatarURL)
	}
	if patch.Bio != nil {
		sets = append(sets, "bio = ?")
		args = append(args, *patch.Bio)
	}

	if len(sets) > 0 {
		args = append(args, userID)
		query := "UPDATE users SET " + strings.Join(sets, ", ") + " WHERE id = ?"
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return nil, fmt.Errorf("更新用户资料: %w", err)
		}
	}

	u, err := findUser(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("提交更新用户资料: %w", err)
	}
	return u, nil
}

// queryer 抽象 *sql.DB 与 *sql.Tx 的查询能力。
type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func findUser(ctx context.Context, q queryer, userID int64) (*User, error) {
	var u User
	err := scanUser(q.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE id = ?", userID), &u)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// scanUser 按 userColumns 的顺序读取账号，extra 用于追加 password_hash。
func scanUser(row *sql.Row, u *User, extra ...any) error {
	dest := []any{&u.ID, &u.Username, &u.Nickname, &u.AvatarURL, &u.Bio, &u.Status, &u.AuthVersion, &u.CreatedAt, &u.UpdatedAt}
	dest = append(dest, extra...)

	err := row.Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("读取用户: %w", err)
	}
	return nil
}
