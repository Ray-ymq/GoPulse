package hot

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

	hotQuery = `
		SELECT p.id,
		       (CAST(? AS DOUBLE) * p.like_count
		        + CAST(? AS DOUBLE) * p.comment_count
		        + CAST(? AS DOUBLE) * p.collect_count)
		       / POW(GREATEST(TIMESTAMPDIFF(MICROSECOND, p.created_at, ?), 0) / 3600000000.0
		             + CAST(? AS DOUBLE), CAST(? AS DOUBLE)) AS score
		FROM posts p
		JOIN users u ON u.id = p.user_id AND u.status <> 2
		WHERE p.status = 0
		  AND p.created_at >= ?
		ORDER BY score DESC, p.id DESC
		LIMIT ?`
)

// Repository 读写帖子表与用户表，提供热榜快照与补全查询。
type Repository struct {
	db    *sql.DB
	score ScoreConfig
}

// NewRepository 创建热榜仓储。
func NewRepository(db *sql.DB, score ScoreConfig) *Repository {
	return &Repository{db: db, score: score}
}

// Snapshot 返回 reference 时刻最近 24 小时正常帖子的 Top100 候选。
func (r *Repository) Snapshot(ctx context.Context, reference time.Time) ([]Candidate, error) {
	reference = reference.UTC()
	rows, err := r.db.QueryContext(ctx, hotQuery,
		r.score.LikeWeight,
		r.score.CommentWeight,
		r.score.CollectWeight,
		reference,
		r.score.SmoothingHours,
		r.score.Exponent,
		reference.Add(-window),
		topN,
	)
	if err != nil {
		return nil, fmt.Errorf("查询热榜快照: %w", err)
	}
	defer func() { _ = rows.Close() }()

	candidates := make([]Candidate, 0, topN)
	for rows.Next() {
		var candidate Candidate
		if err := rows.Scan(&candidate.PostID, &candidate.Score); err != nil {
			return nil, fmt.Errorf("读取热榜快照: %w", err)
		}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历热榜快照: %w", err)
	}
	return candidates, nil
}

// VisiblePosts 按候选 ID 批量补全帖子与作者，只返回未删除、作者行存在且对当前浏览者可见的帖子。
// 浏览者与作者存在拉黑关系或屏蔽了作者时，该候选不返回；结果顺序不保证，由调用方按候选顺序重排。
func (r *Repository) VisiblePosts(ctx context.Context, ids []int64) ([]post.Item, error) {
	if len(ids) == 0 {
		return []post.Item{}, nil
	}
	viewerID := viewer.ID(ctx)
	args := make([]any, 0, len(ids)+3)
	args = append(args, viewerID, viewerID, viewerID)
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
		return nil, fmt.Errorf("补全热榜帖子: %w", err)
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
		return nil, fmt.Errorf("遍历热榜帖子: %w", err)
	}
	if err := r.loadImages(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// FallbackTop 在回源降级时直接返回 reference 时刻的 Top limit 帖子。
func (r *Repository) FallbackTop(ctx context.Context, reference time.Time, limit int) ([]post.Item, error) {
	if limit <= 0 {
		return []post.Item{}, nil
	}
	reference = reference.UTC()
	viewerID := viewer.ID(ctx)
	query := `
		SELECT ` + postColumns + `, ` + authorColumns + `,
		       (CAST(? AS DOUBLE) * p.like_count
		        + CAST(? AS DOUBLE) * p.comment_count
		        + CAST(? AS DOUBLE) * p.collect_count)
		       / POW(GREATEST(TIMESTAMPDIFF(MICROSECOND, p.created_at, ?), 0) / 3600000000.0
		             + CAST(? AS DOUBLE), CAST(? AS DOUBLE)) AS score
		FROM posts p
		JOIN users u ON u.id = p.user_id AND u.status <> 2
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
		  AND p.created_at >= ?
		ORDER BY score DESC, p.id DESC
		LIMIT ?`

	rows, err := r.db.QueryContext(ctx, query,
		r.score.LikeWeight,
		r.score.CommentWeight,
		r.score.CollectWeight,
		reference,
		r.score.SmoothingHours,
		r.score.Exponent,
		viewerID,
		viewerID,
		viewerID,
		reference.Add(-window),
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("回源查询热榜: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]post.Item, 0, limit)
	for rows.Next() {
		var item post.Item
		var score float64
		var editedAt sql.NullTime
		if err := rows.Scan(
			&item.Post.ID, &item.Post.AuthorID, &item.Post.Content,
			&item.Post.LikeCount, &item.Post.CommentCount, &item.Post.CollectCount,
			&item.Post.CreatedAt, &item.Post.UpdatedAt, &editedAt,
			&item.Author.ID, &item.Author.Username, &item.Author.Nickname, &item.Author.AvatarURL,
			&score,
		); err != nil {
			return nil, fmt.Errorf("读取回源热榜帖子: %w", err)
		}
		if editedAt.Valid {
			t := editedAt.Time
			item.Post.EditedAt = &t
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历回源热榜帖子: %w", err)
	}
	if err := r.loadImages(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// scanner 抽象 *sql.Row 与 *sql.Rows 的扫描能力。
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
		return post.Item{}, fmt.Errorf("读取热榜帖子: %w", err)
	}
	if editedAt.Valid {
		t := editedAt.Time
		item.Post.EditedAt = &t
	}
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
