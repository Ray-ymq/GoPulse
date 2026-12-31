package interaction

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	driver "github.com/go-sql-driver/mysql"

	"gopulse/internal/modules/media"
	"gopulse/internal/modules/post"
	"gopulse/internal/outbox"
	"gopulse/internal/viewer"
)

// erDupEntry 是 MySQL 唯一索引冲突的错误号。
const erDupEntry = 1062

// postColumns 按帖子模块 postColumns 的相同顺序书写，扫描结果直接组装成 post.Item。
const postColumns = "p.id, p.user_id, p.content, p.like_count, p.comment_count, p.collect_count, p.created_at, p.updated_at, p.edited_at"

// authorColumns 按帖子模块 authorColumns 的相同顺序书写。
const authorColumns = "u.id, u.username, u.nickname, u.avatar_url"

// commentColumns 是读取评论时的固定列顺序，不使用 SELECT *。
const commentColumns = "c.id, c.post_id, c.user_id, c.content, c.status, c.created_at"

// countColumn 是 posts 的冗余计数列名，只接受本包定义的常量，不拼接用户输入。
type countColumn string

const (
	columnLikeCount    countColumn = "like_count"
	columnCollectCount countColumn = "collect_count"
	columnCommentCount countColumn = "comment_count"
)

// relationTable 是点赞与收藏关系表名，只接受本包定义的常量，不拼接用户输入。
type relationTable string

const (
	tableLikes    relationTable = "post_likes"
	tableCollects relationTable = "post_collects"
)

// Repository 读写互动相关表，全部使用参数化 SQL 并传递请求上下文。
type Repository struct {
	db *sql.DB
}

// NewRepository 创建互动仓储。
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// TargetAuthor 校验帖子对当前浏览者可见并返回作者 ID。
//
// 帖子不存在、已删除、作者行缺失或双方存在任一方向拉黑关系都返回 ErrNotFound；
// 作者被禁用不影响其帖子的可互动性。屏蔽不隐藏帖子详情，也不阻止互动。
// 预检不持锁，事务内的计数更新会再次通过 status = 0 复查。
func (r *Repository) TargetAuthor(ctx context.Context, postID int64) (int64, error) {
	viewerID := viewer.ID(ctx)
	var authorID int64
	err := r.db.QueryRowContext(ctx, `
		SELECT p.user_id
		FROM posts p
		JOIN users u ON u.id = p.user_id
		WHERE p.id = ? AND p.status = 0 AND u.status <> 2
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = p.user_id)
			   OR (b.blocker_id = p.user_id AND b.blocked_id = ?)
		  )`, postID, viewerID, viewerID).Scan(&authorID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("查询帖子作者: %w", err)
	}
	return authorID, nil
}

// FindAuthor 读取评论作者的展示信息。作者行缺失时返回 ErrNotFound。
func (r *Repository) FindAuthor(ctx context.Context, userID int64) (*post.Author, error) {
	var a post.Author
	err := r.db.QueryRowContext(ctx,
		"SELECT "+authorColumns+" FROM users u WHERE u.id = ?", userID,
	).Scan(&a.ID, &a.Username, &a.Nickname, &a.AvatarURL)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("读取评论作者: %w", err)
	}
	return &a, nil
}

// Like 在单个事务内写入点赞关系、增加计数并写入 like_created 事件，返回最新计数。
// ev 为 nil 表示作者是自己，不写事件。重复点赞返回 errRelationExists 与当前计数。
func (r *Repository) Like(ctx context.Context, l *Like, ev *outbox.Event) (int64, error) {
	return r.addRelation(ctx, tableLikes, columnLikeCount, l.ID, l.UserID, l.PostID, l.CreatedAt, ev)
}

// Collect 在单个事务内写入收藏关系并增加计数，返回最新计数。
// 收藏没有对应的事件类型，任何分支都不写 outbox。
func (r *Repository) Collect(ctx context.Context, c *Collect) (int64, error) {
	return r.addRelation(ctx, tableCollects, columnCollectCount, c.ID, c.UserID, c.PostID, c.CreatedAt, nil)
}

// Unlike 在单个事务内删除点赞关系并在影响 1 行时减少计数，返回最新计数。
// 关系不存在同样返回成功；posts 行不存在返回 ErrNotFound。
func (r *Repository) Unlike(ctx context.Context, userID, postID int64) (int64, error) {
	return r.removeRelation(ctx, tableLikes, columnLikeCount, userID, postID)
}

