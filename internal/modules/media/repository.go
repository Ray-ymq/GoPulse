package media

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gopulse/internal/viewer"
)

const imageColumns = "id, user_id, post_id, position, media_type, width, height, byte_size, status, created_at, updated_at"

// Repository 读写 post_images 表。
type Repository struct {
	db *sql.DB
}

// NewRepository 创建媒体仓储。
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// InsertDraft 插入一条待关联图片记录。文件写入在事务外完成。
func (r *Repository) InsertDraft(ctx context.Context, img *Image) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO post_images
			(id, user_id, post_id, position, media_type, width, height, byte_size, status, created_at, updated_at)
		VALUES (?, ?, NULL, 0, ?, ?, ?, ?, 0, ?, ?)`,
		img.ID, img.UserID, img.Type, img.Width, img.Height, img.ByteSize, img.CreatedAt, img.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("写入待关联图片: %w", err)
	}
	return nil
}

// DeleteDraft 删除尚未关联的图片行，用于上传后写文件失败的回滚。
func (r *Repository) DeleteDraft(ctx context.Context, id int64) error {
	if _, err := r.db.ExecContext(ctx,
		"DELETE FROM post_images WHERE id = ? AND status = 0 AND post_id IS NULL", id,
	); err != nil {
		return fmt.Errorf("删除待关联图片: %w", err)
	}
	return nil
}

// FindVisible 读取可公开访问的图片元数据。
// 携带有效登录态的浏览者与图片作者存在拉黑关系时同样返回 ErrNotFound。
func (r *Repository) FindVisible(ctx context.Context, id int64) (*ServingImage, error) {
	viewerID := viewer.ID(ctx)
	var (
		img       ServingImage
		mediaType uint8
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT i.id, i.media_type, i.byte_size, i.created_at
		FROM post_images i
		JOIN posts p ON p.id = i.post_id
		JOIN users u ON u.id = p.user_id
		WHERE i.id = ? AND i.status = 1 AND i.user_id = p.user_id
		  AND p.status = 0 AND u.status <> 2
		  AND NOT EXISTS (
			SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id = ? AND b.blocked_id = p.user_id)
			   OR (b.blocker_id = p.user_id AND b.blocked_id = ?)
		  )`, id, viewerID, viewerID,
	).Scan(&img.ID, &mediaType, &img.ByteSize, &img.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询图片: %w", err)
	}
	img.Type = Type(mediaType)
	return &img, nil
}

// ListByPostIDs 批量读取一页帖子的已关联图片，按帖子 ID 分组并保持 position 顺序。
func ListByPostIDs(ctx context.Context, db *sql.DB, postIDs []int64) (map[int64][]Image, error) {
	result := make(map[int64][]Image, len(postIDs))
	if len(postIDs) == 0 {
		return result, nil
	}
	args := make([]any, 0, len(postIDs))
	placeholders := make([]string, 0, len(postIDs))
	seen := make(map[int64]struct{}, len(postIDs))
	for _, id := range postIDs {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	query := `
		SELECT ` + imageColumns + `
		FROM post_images
		WHERE status = 1 AND post_id IN (` + strings.Join(placeholders, ", ") + `)
		ORDER BY post_id, position`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询帖子图片: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		img, err := scanImage(rows)
		if err != nil {
			return nil, err
		}
		result[img.PostID] = append(result[img.PostID], img)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历帖子图片: %w", err)
	}
	return result, nil
}

