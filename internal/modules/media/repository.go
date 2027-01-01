package media

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"gopulse/internal/viewer"
)

const imageColumns = "id, user_id, post_id, position, media_type, width, height, byte_size, status, upload_expires_at, created_at, updated_at"

// Repository 读写 post_images 表。
type Repository struct {
	db *sql.DB
}

// NewRepository 创建媒体仓储。
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// InsertDraft 插入一条待关联图片记录。文件写入在事务外完成，供测试与辅助流程使用。
func (r *Repository) InsertDraft(ctx context.Context, img *Image) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO post_images
			(id, user_id, post_id, position, media_type, width, height, byte_size, status, upload_expires_at, created_at, updated_at)
		VALUES (?, ?, NULL, 0, ?, ?, ?, ?, 0, NULL, ?, ?)`,
		img.ID, img.UserID, img.Type, img.Width, img.Height, img.ByteSize, img.CreatedAt, img.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("写入待关联图片: %w", err)
	}
	img.Status = StatusDraft
	img.PostID = 0
	img.Position = 0
	img.UploadExpiresAt = nil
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

// PrepareUpload 在事务内复核账号状态与版本，并写入上传中图片记录。
// 只有确认提交成功后调用方才可创建文件。
func (r *Repository) PrepareUpload(ctx context.Context, userID int64, authVersion uint64, img *Image) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启上传准备事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockActiveUserShareTx(ctx, tx, userID, authVersion); err != nil {
		return err
	}
	if img.UploadExpiresAt == nil {
		return errors.New("缺少上传截止时间")
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO post_images
			(id, user_id, post_id, position, media_type, width, height, byte_size, status, upload_expires_at, created_at, updated_at)
		VALUES (?, ?, NULL, 0, ?, ?, ?, ?, ?, ?, ?, ?)`,
		img.ID, img.UserID, img.Type, img.Width, img.Height, img.ByteSize,
		StatusUploading, img.UploadExpiresAt, img.CreatedAt, img.UpdatedAt,
	); err != nil {
		return fmt.Errorf("写入上传中图片: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	img.Status = StatusUploading
	img.PostID = 0
	img.Position = 0
	return nil
}

// CreateUploadPath 在事务内依次锁定用户与图片并复核上传条件，确认全部有效后
// 才调用 create 排他创建临时文件。只有确认事务提交成功后才返回打开的文件句柄。
func (r *Repository) CreateUploadPath(
	ctx context.Context, userID int64, authVersion uint64, imageID int64, now time.Time,
	create func() (*os.File, error),
) (*os.File, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("开启上传路径事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockActiveUserShareTx(ctx, tx, userID, authVersion); err != nil {
		return nil, err
	}
	if _, err := lockUploadingImageTx(ctx, tx, userID, imageID, now); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := create()
	if err != nil {
		return nil, wrapStoreError(err)
	}
	if file == nil {
		return nil, fmt.Errorf("%w: 未创建临时文件", ErrUnavailable)
	}
	if err := ctx.Err(); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return file, nil
}

// CompleteUpload 在事务内再次复核用户与上传中图片，有效时才执行最终重命名并把
// 图片改为待关联。提交结果未知时返回 ErrCommitUncertain，调用方不得删除文件或撤销状态。
func (r *Repository) CompleteUpload(
	ctx context.Context, userID int64, authVersion uint64, imageID int64, now time.Time,
	finalize func() error,
) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启上传完成事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockActiveUserShareTx(ctx, tx, userID, authVersion); err != nil {
		return err
	}
	if _, err := lockUploadingImageTx(ctx, tx, userID, imageID, now); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := finalize(); err != nil {
		return wrapStoreError(err)
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE post_images
		SET status = ?, upload_expires_at = NULL, updated_at = ?
		WHERE id = ? AND status = ? AND post_id IS NULL`,
		StatusDraft, now, imageID, StatusUploading,
	)
	if err != nil {
		return fmt.Errorf("更新上传完成状态: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取上传状态影响行数: %w", err)
	}
	if affected != 1 {
		return ErrUploadExpired
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return nil
}

// AbortUpload 用独立事务尝试把仍为上传中的记录改为待清理。
// 返回 true 表示已确认提交为待清理，调用方才可删除对应文件。
func (r *Repository) AbortUpload(ctx context.Context, imageID int64, now time.Time) (bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("开启上传失败收尾事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, `
		UPDATE post_images
		SET status = ?, post_id = NULL, position = 0, upload_expires_at = NULL, updated_at = ?
		WHERE id = ? AND status = ? AND post_id IS NULL`,
		StatusPendingDelete, now, imageID, StatusUploading,
	)
	if err != nil {
		return false, fmt.Errorf("标记上传失败图片: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("读取上传失败影响行数: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("提交上传失败收尾事务: %w", err)
	}
	return affected > 0, nil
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

// LockPostImagesTx 锁定某帖当前的已关联图片，按 ID 升序加锁并按 position 返回。
func LockPostImagesTx(ctx context.Context, tx *sql.Tx, postID int64) ([]Image, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT `+imageColumns+`
		FROM post_images
		WHERE post_id = ? AND status = 1
		ORDER BY id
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
	sort.Slice(images, func(i, j int) bool { return images[i].Position < images[j].Position })
	return images, nil
}

// LockImagesTx 按 ID 升序锁定给定图片行，返回实际存在的行。
func LockImagesTx(ctx context.Context, tx *sql.Tx, ids []int64) (map[int64]Image, error) {
	sorted := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		sorted = append(sorted, id)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	result := make(map[int64]Image, len(sorted))
	for _, id := range sorted {
		img, err := lockImageTx(ctx, tx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		result[id] = img
	}
	return result, nil
}

func lockImageTx(ctx context.Context, tx *sql.Tx, id int64) (Image, error) {
	row := tx.QueryRowContext(ctx, `
		SELECT `+imageColumns+`
		FROM post_images
		WHERE id = ?
		FOR UPDATE`, id)
	img, err := scanImage(row)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Image{}, sql.ErrNoRows
		}
		return Image{}, fmt.Errorf("锁定图片: %w", err)
	}
	return img, nil
}

// LockDraftsTx 在事务内按 ID 升序锁定上传者的待关联图片并校验归属与状态。
func LockDraftsTx(ctx context.Context, tx *sql.Tx, ownerID int64, ids []int64) (map[int64]Image, error) {
	if len(ids) == 0 {
		return map[int64]Image{}, nil
	}
	sorted := append([]int64(nil), ids...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	for i := 1; i < len(sorted); i++ {
		if sorted[i] == sorted[i-1] {
			return nil, ErrImageUnavailable
		}
	}
	locked, err := LockImagesTx(ctx, tx, sorted)
	if err != nil {
		return nil, err
	}
	result := make(map[int64]Image, len(ids))
	for _, id := range sorted {
		img, ok := locked[id]
		if !ok {
			return nil, ErrImageUnavailable
		}
		if img.UserID != ownerID || img.Status != StatusDraft || img.PostID != 0 {
			return nil, ErrImageUnavailable
		}
		result[id] = img
	}
	return result, nil
}

// AttachDraftsTx 在事务内把已锁定的待关联图片关联到帖子，按传入顺序写入位置。
func AttachDraftsTx(
	ctx context.Context, tx *sql.Tx, postID int64, drafts map[int64]Image, ids []int64, now time.Time,
) ([]Image, error) {
	if len(ids) == 0 {
		return []Image{}, nil
	}
	result := make([]Image, 0, len(ids))
	for pos, id := range ids {
		img, ok := drafts[id]
		if !ok {
			return nil, ErrImageUnavailable
		}
		resultExec, err := tx.ExecContext(ctx, `
			UPDATE post_images
			SET post_id = ?, position = ?, status = ?, upload_expires_at = NULL, updated_at = ?
			WHERE id = ? AND status = ? AND post_id IS NULL`,
			postID, pos, StatusAttached, now, id, StatusDraft,
		)
		if err != nil {
			return nil, fmt.Errorf("关联帖子图片: %w", err)
		}
		affected, err := resultExec.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("读取关联图片影响行数: %w", err)
		}
		if affected != 1 {
			return nil, ErrImageUnavailable
		}
		img.PostID, img.Position, img.Status, img.UpdatedAt, img.UploadExpiresAt = postID, pos, StatusAttached, now, nil
		result = append(result, img)
	}
	return result, nil
}

// BindDraftsTx 在事务内锁定并关联上传者的新图片，按传入顺序写入位置。
func BindDraftsTx(
	ctx context.Context, tx *sql.Tx, ownerID, postID int64, ids []int64, now time.Time,
) ([]Image, error) {
	drafts, err := LockDraftsTx(ctx, tx, ownerID, ids)
	if err != nil {
		return nil, err
	}
	return AttachDraftsTx(ctx, tx, postID, drafts, ids, now)
}

// ReplacePostImagesTx 校验并替换帖子的完整有序图片列表。
// current 必须是已锁定的当前图片；locked 必须包含当前图片与所有新图片的已锁定行。
func ReplacePostImagesTx(
	ctx context.Context, tx *sql.Tx, ownerID, postID int64,
	current []Image, finalIDs []int64, locked map[int64]Image, now time.Time,
) ([]Image, error) {
	seen := make(map[int64]struct{}, len(finalIDs))
	for _, id := range finalIDs {
		if _, ok := seen[id]; ok {
			return nil, ErrImageUnavailable
		}
		seen[id] = struct{}{}
	}
	currentByID := make(map[int64]Image, len(current))
	for _, img := range current {
		currentByID[img.ID] = img
	}
	for _, id := range finalIDs {
		if _, ok := currentByID[id]; ok {
			continue
		}
		img, ok := locked[id]
		if !ok {
			return nil, ErrImageUnavailable
		}
		if img.UserID != ownerID || img.Status != StatusDraft || img.PostID != 0 {
			return nil, ErrImageUnavailable
		}
	}

	// 先解除旧关联，避免 (post_id, position) 唯一键在重排时冲突。
	if _, err := tx.ExecContext(ctx, `
		UPDATE post_images
		SET post_id = NULL, position = 0, updated_at = ?
		WHERE post_id = ? AND status = ?`, now, postID, StatusAttached); err != nil {
		return nil, fmt.Errorf("解除旧图片关联: %w", err)
	}
	removed := make([]int64, 0, len(current))
	for _, img := range current {
		if _, ok := seen[img.ID]; !ok {
			removed = append(removed, img.ID)
		}
	}
	if len(removed) > 0 {
		args := make([]any, 0, len(removed)+2)
		args = append(args, StatusPendingDelete, now)
		placeholders := make([]string, len(removed))
		for i, id := range removed {
			placeholders[i] = "?"
			args = append(args, id)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE post_images
			SET status = ?, upload_expires_at = NULL, updated_at = ?
			WHERE id IN (`+strings.Join(placeholders, ", ")+`) AND status = ?`,
			append(args, StatusAttached)...); err != nil {
			return nil, fmt.Errorf("标记移除图片: %w", err)
		}
	}

	result := make([]Image, 0, len(finalIDs))
	for pos, id := range finalIDs {
		img, isCurrent := currentByID[id]
		if !isCurrent {
			img = locked[id]
		}
		resultExec, err := tx.ExecContext(ctx, `
			UPDATE post_images
			SET status = ?, post_id = ?, position = ?, upload_expires_at = NULL, updated_at = ?
			WHERE id = ? AND status IN (?, ?)`,
			StatusAttached, postID, pos, now, id, StatusDraft, StatusAttached,
		)
		if err != nil {
			return nil, fmt.Errorf("写入图片顺序: %w", err)
		}
		affected, err := resultExec.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("读取图片顺序影响行数: %w", err)
		}
		if affected != 1 {
			return nil, ErrImageUnavailable
		}
		img.PostID, img.Position, img.Status, img.UpdatedAt, img.UploadExpiresAt = postID, pos, StatusAttached, now, nil
		result = append(result, img)
	}
	return result, nil
}

