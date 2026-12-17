package post

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"gopulse/internal/outbox"
)

// postColumns 是读取帖子时的固定列顺序，不使用 SELECT *。
const postColumns = "p.id, p.user_id, p.content, p.like_count, p.comment_count, p.collect_count, p.created_at, p.updated_at"

// authorColumns 是读取作者时的固定列顺序，与 postColumns 一起组成列表与详情的查询列。
const authorColumns = "u.id, u.username, u.nickname, u.avatar_url"

// ListParams 是列表查询参数。
type ListParams struct {
	// AuthorID 非 0 时只返回该作者的帖子，查询走 idx_user(user_id, id)。
	AuthorID int64
	// Cursor 非 0 时只返回 ID 小于它的帖子，0 表示第一页。
	Cursor int64
	// Limit 是期望返回的最大条数，由 service 负责多取一条判断下一页。
	Limit int
}

// Repository 读写 posts 与 users 表，全部使用参数化 SQL 并传递请求上下文。
type Repository struct {
	db *sql.DB
}

// NewRepository 创建帖子仓储。
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// Create 在单个事务内写入帖子与 outbox 事件，任一语句失败都回滚。
// 事务内固定先写业务行、再写 outbox 行，与其他模块保持同一顺序。
func (r *Repository) Create(ctx context.Context, p *Post, ev outbox.Event) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启发帖事务: %w", err)
	}
	// 提交成功后 Rollback 返回 sql.ErrTxDone，可以忽略；事务不跨请求复用。
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, ?, 0, 0, 0, 0, ?, ?)`,
		p.ID, p.AuthorID, p.Content, p.CreatedAt, p.UpdatedAt,
	); err != nil {
		return fmt.Errorf("写入帖子: %w", err)
	}

	if err := outbox.Append(ctx, tx, ev); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		// 提交结果可能未知：数据库可能已提交，不能据此认定业务行与事件未落库。
		return fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return nil
}

// FindByID 读取可见帖子及其作者。帖子不存在、已删除或作者行缺失都返回 ErrNotFound。
func (r *Repository) FindByID(ctx context.Context, postID int64) (*Item, error) {
	row := r.db.QueryRowContext(ctx, `
		SELECT `+postColumns+`, `+authorColumns+`
		FROM posts p
		JOIN users u ON u.id = p.user_id
		WHERE p.id = ? AND p.status = 0 AND u.status <> 2`, postID)

	item, err := scanItem(row)
	if err != nil {
		return nil, err
	}
	return &item, nil
}

// List 按帖子 ID 倒序返回可见帖子，最多返回 params.Limit 条。
// 作者被禁用不影响其历史帖子的可见性：只按 posts.status 过滤。
func (r *Repository) List(ctx context.Context, params ListParams) ([]Item, error) {
	var query strings.Builder
	query.WriteString(`
		SELECT ` + postColumns + `, ` + authorColumns + `
		FROM posts p
		JOIN users u ON u.id = p.user_id
		WHERE p.status = 0 AND u.status <> 2`)

	args := make([]any, 0, 3)
	if params.AuthorID != 0 {
		query.WriteString(" AND p.user_id = ?")
		args = append(args, params.AuthorID)
	}
	// 只拼接固定片段，用户输入全部通过参数传递；第一页不拼接游标条件。
	if params.Cursor != 0 {
		query.WriteString(" AND p.id < ?")
		args = append(args, params.Cursor)
	}
	query.WriteString(" ORDER BY p.id DESC LIMIT ?")
	args = append(args, params.Limit)

	rows, err := r.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("查询帖子列表: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]Item, 0, params.Limit)
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历帖子列表: %w", err)
	}
	return items, nil
}

// FindAuthor 读取帖子作者信息。作者行缺失时返回 ErrNotFound。
func (r *Repository) FindAuthor(ctx context.Context, userID int64) (*Author, error) {
	var a Author
	err := r.db.QueryRowContext(ctx,
		"SELECT "+authorColumns+" FROM users u WHERE u.id = ?", userID,
	).Scan(&a.ID, &a.Username, &a.Nickname, &a.AvatarURL)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("读取帖子作者: %w", err)
	}
	return &a, nil
}

// UserExists 用一次主键查询确认用户存在且未注销。
func (r *Repository) UserExists(ctx context.Context, userID int64) (bool, error) {
	var found int
	err := r.db.QueryRowContext(ctx, "SELECT 1 FROM users WHERE id = ? AND status <> 2", userID).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("查询用户: %w", err)
	}
	return true, nil
}

// scanner 抽象 *sql.Row 与 *sql.Rows 的扫描能力。
type scanner interface {
	Scan(dest ...any) error
}

// scanItem 按 postColumns 与 authorColumns 的顺序读取帖子与作者。
func scanItem(s scanner) (Item, error) {
	var item Item
	err := s.Scan(
		&item.Post.ID, &item.Post.AuthorID, &item.Post.Content,
		&item.Post.LikeCount, &item.Post.CommentCount, &item.Post.CollectCount,
		&item.Post.CreatedAt, &item.Post.UpdatedAt,
		&item.Author.ID, &item.Author.Username, &item.Author.Nickname, &item.Author.AvatarURL,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	if err != nil {
		return Item{}, fmt.Errorf("读取帖子: %w", err)
	}
	return item, nil
}
