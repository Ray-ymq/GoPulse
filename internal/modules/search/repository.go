package search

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
)

// Repository 提供搜索查询与热搜词小时桶读写。
type Repository struct {
	db *sql.DB
}

// NewRepository 创建搜索仓储。
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// SearchPosts 按正文子串匹配正常帖子，按 ID 倒序返回最多 limit 条。
// 已登录浏览者不会看到与作者存在任一方向拉黑关系或被其屏蔽的帖子。
func (r *Repository) SearchPosts(ctx context.Context, pattern string, cursor int64, limit int) ([]post.Item, error) {
	if limit <= 0 {
		return []post.Item{}, nil
	}
	viewerID := viewer.ID(ctx)
	args := make([]any, 0, 7)
	args = append(args, pattern)
	var query strings.Builder
	query.WriteString(`
		SELECT ` + postColumns + `, ` + authorColumns + `
		FROM posts p
		JOIN users u ON u.id = p.user_id AND u.status <> 2
		WHERE p.status = 0
		  AND p.content LIKE ? ESCAPE '\\'`)
	if cursor > 0 {
		query.WriteString(" AND p.id < ?")
		args = append(args, cursor)
	}
	query.WriteString(`
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = p.user_id)
			   OR (b.blocker_id = p.user_id AND b.blocked_id = ?)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM user_mutes m
			WHERE m.muter_id = ? AND m.muted_id = p.user_id
		  )
		ORDER BY p.id DESC
		LIMIT ?`)
	args = append(args, viewerID, viewerID, viewerID, limit)

	rows, err := r.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("搜索帖子: %w", err)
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
		return nil, fmt.Errorf("遍历搜索结果: %w", err)
	}
	if err := r.loadImages(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// SearchUsers 按用户名或昵称子串匹配正常用户，按 ID 倒序返回最多 limit 条。
// 屏蔽不隐藏用户资料，因此只应用双向拉黑过滤。
func (r *Repository) SearchUsers(ctx context.Context, pattern string, cursor int64, limit int) ([]UserItem, error) {
	if limit <= 0 {
		return []UserItem{}, nil
	}
	viewerID := viewer.ID(ctx)
	args := make([]any, 0, 6)
	args = append(args, pattern, pattern)
	var query strings.Builder
	query.WriteString(`
		SELECT u.id, u.username, u.nickname, u.avatar_url, u.bio
		FROM users u
		WHERE u.status = 0
		  AND (u.username LIKE ? ESCAPE '\\' OR u.nickname LIKE ? ESCAPE '\\')`)
	if cursor > 0 {
		query.WriteString(" AND u.id < ?")
		args = append(args, cursor)
	}
	query.WriteString(`
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = u.id)
			   OR (b.blocker_id = u.id AND b.blocked_id = ?)
		  )
		ORDER BY u.id DESC
		LIMIT ?`)
	args = append(args, viewerID, viewerID, limit)

	rows, err := r.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("搜索用户: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]UserItem, 0, limit)
	for rows.Next() {
		var item UserItem
		if err := rows.Scan(&item.ID, &item.Username, &item.Nickname, &item.AvatarURL, &item.Bio); err != nil {
			return nil, fmt.Errorf("读取用户搜索结果: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历用户搜索结果: %w", err)
	}
	return items, nil
}

// RecordTerm 把关键词在当前 UTC 小时桶的搜索次数原子加一。
func (r *Repository) RecordTerm(ctx context.Context, keyword string, now time.Time) error {
	now = now.UTC().Truncate(time.Millisecond)
	bucket := now.Truncate(time.Hour)
	if _, err := r.db.ExecContext(ctx, `
		INSERT INTO search_term_buckets (keyword, bucket_start, search_count, updated_at)
		VALUES (?, ?, 1, ?)
		ON DUPLICATE KEY UPDATE
		  search_count = search_count + 1,
		  updated_at = ?`,
		keyword, bucket, now, now,
	); err != nil {
		return fmt.Errorf("记录搜索词小时桶: %w", err)
	}
	return nil
}

// HotTerms 汇总 [from, to] 小时桶内的搜索次数，按热度倒序、关键词升序返回最多 limit 条。
func (r *Repository) HotTerms(ctx context.Context, from, to time.Time, limit int) ([]HotTerm, error) {
	if limit <= 0 {
		return []HotTerm{}, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT keyword, SUM(search_count) AS total
		FROM search_term_buckets
		WHERE bucket_start >= ? AND bucket_start <= ?
		GROUP BY keyword
		ORDER BY total DESC, keyword ASC
		LIMIT ?`,
		from.UTC(), to.UTC(), limit,
	)
	if err != nil {
		return nil, fmt.Errorf("查询热搜词: %w", err)
	}
	defer func() { _ = rows.Close() }()

	terms := make([]HotTerm, 0, limit)
	for rows.Next() {
		var term HotTerm
		if err := rows.Scan(&term.Keyword, &term.SearchCount); err != nil {
			return nil, fmt.Errorf("读取热搜词: %w", err)
		}
		terms = append(terms, term)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历热搜词: %w", err)
	}
	return terms, nil
}

// DeleteExpiredBuckets 删除 bucket_start 早于 cutoff 的最多 batch 行，返回删除行数。
func (r *Repository) DeleteExpiredBuckets(ctx context.Context, cutoff time.Time, batch int) (int, error) {
	if batch <= 0 {
		return 0, nil
	}
	result, err := r.db.ExecContext(ctx,
		"DELETE FROM search_term_buckets WHERE bucket_start < ? LIMIT ?",
		cutoff.UTC(), batch,
	)
	if err != nil {
		return 0, fmt.Errorf("清理过期搜索词小时桶: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("读取清理行数: %w", err)
	}
	return int(affected), nil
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
		return post.Item{}, fmt.Errorf("读取搜索帖子: %w", err)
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