// LockPostImagesTx 锁定并读取某帖当前的已关联图片，按 position 排序。
func LockPostImagesTx(ctx context.Context, tx *sql.Tx, postID int64) ([]Image, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT `+imageColumns+`
		FROM post_images
		WHERE post_id = ? AND status = 1
		ORDER BY position
		FOR UPDATE`, postID)
	if err != nil {
		return nil, fmt.Errorf("锁定帖子图片: %w", err)
	}
	defer func() { _ = rows.Close() }()
	images := make([]Image, 0)
	for rows.Next() {
		img, err := scanImage(rows)
		if err != nil {
			return nil, err
		}
		images = append(images, img)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历帖子图片: %w", err)
	}
	return images, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanImage(s scanner) (Image, error) {
	var (
		img       Image
		postID    sql.NullInt64
		mediaType uint8
		status    uint8
	)
	if err := s.Scan(
		&img.ID, &img.UserID, &postID, &img.Position, &mediaType,
		&img.Width, &img.Height, &img.ByteSize, &status, &img.CreatedAt, &img.UpdatedAt,
	); err != nil {
		return Image{}, fmt.Errorf("读取图片: %w", err)
	}
	if postID.Valid {
		img.PostID = postID.Int64
	}
	img.Type = Type(mediaType)
	img.Status = Status(status)
	return img, nil
}

// BindDraftsTx 在事务内锁定并关联上传者的新图片，按传入顺序写入位置。
func BindDraftsTx(
	ctx context.Context, tx *sql.Tx, ownerID, postID int64, ids []int64, now time.Time,
) ([]Image, error) {
	if len(ids) == 0 {
		return []Image{}, nil
	}
	drafts, err := lockDraftsTx(ctx, tx, ownerID, ids)
	if err != nil {
		return nil, err
	}
	result := make([]Image, 0, len(ids))
	for pos, id := range ids {
		img := drafts[id]
		if _, err := tx.ExecContext(ctx, `
			UPDATE post_images
			SET post_id = ?, position = ?, status = 1, updated_at = ?
			WHERE id = ? AND status = 0`, postID, pos, now, id); err != nil {
			return nil, fmt.Errorf("关联帖子图片: %w", err)
		}
		img.PostID, img.Position, img.Status, img.UpdatedAt = postID, pos, StatusAttached, now
		result = append(result, img)
	}
	return result, nil
}

// ReplacePostImagesTx 校验并替换帖子的完整有序图片列表。
// current 必须是已由 LockPostImagesTx 锁定的当前图片。
func ReplacePostImagesTx(
	ctx context.Context, tx *sql.Tx, ownerID, postID int64, current []Image, finalIDs []int64, now time.Time,
) ([]Image, error) {
	if sameImageOrder(current, finalIDs) {
		return current, nil
	}
	currentByID := make(map[int64]Image, len(current))
	for _, img := range current {
		currentByID[img.ID] = img
	}
	var newIDs []int64
	seen := make(map[int64]struct{}, len(finalIDs))
	for _, id := range finalIDs {
		if _, ok := currentByID[id]; ok {
			continue
		}
		if _, ok := seen[id]; ok {
			return nil, ErrImageUnavailable
		}
		seen[id] = struct{}{}
		newIDs = append(newIDs, id)
	}
	drafts := map[int64]Image{}
	if len(newIDs) > 0 {
		var err error
		drafts, err = lockDraftsTx(ctx, tx, ownerID, newIDs)
		if err != nil {
			return nil, err
		}
	}

	keep := make(map[int64]struct{}, len(finalIDs))
	for _, id := range finalIDs {
		if _, ok := currentByID[id]; ok {
			keep[id] = struct{}{}
			continue
		}
		if _, ok := drafts[id]; ok {
			keep[id] = struct{}{}
			continue
		}
		return nil, ErrImageUnavailable
	}

	// 先解除旧关联，避免 (post_id, position) 唯一键在重排时冲突。
	if _, err := tx.ExecContext(ctx, `
		UPDATE post_images
		SET post_id = NULL, position = 0, updated_at = ?
		WHERE post_id = ? AND status = 1`, now, postID); err != nil {
		return nil, fmt.Errorf("解除旧图片关联: %w", err)
	}
	var removed []int64
	for _, img := range current {
		if _, ok := keep[img.ID]; !ok {
			removed = append(removed, img.ID)
		}
	}
	if len(removed) > 0 {
		args := make([]any, 0, len(removed)+1)
		args = append(args, now)
		placeholders := make([]string, len(removed))
		for i, id := range removed {
			placeholders[i] = "?"
			args = append(args, id)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE post_images SET status = 2, updated_at = ?
			WHERE id IN (`+strings.Join(placeholders, ", ")+`) AND status = 1`, args...); err != nil {
			return nil, fmt.Errorf("标记移除图片: %w", err)
		}
	}

	result := make([]Image, 0, len(finalIDs))
	for pos, id := range finalIDs {
		img, isCurrent := currentByID[id]
		if !isCurrent {
			img = drafts[id]
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE post_images
			SET status = 1, post_id = ?, position = ?, updated_at = ?
			WHERE id = ?`, postID, pos, now, id); err != nil {
			return nil, fmt.Errorf("写入图片顺序: %w", err)
		}
		img.PostID, img.Position, img.Status, img.UpdatedAt = postID, pos, StatusAttached, now
		result = append(result, img)
	}
	return result, nil
}

// DetachPostImagesTx 在事务内解除帖子全部图片关联并标记为待清理。
func DetachPostImagesTx(ctx context.Context, tx *sql.Tx, postID int64, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE post_images
		SET post_id = NULL, position = 0, status = 2, updated_at = ?
		WHERE post_id = ? AND status = 1`, now, postID); err != nil {
		return fmt.Errorf("解除帖子图片: %w", err)
	}
	return nil
}

