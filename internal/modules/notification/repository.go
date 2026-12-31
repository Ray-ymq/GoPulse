package notification

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// notificationColumns 是读取通知时的固定列顺序，不使用 SELECT *。
const notificationColumns = "n.id, n.receiver_id, n.actor_id, n.type, n.post_id, n.comment_id, n.root_id, n.is_read, n.created_at"

// actorColumns 是读取触发者时的固定列顺序，与 notificationColumns 一起组成列表查询列。
const actorColumns = "u.id, u.username, u.nickname, u.avatar_url"

// Repository 读写 notifications 与 users 表，全部使用参数化 SQL 并传递调用 context。
type Repository struct {
	db *sql.DB
}

// NewRepository 创建通知仓储。
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// Insert 幂等写入一条通知。
//
// 主键冲突表示同一事件重复投递：不修改任何列，尤其不能把 is_read 重置为 0。
// 非主键冲突的错误照常返回，不使用 INSERT IGNORE。
// 写入前按用户 ID 升序共享锁定触发者与接收者，确认两者均正常，且不存在拉黑关系、
// 接收者也没有屏蔽触发者；不满足条件时视为无需通知，返回 nil 由消费者确认消息。
func (r *Repository) Insert(ctx context.Context, n *Notification) error {
	if n.ID <= 0 || n.ReceiverID <= 0 || n.ActorID <= 0 {
		return fmt.Errorf("通知参数无效")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启通知事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	ids := []int64{n.ActorID, n.ReceiverID}
	if ids[0] > ids[1] {
		ids[0], ids[1] = ids[1], ids[0]
	}
	var (
		rows *sql.Rows
	)
	if ids[0] == ids[1] {
		rows, err = tx.QueryContext(ctx,
			"SELECT id, status FROM users WHERE id = ? FOR SHARE", ids[0])
	} else {
		rows, err = tx.QueryContext(ctx,
			"SELECT id, status FROM users WHERE id IN (?, ?) ORDER BY id FOR SHARE", ids[0], ids[1])
	}
	if err != nil {
		return fmt.Errorf("锁定通知账号: %w", err)
	}
	active := make(map[int64]bool, 2)
	for rows.Next() {
		var (
			id     int64
			status uint8
		)
		if err := rows.Scan(&id, &status); err != nil {
			_ = rows.Close()
			return fmt.Errorf("读取通知账号: %w", err)
		}
		active[id] = status == 0
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("遍历通知账号: %w", err)
	}
	_ = rows.Close()
	if !active[n.ActorID] || !active[n.ReceiverID] {
		return nil
	}

	if n.ActorID != n.ReceiverID {
		var suppressed int
		err := tx.QueryRowContext(ctx, `
			SELECT
				EXISTS (
					SELECT 1 FROM user_blocks b
					WHERE (b.blocker_id = ? AND b.blocked_id = ?)
					   OR (b.blocker_id = ? AND b.blocked_id = ?)
				) OR EXISTS (
					SELECT 1 FROM user_mutes m
					WHERE m.muter_id = ? AND m.muted_id = ?
				)`,
			n.ReceiverID, n.ActorID, n.ActorID, n.ReceiverID,
			n.ReceiverID, n.ActorID,
		).Scan(&suppressed)
		if err != nil {
			return fmt.Errorf("检查通知抑制关系: %w", err)
		}
		if suppressed == 1 {
			return nil
		}
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO notifications (id, receiver_id, actor_id, type, post_id, comment_id, root_id, is_read, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?)
		ON DUPLICATE KEY UPDATE notifications.id = notifications.id`,
		n.ID, n.ReceiverID, n.ActorID, n.Type, n.PostID, n.CommentID, n.RootID, n.CreatedAt,
	); err != nil {
		return fmt.Errorf("写入通知: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交通知事务: %w", err)
	}
	return nil
}

// List 按通知 ID 倒序返回当前用户的通知，最多返回 params.Limit 条。
// 触发者资料通过一次 JOIN 取得；触发者行缺失、与接收者存在拉黑关系或被接收者屏蔽时不返回。
func (r *Repository) List(ctx context.Context, params ListParams) ([]Item, error) {
	var query strings.Builder
	query.WriteString(`
		SELECT ` + notificationColumns + `, ` + actorColumns + `
		FROM notifications n
		JOIN users u ON u.id = n.actor_id AND u.status <> 2
		WHERE n.receiver_id = ?
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = n.receiver_id AND b.blocked_id = n.actor_id)
			   OR (b.blocker_id = n.actor_id AND b.blocked_id = n.receiver_id)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM user_mutes m
			WHERE m.muter_id = n.receiver_id AND m.muted_id = n.actor_id
		  )`)

	args := make([]any, 0, 3)
	args = append(args, params.ReceiverID)
	// 只拼接固定片段，用户输入全部通过参数传递；第一页不拼接游标条件。
	if params.Cursor != 0 {
		query.WriteString(" AND n.id < ?")
		args = append(args, params.Cursor)
	}
	query.WriteString(" ORDER BY n.id DESC LIMIT ?")
	args = append(args, params.Limit)

	rows, err := r.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("查询通知列表: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]Item, 0, params.Limit)
	for rows.Next() {
		var item Item
		if err := rows.Scan(
			&item.Notification.ID, &item.Notification.ReceiverID, &item.Notification.ActorID,
			&item.Notification.Type, &item.Notification.PostID, &item.Notification.CommentID,
			&item.Notification.RootID, &item.Notification.IsRead, &item.Notification.CreatedAt,
			&item.Actor.ID, &item.Actor.Username, &item.Actor.Nickname, &item.Actor.AvatarURL,
		); err != nil {
			return nil, fmt.Errorf("读取通知: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历通知列表: %w", err)
	}
	return items, nil
}

// UnreadCount 统计当前用户的未读通知数，走 idx_receiver_read(receiver_id, is_read, id)。
func (r *Repository) UnreadCount(ctx context.Context, receiverID int64) (int64, error) {
	var count int64
	if err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM notifications n
		JOIN users u ON u.id = n.actor_id AND u.status <> 2
		WHERE n.receiver_id = ? AND n.is_read = 0
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = n.receiver_id AND b.blocked_id = n.actor_id)
			   OR (b.blocker_id = n.actor_id AND b.blocked_id = n.receiver_id)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM user_mutes m
			WHERE m.muter_id = n.receiver_id AND m.muted_id = n.actor_id
		  )`, receiverID,
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("统计未读通知: %w", err)
	}
	return count, nil
}

