package media

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

func setupCleanupTable(t *testing.T) *sql.DB {
	t.Helper()
	db := openMediaTestDB(t)
	// 临时表只对当前连接可见，避免清理其他测试的图片。
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("CREATE TEMPORARY TABLE cleanup_test_images LIKE post_images"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("ALTER TABLE cleanup_test_images RENAME TO post_images"); err != nil {
		t.Fatal(err)
	}
	return db
}

func insertCleanupImage(
	t *testing.T, db *sql.DB, img Image, createdAt, updatedAt time.Time,
) {
	t.Helper()
	var expires any
	if img.UploadExpiresAt != nil {
		expires = *img.UploadExpiresAt
	}
	var postID any
	if img.PostID != 0 {
		postID = img.PostID
	}
	if img.Type == 0 {
		img.Type = TypePNG
	}
	if _, err := db.Exec(`
		INSERT INTO post_images
			(id, user_id, post_id, position, media_type, width, height, byte_size, status, upload_expires_at, created_at, updated_at)
		VALUES (?, 1, ?, 0, ?, 1, 1, 5, ?, ?, ?, ?)`,
		img.ID, postID, img.Type, img.Status, expires, createdAt, updatedAt,
	); err != nil {
		t.Fatal(err)
	}
}

func writeFinalFile(t *testing.T, store *FSStore, id int64, typ Type) {
	t.Helper()
	ctx := context.Background()
	file, err := store.CreateTemp(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("image")); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Finalize(ctx, id, typ); err != nil {
		t.Fatal(err)
	}
}

func writeTempFile(t *testing.T, store *FSStore, id int64) {
	t.Helper()
	file, err := store.CreateTemp(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("partial")); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCleanupTwoPhaseMarksExpiredThenDeletes(t *testing.T) {
	db := setupCleanupTable(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	old := now.Add(-48 * time.Hour)
	future := now.Add(time.Hour)
	images := []Image{
		{ID: 1, Status: StatusDraft, UpdatedAt: old},
		{ID: 2, Status: StatusDraft, UpdatedAt: now},
		{ID: 3, Status: StatusUploading, UploadExpiresAt: &old, UpdatedAt: old},
		{ID: 4, Status: StatusUploading, UploadExpiresAt: &future, UpdatedAt: now},
		{ID: 5, PostID: 10, Status: StatusAttached, UpdatedAt: old},
		{ID: 6, Status: StatusPendingDelete, UpdatedAt: old},
	}
	store := NewFSStore(t.TempDir())
	for _, img := range images {
		insertCleanupImage(t, db, img, old, img.UpdatedAt)
	}
	writeFinalFile(t, store, 1, TypePNG)
	writeFinalFile(t, store, 2, TypePNG)
	writeTempFile(t, store, 3)
	writeTempFile(t, store, 4)
	writeFinalFile(t, store, 5, TypePNG)
	writeFinalFile(t, store, 6, TypePNG)

	cfg := testMediaConfig()
	cfg.DraftTTL = 24 * time.Hour
	cfg.Cleanup.BatchSize = 10
	worker := NewCleanupWorker(db, store, cfg, nil)
	t.Cleanup(func() { _ = worker.Close() })
	worker.now = func() time.Time { return now }

	marked, err := worker.markExpired(ctx)
	if err != nil || marked != 2 {
		t.Fatalf("标记过期数量 = %d, %v，期望 2", marked, err)
	}
	// 标记提交后、物理清理前，文件仍存在且记录已不可关联。
	if _, err := os.Stat(store.Path(1, TypePNG)); err != nil {
		t.Fatalf("标记阶段不应删除最终文件: %v", err)
	}
	if _, err := os.Stat(store.TempPath(3)); err != nil {
		t.Fatalf("标记阶段不应删除临时文件: %v", err)
	}
	for _, id := range []int64{1, 3} {
		var status uint8
		var expires sql.NullTime
		if err := db.QueryRow("SELECT status, upload_expires_at FROM post_images WHERE id = ?", id).
			Scan(&status, &expires); err != nil {
			t.Fatal(err)
		}
		if status != uint8(StatusPendingDelete) || expires.Valid {
			t.Fatalf("图片 %d 标记后 status=%d expires=%v，期望待清理且清空截止时间", id, status, expires)
		}
	}

	deleted, err := worker.cleanupPending(ctx)
	if err != nil || deleted != 3 {
		t.Fatalf("物理清理数量 = %d, %v，期望 3", deleted, err)
	}
	for _, id := range []int64{1, 3, 6} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM post_images WHERE id = ?", id).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("待清理图片 %d 应删除记录", id)
		}
	}
	for _, id := range []int64{1, 2, 3, 4, 5, 6} {
		_, finalErr := os.Stat(store.Path(id, TypePNG))
		_, tempErr := os.Stat(store.TempPath(id))
		if id == 1 || id == 3 || id == 6 {
			if !os.IsNotExist(finalErr) || !os.IsNotExist(tempErr) {
				t.Fatalf("待清理图片 %d 文件应删除: final=%v temp=%v", id, finalErr, tempErr)
			}
		} else if id == 2 || id == 5 {
			if finalErr != nil {
				t.Fatalf("有效图片 %d 最终文件应保留: %v", id, finalErr)
			}
		} else if id == 4 {
			if tempErr != nil {
				t.Fatalf("有效上传中图片 %d 临时文件应保留: %v", id, tempErr)
			}
		}
	}
	if processed, err := worker.cleanupBatch(ctx); err != nil || processed {
		t.Fatalf("无待清理图片时 = %v, %v", processed, err)
	}
}

func TestCleanupFailureKeepsPendingDeleteAndRetries(t *testing.T) {
	db := setupCleanupTable(t)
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
		insertCleanupImage(t, db, img, old, img.UpdatedAt)
	}
	writeFinalFile(t, store, 1, TypePNG)
	writeFinalFile(t, store, 2, TypePNG)
	writeFinalFile(t, store, 3, TypePNG)
	writeFinalFile(t, store, 4, TypePNG)
	writeFinalFile(t, store, 5, TypePNG)
	// 文件缺失按已删除处理。
	if err := os.Remove(store.Path(2, TypePNG)); err != nil {
		t.Fatal(err)
	}
	deleteErr := errors.New("模拟文件删除失败")
	failing := &failingDeleteStore{Store: store, failID: 1, err: deleteErr}
	cfg := testMediaConfig()
	cfg.DraftTTL = 24 * time.Hour
	cfg.Cleanup.BatchSize = 10
	worker := NewCleanupWorker(db, failing, cfg, nil)
	t.Cleanup(func() { _ = worker.Close() })
	worker.now = func() time.Time { return now }
	if processed, err := worker.cleanupBatch(ctx); err != nil || !processed {
		t.Fatalf("清理批次 = %v, %v，期望处理成功", processed, err)
	}
	var status uint8
	if err := db.QueryRow("SELECT status FROM post_images WHERE id = 1").Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != uint8(StatusPendingDelete) {
		t.Fatalf("删除失败图片状态 = %d，期望待清理", status)
	}
	if _, err := os.Stat(store.Path(1, TypePNG)); err != nil {
		t.Fatalf("删除失败图片文件应保留: %v", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = BindDraftsTx(ctx, tx, 1, 10, []int64{1}, now)
	_ = tx.Rollback()
	if !errors.Is(err, ErrImageUnavailable) {
		t.Fatalf("待清理图片关联错误 = %v，期望图片不可用", err)
	}
	for _, id := range []int64{2, 5} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM post_images WHERE id = ?", id).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("图片 %d 应已清理", id)
		}
	}
	for _, id := range []int64{3, 4} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM post_images WHERE id = ?", id).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("有效图片 %d 应保留", id)
		}
	}
	failing.failID = 0
	if deleted, err := worker.cleanupPending(ctx); err != nil || deleted != 1 {
		t.Fatalf("重试清理 = %d, %v，期望清理 1 条", deleted, err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM post_images WHERE id = 1").Scan(&count); err != nil || count != 0 {
		t.Fatalf("重试后记录应删除: count=%d err=%v", count, err)
	}
	if _, err := os.Stat(store.Path(1, TypePNG)); !os.IsNotExist(err) {
		t.Fatalf("重试后文件应删除: %v", err)
	}
}