func lockDraftsTx(ctx context.Context, tx *sql.Tx, ownerID int64, ids []int64) (map[int64]Image, error) {
	sorted := append([]int64(nil), ids...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	result := make(map[int64]Image, len(ids))
	for i, id := range sorted {
		if i > 0 && sorted[i-1] == id {
			return nil, ErrImageUnavailable
		}
		var (
			img       Image
			postID    sql.NullInt64
			mediaType uint8
			status    uint8
		)
		err := tx.QueryRowContext(ctx, `
			SELECT `+imageColumns+`
			FROM post_images
			WHERE id = ?
			FOR UPDATE`, id,
		).Scan(
			&img.ID, &img.UserID, &postID, &img.Position, &mediaType,
			&img.Width, &img.Height, &img.ByteSize, &status, &img.CreatedAt, &img.UpdatedAt,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrImageUnavailable
		}
		if err != nil {
			return nil, fmt.Errorf("锁定待关联图片: %w", err)
		}
		if postID.Valid {
			img.PostID = postID.Int64
		}
		img.Type = Type(mediaType)
		img.Status = Status(status)
		if img.UserID != ownerID || img.Status != StatusDraft || img.PostID != 0 {
			return nil, ErrImageUnavailable
		}
		result[id] = img
	}
	return result, nil
}

func sameImageOrder(current []Image, finalIDs []int64) bool {
	if len(current) != len(finalIDs) {
		return false
	}
	for i := range current {
		if current[i].ID != finalIDs[i] {
			return false
		}
	}
	return true
}

// LockExpiredTx 用 SKIP LOCKED 领取待清理或过期待关联的图片行。
func (r *Repository) LockExpiredTx(
	ctx context.Context, tx *sql.Tx, draftCutoff time.Time, batch int,
) ([]Image, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, media_type
		FROM post_images
		WHERE status = 2 OR (status = 0 AND updated_at < ?)
		ORDER BY id
		LIMIT ?
		FOR UPDATE SKIP LOCKED`, draftCutoff, batch)
	if err != nil {
		return nil, fmt.Errorf("领取待清理图片: %w", err)
	}
	defer func() { _ = rows.Close() }()
	images := make([]Image, 0, batch)
	for rows.Next() {
		var mediaType uint8
		var img Image
		if err := rows.Scan(&img.ID, &mediaType); err != nil {
			return nil, fmt.Errorf("读取待清理图片: %w", err)
		}
		img.Type = Type(mediaType)
		images = append(images, img)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历待清理图片: %w", err)
	}
	return images, nil
}

// MarkPendingDeleteTx 将已锁定的草稿标记为待清理。
func MarkPendingDeleteTx(ctx context.Context, tx *sql.Tx, ids []int64, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, now)
	placeholders := make([]string, len(ids))
	for i, id := range ids {
		args = append(args, id)
		placeholders[i] = "?"
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE post_images SET status = 2, updated_at = ? WHERE status = 0 AND id IN ("+
			strings.Join(placeholders, ", ")+")", args...,
	); err != nil {
		return fmt.Errorf("标记待清理图片: %w", err)
	}
	return nil
}

// DeleteRowsTx 删除指定图片行。
func DeleteRowsTx(ctx context.Context, tx *sql.Tx, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, len(ids))
	placeholders := make([]string, len(ids))
	for i, id := range ids {
		args[i] = id
		placeholders[i] = "?"
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM post_images WHERE id IN ("+strings.Join(placeholders, ", ")+")", args...,
	); err != nil {
		return fmt.Errorf("删除图片记录: %w", err)
	}
	return nil
}