// DetachPostImagesTx 在事务内解除帖子全部图片关联并标记为待清理。
func DetachPostImagesTx(ctx context.Context, tx *sql.Tx, postID int64, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE post_images
		SET post_id = NULL, position = 0, status = ?, upload_expires_at = NULL, updated_at = ?
		WHERE post_id = ? AND status = ?`,
		StatusPendingDelete, now, postID, StatusAttached); err != nil {
		return fmt.Errorf("解除帖子图片: %w", err)
	}
	return nil
}

// ClaimExpiredTx 在事务内锁定过期待关联或到上传截止时间的上传中图片，
// 重新校验条件后改为待清理并返回标记数量。调用方必须在提交成功后才删除文件。
func ClaimExpiredTx(
	ctx context.Context, tx *sql.Tx, draftCutoff, now time.Time, batch int,
) (int, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id
		FROM post_images
		WHERE (status = ? AND updated_at < ?)
		   OR (status = ? AND upload_expires_at IS NOT NULL AND upload_expires_at <= ?)
		ORDER BY id
		LIMIT ?
		FOR UPDATE SKIP LOCKED`,
		StatusDraft, draftCutoff, StatusUploading, now, batch,
	)
	if err != nil {
		return 0, fmt.Errorf("领取过期图片: %w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("读取过期图片: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, fmt.Errorf("遍历过期图片: %w", err)
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("关闭过期图片结果: %w", err)
	}
	marked := 0
	for _, id := range ids {
		result, err := tx.ExecContext(ctx, `
			UPDATE post_images
			SET status = ?, post_id = NULL, position = 0, upload_expires_at = NULL, updated_at = ?
			WHERE id = ? AND (
				(status = ? AND updated_at < ?)
				OR (status = ? AND upload_expires_at IS NOT NULL AND upload_expires_at <= ?)
			)`,
			StatusPendingDelete, now, id,
			StatusDraft, draftCutoff, StatusUploading, now,
		)
		if err != nil {
			return 0, fmt.Errorf("标记过期图片: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("读取过期图片影响行数: %w", err)
		}
		if affected > 0 {
			marked++
		}
	}
	return marked, nil
}

// LockPendingDeleteTx 用 SKIP LOCKED 领取已提交为待清理的图片行。
func (r *Repository) LockPendingDeleteTx(ctx context.Context, tx *sql.Tx, batch int) ([]Image, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, media_type
		FROM post_images
		WHERE status = ?
		ORDER BY id
		LIMIT ?
		FOR UPDATE SKIP LOCKED`, StatusPendingDelete, batch)
	if err != nil {
		return nil, fmt.Errorf("领取待清理图片: %w", err)
	}
	defer func() { _ = rows.Close() }()
	images := make([]Image, 0, batch)
	for rows.Next() {
		var (
			img       Image
			mediaType uint8
		)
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

// DeletePendingRowsTx 删除仍为待清理状态的指定图片行。
func DeletePendingRowsTx(ctx context.Context, tx *sql.Tx, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, StatusPendingDelete)
	placeholders := make([]string, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM post_images WHERE status = ? AND id IN ("+strings.Join(placeholders, ", ")+")", args...,
	); err != nil {
		return fmt.Errorf("删除图片记录: %w", err)
	}
	return nil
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
		expiresAt sql.NullTime
	)
	if err := s.Scan(
		&img.ID, &img.UserID, &postID, &img.Position, &mediaType,
		&img.Width, &img.Height, &img.ByteSize, &status, &expiresAt, &img.CreatedAt, &img.UpdatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Image{}, ErrNotFound
		}
		return Image{}, fmt.Errorf("读取图片: %w", err)
	}
	if postID.Valid {
		img.PostID = postID.Int64
	}
	if expiresAt.Valid {
		t := expiresAt.Time
		img.UploadExpiresAt = &t
	}
	img.Type = Type(mediaType)
	img.Status = Status(status)
	return img, nil
}

func lockActiveUserShareTx(ctx context.Context, tx *sql.Tx, userID int64, authVersion uint64) error {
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

func lockUploadingImageTx(
	ctx context.Context, tx *sql.Tx, userID, imageID int64, now time.Time,
) (Image, error) {
	img, err := lockImageTx(ctx, tx, imageID)
	if errors.Is(err, sql.ErrNoRows) {
		return Image{}, ErrUploadExpired
	}
	if err != nil {
		return Image{}, err
	}
	if img.UserID != userID || img.Status != StatusUploading || img.PostID != 0 {
		return Image{}, ErrUploadExpired
	}
	if img.UploadExpiresAt == nil || !img.UploadExpiresAt.After(now) {
		return Image{}, ErrUploadExpired
	}
	return img, nil
}

func wrapStoreError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}
