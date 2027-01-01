package interaction

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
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
const commentColumns = "c.id, c.post_id, c.root_id, c.parent_id, c.reply_to_user_id, c.user_id, c.content, c.status, c.like_count, c.reply_count, c.created_at"

// commentAuthorColumns 是评论作者列，最后额外带账号状态供关系字段判断。
const commentAuthorColumns = "u.id, u.username, u.nickname, u.avatar_url, u.status"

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

// ParentTarget 预检直接父评论：必须属于当前帖子、正常且对当前浏览者可见。
func (r *Repository) ParentTarget(ctx context.Context, postID, parentID int64) (*ParentTarget, error) {
	viewerID := viewer.ID(ctx)
	var t ParentTarget
	err := r.db.QueryRowContext(ctx, `
		SELECT c.id, c.root_id, c.user_id, u.id, u.username, u.nickname, u.avatar_url
		FROM comments c
		JOIN users u ON u.id = c.user_id
		WHERE c.id = ? AND c.post_id = ? AND c.status = 0 AND u.status <> 2
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = c.user_id)
			   OR (b.blocker_id = c.user_id AND b.blocked_id = ?)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM user_mutes m
			WHERE m.muter_id = ? AND m.muted_id = c.user_id
		  )`, parentID, postID, viewerID, viewerID, viewerID,
	).Scan(&t.ID, &t.RootID, &t.AuthorID, &t.Author.ID, &t.Author.Username, &t.Author.Nickname, &t.Author.AvatarURL)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrCommentNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询父评论: %w", err)
	}
	return &t, nil
}

// CommentTarget 预检评论点赞目标，复核评论、帖子、作者与拉黑/屏蔽可见性。
func (r *Repository) CommentTarget(ctx context.Context, commentID int64) (*CommentTarget, error) {
	viewerID := viewer.ID(ctx)
	var t CommentTarget
	err := r.db.QueryRowContext(ctx, `
		SELECT c.post_id, p.user_id, c.user_id, c.root_id
		FROM comments c
		JOIN posts p ON p.id = c.post_id AND p.status = 0
		JOIN users cu ON cu.id = c.user_id AND cu.status <> 2
		JOIN users pu ON pu.id = p.user_id AND pu.status <> 2
		WHERE c.id = ? AND c.status = 0
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = p.user_id)
			   OR (b.blocker_id = p.user_id AND b.blocked_id = ?)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = c.user_id)
			   OR (b.blocker_id = c.user_id AND b.blocked_id = ?)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM user_mutes m
			WHERE m.muter_id = ? AND m.muted_id = c.user_id
		  )`, commentID, viewerID, viewerID, viewerID, viewerID, viewerID,
	).Scan(&t.PostID, &t.PostAuthorID, &t.AuthorID, &t.RootID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrCommentNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询评论点赞目标: %w", err)
	}
	return &t, nil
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

// CreateComment 在单个事务内写入评论或回复、维护帖子评论数与楼层回复数，
// 并写入对应事件。事务先锁定所需账号行并复核操作者状态与版本。
func (r *Repository) CreateComment(ctx context.Context, params CreateCommentParams) (*CreateCommentOutcome, error) {
	c := params.Comment
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("开启评论事务: %w", err)
	}
	// 提交成功后 Rollback 返回 sql.ErrTxDone，可以忽略；事务不跨请求复用。
	defer func() { _ = tx.Rollback() }()

	accountIDs := []int64{c.AuthorID, params.PostAuthorID}
	if params.ParentAuthorID != 0 {
		accountIDs = append(accountIDs, params.ParentAuthorID)
	}
	accounts, err := lockAccountsForShareTx(ctx, tx, accountIDs...)
	if err != nil {
		return nil, err
	}
	if err := validateActor(accounts, c.AuthorID, params.ActorVersion); err != nil {
		return nil, err
	}
	if !accountVisible(accounts, params.PostAuthorID) {
		return nil, ErrNotFound
	}
	blocked, err := blockedEitherWayTx(ctx, tx, c.AuthorID, params.PostAuthorID)
	if err != nil {
		return nil, err
	}
	if blocked {
		return nil, ErrNotFound
	}

	if params.ParentAuthorID == 0 {
		return r.createRootCommentTx(ctx, tx, c, params.Event)
	}
	if !accountVisible(accounts, params.ParentAuthorID) {
		return nil, ErrCommentNotFound
	}
	blocked, err = blockedEitherWayTx(ctx, tx, c.AuthorID, params.ParentAuthorID)
	if err != nil {
		return nil, err
	}
	if blocked {
		return nil, ErrCommentNotFound
	}
	muted, err := mutedTx(ctx, tx, c.AuthorID, params.ParentAuthorID)
	if err != nil {
		return nil, err
	}
	if muted {
		return nil, ErrCommentNotFound
	}
	return r.createReplyTx(ctx, tx, c, params)
}

