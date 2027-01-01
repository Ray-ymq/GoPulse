package discover

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"gopulse/internal/modules/media"
	"gopulse/internal/modules/post"
	"gopulse/internal/viewer"
)

const (
	postColumns   = "p.id, p.user_id, p.content, p.like_count, p.comment_count, p.collect_count, p.created_at, p.updated_at, p.edited_at"
	authorColumns = "u.id, u.username, u.nickname, u.avatar_url"

	scoredCTE = `
		scored AS (
			SELECT p.id, p.user_id,
			       CAST(LEAST(ROUND(
			         (CAST(? AS DOUBLE) * p.like_count
			          + CAST(? AS DOUBLE) * p.comment_count
			          + CAST(? AS DOUBLE) * p.collect_count)
			         / POW(GREATEST(TIMESTAMPDIFF(MICROSECOND, p.created_at, ?), 0) / 3600000000.0
			                + CAST(? AS DOUBLE), CAST(? AS DOUBLE))
			         * 1000
			       ), 9007199254740991) AS SIGNED) AS score
			FROM posts p
			JOIN users u ON u.id = p.user_id AND u.status <> 2
			WHERE p.status = 0
			  AND p.created_at >= ?
		),
		ranked AS (
			SELECT id, score,
			       ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY score DESC, id DESC) AS rn
			FROM scored
		)`

	snapshotQuery = `WITH ` + scoredCTE + `
		SELECT id, score
		FROM ranked
		WHERE rn <= ?
		ORDER BY score DESC, id DESC
		LIMIT 500`

	fallbackQueryHead = `WITH ` + scoredCTE + `,
		candidates AS (
			SELECT id, score
			FROM ranked
			WHERE rn <= ?
			ORDER BY score DESC, id DESC
			LIMIT 500
		)
		SELECT ` + postColumns + `, ` + authorColumns + `, r.score
		FROM candidates r
		JOIN posts p ON p.id = r.id AND p.status = 0
		JOIN users u ON u.id = p.user_id AND u.status <> 2
		WHERE p.user_id <> ?
		  AND NOT EXISTS (SELECT 1 FROM follows f WHERE f.follower_id = ? AND f.followee_id = p.user_id)
		  AND NOT EXISTS (SELECT 1 FROM post_likes l WHERE l.user_id = ? AND l.post_id = p.id)
		  AND NOT EXISTS (SELECT 1 FROM post_collects c WHERE c.user_id = ? AND c.post_id = p.id)
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = p.user_id)
			   OR (b.blocker_id = p.user_id AND b.blocked_id = ?)
		  )
		  AND NOT EXISTS (SELECT 1 FROM user_mutes m WHERE m.muter_id = ? AND m.muted_id = p.user_id)`
)

// Repository 提供推荐快照、可见帖子补全与降级分页查询。
type Repository struct {
	db    *sql.DB
	score ScoreConfig
}

// NewRepository 创建推荐 Feed 仓储。
func NewRepository(db *sql.DB, score ScoreConfig) *Repository {
	return &Repository{db: db, score: score}
}

// Snapshot 返回 reference 时刻窗口内按每作者限额筛选后的全局 Top500 候选。
func (r *Repository) Snapshot(
	ctx context.Context, reference time.Time, window time.Duration, maxPerAuthor int,
) ([]Candidate, error) {
	reference = reference.UTC()
	rows, err := r.db.QueryContext(ctx, snapshotQuery,
		r.score.LikeWeight,
		r.score.CommentWeight,
		r.score.CollectWeight,
		reference,
		r.score.SmoothingHours,
		r.score.Exponent,
		reference.Add(-window),
		maxPerAuthor,
	)
	if err != nil {
		return nil, fmt.Errorf("查询推荐快照: %w", err)
	}
	defer func() { _ = rows.Close() }()

	candidates := make([]Candidate, 0, topN)
	for rows.Next() {
		var candidate Candidate
		if err := rows.Scan(&candidate.PostID, &candidate.Score); err != nil {
			return nil, fmt.Errorf("读取推荐快照: %w", err)
		}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历推荐快照: %w", err)
	}
	return candidates, nil
}

