package media

import (
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"
)

type failingDeleteStore struct {
	Store
	failID int64
	err    error
}

func (s *failingDeleteStore) Delete(ctx context.Context, id int64, typ Type) error {
	if id == s.failID {
		return s.err
	}
	return s.Store.Delete(ctx, id, typ)
}

func TestCleanupFailureKeepsDraftsUnavailableAndRetries(t *testing.T) {
	for _, failID := range []int64{1, 2} {
		t.Run(strconv.FormatInt(failID, 10), func(t *testing.T) {
			db := openMediaTestDB(t)
			// 临时表只对当前连接可见，避免清理其他测试的图片。
			db.SetMaxOpenConns(1)
			if _, err := db.Exec("CREATE TEMPORARY TABLE cleanup_test_images LIKE post_images"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("ALTER TABLE cleanup_test_images RENAME TO post_images"); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Millisecond)
			old := now.Add(-48 * time.Hour)
			images := []Image{
				{ID: 1, Status: StatusDraft, UpdatedAt: old},
				{ID: 2, Status: StatusDraft, UpdatedAt: old},
				{ID: 3, Status: StatusDraft, UpdatedAt: now},
				{ID: 4, PostID: 10, Status: StatusAttached, UpdatedAt: old},
				{ID: 5, Status: StatusPendingDelete, UpdatedAt: old},
			}
			store := NewFSStore(t.TempDir())
			for _, img := range images {
				if _, err := db.Exec(`
					INSERT INTO post_images
						(id, user_id, post_id, media_type, width, height, byte_size, status, created_at, updated_at)
					VALUES (?, 1, NULLIF(?, 0), 2, 1, 1, 5, ?, ?, ?)`,
					img.ID, img.PostID, img.Status, old, img.UpdatedAt,
				); err != nil {
					t.Fatal(err)
				}
				if err := store.Put(ctx, img.ID, TypePNG, []byte("image")); err != nil {
					t.Fatal(err)
				}
			}
			deleteErr := errors.New("模拟文件删除失败")
			failing := &failingDeleteStore{Store: store, failID: failID, err: deleteErr}
			cfg := testMediaConfig()
			cfg.DraftTTL = 24 * time.Hour
			cfg.Cleanup.BatchSize = 10
			worker := NewCleanupWorker(db, failing, cfg, nil)
			worker.now = func() time.Time { return now }
			if _, err := worker.cleanupBatch(ctx); !errors.Is(err, deleteErr) {
				t.Fatalf("清理错误 = %v，期望文件删除失败", err)
			}
			if failID == 2 {
				if _, err := os.Stat(store.Path(1, TypePNG)); !os.IsNotExist(err) {
					t.Fatalf("第一张图片应已删除，实际错误 = %v", err)
				}
			}
			for _, id := range []int64{1, 2} {
				var status Status
				if err := db.QueryRow("SELECT status FROM post_images WHERE id = ?", id).Scan(&status); err != nil {
					t.Fatal(err)
				}
				if status != StatusPendingDelete {
					t.Fatalf("图片 %d 的状态 = %d，期望待删除", id, status)
				}
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				_, err = BindDraftsTx(ctx, tx, 1, 10, []int64{id}, now)
				_ = tx.Rollback()
				if !errors.Is(err, ErrImageUnavailable) {
					t.Fatalf("图片 %d 的关联错误 = %v，期望图片不可用", id, err)
				}
			}
			failing.failID = 0
			if processed, err := worker.cleanupBatch(ctx); err != nil || !processed {
				t.Fatalf("重试清理 = %v, %v，期望成功处理", processed, err)
			}
			for _, img := range images {
				var count int
				if err := db.QueryRow("SELECT COUNT(*) FROM post_images WHERE id = ?", img.ID).Scan(&count); err != nil {
					t.Fatal(err)
				}
				_, fileErr := os.Stat(store.Path(img.ID, TypePNG))
				if img.ID == 3 || img.ID == 4 {
					if count != 1 || fileErr != nil {
						t.Fatalf("有效图片 %d 应保留，记录数 = %d，文件错误 = %v", img.ID, count, fileErr)
					}
				} else if count != 0 || !os.IsNotExist(fileErr) {
					t.Fatalf("待删除图片 %d 应完成清理，记录数 = %d，文件错误 = %v", img.ID, count, fileErr)
				}
			}
			if processed, err := worker.cleanupBatch(ctx); err != nil || processed {
				t.Fatalf("无待清理图片时 = %v, %v", processed, err)
			}
		})
	}
}