func (r *Repository) createRootCommentTx(
	ctx context.Context, tx *sql.Tx, c *Comment, ev *outbox.Event,
) (*CreateCommentOutcome, error) {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO comments
			(id, post_id, root_id, parent_id, reply_to_user_id, user_id, content, like_count, reply_count, status, created_at)
		VALUES (?, ?, 0, 0, 0, ?, ?, 0, 0, ?, ?)`,
		c.ID, c.PostID, c.AuthorID, c.Content, c.Status, c.CreatedAt,
	); err != nil {
		return nil, fmt.Errorf("写入评论: %w", err)
	}
	if err := incrementCount(ctx, tx, c.PostID, columnCommentCount); err != nil {
		return nil, err
	}
	if ev != nil {
		if err := outbox.Append(ctx, tx, *ev); err != nil {
			return nil, err
		}
	}
	count, err := readVisibleCount(ctx, tx, c.PostID, columnCommentCount)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return &CreateCommentOutcome{CommentCount: count}, nil
}

func (r *Repository) createReplyTx(
	ctx context.Context, tx *sql.Tx, c *Comment, params CreateCommentParams,
) (*CreateCommentOutcome, error) {
	root, err := lockCommentTx(ctx, tx, c.RootID, true)
	if err != nil {
		return nil, err
	}
	if root == nil || root.Status != uint8(StatusNormal) || root.PostID != c.PostID || root.RootID != 0 {
		return nil, ErrCommentNotFound
	}
	parent := root
	if c.ParentID != c.RootID {
		parent, err = lockCommentTx(ctx, tx, c.ParentID, false)
		if err != nil {
			return nil, err
		}
		if parent == nil || parent.Status != uint8(StatusNormal) || parent.PostID != c.PostID ||
			parent.RootID != c.RootID || parent.AuthorID != c.ReplyToUserID ||
			parent.AuthorID != params.ParentAuthorID {
			return nil, ErrCommentNotFound
		}
	} else if root.AuthorID != c.ReplyToUserID || root.AuthorID != params.ParentAuthorID {
		return nil, ErrCommentNotFound
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO comments
			(id, post_id, root_id, parent_id, reply_to_user_id, user_id, content, like_count, reply_count, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?)`,
		c.ID, c.PostID, c.RootID, c.ParentID, c.ReplyToUserID, c.AuthorID, c.Content, c.Status, c.CreatedAt,
	); err != nil {
		return nil, fmt.Errorf("写入回复: %w", err)
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE comments SET reply_count = reply_count + 1
		WHERE id = ? AND root_id = 0 AND status = 0`, c.RootID)
	if err != nil {
		return nil, fmt.Errorf("增加楼层回复数: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("读取楼层回复数更新行数: %w", err)
	}
	if affected == 0 {
		return nil, ErrCommentNotFound
	}
	if err := incrementCount(ctx, tx, c.PostID, columnCommentCount); err != nil {
		return nil, err
	}
	if params.Event != nil {
		if err := outbox.Append(ctx, tx, *params.Event); err != nil {
			return nil, err
		}
	}
	count, err := readVisibleCount(ctx, tx, c.PostID, columnCommentCount)
	if err != nil {
		return nil, err
	}
	var replyCount int64
	if err := tx.QueryRowContext(ctx,
		"SELECT reply_count FROM comments WHERE id = ? FOR SHARE", c.RootID,
	).Scan(&replyCount); err != nil {
		return nil, fmt.Errorf("读取楼层回复数: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return &CreateCommentOutcome{CommentCount: count, RootReplyCount: replyCount}, nil
}

// LikeComment 在单个事务内写入评论点赞关系、维护计数并写入 comment_like_created 事件。
// 重复点赞确认关系存在后复核目标可见性并返回当前计数；目标不可见返回 ErrCommentNotFound。
func (r *Repository) LikeComment(
	ctx context.Context, like *CommentLike, ev *outbox.Event, actorVersion uint64, target CommentTarget,
) (int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("开启评论点赞事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	accounts, err := lockAccountsForShareTx(ctx, tx, like.UserID, target.PostAuthorID, target.AuthorID)
	if err != nil {
		return 0, err
	}
	if err := validateActor(accounts, like.UserID, actorVersion); err != nil {
		return 0, err
	}
	if !accountVisible(accounts, target.PostAuthorID) || !accountVisible(accounts, target.AuthorID) {
		return 0, ErrCommentNotFound
	}
	blocked, err := blockedEitherWayTx(ctx, tx, like.UserID, target.PostAuthorID)
	if err != nil {
		return 0, err
	}
	if blocked {
		return 0, ErrCommentNotFound
	}
	blocked, err = blockedEitherWayTx(ctx, tx, like.UserID, target.AuthorID)
	if err != nil {
		return 0, err
	}
	if blocked {
		return 0, ErrCommentNotFound
	}
	muted, err := mutedTx(ctx, tx, like.UserID, target.AuthorID)
	if err != nil {
		return 0, err
	}
	if muted {
		return 0, ErrCommentNotFound
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO comment_likes (id, user_id, comment_id, created_at)
		VALUES (?, ?, ?, ?)`, like.ID, like.UserID, like.CommentID, like.CreatedAt)
	if err != nil {
		var mysqlErr *driver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == erDupEntry {
			var found int
			lookupErr := tx.QueryRowContext(ctx, `
				SELECT 1 FROM comment_likes
				WHERE user_id = ? AND comment_id = ? FOR SHARE`,
				like.UserID, like.CommentID,
			).Scan(&found)
			if errors.Is(lookupErr, sql.ErrNoRows) {
				return 0, fmt.Errorf("写入评论点赞关系: %w", err)
			}
			if lookupErr != nil {
				return 0, fmt.Errorf("确认评论点赞关系: %w", lookupErr)
			}
			// 重复点赞：先锁定评论行，再锁定所属帖子，复核完整可见性并读取当前计数。
			locked, lockErr := lockCommentTx(ctx, tx, like.CommentID, false)
			if lockErr != nil {
				return 0, lockErr
			}
			if locked == nil || locked.Status != uint8(StatusNormal) || locked.PostID != target.PostID ||
				locked.AuthorID != target.AuthorID || locked.RootID != target.RootID {
				return 0, ErrCommentNotFound
			}
			if err := lockVisiblePostTx(ctx, tx, target.PostID, target.PostAuthorID); err != nil {
				return 0, err
			}
			return locked.LikeCount, errRelationExists
		}
		return 0, fmt.Errorf("写入评论点赞关系: %w", err)
	}

	result, err := tx.ExecContext(ctx, `
		UPDATE comments SET like_count = like_count + 1
		WHERE id = ? AND status = 0`, like.CommentID)
	if err != nil {
		return 0, fmt.Errorf("增加评论点赞数: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("读取评论点赞数更新行数: %w", err)
	}
	if affected == 0 {
		return 0, ErrCommentNotFound
	}
	locked, err := lockCommentTx(ctx, tx, like.CommentID, false)
	if err != nil {
		return 0, err
	}
	if locked == nil || locked.Status != uint8(StatusNormal) || locked.PostID != target.PostID ||
		locked.AuthorID != target.AuthorID || locked.RootID != target.RootID {
		return 0, ErrCommentNotFound
	}
	if err := lockVisiblePostTx(ctx, tx, target.PostID, target.PostAuthorID); err != nil {
		return 0, err
	}
	if ev != nil {
		if err := outbox.Append(ctx, tx, *ev); err != nil {
			return 0, err
		}
	}
	var count int64
	if err := tx.QueryRowContext(ctx,
		"SELECT like_count FROM comments WHERE id = ? FOR SHARE", like.CommentID,
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("读取评论点赞数: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return count, nil
}

// UnlikeComment 在单个事务内删除评论点赞关系并在影响 1 行时减少计数。
// 只要求评论行存在，不校验评论状态与可见性；评论行不存在返回 ErrCommentNotFound。
func (r *Repository) UnlikeComment(ctx context.Context, userID, commentID int64, actorVersion uint64) (int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("开启取消评论点赞事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	accounts, err := lockAccountsForShareTx(ctx, tx, userID)
	if err != nil {
		return 0, err
	}
	if err := validateActor(accounts, userID, actorVersion); err != nil {
		return 0, err
	}

	result, err := tx.ExecContext(ctx,
		"DELETE FROM comment_likes WHERE user_id = ? AND comment_id = ?", userID, commentID)
	if err != nil {
		return 0, fmt.Errorf("删除评论点赞关系: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("读取删除行数: %w", err)
	}
	if affected > 0 {
		if _, err := tx.ExecContext(ctx, `
			UPDATE comments SET like_count = like_count - 1
			WHERE id = ? AND like_count > 0`, commentID); err != nil {
			return 0, fmt.Errorf("减少评论点赞数: %w", err)
		}
	}
	var count int64
	err = tx.QueryRowContext(ctx,
		"SELECT like_count FROM comments WHERE id = ? FOR SHARE", commentID,
	).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrCommentNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("读取评论点赞数: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return count, nil
}

// ListComments 按评论 ID 正序返回可见的一级评论，附带点赞状态、关系与最多 2 条预览回复。
// 作者行缺失、与浏览者存在拉黑关系或被浏览者屏蔽的评论不返回；帖子可见性由调用方预检。
func (r *Repository) ListComments(ctx context.Context, postID, cursor int64, limit int) ([]CommentItem, error) {
	viewerID := viewer.ID(ctx)
	var query strings.Builder
	query.WriteString(`
		SELECT ` + commentColumns + `, ` + commentAuthorColumns + `
		FROM comments c
		JOIN users u ON u.id = c.user_id
		WHERE c.post_id = ? AND c.root_id = 0 AND c.status = 0 AND u.status <> 2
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
	rootIDs := make([]int64, 0, limit)
	for rows.Next() {
		item, err := scanCommentItem(rows)
		if err != nil {
			return nil, fmt.Errorf("读取评论: %w", err)
		}
		item.PreviewReplies = []CommentItem{}
		items = append(items, item)
		rootIDs = append(rootIDs, item.Comment.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历评论列表: %w", err)
	}
	if len(items) == 0 {
		return items, nil
	}

	previews, err := r.listPreviewReplies(ctx, viewerID, rootIDs)
	if err != nil {
		return nil, err
	}
	all := make([]*CommentItem, 0, len(items)*3)
	for i := range items {
		items[i].PreviewReplies = previews[items[i].Comment.ID]
		if items[i].PreviewReplies == nil {
			items[i].PreviewReplies = []CommentItem{}
		}
		all = append(all, &items[i])
		for j := range items[i].PreviewReplies {
			all = append(all, &items[i].PreviewReplies[j])
		}
	}
	if err := r.enrichCommentItems(ctx, viewerID, all); err != nil {
		return nil, err
	}
	return items, nil
}

// listPreviewReplies 批量读取每个一级评论下最多 2 条可见回复。
func (r *Repository) listPreviewReplies(
	ctx context.Context, viewerID int64, rootIDs []int64,
) (map[int64][]CommentItem, error) {
	if len(rootIDs) == 0 {
		return map[int64][]CommentItem{}, nil
	}
	idArgs := make([]any, 0, len(rootIDs))
	for _, id := range rootIDs {
		idArgs = append(idArgs, id)
	}
	args := make([]any, 0, len(idArgs)+3)
	args = append(args, idArgs...)
	args = append(args, viewerID, viewerID, viewerID)
	query := `
		SELECT t.id, t.post_id, t.root_id, t.parent_id, t.reply_to_user_id, t.user_id,
		       t.content, t.status, t.like_count, t.reply_count, t.created_at,
		       u.id, u.username, u.nickname, u.avatar_url, u.status
		FROM (
			SELECT c.id, c.post_id, c.root_id, c.parent_id, c.reply_to_user_id, c.user_id,
			       c.content, c.status, c.like_count, c.reply_count, c.created_at,
			       ROW_NUMBER() OVER (PARTITION BY c.root_id ORDER BY c.id ASC) AS rn
			FROM comments c
			JOIN users iu ON iu.id = c.user_id
			WHERE c.root_id IN (` + placeholders(len(rootIDs)) + `) AND c.status = 0 AND iu.status <> 2
			  AND NOT EXISTS (
				SELECT 1 FROM user_blocks b
				WHERE (b.blocker_id = ? AND b.blocked_id = c.user_id)
				   OR (b.blocker_id = c.user_id AND b.blocked_id = ?)
			  )
			  AND NOT EXISTS (
				SELECT 1 FROM user_mutes m
				WHERE m.muter_id = ? AND m.muted_id = c.user_id
			  )
		) t
		JOIN users u ON u.id = t.user_id
		WHERE t.rn <= 2
		ORDER BY t.root_id ASC, t.id ASC`

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询预览回复: %w", err)
	}
	defer func() { _ = rows.Close() }()
	result := make(map[int64][]CommentItem, len(rootIDs))
	for rows.Next() {
		item, err := scanCommentItem(rows)
		if err != nil {
			return nil, fmt.Errorf("读取预览回复: %w", err)
		}
		item.PreviewReplies = []CommentItem{}
		result[item.Comment.RootID] = append(result[item.Comment.RootID], item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历预览回复: %w", err)
	}
	return result, nil
}

// ListReplies 返回指定楼层下按回复 ID 正序的可见回复。
// 楼层不存在、已删除、属于其他帖子或对浏览者不可见时返回 ErrCommentNotFound。
func (r *Repository) ListReplies(
	ctx context.Context, postID, rootID, cursor int64, limit int,
) ([]CommentItem, error) {
	viewerID := viewer.ID(ctx)
	var found int
	err := r.db.QueryRowContext(ctx, `
		SELECT 1
		FROM comments c
		JOIN users u ON u.id = c.user_id
		WHERE c.id = ? AND c.post_id = ? AND c.root_id = 0 AND c.status = 0 AND u.status <> 2
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = c.user_id)
			   OR (b.blocker_id = c.user_id AND b.blocked_id = ?)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM user_mutes m
			WHERE m.muter_id = ? AND m.muted_id = c.user_id
		  )`, rootID, postID, viewerID, viewerID, viewerID,
	).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrCommentNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("确认楼层: %w", err)
	}

	var query strings.Builder
	query.WriteString(`
		SELECT ` + commentColumns + `, ` + commentAuthorColumns + `
		FROM comments c
		JOIN users u ON u.id = c.user_id
		WHERE c.post_id = ? AND c.root_id = ? AND c.status = 0 AND u.status <> 2
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = c.user_id)
			   OR (b.blocker_id = c.user_id AND b.blocked_id = ?)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM user_mutes m
			WHERE m.muter_id = ? AND m.muted_id = c.user_id
		  )`)
	args := []any{postID, rootID, viewerID, viewerID, viewerID}
	if cursor != 0 {
		query.WriteString(" AND c.id > ?")
		args = append(args, cursor)
	}
	query.WriteString(" ORDER BY c.id ASC LIMIT ?")
	args = append(args, limit)

	rows, err := r.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("查询回复列表: %w", err)
	}
	defer func() { _ = rows.Close() }()
	items := make([]CommentItem, 0, limit)
	for rows.Next() {
		item, err := scanCommentItem(rows)
		if err != nil {
			return nil, fmt.Errorf("读取回复: %w", err)
		}
		item.PreviewReplies = []CommentItem{}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历回复列表: %w", err)
	}
	all := make([]*CommentItem, len(items))
	for i := range items {
		all[i] = &items[i]
	}
	if err := r.enrichCommentItems(ctx, viewerID, all); err != nil {
		return nil, err
	}
	return items, nil
}

// enrichCommentItems 批量补充 reply_to_user、liked 与 relation，避免逐条查询。
func (r *Repository) enrichCommentItems(ctx context.Context, viewerID int64, items []*CommentItem) error {
	if len(items) == 0 {
		return nil
	}
	replyToIDs := make([]int64, 0, len(items))
	commentIDs := make([]int64, 0, len(items))
	authorSet := make(map[int64]struct{}, len(items))
	for _, item := range items {
		if item.Comment.ReplyToUserID != 0 {
			replyToIDs = append(replyToIDs, item.Comment.ReplyToUserID)
		}
		commentIDs = append(commentIDs, item.Comment.ID)
		if viewerID != 0 && item.Author.ID != viewerID && item.AuthorStatus == 0 {
			authorSet[item.Author.ID] = struct{}{}
		}
	}

	replyTo := map[int64]post.Author{}
	if ids := dedupeIDs(replyToIDs); len(ids) > 0 {
		rows, err := r.db.QueryContext(ctx, `
			SELECT id, username, nickname, avatar_url
			FROM users WHERE id IN (`+placeholders(len(ids))+`) AND status <> 2`,
			int64Args(ids)...)
		if err != nil {
			return fmt.Errorf("查询被回复用户: %w", err)
		}
		for rows.Next() {
			var a post.Author
			if err := rows.Scan(&a.ID, &a.Username, &a.Nickname, &a.AvatarURL); err != nil {
				_ = rows.Close()
				return fmt.Errorf("读取被回复用户: %w", err)
			}
			replyTo[a.ID] = a
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("遍历被回复用户: %w", err)
		}
		_ = rows.Close()
	}

	liked := map[int64]bool{}
	if viewerID != 0 && len(commentIDs) > 0 {
		ids := dedupeIDs(commentIDs)
		args := make([]any, 0, len(ids)+1)
		args = append(args, viewerID)
		args = append(args, int64Args(ids)...)
		rows, err := r.db.QueryContext(ctx, `
			SELECT comment_id FROM comment_likes
			WHERE user_id = ? AND comment_id IN (`+placeholders(len(ids))+`)`, args...)
		if err != nil {
			return fmt.Errorf("查询评论点赞状态: %w", err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return fmt.Errorf("读取评论点赞状态: %w", err)
			}
			liked[id] = true
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("遍历评论点赞状态: %w", err)
		}
		_ = rows.Close()
	}

	var relations map[int64]*CommentRelation
	if viewerID != 0 && len(authorSet) > 0 {
		authorIDs := make([]int64, 0, len(authorSet))
		for id := range authorSet {
			authorIDs = append(authorIDs, id)
		}
		sort.Slice(authorIDs, func(i, j int) bool { return authorIDs[i] < authorIDs[j] })
		var err error
		relations, err = r.loadCommentRelations(ctx, viewerID, authorIDs)
		if err != nil {
			return err
		}
	}

	for _, item := range items {
		if a, ok := replyTo[item.Comment.ReplyToUserID]; ok && item.Comment.ReplyToUserID != 0 {
			copy := a
			item.ReplyTo = &copy
		}
		item.Liked = liked[item.Comment.ID]
		if relations != nil {
			item.Relation = relations[item.Author.ID]
		}
	}
	return nil
}

// loadCommentRelations 用固定条数 SQL 批量读取双向关注、分组归属与待处理好友申请。
func (r *Repository) loadCommentRelations(
	ctx context.Context, viewerID int64, authorIDs []int64,
) (map[int64]*CommentRelation, error) {
	in := placeholders(len(authorIDs))
	idArgs := int64Args(authorIDs)

	following := make(map[int64]bool, len(authorIDs))
	followedBy := make(map[int64]bool, len(authorIDs))
	args := make([]any, 0, len(authorIDs)*2+2)
	args = append(args, viewerID)
	args = append(args, idArgs...)
	args = append(args, idArgs...)
	args = append(args, viewerID)
	rows, err := r.db.QueryContext(ctx, `
		SELECT follower_id, followee_id FROM follows
		WHERE (follower_id = ? AND followee_id IN (`+in+`))
		   OR (follower_id IN (`+in+`) AND followee_id = ?)`, args...)
	if err != nil {
		return nil, fmt.Errorf("查询评论作者关注关系: %w", err)
	}
	for rows.Next() {
		var followerID, followeeID int64
		if err := rows.Scan(&followerID, &followeeID); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("读取评论作者关注关系: %w", err)
		}
		if followerID == viewerID {
			following[followeeID] = true
		}
		if followeeID == viewerID {
			followedBy[followerID] = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("遍历评论作者关注关系: %w", err)
	}
	_ = rows.Close()

	groups := make(map[int64]*CommentGroupRef)
	groupArgs := make([]any, 0, len(authorIDs)+1)
	groupArgs = append(groupArgs, viewerID)
	groupArgs = append(groupArgs, idArgs...)
	rows, err = r.db.QueryContext(ctx, `
		SELECT m.friend_id, g.id, g.name
		FROM friend_group_members m
		JOIN friend_groups g ON g.id = m.group_id AND g.user_id = m.user_id
		WHERE m.user_id = ? AND m.friend_id IN (`+in+`)`, groupArgs...)
	if err != nil {
		return nil, fmt.Errorf("查询评论作者分组: %w", err)
	}
	for rows.Next() {
		var friendID int64
		var group CommentGroupRef
		if err := rows.Scan(&friendID, &group.ID, &group.Name); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("读取评论作者分组: %w", err)
		}
		copy := group
		groups[friendID] = &copy
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("遍历评论作者分组: %w", err)
	}
	_ = rows.Close()

	incoming := make(map[int64]bool)
	outgoing := make(map[int64]bool)
	requestArgs := make([]any, 0, len(authorIDs)*2+2)
	requestArgs = append(requestArgs, viewerID)
	requestArgs = append(requestArgs, idArgs...)
	requestArgs = append(requestArgs, viewerID)
	requestArgs = append(requestArgs, idArgs...)
	rows, err = r.db.QueryContext(ctx, `
		SELECT from_user_id, to_user_id FROM friend_requests
		WHERE status = 0
		  AND ((from_user_id = ? AND to_user_id IN (`+in+`))
		    OR (to_user_id = ? AND from_user_id IN (`+in+`)))`, requestArgs...)
	if err != nil {
		return nil, fmt.Errorf("查询评论作者好友申请: %w", err)
	}
	for rows.Next() {
		var fromID, toID int64
		if err := rows.Scan(&fromID, &toID); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("读取评论作者好友申请: %w", err)
		}
		if toID == viewerID {
			incoming[fromID] = true
		}
		if fromID == viewerID {
			outgoing[toID] = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("遍历评论作者好友申请: %w", err)
	}
	_ = rows.Close()

	result := make(map[int64]*CommentRelation, len(authorIDs))
	for _, id := range authorIDs {
		mutual := following[id] && followedBy[id]
		rel := &CommentRelation{Mutual: mutual, FriendStatus: "none"}
		switch {
		case mutual:
			rel.FriendStatus = "friends"
			if g := groups[id]; g != nil {
				copy := *g
				rel.Group = &copy
			}
		case incoming[id]:
			rel.FriendStatus = "incoming"
		case outgoing[id]:
			rel.FriendStatus = "outgoing"
		}
		result[id] = rel
	}
	return result, nil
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

// rowScanner 抽象 *sql.Row 与 *sql.Rows 的 Scan 方法。
type rowScanner interface {
	Scan(dest ...any) error
}

// scanCommentItem 按 commentColumns + commentAuthorColumns 的固定顺序扫描。
func scanCommentItem(sc rowScanner) (CommentItem, error) {
	var item CommentItem
	err := sc.Scan(
		&item.Comment.ID, &item.Comment.PostID, &item.Comment.RootID, &item.Comment.ParentID,
		&item.Comment.ReplyToUserID, &item.Comment.AuthorID, &item.Comment.Content,
		&item.Comment.Status, &item.Comment.LikeCount, &item.Comment.ReplyCount,
		&item.Comment.CreatedAt,
		&item.Author.ID, &item.Author.Username, &item.Author.Nickname, &item.Author.AvatarURL,
		&item.AuthorStatus,
	)
	return item, err
}

// accountState 是事务内账号行的锁定结果。
type accountState struct {
	status  uint8
	version uint64
}

// lockAccountsForShareTx 按用户 ID 升序共享锁定账号行。
func lockAccountsForShareTx(ctx context.Context, tx *sql.Tx, ids ...int64) (map[int64]accountState, error) {
	unique := dedupeIDs(ids)
	if len(unique) == 0 {
		return map[int64]accountState{}, nil
	}
	rows, err := tx.QueryContext(ctx,
		"SELECT id, status, auth_version FROM users WHERE id IN ("+placeholders(len(unique))+") ORDER BY id FOR SHARE",
		int64Args(unique)...)
	if err != nil {
		return nil, fmt.Errorf("锁定互动账号: %w", err)
	}
	defer func() { _ = rows.Close() }()
	accounts := make(map[int64]accountState, len(unique))
	for rows.Next() {
		var (
			id      int64
			status  uint8
			version uint64
		)
		if err := rows.Scan(&id, &status, &version); err != nil {
			return nil, fmt.Errorf("读取互动账号: %w", err)
		}
		accounts[id] = accountState{status: status, version: version}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历互动账号: %w", err)
	}
	return accounts, nil
}

// validateActor 复核操作者账号状态与 auth_version。
func validateActor(accounts map[int64]accountState, actorID int64, authVersion uint64) error {
	acc, ok := accounts[actorID]
	if !ok || acc.status == 2 || (acc.status == 0 && acc.version != authVersion) {
		return ErrAccountUnauthorized
	}
	if acc.status != 0 {
		return ErrAccountForbidden
	}
	return nil
}

// accountVisible 表示目标作者行存在且未注销；被禁用作者的历史内容仍可见。
func accountVisible(accounts map[int64]accountState, userID int64) bool {
	acc, ok := accounts[userID]
	return ok && acc.status != 2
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

func mutedTx(ctx context.Context, tx *sql.Tx, muterID, mutedID int64) (bool, error) {
	var found int
	err := tx.QueryRowContext(ctx, `
		SELECT 1 FROM user_mutes
		WHERE muter_id = ? AND muted_id = ?
		LIMIT 1 FOR SHARE`, muterID, mutedID).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("查询屏蔽关系: %w", err)
	}
	return true, nil
}

// lockedComment 是事务内锁定评论行后读取的字段。
type lockedComment struct {
	ID        int64
	PostID    int64
	RootID    int64
	AuthorID  int64
	Status    uint8
	LikeCount int64
}

// lockCommentTx 通过主键当前读锁定评论行；forUpdate 为 false 时使用 FOR SHARE。
func lockCommentTx(ctx context.Context, tx *sql.Tx, commentID int64, forUpdate bool) (*lockedComment, error) {
	clause := " FOR SHARE"
	if forUpdate {
		clause = " FOR UPDATE"
	}
	var c lockedComment
	err := tx.QueryRowContext(ctx, `
		SELECT id, post_id, root_id, user_id, status, like_count
		FROM comments WHERE id = ?`+clause, commentID,
	).Scan(&c.ID, &c.PostID, &c.RootID, &c.AuthorID, &c.Status, &c.LikeCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("锁定评论: %w", err)
	}
	return &c, nil
}

// lockVisiblePostTx 通过主键共享锁定帖子行并复核状态与作者。
func lockVisiblePostTx(ctx context.Context, tx *sql.Tx, postID, authorID int64) error {
	var (
		owner  int64
		status uint8
	)
	err := tx.QueryRowContext(ctx,
		"SELECT user_id, status FROM posts WHERE id = ? FOR SHARE", postID,
	).Scan(&owner, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCommentNotFound
	}
	if err != nil {
		return fmt.Errorf("锁定帖子: %w", err)
	}
	if owner != authorID || status != 0 {
		return ErrCommentNotFound
	}
	return nil
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimRight(strings.Repeat("?,", n), ",")
}

func int64Args(ids []int64) []any {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return args
}

// dedupeIDs 返回升序去重后的 ID 列表，保证账号与评论锁顺序稳定。
func dedupeIDs(ids []int64) []int64 {
	if len(ids) == 0 {
		return nil
	}
	unique := make([]int64, len(ids))
	copy(unique, ids)
	sort.Slice(unique, func(i, j int) bool { return unique[i] < unique[j] })
	n := 1
	for i := 1; i < len(unique); i++ {
		if unique[i] != unique[n-1] {
			unique[n] = unique[i]
			n++
		}
	}
	return unique[:n]
}
