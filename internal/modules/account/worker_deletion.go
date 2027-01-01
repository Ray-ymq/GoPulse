package account

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
)

// deletionBatchQuerySize 是 IN 查询的固定分片大小，避免单条 SQL 参数过多。
const deletionBatchQuerySize = 200

// DeletionWorker 清理已注销账号的内容与关系。
type DeletionWorker struct {
	db  *sql.DB
	cfg config.AccountDeletionConfig
	log *zap.Logger
	now func() time.Time
	// 以下钩子仅用于测试同步点，生产环境为 nil。
	beforeRootLock     func()
	afterCommentChange func()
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

// processOne 使用 READ COMMITTED 事务领取并清理一个注销账号。
// READ COMMITTED 用于在锁定楼层后枚举最新已提交的回复，避免较早的一致性快照漏掉回复。
func (w *DeletionWorker) processOne(ctx context.Context) (bool, error) {
	tx, err := w.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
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

// deletionComment 是清理过程中从 comments 读取的行。
type deletionComment struct {
	ID       int64
	PostID   int64
	RootID   int64
	AuthorID int64
	Status   uint8
}

func (w *DeletionWorker) cleanupUser(ctx context.Context, tx *sql.Tx, userID int64, batch int) error {
	// 阶段 1：删除本人发起的互动关系并暂存计数变化，此阶段不更新帖子或评论计数。
	commentLikeCounts, err := deleteUserInteractionRows(ctx, tx, "comment_likes", "comment_id", userID, batch)
	if err != nil {
		return fmt.Errorf("清理注销评论点赞关系: %w", err)
	}
	postLikeCounts, err := deleteUserInteractionRows(ctx, tx, "post_likes", "post_id", userID, batch)
	if err != nil {
		return fmt.Errorf("清理注销帖子点赞关系: %w", err)
	}
	postCollectCounts, err := deleteUserInteractionRows(ctx, tx, "post_collects", "post_id", userID, batch)
	if err != nil {
		return fmt.Errorf("清理注销帖子收藏关系: %w", err)
	}

	// 收集本人正常评论与第 1 步删除的评论点赞目标，确定涉及的一级评论。
	ownComments, err := loadUserNormalComments(ctx, tx, userID)
	if err != nil {
		return err
	}
	targetComments, err := loadCommentsByIDs(ctx, tx, mapKeys(commentLikeCounts))
	if err != nil {
		return err
	}
	rootSet := make(map[int64]struct{})
	for _, c := range ownComments {
		root := c.RootID
		if root == 0 {
			root = c.ID
		}
		if root != 0 {
			rootSet[root] = struct{}{}
		}
	}
	for _, c := range targetComments {
		root := c.RootID
		if root == 0 {
			root = c.ID
		}
		if root != 0 {
			rootSet[root] = struct{}{}
		}
	}
	rootIDs := sortedKeys(rootSet)
	if w.beforeRootLock != nil {
		w.beforeRootLock()
	}

	// 阶段 2：先按 ID 升序锁定全部相关楼层。
	lockedRoots := make(map[int64]*deletionComment, len(rootIDs))
	for _, rootID := range rootIDs {
		row, err := lockCommentByID(ctx, tx, rootID)
		if err != nil {
			return err
		}
		if row != nil {
			lockedRoots[rootID] = row
		}
	}

	// 待删除的本人正常一级评论：其下所有正常回复都要级联软删除。
	deletedRoots := make(map[int64]bool)
	for _, rootID := range rootIDs {
		row := lockedRoots[rootID]
		if row != nil && row.RootID == 0 && row.AuthorID == userID && row.Status == 0 {
			deletedRoots[rootID] = true
		}
	}

	// 持有楼层锁后枚举楼层下的全部回复，再合并本人回复与待扣减点赞数的回复。
	replyIDSet := make(map[int64]struct{})
	if len(deletedRoots) > 0 {
		replies, err := loadRepliesUnderRoots(ctx, tx, sortedBoolKeys(deletedRoots))
		if err != nil {
			return err
		}
		for _, r := range replies {
			replyIDSet[r.ID] = struct{}{}
		}
	}
	for _, c := range ownComments {
		if c.RootID != 0 {
			replyIDSet[c.ID] = struct{}{}
		}
	}
	for _, c := range targetComments {
		if c.RootID != 0 {
			replyIDSet[c.ID] = struct{}{}
		}
	}
	replyIDs := sortedKeys(replyIDSet)
	lockedReplies := make(map[int64]*deletionComment, len(replyIDs))
	for _, replyID := range replyIDs {
		row, err := lockCommentByID(ctx, tx, replyID)
		if err != nil {
			return err
		}
		if row != nil {
			lockedReplies[replyID] = row
		}
	}

	// 阶段 3：完成所有评论变更，期间不更新或锁定帖子行。
	postCommentDeletes := make(map[int64]int64)
	rootReplyDeletes := make(map[int64]int64)

	for _, rootID := range sortedBoolKeys(deletedRoots) {
		row := lockedRoots[rootID]
		result, err := tx.ExecContext(ctx,
			"UPDATE comments SET status = 1 WHERE id = ? AND status = 0", rootID)
		if err != nil {
			return fmt.Errorf("软删除注销一级评论: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("读取一级评论删除行数: %w", err)
		}
		if affected > 0 && row != nil {
			postCommentDeletes[row.PostID] += affected
		}
	}
	for _, replyID := range replyIDs {
		row := lockedReplies[replyID]
		if row == nil || row.Status != 0 {
			continue
		}
		if !deletedRoots[row.RootID] && row.AuthorID != userID {
			continue
		}
		result, err := tx.ExecContext(ctx,
			"UPDATE comments SET status = 1 WHERE id = ? AND status = 0", replyID)
		if err != nil {
			return fmt.Errorf("软删除注销回复: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("读取回复删除行数: %w", err)
		}
		if affected > 0 {
			postCommentDeletes[row.PostID] += affected
			if !deletedRoots[row.RootID] {
				rootReplyDeletes[row.RootID] += affected
			}
		}
	}
	for rootID, count := range rootReplyDeletes {
		if count == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE comments SET reply_count = IF(reply_count >= ?, reply_count - ?, 0)
			WHERE id = ? AND root_id = 0 AND status = 0`, count, count, rootID); err != nil {
			return fmt.Errorf("修正楼层回复数: %w", err)
		}
	}
	for commentID, count := range commentLikeCounts {
		if count == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE comments SET like_count = IF(like_count >= ?, like_count - ?, 0)
			WHERE id = ?`, count, count, commentID); err != nil {
			return fmt.Errorf("修正评论点赞数: %w", err)
		}
	}

	if w.afterCommentChange != nil {
		w.afterCommentChange()
	}

	// 阶段 4：统一锁定帖子并修正计数、软删除本人正常帖子。
	postSet := make(map[int64]struct{})
	for postID := range postCommentDeletes {
		postSet[postID] = struct{}{}
	}
	for postID := range postLikeCounts {
		postSet[postID] = struct{}{}
	}
	for postID := range postCollectCounts {
		postSet[postID] = struct{}{}
	}
	ownPostIDs, err := loadUserNormalPosts(ctx, tx, userID)
	if err != nil {
		return err
	}
	for _, postID := range ownPostIDs {
		postSet[postID] = struct{}{}
	}
	for _, postID := range sortedKeys(postSet) {
		var (
			owner  int64
			status uint8
		)
		err := tx.QueryRowContext(ctx,
			"SELECT user_id, status FROM posts WHERE id = ? FOR UPDATE", postID,
		).Scan(&owner, &status)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return fmt.Errorf("锁定注销帖子: %w", err)
		}
		commentDec := postCommentDeletes[postID]
		likeDec := postLikeCounts[postID]
		collectDec := postCollectCounts[postID]
		if commentDec > 0 || likeDec > 0 || collectDec > 0 {
			if _, err := tx.ExecContext(ctx, `
				UPDATE posts SET
					comment_count = IF(comment_count >= ?, comment_count - ?, 0),
					like_count = IF(like_count >= ?, like_count - ?, 0),
					collect_count = IF(collect_count >= ?, collect_count - ?, 0)
				WHERE id = ?`,
				commentDec, commentDec, likeDec, likeDec, collectDec, collectDec, postID); err != nil {
				return fmt.Errorf("修正帖子互动计数: %w", err)
			}
		}
		if owner == userID && status == 0 {
			if _, err := tx.ExecContext(ctx,
				"UPDATE posts SET status = 1 WHERE id = ? AND status = 0", postID); err != nil {
				return fmt.Errorf("软删除注销帖子: %w", err)
			}
		}
	}

	// 帖子已全部不可见：该账号的图片（含待关联与上传中）统一解除关联并交给媒体清理 worker。
	if _, err := tx.ExecContext(ctx, `
		UPDATE post_images
		SET post_id = NULL, position = 0, status = 2, upload_expires_at = NULL, updated_at = ?
		WHERE user_id = ? AND status IN (0, 1, 3)`,
		w.now().UTC().Truncate(time.Millisecond), userID); err != nil {
		return fmt.Errorf("标记注销账号图片: %w", err)
	}

	// 阶段 5：清理其余数据，全部成功后才写入 purged_at 并提交。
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

// deleteUserInteractionRows 按批锁定并删除本人发起的互动关系，返回目标 ID → 实际删除条数。
func deleteUserInteractionRows(
	ctx context.Context, tx *sql.Tx, table, targetColumn string, userID int64, batch int,
) (map[int64]int64, error) {
	counts := make(map[int64]int64)
	for {
		rows, err := tx.QueryContext(ctx, `
			SELECT id, `+targetColumn+` FROM `+table+` WHERE user_id = ?
			ORDER BY id LIMIT ? FOR UPDATE`, userID, batch)
		if err != nil {
			return nil, err
		}
		type relationRow struct {
			id     int64
			target int64
		}
		var list []relationRow
		for rows.Next() {
			var row relationRow
			if err := rows.Scan(&row.id, &row.target); err != nil {
				_ = rows.Close()
				return nil, err
			}
			list = append(list, row)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
		if len(list) == 0 {
			break
		}
		ids := make([]any, len(list))
		for i, row := range list {
			ids[i] = row.id
		}
		result, err := tx.ExecContext(ctx,
			"DELETE FROM "+table+" WHERE id IN ("+placeholders(len(ids))+")", ids...)
		if err != nil {
			return nil, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		if affected != int64(len(list)) {
			return nil, fmt.Errorf("删除 %s 行数不一致: affected=%d want=%d", table, affected, len(list))
		}
		for _, row := range list {
			counts[row.target]++
		}
		if len(list) < batch {
			break
		}
	}
	return counts, nil
}

func loadUserNormalComments(ctx context.Context, tx *sql.Tx, userID int64) ([]deletionComment, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, post_id, root_id, user_id, status
		FROM comments WHERE user_id = ? AND status = 0`, userID)
	if err != nil {
		return nil, fmt.Errorf("查询注销评论: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var list []deletionComment
	for rows.Next() {
		var c deletionComment
		if err := rows.Scan(&c.ID, &c.PostID, &c.RootID, &c.AuthorID, &c.Status); err != nil {
			return nil, fmt.Errorf("读取注销评论: %w", err)
		}
		list = append(list, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历注销评论: %w", err)
	}
	return list, nil
}

func loadCommentsByIDs(ctx context.Context, tx *sql.Tx, ids []int64) ([]deletionComment, error) {
	var list []deletionComment
	for start := 0; start < len(ids); start += deletionBatchQuerySize {
		end := start + deletionBatchQuerySize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := tx.QueryContext(ctx, `
			SELECT id, post_id, root_id, user_id, status
			FROM comments WHERE id IN (`+placeholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("查询评论点赞目标: %w", err)
		}
		for rows.Next() {
			var c deletionComment
			if err := rows.Scan(&c.ID, &c.PostID, &c.RootID, &c.AuthorID, &c.Status); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("读取评论点赞目标: %w", err)
			}
			list = append(list, c)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("遍历评论点赞目标: %w", err)
		}
		_ = rows.Close()
	}
	return list, nil
}

func loadRepliesUnderRoots(ctx context.Context, tx *sql.Tx, rootIDs []int64) ([]deletionComment, error) {
	var list []deletionComment
	for start := 0; start < len(rootIDs); start += deletionBatchQuerySize {
		end := start + deletionBatchQuerySize
		if end > len(rootIDs) {
			end = len(rootIDs)
		}
		chunk := rootIDs[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := tx.QueryContext(ctx, `
			SELECT id, post_id, root_id, user_id, status
			FROM comments WHERE root_id IN (`+placeholders(len(chunk))+`) AND status = 0`, args...)
		if err != nil {
			return nil, fmt.Errorf("查询楼层回复: %w", err)
		}
		for rows.Next() {
			var c deletionComment
			if err := rows.Scan(&c.ID, &c.PostID, &c.RootID, &c.AuthorID, &c.Status); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("读取楼层回复: %w", err)
			}
			list = append(list, c)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("遍历楼层回复: %w", err)
		}
		_ = rows.Close()
	}
	return list, nil
}

func lockCommentByID(ctx context.Context, tx *sql.Tx, id int64) (*deletionComment, error) {
	var c deletionComment
	err := tx.QueryRowContext(ctx, `
		SELECT id, post_id, root_id, user_id, status
		FROM comments WHERE id = ? FOR UPDATE`, id,
	).Scan(&c.ID, &c.PostID, &c.RootID, &c.AuthorID, &c.Status)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("锁定注销评论: %w", err)
	}
	return &c, nil
}

func loadUserNormalPosts(ctx context.Context, tx *sql.Tx, userID int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx,
		"SELECT id FROM posts WHERE user_id = ? AND status = 0", userID)
	if err != nil {
		return nil, fmt.Errorf("查询注销帖子: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("读取注销帖子: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历注销帖子: %w", err)
	}
	return ids, nil
}

func sortedKeys(m map[int64]struct{}) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

func sortedBoolKeys(m map[int64]bool) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

func mapKeys(m map[int64]int64) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimRight(strings.Repeat("?,", n), ",")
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