// VisiblePosts 按候选 ID 批量补全帖子与作者，并应用当前浏览者的个性化过滤。
func (r *Repository) VisiblePosts(ctx context.Context, ids []int64) ([]post.Item, error) {
	if len(ids) == 0 {
		return []post.Item{}, nil
	}
	viewerID := viewer.ID(ctx)
	args := make([]any, 0, len(ids)+7)
	args = append(args, viewerID, viewerID, viewerID, viewerID, viewerID, viewerID, viewerID)
	placeholders := make([]string, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	query := `
		SELECT ` + postColumns + `, ` + authorColumns + `
		FROM posts p
		JOIN users u ON u.id = p.user_id AND u.status <> 2
		WHERE p.status = 0
		  AND p.user_id <> ?
		  AND NOT EXISTS (SELECT 1 FROM follows f WHERE f.follower_id = ? AND f.followee_id = p.user_id)
		  AND NOT EXISTS (SELECT 1 FROM post_likes l WHERE l.user_id = ? AND l.post_id = p.id)
		  AND NOT EXISTS (SELECT 1 FROM post_collects c WHERE c.user_id = ? AND c.post_id = p.id)
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = p.user_id)
			   OR (b.blocker_id = p.user_id AND b.blocked_id = ?)
		  )
		  AND NOT EXISTS (SELECT 1 FROM user_mutes m WHERE m.muter_id = ? AND m.muted_id = p.user_id)
		  AND p.id IN (` + strings.Join(placeholders, ", ") + `)`

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("补全推荐帖子: %w", err)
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
		return nil, fmt.Errorf("遍历推荐帖子: %w", err)
	}
	if err := r.loadImages(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// FallbackPage 在快照未就绪且无法构建时直接从 MySQL 取一页。
// 全局 Top500 在个人关系与游标过滤之前确定，不会回填第 501 条及之后的帖子。
func (r *Repository) FallbackPage(
	ctx context.Context,
	reference time.Time,
	window time.Duration,
	maxPerAuthor int,
	cursor *Cursor,
	limit int,
) ([]ScoredItem, error) {
	if limit <= 0 {
		return []ScoredItem{}, nil
	}
	reference = reference.UTC()
	viewerID := viewer.ID(ctx)
	var query strings.Builder
	query.WriteString(fallbackQueryHead)

	args := make([]any, 0, 20)
	args = append(args,
		r.score.LikeWeight,
		r.score.CommentWeight,
		r.score.CollectWeight,
		reference,
		r.score.SmoothingHours,
		r.score.Exponent,
		reference.Add(-window),
		maxPerAuthor,
		viewerID, viewerID, viewerID, viewerID, viewerID, viewerID, viewerID,
	)
	if cursor != nil {
		query.WriteString(" AND (r.score < ? OR (r.score = ? AND p.id < ?))")
		args = append(args, cursor.Score, cursor.Score, cursor.PostID)
	}
	query.WriteString(" ORDER BY r.score DESC, p.id DESC LIMIT ?")
	args = append(args, limit)

	rows, err := r.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("降级查询推荐 Feed: %w", err)
	}
	defer func() { _ = rows.Close() }()

	entries := make([]ScoredItem, 0, limit)
	for rows.Next() {
		var entry ScoredItem
		var editedAt sql.NullTime
		if err := rows.Scan(
			&entry.Item.Post.ID, &entry.Item.Post.AuthorID, &entry.Item.Post.Content,
			&entry.Item.Post.LikeCount, &entry.Item.Post.CommentCount, &entry.Item.Post.CollectCount,
			&entry.Item.Post.CreatedAt, &entry.Item.Post.UpdatedAt, &editedAt,
			&entry.Item.Author.ID, &entry.Item.Author.Username, &entry.Item.Author.Nickname, &entry.Item.Author.AvatarURL,
			&entry.Score,
		); err != nil {
			return nil, fmt.Errorf("读取降级推荐帖子: %w", err)
		}
		if editedAt.Valid {
			t := editedAt.Time
			entry.Item.Post.EditedAt = &t
		}
		entry.Item.Post.Status = post.StatusNormal
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历降级推荐帖子: %w", err)
	}
	items := make([]post.Item, 0, len(entries))
	for _, entry := range entries {
		items = append(items, entry.Item)
	}
	if err := r.loadImages(ctx, items); err != nil {
		return nil, err
	}
	for i := range entries {
		entries[i].Item = items[i]
	}
	return entries, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanItem(s scanner) (post.Item, error) {
	var item post.Item
	var editedAt sql.NullTime
	if err := s.Scan(
		&item.Post.ID, &item.Post.AuthorID, &item.Post.Content,
		&item.Post.LikeCount, &item.Post.CommentCount, &item.Post.CollectCount,
		&item.Post.CreatedAt, &item.Post.UpdatedAt, &editedAt,
		&item.Author.ID, &item.Author.Username, &item.Author.Nickname, &item.Author.AvatarURL,
	); err != nil {
		return post.Item{}, fmt.Errorf("读取推荐帖子: %w", err)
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