// Uncollect 在单个事务内删除收藏关系并在影响 1 行时减少计数，返回最新计数。
func (r *Repository) Uncollect(ctx context.Context, userID, postID int64) (int64, error) {
	return r.removeRelation(ctx, tableCollects, columnCollectCount, userID, postID)
}

// CreateComment 在单个事务内写入评论、增加帖子评论数并写入 comment_created 事件，
// 返回写入后的评论数。ev 为 nil 表示作者是自己，不写事件。
func (r *Repository) CreateComment(ctx context.Context, c *Comment, ev *outbox.Event) (int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("开启评论事务: %w", err)
	}
	// 提交成功后 Rollback 返回 sql.ErrTxDone，可以忽略；事务不跨请求复用。
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO comments (id, post_id, user_id, content, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		c.ID, c.PostID, c.AuthorID, c.Content, c.Status, c.CreatedAt,
	); err != nil {
		return 0, fmt.Errorf("写入评论: %w", err)
	}

	// 目标帖子在事务内被软删除时影响 0 行，整个事务回滚并返回 404。
	if err := incrementCount(ctx, tx, c.PostID, columnCommentCount); err != nil {
		return 0, err
	}
	if ev != nil {
		if err := outbox.Append(ctx, tx, *ev); err != nil {
			return 0, err
		}
	}
	count, err := readVisibleCount(ctx, tx, c.PostID, columnCommentCount)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		// 提交结果可能未知：评论可能已落库，重试会创建重复评论与重复通知。
		return 0, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return count, nil
}

// ListComments 按评论 ID 正序返回可见评论，最多返回 limit 条。
// 作者行缺失、与浏览者存在拉黑关系或被浏览者屏蔽的评论不返回；帖子可见性由调用方预检。
func (r *Repository) ListComments(ctx context.Context, postID, cursor int64, limit int) ([]CommentItem, error) {
	viewerID := viewer.ID(ctx)
	var query strings.Builder
	query.WriteString(`
		SELECT ` + commentColumns + `, ` + authorColumns + `
		FROM comments c
		JOIN users u ON u.id = c.user_id
		WHERE c.post_id = ? AND c.status = 0 AND u.status <> 2
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = c.user_id)
			   OR (b.blocker_id = c.user_id AND b.blocked_id = ?)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM user_mutes m
			WHERE m.muter_id = ? AND m.muted_id = c.user_id
		  )`)

	args := make([]any, 0, 6)
	args = append(args, postID, viewerID, viewerID, viewerID)
	// 只拼接固定片段，用户输入全部通过参数传递；第一页不拼接游标条件。
	if cursor != 0 {
		query.WriteString(" AND c.id > ?")
		args = append(args, cursor)
	}
	query.WriteString(" ORDER BY c.id ASC LIMIT ?")
	args = append(args, limit)

	rows, err := r.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("查询评论列表: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]CommentItem, 0, limit)
	for rows.Next() {
		var item CommentItem
		if err := rows.Scan(
			&item.Comment.ID, &item.Comment.PostID, &item.Comment.AuthorID,
			&item.Comment.Content, &item.Comment.Status, &item.Comment.CreatedAt,
			&item.Author.ID, &item.Author.Username, &item.Author.Nickname, &item.Author.AvatarURL,
		); err != nil {
			return nil, fmt.Errorf("读取评论: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历评论列表: %w", err)
	}
	return items, nil
}

// State 读取当前用户对单帖的点赞与收藏状态。帖子可见性由调用方预检。
func (r *Repository) State(ctx context.Context, userID, postID int64) (bool, bool, error) {
	var liked, collected bool
	err := r.db.QueryRowContext(ctx, `
		SELECT
			EXISTS(SELECT 1 FROM post_likes WHERE user_id = ? AND post_id = ?),
			EXISTS(SELECT 1 FROM post_collects WHERE user_id = ? AND post_id = ?)`,
		userID, postID, userID, postID,
	).Scan(&liked, &collected)
	if err != nil {
		return false, false, fmt.Errorf("查询互动状态: %w", err)
	}
	return liked, collected, nil
}

// LikedPosts 按点赞关系 ID 倒序返回当前用户赞过的可见帖子，最多返回 limit 条。
func (r *Repository) LikedPosts(ctx context.Context, userID, cursor int64, limit int) ([]PostItem, error) {
	return r.listPosts(ctx, tableLikes, userID, cursor, limit)
}

// CollectedPosts 按收藏关系 ID 倒序返回当前用户收藏的可见帖子，最多返回 limit 条。
func (r *Repository) CollectedPosts(ctx context.Context, userID, cursor int64, limit int) ([]PostItem, error) {
	return r.listPosts(ctx, tableCollects, userID, cursor, limit)
}

// addRelation 执行新增方向的事务：关系行 → 计数行 → outbox 行 → 计数回读。
// 重复关系返回 errRelationExists 与当前计数；目标帖子不可见返回 ErrNotFound。
func (r *Repository) addRelation(
	ctx context.Context, table relationTable, col countColumn,
	id, userID, postID int64, createdAt time.Time, ev *outbox.Event,
) (int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("开启互动事务: %w", err)
	}
	// 提交成功后 Rollback 返回 sql.ErrTxDone，可以忽略；事务不跨请求复用。
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx,
		"INSERT INTO "+string(table)+" (id, user_id, post_id, created_at) VALUES (?, ?, ?, ?)",
		id, userID, postID, createdAt,
	)
	if err != nil {
		var mysqlErr *driver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == erDupEntry {
			// 1062 也可能来自主键冲突：先用当前读确认关系确实存在。
			exists, lookupErr := relationExists(ctx, tx, table, userID, postID)
			if lookupErr != nil {
				return 0, lookupErr
			}
			if exists {
				// 重复请求：用当前读校验目标可见性并读取最新计数，随后回滚。
				count, readErr := readVisibleCount(ctx, tx, postID, col)
				if readErr != nil {
					return 0, readErr
				}
				return count, errRelationExists
			}
		}
		return 0, fmt.Errorf("写入互动关系: %w", err)
	}

	if err := incrementCount(ctx, tx, postID, col); err != nil {
		return 0, err
	}
	if ev != nil {
		if err := outbox.Append(ctx, tx, *ev); err != nil {
			return 0, err
		}
	}
	count, err := readVisibleCount(ctx, tx, postID, col)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		// 提交结果可能未知：PUT/DELETE 本身幂等，客户端重试安全。
		return 0, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return count, nil
}

