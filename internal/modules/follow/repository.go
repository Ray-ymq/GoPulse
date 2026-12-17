package follow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	driver "github.com/go-sql-driver/mysql"

	"gopulse/internal/outbox"
)

// erDupEntry 是 MySQL 唯一索引冲突的错误号。
const erDupEntry = 1062

// Repository 读写 follows 与 users 表，全部使用参数化 SQL 并传递请求上下文。
type Repository struct {
	db *sql.DB
}

// NewRepository 创建关注仓储。
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// Create 在单个事务内写入关注关系与 follow_created 事件。
// 并发重复关注由 uk_pair 裁决：发生 1062 冲突后，只有确认目标关系存在，
// 才回滚事务并返回 ErrAlreadyFollowing；其他冲突保留写入错误。
func (r *Repository) Create(ctx context.Context, f *Follow, ev outbox.Event) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启关注事务: %w", err)
	}
	// 提交成功后 Rollback 返回 sql.ErrTxDone，可以忽略；事务不跨请求复用。
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO follows (id, follower_id, followee_id, created_at)
		VALUES (?, ?, ?, ?)`,
		f.ID, f.FollowerID, f.FolloweeID, f.CreatedAt,
	); err != nil {
		var mysqlErr *driver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == erDupEntry {
			// 1062 也可能来自主键冲突；使用当前读确认目标关系是否存在。
			var found int
			lookupErr := tx.QueryRowContext(ctx,
				"SELECT 1 FROM follows WHERE follower_id = ? AND followee_id = ? FOR SHARE",
				f.FollowerID, f.FolloweeID,
			).Scan(&found)
			if lookupErr == nil {
				return ErrAlreadyFollowing
			}
			if !errors.Is(lookupErr, sql.ErrNoRows) {
				return fmt.Errorf("确认关注关系: %w", lookupErr)
			}
		}
		return fmt.Errorf("写入关注关系: %w", err)
	}

	if err := outbox.Append(ctx, tx, ev); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		// 提交结果可能未知；PUT 关注本身幂等，客户端重试不会产生重复关系与事件。
		return fmt.Errorf("提交关注事务: %w", err)
	}
	return nil
}

// Delete 物理删除关注关系。关系不存在时不影响返回结果，由调用方按幂等处理。
func (r *Repository) Delete(ctx context.Context, followerID, followeeID int64) error {
	_, err := r.db.ExecContext(ctx,
		"DELETE FROM follows WHERE follower_id = ? AND followee_id = ?",
		followerID, followeeID,
	)
	if err != nil {
		return fmt.Errorf("删除关注关系: %w", err)
	}
	return nil
}

// TargetStatus 只查询目标账号状态。账号不存在时返回 ErrNotFound。
func (r *Repository) TargetStatus(ctx context.Context, userID int64) (Status, error) {
	var status Status
	err := r.db.QueryRowContext(ctx, "SELECT status FROM users WHERE id = ?", userID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("查询目标账号状态: %w", err)
	}
	return status, nil
}

// Exists 查询关注关系是否存在，供关注状态读取使用。
func (r *Repository) Exists(ctx context.Context, followerID, followeeID int64) (bool, error) {
	var exists int
	err := r.db.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM follows WHERE follower_id = ? AND followee_id = ?)",
		followerID, followeeID,
	).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("查询关注关系: %w", err)
	}
	return exists == 1, nil
}
