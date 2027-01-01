package post

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gopulse/internal/modules/media"
	"gopulse/internal/outbox"
	"gopulse/internal/viewer"
)

// postColumns 是读取帖子时的固定列顺序，不使用 SELECT *。
const postColumns = "p.id, p.user_id, p.content, p.like_count, p.comment_count, p.collect_count, p.created_at, p.updated_at, p.edited_at"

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

// Create 在单个事务内校验账号、写入帖子与图片关联及 outbox 事件。
func (r *Repository) Create(
	ctx context.Context, actorID int64, authVersion uint64,
	p *Post, imageIDs []int64, ev outbox.Event,
) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启发帖事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockActiveUserTx(ctx, tx, actorID, authVersion); err != nil {
		return err
	}
	// 创建帖子的图片行在插入帖子前按 ID 升序取得锁。
	drafts, err := media.LockDraftsTx(ctx, tx, actorID, imageIDs)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, ?, 0, 0, 0, 0, ?, ?)`,
		p.ID, p.AuthorID, p.Content, p.CreatedAt, p.UpdatedAt,
	); err != nil {
		return fmt.Errorf("写入帖子: %w", err)
	}
	images, err := media.AttachDraftsTx(ctx, tx, p.ID, drafts, imageIDs,
		time.Now().UTC().Truncate(time.Millisecond))
	if err != nil {
		return err
	}
	p.Images = images
	if err := outbox.Append(ctx, tx, ev); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return nil
}

// Update 在单个事务内编辑帖子。只有作者可以编辑，图片列表为完整替换。
func (r *Repository) Update(
	ctx context.Context, actorID int64, authVersion uint64, postID int64, patch UpdatePatch,
) (*Post, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("开启编辑事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockActiveUserTx(ctx, tx, actorID, authVersion); err != nil {
		return nil, err
	}
	var (
		p        Post
		editedAt sql.NullTime
	)
	err = tx.QueryRowContext(ctx, `
		SELECT id, user_id, content, like_count, comment_count, collect_count,
		       status, created_at, updated_at, edited_at
		FROM posts
		WHERE id = ? AND status = 0
		FOR UPDATE`, postID,
	).Scan(
		&p.ID, &p.AuthorID, &p.Content, &p.LikeCount, &p.CommentCount, &p.CollectCount,
		&p.Status, &p.CreatedAt, &p.UpdatedAt, &editedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("锁定帖子: %w", err)
	}
	if p.AuthorID != actorID {
		return nil, ErrForbidden
	}
	if editedAt.Valid {
		t := editedAt.Time
		p.EditedAt = &t
	}
	currentIDs, err := loadPostImageIDsTx(ctx, tx, postID)
	if err != nil {
		return nil, err
	}
	unionIDs := append([]int64(nil), currentIDs...)
	if patch.ImageIDsSet {
		unionIDs = append(unionIDs, patch.ImageIDs...)
	}
	locked, err := media.LockImagesTx(ctx, tx, unionIDs)
	if err != nil {
		return nil, err
	}
	currentImages := make([]media.Image, 0, len(currentIDs))
	for _, id := range currentIDs {
		img, ok := locked[id]
		if !ok || img.PostID != postID || img.Status != media.StatusAttached || img.UserID != actorID {
			return nil, fmt.Errorf("帖子当前图片状态异常: %d", id)
		}
		currentImages = append(currentImages, img)
	}
	sort.Slice(currentImages, func(i, j int) bool { return currentImages[i].Position < currentImages[j].Position })
	finalContent := p.Content
	if patch.Content != nil {
		finalContent = *patch.Content
	}
	finalIDs := make([]int64, 0, len(currentImages))
	for _, img := range currentImages {
		finalIDs = append(finalIDs, img.ID)
	}
	if patch.ImageIDsSet {
		finalIDs = patch.ImageIDs
	}
	if finalContent == "" && len(finalIDs) == 0 {
		return nil, invalid("正文和图片不能同时为空")
	}
	contentChanged := patch.Content != nil && finalContent != p.Content
	imagesChanged := patch.ImageIDsSet && !sameIDOrder(currentImages, finalIDs)
	if !contentChanged && !imagesChanged {
		p.Images = currentImages
		return &p, nil
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	finalImages := currentImages
	if imagesChanged {
		finalImages, err = media.ReplacePostImagesTx(
			ctx, tx, actorID, postID, currentImages, finalIDs, locked, now)
		if err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE posts SET content = ?, edited_at = ?, updated_at = ?
		WHERE id = ? AND status = 0`, finalContent, now, now, postID,
	); err != nil {
		return nil, fmt.Errorf("更新帖子: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	p.Content = finalContent
	p.UpdatedAt = now
	p.EditedAt = &now
	p.Images = finalImages
	return &p, nil
}

// Delete 在单个事务内软删除帖子并解除、标记全部图片待清理。
func (r *Repository) Delete(ctx context.Context, actorID int64, authVersion uint64, postID int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启删除事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockActiveUserTx(ctx, tx, actorID, authVersion); err != nil {
		return err
	}
	var (
		authorID int64
		status   uint8
	)
	err = tx.QueryRowContext(ctx,
		"SELECT user_id, status FROM posts WHERE id = ? FOR UPDATE", postID,
	).Scan(&authorID, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("锁定待删除帖子: %w", err)
	}
	if status != uint8(StatusNormal) {
		return ErrNotFound
	}
	if authorID != actorID {
		return ErrForbidden
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	if _, err := tx.ExecContext(ctx, `
		UPDATE posts SET status = 1, updated_at = ?
		WHERE id = ? AND status = 0`, now, postID); err != nil {
		return fmt.Errorf("删除帖子: %w", err)
	}
	if err := media.DetachPostImagesTx(ctx, tx, postID, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return nil
}

// FindByID 读取可见帖子及其作者和图片。
// 当前浏览者与作者存在任一方向拉黑关系时按不存在处理；屏蔽不影响直接读取详情。
func (r *Repository) FindByID(ctx context.Context, postID int64) (*Item, error) {
	viewerID := viewer.ID(ctx)
	row := r.db.QueryRowContext(ctx, `
		SELECT `+postColumns+`, `+authorColumns+`
		FROM posts p
		JOIN users u ON u.id = p.user_id
		WHERE p.id = ? AND p.status = 0 AND u.status <> 2
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = p.user_id)
			   OR (b.blocker_id = p.user_id AND b.blocked_id = ?)
		  )`, postID, viewerID, viewerID)

	item, err := scanItem(row)
	if err != nil {
		return nil, err
	}
	items := []Item{item}
	if err := r.loadImages(ctx, items); err != nil {
		return nil, err
	}
	item.Post.Images = items[0].Post.Images
	return &item, nil
}

// List 按帖子 ID 倒序返回可见帖子，最多返回 params.Limit 条。
// 全局列表同时隐藏与浏览者存在拉黑关系或被浏览者屏蔽的作者；按作者列表只应用拉黑过滤。
func (r *Repository) List(ctx context.Context, params ListParams) ([]Item, error) {
	viewerID := viewer.ID(ctx)
	var query strings.Builder
	query.WriteString(`
		SELECT ` + postColumns + `, ` + authorColumns + `
		FROM posts p
		JOIN users u ON u.id = p.user_id
		WHERE p.status = 0 AND u.status <> 2
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = p.user_id)
			   OR (b.blocker_id = p.user_id AND b.blocked_id = ?)
		  )`)

	args := make([]any, 0, 6)
	args = append(args, viewerID, viewerID)
	if params.AuthorID == 0 {
		query.WriteString(`
		  AND NOT EXISTS (
			SELECT 1 FROM user_mutes m
			WHERE m.muter_id = ? AND m.muted_id = p.user_id
		  )`)
		args = append(args, viewerID)
	}
	if params.AuthorID != 0 {
		query.WriteString(" AND p.user_id = ?")
		args = append(args, params.AuthorID)
	}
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
	if err := r.loadImages(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

func (r *Repository) loadImages(ctx context.Context, items []Item) error {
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

// UserExists 用一次主键查询确认用户存在、未注销且未被当前浏览者拉黑。
func (r *Repository) UserExists(ctx context.Context, userID int64) (bool, error) {
	viewerID := viewer.ID(ctx)
	var found int
	err := r.db.QueryRowContext(ctx, `
		SELECT 1 FROM users u
		WHERE u.id = ? AND u.status <> 2
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = u.id)
			   OR (b.blocker_id = u.id AND b.blocked_id = ?)
		  )`, userID, viewerID, viewerID).Scan(&found)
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
	var (
		item     Item
		editedAt sql.NullTime
	)
	err := s.Scan(
		&item.Post.ID, &item.Post.AuthorID, &item.Post.Content,
		&item.Post.LikeCount, &item.Post.CommentCount, &item.Post.CollectCount,
		&item.Post.CreatedAt, &item.Post.UpdatedAt, &editedAt,
		&item.Author.ID, &item.Author.Username, &item.Author.Nickname, &item.Author.AvatarURL,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	if err != nil {
		return Item{}, fmt.Errorf("读取帖子: %w", err)
	}
	if editedAt.Valid {
		t := editedAt.Time
		item.Post.EditedAt = &t
	}
	return item, nil
}

func lockActiveUserTx(ctx context.Context, tx *sql.Tx, userID int64, authVersion uint64) error {
	var (
		status  uint8
		version uint64
	)
	err := tx.QueryRowContext(ctx,
		"SELECT status, auth_version FROM users WHERE id = ? FOR SHARE", userID,
	).Scan(&status, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAccountChanged
	}
	if err != nil {
		return fmt.Errorf("锁定账号: %w", err)
	}
	if status == 2 || version != authVersion {
		return ErrAccountChanged
	}
	if status != 0 {
		return ErrAccountDisabled
	}
	return nil
}

func loadPostImageIDsTx(ctx context.Context, tx *sql.Tx, postID int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id
		FROM post_images
		WHERE post_id = ? AND status = ?
		ORDER BY id`, postID, media.StatusAttached)
	if err != nil {
		return nil, fmt.Errorf("读取帖子图片 ID: %w", err)
	}
	defer func() { _ = rows.Close() }()
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("读取帖子图片 ID: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历帖子图片 ID: %w", err)
	}
	return ids, nil
}

func sameIDOrder(images []media.Image, ids []int64) bool {
	if len(images) != len(ids) {
		return false
	}
	for i := range images {
		if images[i].ID != ids[i] {
			return false
		}
	}
	return true
}
