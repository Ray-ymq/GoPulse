package media

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
)

// CleanupWorker 清理待删除图片和过期待关联图片。
type CleanupWorker struct {
	db    *sql.DB
	repo  *Repository
	store Store
	cfg   config.MediaConfig
	log   *zap.Logger
	now   func() time.Time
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
	ticker := time.NewTicker(w.cfg.Cleanup.Interval)
	defer ticker.Stop()
	for {
		for i := 0; i < 10; i++ {
			if ctx.Err() != nil {
				return
			}
			processed, err := w.cleanupBatch(ctx)
			if err != nil {
				if ctx.Err() == nil {
					w.log.Warn("清理媒体文件失败", zap.Error(err))
				}
				break
			}
			if !processed {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *CleanupWorker) cleanupBatch(ctx context.Context) (bool, error) {
	images, err := w.claimBatch(ctx)
	if err != nil || len(images) == 0 {
		return false, err
	}
	ids := make([]int64, 0, len(images))
	for _, img := range images {
		if err := w.store.Delete(ctx, img.ID, img.Type); err != nil {
			return false, fmt.Errorf("删除图片 %d: %w", img.ID, err)
		}
		ids = append(ids, img.ID)
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("开启媒体清理事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := DeleteRowsTx(ctx, tx, ids); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("提交媒体清理事务: %w", err)
	}
	return true, nil
}

func (w *CleanupWorker) claimBatch(ctx context.Context) ([]Image, error) {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("开启媒体领取事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := w.now().UTC().Truncate(time.Millisecond)
	cutoff := now.Add(-w.cfg.DraftTTL)
	images, err := w.repo.LockExpiredTx(ctx, tx, cutoff, w.cfg.Cleanup.BatchSize)
	if err != nil {
		return nil, err
	}
	if len(images) == 0 {
		return nil, nil
	}
	ids := make([]int64, 0, len(images))
	for _, img := range images {
		ids = append(ids, img.ID)
	}
	// 删除文件前先提交状态，使失败后的草稿无法再关联到帖子。
	if err := MarkPendingDeleteTx(ctx, tx, ids, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("提交媒体领取事务: %w", err)
	}
	return images, nil
}