// removeRelation 执行取消方向的事务：删除关系 → 影响 1 行时减少计数 → 计数回读。
// 关系不存在时计数不变；posts 行不存在返回 ErrNotFound。
func (r *Repository) removeRelation(
	ctx context.Context, table relationTable, col countColumn, userID, postID int64,
) (int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("开启互动事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.ExecContext(ctx,
		"DELETE FROM "+string(table)+" WHERE user_id = ? AND post_id = ?", userID, postID)
	if err != nil {
		return 0, fmt.Errorf("删除互动关系: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("读取删除行数: %w", err)
	}
	if affected > 0 {
		if err := decrementCount(ctx, tx, postID, col); err != nil {
			return 0, err
		}
	}

	// 取消方向只要求 posts 行存在：帖子被软删除后仍可取消，避免关系残留。
	count, err := readExistingCount(ctx, tx, postID, col)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return count, nil
}

// listPosts 按关系 ID 倒序返回帖子，查询走 idx_user(user_id, id)。
// 与当前用户存在拉黑关系或被当前用户屏蔽的作者，其帖子不出现在列表中。
func (r *Repository) listPosts(
	ctx context.Context, table relationTable, userID, cursor int64, limit int,
) ([]PostItem, error) {
	var query strings.Builder
	query.WriteString(`
		SELECT l.id, ` + postColumns + `, ` + authorColumns + `
		FROM ` + string(table) + ` l
		JOIN posts p ON p.id = l.post_id
		JOIN users u ON u.id = p.user_id
		WHERE l.user_id = ? AND p.status = 0 AND u.status <> 2
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = u.id)
			   OR (b.blocker_id = u.id AND b.blocked_id = ?)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM user_mutes m
			WHERE m.muter_id = ? AND m.muted_id = u.id
		  )`)

	args := make([]any, 0, 6)
	args = append(args, userID, userID, userID, userID)
	if cursor != 0 {
		query.WriteString(" AND l.id < ?")
		args = append(args, cursor)
	}
	query.WriteString(" ORDER BY l.id DESC LIMIT ?")
	args = append(args, limit)

	rows, err := r.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("查询互动帖子列表: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]PostItem, 0, limit)
	for rows.Next() {
		var item PostItem
		var editedAt sql.NullTime
		if err := rows.Scan(
			&item.RelationID,
			&item.Item.Post.ID, &item.Item.Post.AuthorID, &item.Item.Post.Content,
			&item.Item.Post.LikeCount, &item.Item.Post.CommentCount, &item.Item.Post.CollectCount,
			&item.Item.Post.CreatedAt, &item.Item.Post.UpdatedAt, &editedAt,
			&item.Item.Author.ID, &item.Item.Author.Username,
			&item.Item.Author.Nickname, &item.Item.Author.AvatarURL,
		); err != nil {
			return nil, fmt.Errorf("读取互动帖子: %w", err)
		}
		if editedAt.Valid {
			t := editedAt.Time
			item.Item.Post.EditedAt = &t
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历互动帖子列表: %w", err)
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.Item.Post.ID)
	}
	images, err := media.ListByPostIDs(ctx, r.db, ids)
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].Item.Post.Images = images[items[i].Item.Post.ID]
		if items[i].Item.Post.Images == nil {
			items[i].Item.Post.Images = []media.Image{}
		}
	}
	return items, nil
}

