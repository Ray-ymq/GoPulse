package account

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
)

// DeletionWorker 清理已注销账号的内容与关系。
type DeletionWorker struct {
	db  *sql.DB
	cfg config.AccountDeletionConfig
	log *zap.Logger
	now func() time.Time
}

// NewDeletionWorker 创建注销清理 worker。
func NewDeletionWorker(db *sql.DB, cfg config.AccountDeletionConfig, log *zap.Logger) *DeletionWorker {
	return &DeletionWorker{db: db, cfg: cfg, log: log, now: time.Now}
}

// Run 持续清理注销账号直到 ctx 取消。
func (w *DeletionWorker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.cfg.Interval)
	defer ticker.Stop()
	for {
		for i := 0; i < 10; i++ {
			if ctx.Err() != nil {
				return
			}
			processed, err := w.processOne(ctx)
			if err != nil {
				w.log.Warn("清理注销账号失败", zap.Error(err))
				break
			}
			if !processed {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *DeletionWorker) processOne(ctx context.Context) (bool, error) {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("开启注销清理事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var userID int64
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM users
		WHERE status = 2 AND purged_at IS NULL
		ORDER BY id
		LIMIT 1
		FOR UPDATE SKIP LOCKED`).Scan(&userID)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("领取待清理账号: %w", err)
	}
	batch := w.cfg.BatchSize
	if batch <= 0 {
		batch = 50
	}
	if err := w.cleanupUser(ctx, tx, userID, batch); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE users SET purged_at = ? WHERE id = ? AND status = 2", w.now().UTC().Truncate(time.Millisecond), userID,
	); err != nil {
		return false, fmt.Errorf("标记注销清理完成: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("提交注销清理事务: %w", err)
	}
	return true, nil
}

func (w *DeletionWorker) cleanupUser(ctx context.Context, tx *sql.Tx, userID int64, batch int) error {
	// 评论软删除并按所属帖子减少评论计数。
	for {
		rows, err := tx.QueryContext(ctx, `
			SELECT id, post_id FROM comments
			WHERE user_id = ? AND status = 0
			ORDER BY id LIMIT ? FOR UPDATE`, userID, batch)
		if err != nil {
			return fmt.Errorf("查询注销评论: %w", err)
		}
		type commentRow struct {
			id     int64
			postID int64
		}
		var list []commentRow
		for rows.Next() {
			var row commentRow
			if err := rows.Scan(&row.id, &row.postID); err != nil {
				_ = rows.Close()
				return fmt.Errorf("读取注销评论: %w", err)
			}
			list = append(list, row)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("遍历注销评论: %w", err)
		}
		if len(list) == 0 {
			break
		}
		ids := make([]any, len(list))
		counts := map[int64]int{}
		for i, row := range list {
			ids[i] = row.id
			counts[row.postID]++
		}
		placeholders := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
		args := append([]any{}, ids...)
		if _, err := tx.ExecContext(ctx,
			"UPDATE comments SET status = 1 WHERE status = 0 AND id IN ("+placeholders+")", args...); err != nil {
			return fmt.Errorf("软删除注销评论: %w", err)
		}
		for postID, count := range counts {
			if _, err := tx.ExecContext(ctx, `
				UPDATE posts SET comment_count = IF(comment_count >= ?, comment_count - ?, 0)
				WHERE id = ?`, count, count, postID); err != nil {
				return fmt.Errorf("修正帖子评论数: %w", err)
			}
		}
		if len(list) < batch {
			break
		}
	}

	// 帖子软删除。
	for {
		rows, err := tx.QueryContext(ctx, `
			SELECT id FROM posts WHERE user_id = ? AND status = 0
			ORDER BY id LIMIT ? FOR UPDATE`, userID, batch)
		if err != nil {
			return fmt.Errorf("查询注销帖子: %w", err)
		}
		var ids []any
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return fmt.Errorf("读取注销帖子: %w", err)
			}
			ids = append(ids, id)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("遍历注销帖子: %w", err)
		}
		if len(ids) == 0 {
			break
		}
		placeholders := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
		if _, err := tx.ExecContext(ctx,
			"UPDATE posts SET status = 1 WHERE status = 0 AND id IN ("+placeholders+")", ids...); err != nil {
			return fmt.Errorf("软删除注销帖子: %w", err)
		}
		if len(ids) < batch {
			break
		}
	}

	// 帖子已全部不可见：该账号的图片（含未关联草稿）统一解除关联并交给媒体清理 worker。
	if _, err := tx.ExecContext(ctx, `
		UPDATE post_images
		SET post_id = NULL, position = 0, status = 2, updated_at = ?
		WHERE user_id = ? AND status IN (0, 1)`,
		w.now().UTC().Truncate(time.Millisecond), userID); err != nil {
		return fmt.Errorf("标记注销账号图片: %w", err)
	}

	if err := w.cleanupRelations(ctx, tx, "post_likes", "like_count", userID, batch); err != nil {
		return err
	}
	if err := w.cleanupRelations(ctx, tx, "post_collects", "collect_count", userID, batch); err != nil {
		return err
	}
	for {
		result, err := tx.ExecContext(ctx,
			"DELETE FROM follows WHERE follower_id = ? OR followee_id = ? LIMIT ?", userID, userID, batch)
		if err != nil {
			return fmt.Errorf("删除注销关注关系: %w", err)
		}
		affected, _ := result.RowsAffected()
		if affected < int64(batch) {
			break
		}
	}
	for {
		result, err := tx.ExecContext(ctx,
			"DELETE FROM notifications WHERE receiver_id = ? OR actor_id = ? LIMIT ?", userID, userID, batch)
		if err != nil {
			return fmt.Errorf("删除注销通知: %w", err)
		}
		affected, _ := result.RowsAffected()
		if affected < int64(batch) {
			break
		}
	}
	// 关系扩展数据：好友分组归属、分组、好友申请、拉黑与屏蔽。
	if err := deleteUserRows(ctx, tx, "friend_group_members", "user_id = ? OR friend_id = ?", []any{userID, userID}, batch); err != nil {
		return fmt.Errorf("删除注销好友分组归属: %w", err)
	}
	if err := deleteUserRows(ctx, tx, "friend_groups", "user_id = ?", []any{userID}, batch); err != nil {
		return fmt.Errorf("删除注销好友分组: %w", err)
	}
	if err := deleteUserRows(ctx, tx, "friend_requests", "from_user_id = ? OR to_user_id = ?", []any{userID, userID}, batch); err != nil {
		return fmt.Errorf("删除注销好友申请: %w", err)
	}
	if err := deleteUserRows(ctx, tx, "user_blocks", "blocker_id = ? OR blocked_id = ?", []any{userID, userID}, batch); err != nil {
		return fmt.Errorf("删除注销拉黑关系: %w", err)
	}
	if err := deleteUserRows(ctx, tx, "user_mutes", "muter_id = ? OR muted_id = ?", []any{userID, userID}, batch); err != nil {
		return fmt.Errorf("删除注销屏蔽关系: %w", err)
	}
	return nil
}

// deleteUserRows 按批删除注销账号的关系扩展行，表名与条件只来自本文件常量。
func deleteUserRows(ctx context.Context, tx *sql.Tx, table, where string, args []any, batch int) error {
	query := "DELETE FROM " + table + " WHERE " + where + " LIMIT ?"
	deleteArgs := append(append([]any{}, args...), batch)
	for {
		result, err := tx.ExecContext(ctx, query, deleteArgs...)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected < int64(batch) {
			return nil
		}
	}
}

func (w *DeletionWorker) cleanupRelations(ctx context.Context, tx *sql.Tx, table, countColumn string, userID int64, batch int) error {
	for {
		rows, err := tx.QueryContext(ctx, `
			SELECT id, post_id FROM `+table+` WHERE user_id = ?
			ORDER BY id LIMIT ? FOR UPDATE`, userID, batch)
		if err != nil {
			return fmt.Errorf("查询注销互动: %w", err)
		}
		type relationRow struct {
			id     int64
			postID int64
		}
		var list []relationRow
		for rows.Next() {
			var row relationRow
			if err := rows.Scan(&row.id, &row.postID); err != nil {
				_ = rows.Close()
				return fmt.Errorf("读取注销互动: %w", err)
			}
			list = append(list, row)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("遍历注销互动: %w", err)
		}
		if len(list) == 0 {
			break
		}
		ids := make([]any, len(list))
		counts := map[int64]int{}
		for i, row := range list {
			ids[i] = row.id
			counts[row.postID]++
		}
		placeholders := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
		if _, err := tx.ExecContext(ctx,
			"DELETE FROM "+table+" WHERE id IN ("+placeholders+")", ids...); err != nil {
			return fmt.Errorf("删除注销互动: %w", err)
		}
		for postID, count := range counts {
			if _, err := tx.ExecContext(ctx, `
				UPDATE posts SET `+countColumn+` = IF(`+countColumn+` >= ?, `+countColumn+` - ?, 0)
				WHERE id = ?`, count, count, postID); err != nil {
				return fmt.Errorf("修正帖子互动计数: %w", err)
			}
		}
		if len(list) < batch {
			break
		}
	}
	return nil
}