func TestOrphanScanRemovesOnlyUnreferencedFilesAndRotates(t *testing.T) {
	db := setupCleanupTable(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	future := now.Add(time.Hour)
	store := NewFSStore(t.TempDir())
	// 10 与 266 同在分片 0x0a，扫描按目录顺序读取。
	insertCleanupImage(t, db, Image{ID: 10, PostID: 1, Status: StatusAttached}, now, now)
	insertCleanupImage(t, db, Image{ID: 20, Status: StatusUploading, UploadExpiresAt: &future}, now, now)
	insertCleanupImage(t, db, Image{ID: 30, Status: StatusDraft}, now, now)
	writeFinalFile(t, store, 10, TypeJPEG)
	writeTempFile(t, store, 20)
	writeFinalFile(t, store, 30, TypePNG)
	// 无记录文件：266 与 10 同分片，77 在另一分片。
	writeFinalFile(t, store, 266, TypeJPEG)
	writeTempFile(t, store, 77)
	// 无关文件应被忽略。
	unrelatedDir := filepath.Dir(store.Path(10, TypeJPEG))
	if err := os.WriteFile(filepath.Join(unrelatedDir, "notes.txt"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}

	cfg := testMediaConfig()
	cfg.Cleanup.BatchSize = 1
	worker := NewCleanupWorker(db, store, cfg, nil)
	t.Cleanup(func() { _ = worker.Close() })
	worker.now = func() time.Time { return now }
	worker.scanShard = 10
	if err := worker.scanOrphans(ctx); err != nil {
		t.Fatal(err)
	}
	if worker.scanShard != 10 || worker.scanner == nil {
		t.Fatalf("首批扫描应保留分片读取位置: shard=%d scanner=%v", worker.scanShard, worker.scanner)
	}
	// 不依赖目录项顺序；跨批次继续读取，直到该分片的无记录文件被清理。
	for i := 0; i < 4; i++ {
		if err := worker.scanOrphans(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(store.Path(266, TypeJPEG)); !os.IsNotExist(err) {
		t.Fatalf("续扫应删除无记录的 266.jpg: %v", err)
	}
	// 继续轮转到分片 77，删除无记录临时文件。
	for i := 0; i < 300; i++ {
		if err := worker.scanOrphans(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(store.TempPath(77)); os.IsNotExist(err) {
			break
		}
	}
	if _, err := os.Stat(store.TempPath(77)); !os.IsNotExist(err) {
		t.Fatalf("轮转扫描应删除无记录临时文件 77: %v", err)
	}
	for _, check := range []struct {
		path string
		want bool
	}{
		{store.Path(10, TypeJPEG), true},
		{store.TempPath(20), true},
		{store.Path(30, TypePNG), true},
		{filepath.Join(unrelatedDir, "notes.txt"), true},
	} {
		if _, err := os.Stat(check.path); check.want && err != nil {
			t.Fatalf("文件 %s 应保留: %v", check.path, err)
		}
	}
}

func TestOrphanScanSkipsWhenDatabaseUnavailable(t *testing.T) {
	db := openMediaTestDB(t)
	store := NewFSStore(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	const orphanID int64 = 987654321987654321
	writeFinalFile(t, store, orphanID, TypePNG)
	cfg := testMediaConfig()
	cfg.Cleanup.BatchSize = 10
	worker := NewCleanupWorker(db, store, cfg, nil)
	t.Cleanup(func() { _ = worker.Close() })
	_ = db.Close()
	if err := worker.scanOrphans(context.Background()); err == nil {
		t.Fatal("MySQL 不可用时扫描应返回错误")
	}
	if _, err := os.Stat(store.Path(orphanID, TypePNG)); err != nil {
		t.Fatalf("MySQL 不可用时不得删除文件: %v", err)
	}
	if worker.scanner != nil {
		t.Fatal("查库失败后应关闭扫描句柄，以便恢复后重新扫描")
	}
}

func TestOrphanScanBudgetsUnrelatedEntriesAndClosesOnCancel(t *testing.T) {
	store := NewFSStore(t.TempDir())
	dir := filepath.Dir(store.Path(1, TypeJPEG))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 7; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("notes-%d.txt", i)), nil, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	cfg := testMediaConfig()
	cfg.Cleanup.BatchSize = 2
	worker := NewCleanupWorker(nil, store, cfg, nil)
	t.Cleanup(func() { _ = worker.Close() })
	worker.scanShard = 1
	for i := 0; i < 3; i++ {
		if err := worker.scanOrphans(context.Background()); err != nil {
			t.Fatal(err)
		}
		if worker.scanShard != 1 || worker.scanner == nil {
			t.Fatalf("无关目录项应消耗本轮预算并保留续扫状态: shard=%d scanner=%v", worker.scanShard, worker.scanner)
		}
	}
	scanner := worker.scanner.(*fsScanner)
	// 三轮应恰好读取六项，下一项仍可从同一目录句柄读出。
	files, count, err := scanner.Read(context.Background(), 2)
	if err != nil || count != 1 || len(files) != 0 {
		t.Fatalf("续扫目录项 = %+v, count=%d, err=%v", files, count, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := worker.scanOrphans(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消后扫描错误 = %v", err)
	}
	if _, err := scanner.dir.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("取消后目录句柄应关闭: %v", err)
	}
	if err := worker.Close(); err != nil {
		t.Fatalf("重复关闭应成功: %v", err)
	}
}