// relationExists 用当前读确认关系是否存在。
func relationExists(
	ctx context.Context, tx *sql.Tx, table relationTable, userID, postID int64,
) (bool, error) {
	var found int
	err := tx.QueryRowContext(ctx,
		"SELECT 1 FROM "+string(table)+" WHERE user_id = ? AND post_id = ? FOR SHARE",
		userID, postID,
	).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("确认互动关系: %w", err)
	}
	return true, nil
}

// incrementCount 增加计数。帖子在事务内不可见时影响 0 行并返回 ErrNotFound。
func incrementCount(ctx context.Context, tx *sql.Tx, postID int64, col countColumn) error {
	result, err := tx.ExecContext(ctx,
		"UPDATE posts SET "+string(col)+" = "+string(col)+" + 1 WHERE id = ? AND status = 0", postID)
	if err != nil {
		return fmt.Errorf("增加 %s: %w", col, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取 %s 更新行数: %w", col, err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// decrementCount 减少计数，附带 > 0 守卫避免 INT UNSIGNED 下溢报错。
// 计数已为 0 时不写入，人工改库造成的偏差接受，后续由数据修复脚本处理。
func decrementCount(ctx context.Context, tx *sql.Tx, postID int64, col countColumn) error {
	_, err := tx.ExecContext(ctx,
		"UPDATE posts SET "+string(col)+" = "+string(col)+" - 1 WHERE id = ? AND "+string(col)+" > 0", postID)
	if err != nil {
		return fmt.Errorf("减少 %s: %w", col, err)
	}
	return nil
}

// readVisibleCount 用当前读校验帖子可见性并读取计数：
// 帖子不存在、已删除或作者行缺失都返回 ErrNotFound。
//
// FOR SHARE OF p 只对 posts 行加共享锁：作者行只用于可见性校验，不需要锁定，
// 避免点赞事务与资料编辑互相等待。
func readVisibleCount(ctx context.Context, tx *sql.Tx, postID int64, col countColumn) (int64, error) {
	var count int64
	err := tx.QueryRowContext(ctx, `
		SELECT p.`+string(col)+`
		FROM posts p
		JOIN users u ON u.id = p.user_id
		WHERE p.id = ? AND p.status = 0 AND u.status <> 2
		FOR SHARE OF p`, postID).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("读取帖子计数: %w", err)
	}
	return count, nil
}

// readExistingCount 用当前读读取计数，只要求 posts 行存在。
// 取消点赞与取消收藏不要求帖子正常或作者行存在。
func readExistingCount(ctx context.Context, tx *sql.Tx, postID int64, col countColumn) (int64, error) {
	var count int64
	err := tx.QueryRowContext(ctx,
		"SELECT "+string(col)+" FROM posts WHERE id = ? FOR SHARE", postID,
	).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("读取帖子计数: %w", err)
	}
	return count, nil
}