// MarkRead 把单条通知标记为已读，只作用于属于 receiverID 的通知。
//
// 影响 0 行时再确认一次归属：已读返回成功（幂等），不存在或不属于当前用户返回 ErrNotFound。
func (r *Repository) MarkRead(ctx context.Context, notificationID, receiverID int64) error {
	result, err := r.db.ExecContext(ctx, `
		UPDATE notifications SET is_read = 1
		WHERE id = ? AND receiver_id = ? AND is_read = 0`,
		notificationID, receiverID,
	)
	if err != nil {
		return fmt.Errorf("标记通知已读: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取已读更新行数: %w", err)
	}
	if affected > 0 {
		return nil
	}

	var found int
	err = r.db.QueryRowContext(ctx,
		"SELECT 1 FROM notifications WHERE id = ? AND receiver_id = ?",
		notificationID, receiverID,
	).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("确认通知归属: %w", err)
	}
	return nil
}

// MarkAllRead 把当前用户的全部未读通知标记为已读，返回本次实际更新条数。
func (r *Repository) MarkAllRead(ctx context.Context, receiverID int64) (int64, error) {
	result, err := r.db.ExecContext(ctx, `
		UPDATE notifications SET is_read = 1
		WHERE receiver_id = ? AND is_read = 0`, receiverID)
	if err != nil {
		return 0, fmt.Errorf("全部标记已读: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("读取已读更新行数: %w", err)
	}
	return affected, nil
}
