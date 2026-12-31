package follow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"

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

// lockFollowPairTx 按用户 ID 升序锁定双方账号行，并复核操作者正常、目标正常。
// 关系扩展的拉黑、好友申请接受与好友分组设置使用相同的锁顺序。
func lockFollowPairTx(ctx context.Context, tx *sql.Tx, actorID, targetID int64) error {
	ids := []int64{actorID, targetID}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	if ids[0] == ids[1] {
		ids = ids[:1]
	}
	args := make([]any, 0, len(ids))
	placeholders := ""
	for i, id := range ids {
		if i > 0 {
			placeholders += ","
		}
		placeholders += "?"
		args = append(args, id)
	}
	rows, err := tx.QueryContext(ctx,
		"SELECT id, status FROM users WHERE id IN ("+placeholders+") ORDER BY id FOR UPDATE", args...)
	if err != nil {
		return fmt.Errorf("锁定关注账号: %w", err)
	}
	defer func() { _ = rows.Close() }()
	statuses := make(map[int64]uint8, len(ids))
	for rows.Next() {
		var (
			id     int64
			status uint8
		)
		if err := rows.Scan(&id, &status); err != nil {
			return fmt.Errorf("读取关注账号: %w", err)
		}
		statuses[id] = status
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("遍历关注账号: %w", err)
	}
	actorStatus, ok := statuses[actorID]
	if !ok || actorStatus != 0 {
		return ErrAccountChanged
	}
	// 已注销或缺失的目标账号不可再写入关注；禁用账号仍由 service 在事务外统一拒绝，
	// 这里保留仓储层对禁用目标的兼容行为，避免与既有直接调用仓储的测试冲突。
	targetStatus, ok := statuses[targetID]
	if !ok || targetStatus == 2 {
		return ErrNotFound
	}
	return nil
}

func blockedEitherWayTx(ctx context.Context, tx *sql.Tx, a, b int64) (bool, error) {
	var found int
	err := tx.QueryRowContext(ctx, `
		SELECT 1 FROM user_blocks
		WHERE (blocker_id = ? AND blocked_id = ?) OR (blocker_id = ? AND blocked_id = ?)
		LIMIT 1 FOR SHARE`, a, b, b, a).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("查询拉黑关系: %w", err)
	}
	return true, nil
}

// Create 在单个事务内写入关注关系与 follow_created 事件。
// 并发重复关注由 uk_pair 裁决：发生 1062 冲突后，只有确认目标关系存在，
// 才回滚事务并返回 ErrAlreadyFollowing；其他冲突保留写入错误。
// 双方存在拉黑关系时返回 ErrBlocked；成为互关时顺带取消双方待处理好友申请。
func (r *Repository) Create(ctx context.Context, f *Follow, ev outbox.Event) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启关注事务: %w", err)
	}
	// 提交成功后 Rollback 返回 sql.ErrTxDone，可以忽略；事务不跨请求复用。
	defer func() { _ = tx.Rollback() }()

	if err := lockFollowPairTx(ctx, tx, f.FollowerID, f.FolloweeID); err != nil {
		return err
	}
	blocked, err := blockedEitherWayTx(ctx, tx, f.FollowerID, f.FolloweeID)
	if err != nil {
		return err
	}
	if blocked {
		return ErrBlocked
	}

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

	// 新关注补齐后若已互关，取消这一对用户之间仍待处理的好友申请。
	var reverse int
	err = tx.QueryRowContext(ctx,
		"SELECT 1 FROM follows WHERE follower_id = ? AND followee_id = ? FOR SHARE",
		f.FolloweeID, f.FollowerID,
	).Scan(&reverse)
	if err == nil {
		low, high := f.FollowerID, f.FolloweeID
		if low > high {
			low, high = high, low
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE friend_requests
			SET status = 3, updated_at = ?, handled_at = ?
			WHERE status = 0 AND user_low = ? AND user_high = ?`,
			f.CreatedAt, f.CreatedAt, low, high); err != nil {
			return fmt.Errorf("取消已互关用户的好友申请: %w", err)
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("确认互关关系: %w", err)
	}

	if err := tx.Commit(); err != nil {
		// 提交结果可能未知；PUT 关注本身幂等，客户端重试不会产生重复关系与事件。
		return fmt.Errorf("提交关注事务: %w", err)
	}
	return nil
}

// Delete 物理删除关注关系，并在同一事务内移除双方的好友分组归属。
// 关系不存在时不影响返回结果，由调用方按幂等处理。
func (r *Repository) Delete(ctx context.Context, followerID, followeeID int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启取关事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// 锁定关注者账号行，与好友分组设置等锁定双方账号的事务串行。
	var locked int64
	if err := tx.QueryRowContext(ctx,
		"SELECT id FROM users WHERE id = ? FOR UPDATE", followerID).Scan(&locked); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("锁定关注者账号: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM follows WHERE follower_id = ? AND followee_id = ?",
		followerID, followeeID,
	); err != nil {
		return fmt.Errorf("删除关注关系: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM friend_group_members
		WHERE (user_id = ? AND friend_id = ?) OR (user_id = ? AND friend_id = ?)`,
		followerID, followeeID, followeeID, followerID); err != nil {
		return fmt.Errorf("移除取关双方好友分组归属: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交取关事务: %w", err)
	}
	return nil
}

// Blocked 查询双方是否存在任一方向的拉黑关系。
func (r *Repository) Blocked(ctx context.Context, a, b int64) (bool, error) {
	var found int
	err := r.db.QueryRowContext(ctx, `
		SELECT 1 FROM user_blocks
		WHERE (blocker_id = ? AND blocked_id = ?) OR (blocker_id = ? AND blocked_id = ?)
		LIMIT 1`, a, b, b, a).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("查询拉黑关系: %w", err)
	}
	return true, nil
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
