package media

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
)

// CleanupWorker 清理过期待关联/上传中图片、已提交为待清理的图片，并扫描回收无记录文件。
type CleanupWorker struct {
	db    *sql.DB
	repo  *Repository
	store Store
	cfg   config.MediaConfig
	log   *zap.Logger
	now   func() time.Time

	scanMu    sync.Mutex
	scanShard int
	scanner   StoredFileScanner
}

// NewCleanupWorker 创建图片清理 worker。
func NewCleanupWorker(db *sql.DB, store Store, cfg config.MediaConfig, log *zap.Logger) *CleanupWorker {
	if log == nil {
		log = zap.NewNop()
	}
	return &CleanupWorker{
		db:    db,
		repo:  NewRepository(db),
		store: store,
		cfg:   cfg,
		log:   log,
		now:   time.Now,
	}
}

// Run 定期清理直到上下文取消。
func (w *CleanupWorker) Run(ctx context.Context) {
	defer func() { _ = w.Close() }()
	ticker := time.NewTicker(w.cfg.Cleanup.Interval)
	defer ticker.Stop()
	for {
		w.runOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Close 关闭当前分片的扫描句柄，可与取消中的 worker 并发调用。
func (w *CleanupWorker) Close() error {
	w.scanMu.Lock()
	defer w.scanMu.Unlock()
	return w.closeScan()
}

func (w *CleanupWorker) closeScan() error {
	if w.scanner == nil {
		return nil
	}
	err := w.scanner.Close()
	w.scanner = nil
	return err
}

func (w *CleanupWorker) runOnce(ctx context.Context) {
	for i := 0; i < 10; i++ {
		if ctx.Err() != nil {
			return
		}
		processed, err := w.cleanupBatch(ctx)
		if err != nil {
			if ctx.Err() == nil {
				w.log.Warn("清理媒体文件失败", zap.String("category", "cleanup"), zap.Error(err))
			}
			break
		}
		if !processed {
			break
		}
	}
	if ctx.Err() != nil {
		return
	}
	if err := w.scanOrphans(ctx); err != nil && ctx.Err() == nil {
		w.log.Warn("扫描遗留媒体文件失败", zap.String("category", "orphan_scan"), zap.Error(err))
	}
}

// cleanupBatch 先提交过期标记，再在另一事务中持有行锁执行物理删除。
func (w *CleanupWorker) cleanupBatch(ctx context.Context) (bool, error) {
	marked, err := w.markExpired(ctx)
	if err != nil {
		return false, err
	}
	deleted, err := w.cleanupPending(ctx)
	if err != nil {
		return false, err
	}
	return marked > 0 || deleted > 0, nil
}

func (w *CleanupWorker) markExpired(ctx context.Context) (int, error) {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("开启过期图片标记事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	now := w.now().UTC().Truncate(time.Millisecond)
	cutoff := now.Add(-w.cfg.DraftTTL)
	marked, err := ClaimExpiredTx(ctx, tx, cutoff, now, w.cfg.Cleanup.BatchSize)
	if err != nil {
		return 0, err
	}
	if marked == 0 {
		return 0, nil
	}
	// 只有确认待清理状态已提交，后续物理清理才可删除文件。
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("提交过期图片标记事务: %w", err)
	}
	return marked, nil
}

func (w *CleanupWorker) cleanupPending(ctx context.Context) (int, error) {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("开启媒体物理清理事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	images, err := w.repo.LockPendingDeleteTx(ctx, tx, w.cfg.Cleanup.BatchSize)
	if err != nil {
		return 0, err
	}
	if len(images) == 0 {
		return 0, nil
	}
	ids := make([]int64, 0, len(images))
	for _, img := range images {
		// 持有图片行锁删除临时与最终文件；任一文件删除失败保留该行，下轮重试。
		if err := w.store.Delete(ctx, img.ID, img.Type); err != nil {
			w.log.Warn("删除媒体文件失败，保留待清理记录",
				zap.Int64("image_id", img.ID),
				zap.String("category", "storage_delete"),
				zap.Error(err),
			)
			continue
		}
		ids = append(ids, img.ID)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if err := DeletePendingRowsTx(ctx, tx, ids); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("提交媒体物理清理事务: %w", err)
	}
	return len(ids), nil
}

// scanOrphans 按分片轮转、有界扫描媒体目录，回收没有数据库记录的遗留文件。
// MySQL 查询失败时停止本轮扫描，不按文件年龄盲目删除。
func (w *CleanupWorker) scanOrphans(ctx context.Context) error {
	w.scanMu.Lock()
	defer w.scanMu.Unlock()

	budget := w.cfg.Cleanup.BatchSize
	if budget <= 0 {
		budget = 100
	}
	scannedShards := 0
	for scannedShards < 256 && budget > 0 {
		if err := ctx.Err(); err != nil {
			return errors.Join(err, w.closeScan())
		}
		if w.scanner == nil {
			scanner, err := w.store.OpenScan(ctx, w.scanShard)
			if errors.Is(err, os.ErrNotExist) {
				w.scanShard = (w.scanShard + 1) % 256
				scannedShards++
				continue
			}
			if err != nil {
				return err
			}
			w.scanner = scanner
		}
		files, scanned, scanErr := w.scanner.Read(ctx, budget)
		if scanErr != nil && !errors.Is(scanErr, io.EOF) {
			return errors.Join(scanErr, w.closeScan())
		}
		budget -= scanned
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return errors.Join(err, w.closeScan())
			}
			exists, err := w.imageRowExists(ctx, file.ID)
			if err != nil {
				return errors.Join(err, w.closeScan())
			}
			if exists {
				continue
			}
			if err := w.store.RemoveStored(ctx, file); err != nil {
				w.log.Warn("删除无记录媒体文件失败",
					zap.Int64("image_id", file.ID),
					zap.String("category", "orphan_delete"),
					zap.Error(err),
				)
			}
		}
		if errors.Is(scanErr, io.EOF) {
			if err := w.closeScan(); err != nil {
				return err
			}
			w.scanShard = (w.scanShard + 1) % 256
			scannedShards++
		}
	}
	return nil
}

func (w *CleanupWorker) imageRowExists(ctx context.Context, imageID int64) (bool, error) {
	var id int64
	err := w.db.QueryRowContext(ctx,
		"SELECT id FROM post_images WHERE id = ?", imageID,
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("确认图片记录是否存在: %w", err)
	}
	return true, nil
}
