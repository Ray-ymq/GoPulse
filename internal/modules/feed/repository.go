package feed

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"gopulse/internal/modules/media"
	"gopulse/internal/modules/post"
)

const (
	postColumns   = "p.id, p.user_id, p.content, p.like_count, p.comment_count, p.collect_count, p.created_at, p.updated_at, p.edited_at"
	authorColumns = "u.id, u.username, u.nickname, u.avatar_url"
)

// Repository 读写 Feed 所需的 follows、posts 与 users 表。
type Repository struct {
	db *sql.DB
}

// NewRepository 创建 Feed 仓储。
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// Followers 按关系 ID 正序返回作者的下一批粉丝，最多 limit 条。
// 使用 idx_followee(followee_id, id) 做 keyset 分页。
func (r *Repository) Followers(ctx context.Context, followeeID, afterID int64, limit int) ([]FollowEdge, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, follower_id
		FROM follows
		WHERE followee_id = ? AND id > ?
		ORDER BY id
		LIMIT ?`,
		followeeID, afterID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("查询粉丝列表: %w", err)
	}
	defer func() { _ = rows.Close() }()

	edges := make([]FollowEdge, 0, limit)
	for rows.Next() {
		var edge FollowEdge
		if err := rows.Scan(&edge.ID, &edge.FollowerID); err != nil {
			return nil, fmt.Errorf("读取粉丝关系: %w", err)
		}
		edges = append(edges, edge)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历粉丝列表: %w", err)
	}
	return edges, nil
}

// RebuildCandidates 返回当前用户关注的可见帖子中最新 limit 条候选。
// 只读候选 ID 与创建时间；可见性过滤在读取页面时按当前关注关系再次执行。
func (r *Repository) RebuildCandidates(ctx context.Context, followerID int64, limit int) ([]Candidate, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT p.id, p.created_at
		FROM follows f
		JOIN posts p ON p.user_id = f.followee_id AND p.status = 0
		JOIN users u ON u.id = p.user_id AND u.status <> 2
		WHERE f.follower_id = ?
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = p.user_id)
			   OR (b.blocker_id = p.user_id AND b.blocked_id = ?)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM user_mutes m
			WHERE m.muter_id = ? AND m.muted_id = p.user_id
		  )
		ORDER BY p.created_at DESC, p.id DESC
		LIMIT ?`,
		followerID, followerID, followerID, followerID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("查询 Feed 重建候选: %w", err)
	}
	defer func() { _ = rows.Close() }()

	candidates := make([]Candidate, 0, limit)
	for rows.Next() {
		var (
			id        int64
			createdAt time.Time
		)
		if err := rows.Scan(&id, &createdAt); err != nil {
			return nil, fmt.Errorf("读取 Feed 重建候选: %w", err)
		}
		candidates = append(candidates, Candidate{
			PostID:        id,
			PublishedAtMS: createdAt.UTC().UnixMilli(),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历 Feed 重建候选: %w", err)
	}
	return candidates, nil
}

// VisiblePosts 按候选 ID 批量补全帖子与作者，并只返回当前关注关系内、
// 未删除且作者行存在的帖子。结果顺序不保证，由调用方按候选顺序重排。
func (r *Repository) VisiblePosts(ctx context.Context, followerID int64, ids []int64) ([]post.Item, error) {
	if len(ids) == 0 {
		return []post.Item{}, nil
	}

	args := make([]any, 0, len(ids)+4)
	args = append(args, followerID, followerID, followerID, followerID)
	placeholders := make([]string, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}

	query := `
		SELECT ` + postColumns + `, ` + authorColumns + `
		FROM posts p
		JOIN users u ON u.id = p.user_id AND u.status <> 2
		JOIN follows f ON f.follower_id = ? AND f.followee_id = p.user_id
		WHERE p.status = 0
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = p.user_id)
			   OR (b.blocker_id = p.user_id AND b.blocked_id = ?)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM user_mutes m
			WHERE m.muter_id = ? AND m.muted_id = p.user_id
		  )
		  AND p.id IN (` + strings.Join(placeholders, ", ") + `)`

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("补全 Feed 帖子: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]post.Item, 0, len(ids))
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历 Feed 帖子: %w", err)
	}
	if err := r.loadImages(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// FallbackPage 在收件箱未就绪时直接从 MySQL 取一页。
// 它先按当前关注关系与正常帖子确定最新 500 条候选窗口，再应用双键游标和 limit。
func (r *Repository) FallbackPage(ctx context.Context, followerID int64, cursor *Cursor, limit int) ([]post.Item, error) {
	var query strings.Builder
	query.WriteString(`
		WITH candidate_window AS (
			SELECT p.id, p.created_at
			FROM follows f
			JOIN posts p ON p.user_id = f.followee_id AND p.status = 0
			JOIN users u ON u.id = p.user_id AND u.status <> 2
			WHERE f.follower_id = ?
			  AND NOT EXISTS (
				SELECT 1 FROM user_blocks b
				WHERE (b.blocker_id = ? AND b.blocked_id = p.user_id)
				   OR (b.blocker_id = p.user_id AND b.blocked_id = ?)
			  )
			  AND NOT EXISTS (
				SELECT 1 FROM user_mutes m
				WHERE m.muter_id = ? AND m.muted_id = p.user_id
			  )
			ORDER BY p.created_at DESC, p.id DESC
			LIMIT ?
		)
		SELECT ` + postColumns + `, ` + authorColumns + `
		FROM candidate_window w
		JOIN posts p ON p.id = w.id AND p.status = 0
		JOIN users u ON u.id = p.user_id AND u.status <> 2`)

	args := make([]any, 0, 9)
	args = append(args, followerID, followerID, followerID, followerID, maxCandidates)
	if cursor != nil {
		cursorTime := time.UnixMilli(cursor.PublishedAtMS).UTC()
		query.WriteString(" WHERE (p.created_at < ? OR (p.created_at = ? AND p.id < ?))")
		args = append(args, cursorTime, cursorTime, cursor.PostID)
	}
	query.WriteString(" ORDER BY p.created_at DESC, p.id DESC LIMIT ?")
	args = append(args, limit)

	rows, err := r.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("降级查询 Feed: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]post.Item, 0, limit)
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历降级 Feed: %w", err)
	}
	if err := r.loadImages(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanItem(s scanner) (post.Item, error) {
	var item post.Item
	var editedAt sql.NullTime
	err := s.Scan(
		&item.Post.ID, &item.Post.AuthorID, &item.Post.Content,
		&item.Post.LikeCount, &item.Post.CommentCount, &item.Post.CollectCount,
		&item.Post.CreatedAt, &item.Post.UpdatedAt, &editedAt,
		&item.Author.ID, &item.Author.Username, &item.Author.Nickname, &item.Author.AvatarURL,
	)
	if err != nil {
		return post.Item{}, fmt.Errorf("读取 Feed 帖子: %w", err)
	}
	if editedAt.Valid {
		t := editedAt.Time
		item.Post.EditedAt = &t
	}
	item.Post.Status = post.StatusNormal
	return item, nil
}

func (r *Repository) loadImages(ctx context.Context, items []post.Item) error {
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.Post.ID)
	}
	images, err := media.ListByPostIDs(ctx, r.db, ids)
	if err != nil {
		return err
	}
	for i := range items {
		items[i].Post.Images = images[items[i].Post.ID]
		if items[i].Post.Images == nil {
			items[i].Post.Images = []media.Image{}
		}
	}
	return nil
}
