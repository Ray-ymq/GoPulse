package media

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/bwmarrin/snowflake"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/infra/mysql"
)

func openMediaTestDB(t *testing.T) *sql.DB {
	t.Helper()
	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	cfg.MySQL.PingTimeout = time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	db, err := mysql.Open(ctx, cfg.MySQL)
	if err != nil {
		t.Skipf("MySQL 不可用，跳过媒体集成测试: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func newMediaTestUser(t *testing.T, db *sql.DB, node *snowflake.Node, status uint8, authVersion uint64) int64 {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Millisecond)
	userID := node.Generate().Int64()
	if _, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, status, auth_version, created_at, updated_at)
		VALUES (?, ?, 'hash', '媒体测试', ?, ?, ?, ?)`,
		userID, "media_"+strconv.FormatInt(userID, 10), status, authVersion, now, now,
	); err != nil {
		t.Fatalf("写入测试用户失败: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM post_images WHERE user_id = ?", userID)
		_, _ = db.Exec("DELETE FROM posts WHERE user_id = ?", userID)
		_, _ = db.Exec("DELETE FROM users WHERE id = ?", userID)
	})
	return userID
}

func newTestMediaService(t *testing.T, db *sql.DB, store Store) (*Service, *snowflake.Node) {
	t.Helper()
	node, err := snowflake.NewNode(1004)
	if err != nil {
		t.Fatalf("创建雪花节点失败: %v", err)
	}
	cfg := testMediaConfig()
	cfg.MaxImagesPerPost = 9
	cfg.UploadTimeout = 5 * time.Second
	cfg.DraftTTL = 24 * time.Hour
	cfg.Cleanup.BatchSize = 10
	return NewService(Options{
		Repo: NewRepository(db), Store: store, Processor: NewProcessor(cfg),
		IDs: node, Config: cfg,
	}), node
}

func TestServiceUploadIsDraftUntilVisiblePostAttachesIt(t *testing.T) {
	db := openMediaTestDB(t)
	store := NewFSStore(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	svc, node := newTestMediaService(t, db, store)
	userID := newMediaTestUser(t, db, node, 0, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	uploaded, err := svc.Upload(ctx, auth.Identity{UserID: userID}, encodeTestPNG(t, 4, 3, true))
	if err != nil {
		t.Fatalf("上传失败: %v", err)
	}
	if uploaded.Status != StatusDraft || uploaded.Width != 4 || uploaded.Height != 3 {
		t.Fatalf("上传结果 = %+v", uploaded)
	}
	var (
		status    uint8
		expiresAt sql.NullTime
	)
	if err := db.QueryRow("SELECT status, upload_expires_at FROM post_images WHERE id = ?", uploaded.ID).
		Scan(&status, &expiresAt); err != nil {
		t.Fatal(err)
	}
	if status != uint8(StatusDraft) || expiresAt.Valid {
		t.Fatalf("上传完成后状态 = %d, upload_expires_at = %v", status, expiresAt)
	}
	if _, err := os.Stat(store.Path(uploaded.ID, uploaded.Type)); err != nil {
		t.Fatalf("处理后文件不存在: %v", err)
	}
	if _, err := os.Stat(store.TempPath(uploaded.ID)); !os.IsNotExist(err) {
		t.Fatalf("完成后不应残留临时文件: %v", err)
	}
	if _, _, err := svc.OpenVisible(ctx, uploaded.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("待关联图片不应公开可见，实际为 %v", err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	postID := node.Generate().Int64()
	if _, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, '', 0, 0, 0, 0, ?, ?)`,
		postID, userID, now, now,
	); err != nil {
		t.Fatalf("写入测试帖子失败: %v", err)
	}
	if _, err := db.Exec(`
		UPDATE post_images SET post_id = ?, position = 0, status = 1, updated_at = ?
		WHERE id = ?`, postID, now, uploaded.ID,
	); err != nil {
		t.Fatalf("关联图片失败: %v", err)
	}
	file, meta, err := svc.OpenVisible(ctx, uploaded.ID)
	if err != nil {
		t.Fatalf("公开读取失败: %v", err)
	}
	_ = file.Close()
	if meta.Type != TypePNG || meta.ByteSize != uploaded.ByteSize {
		t.Fatalf("公开元数据 = %+v", meta)
	}

	if _, err := db.Exec("UPDATE posts SET status = 1 WHERE id = ?", postID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.OpenVisible(ctx, uploaded.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("帖子删除后图片应不可见，实际为 %v", err)
	}
}

func TestServiceUploadRechecksAccountState(t *testing.T) {
	db := openMediaTestDB(t)
	store := NewFSStore(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	svc, node := newTestMediaService(t, db, store)
	activeID := newMediaTestUser(t, db, node, 0, 2)
	disabledID := newMediaTestUser(t, db, node, 1, 0)
	raw := encodeTestPNG(t, 2, 2, false)
	ctx := context.Background()

	if _, err := svc.Upload(ctx, auth.Identity{UserID: activeID, AuthVersion: 1}, raw); !errors.Is(err, ErrAccountChanged) {
		t.Fatalf("版本不匹配应返回 ErrAccountChanged，实际为 %v", err)
	}
	if _, err := svc.Upload(ctx, auth.Identity{UserID: disabledID}, raw); !errors.Is(err, ErrAccountDisabled) {
		t.Fatalf("禁用账号应返回 ErrAccountDisabled，实际为 %v", err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM post_images WHERE user_id IN (?, ?)", activeID, disabledID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("复核失败时不应写入图片记录，实际 %d 条", count)
	}
}

type failingStore struct {
	Store
	failCreate   error
	failFinalize error
	failDelete   error
}

func (s *failingStore) CreateTemp(ctx context.Context, id int64) (*os.File, error) {
	if s.failCreate != nil {
		return nil, s.failCreate
	}
	return s.Store.CreateTemp(ctx, id)
}

func (s *failingStore) Finalize(ctx context.Context, id int64, typ Type) error {
	if s.failFinalize != nil {
		return s.failFinalize
	}
	return s.Store.Finalize(ctx, id, typ)
}

func (s *failingStore) Delete(ctx context.Context, id int64, typ Type) error {
	if s.failDelete != nil {
		return s.failDelete
	}
	return s.Store.Delete(ctx, id, typ)
}

func TestServiceUploadFailureMarksPendingDeleteAndRemovesFiles(t *testing.T) {
	for name, fail := range map[string]func(*failingStore){
		"创建临时文件失败": func(s *failingStore) { s.failCreate = errors.New("disk full") },
		"最终重命名失败":  func(s *failingStore) { s.failFinalize = errors.New("rename failed") },
	} {
		t.Run(name, func(t *testing.T) {
			db := openMediaTestDB(t)
			base := NewFSStore(t.TempDir())
			if err := base.Ensure(); err != nil {
				t.Fatal(err)
			}
			store := &failingStore{Store: base}
			fail(store)
			svc, node := newTestMediaService(t, db, store)
			userID := newMediaTestUser(t, db, node, 0, 0)
			ctx := context.Background()
			if _, err := svc.Upload(ctx, auth.Identity{UserID: userID}, encodeTestPNG(t, 2, 2, false)); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("上传错误 = %v，期望 ErrUnavailable", err)
			}
			var status uint8
			var expiresAt sql.NullTime
			err := db.QueryRow("SELECT status, upload_expires_at FROM post_images WHERE user_id = ?", userID).
				Scan(&status, &expiresAt)
			if err != nil {
				t.Fatalf("读取失败上传记录失败: %v", err)
			}
			if status != uint8(StatusPendingDelete) || expiresAt.Valid {
				t.Fatalf("失败收尾后状态 = %d, upload_expires_at = %v，期望待清理且清空截止时间", status, expiresAt)
			}
			var id int64
			if err := db.QueryRow("SELECT id FROM post_images WHERE user_id = ?", userID).Scan(&id); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(base.Path(id, TypePNG)); !os.IsNotExist(err) {
				t.Fatalf("失败收尾应移除最终文件，实际错误 = %v", err)
			}
			if _, err := os.Stat(base.TempPath(id)); !os.IsNotExist(err) {
				t.Fatalf("失败收尾应移除临时文件，实际错误 = %v", err)
			}
		})
	}
}

type cancelOnCreateStore struct {
	Store
	cancel context.CancelFunc
}

func (s *cancelOnCreateStore) CreateTemp(ctx context.Context, id int64) (*os.File, error) {
	file, err := s.Store.CreateTemp(ctx, id)
	s.cancel()
	return file, err
}

type cancelOnFinalizeStore struct {
	Store
	cancel context.CancelFunc
}

func (s *cancelOnFinalizeStore) Finalize(ctx context.Context, id int64, typ Type) error {
	if err := s.Store.Finalize(ctx, id, typ); err != nil {
		return err
	}
	s.cancel()
	return nil
}

func TestServiceUploadContextCancelDuringCompletionCleansUp(t *testing.T) {
	db := openMediaTestDB(t)
	base := NewFSStore(t.TempDir())
	if err := base.Ensure(); err != nil {
		t.Fatal(err)
	}
	svc, node := newTestMediaService(t, db, base)
	userID := newMediaTestUser(t, db, node, 0, 0)
	ctx, cancel := context.WithCancel(context.Background())
	svc.store = &cancelOnFinalizeStore{Store: base, cancel: cancel}
	if _, err := svc.Upload(ctx, auth.Identity{UserID: userID}, encodeTestPNG(t, 2, 2, false)); !errors.Is(err, context.Canceled) {
		t.Fatalf("上传错误 = %v，期望 context.Canceled", err)
	}
	var status uint8
	var id int64
	if err := db.QueryRow("SELECT id, status FROM post_images WHERE user_id = ?", userID).Scan(&id, &status); err != nil {
		t.Fatal(err)
	}
	if status != uint8(StatusPendingDelete) {
		t.Fatalf("完成阶段取消后状态 = %d，期望待清理", status)
	}
	if _, err := os.Stat(base.Path(id, TypePNG)); !os.IsNotExist(err) {
		t.Fatalf("完成阶段取消后应清理最终文件，实际错误 = %v", err)
	}
	if _, err := os.Stat(base.TempPath(id)); !os.IsNotExist(err) {
		t.Fatalf("完成阶段取消后不应残留临时文件，实际错误 = %v", err)
	}
}

func TestServiceUploadContextCancelAfterPathCreationCleansUp(t *testing.T) {
	db := openMediaTestDB(t)
	base := NewFSStore(t.TempDir())
	if err := base.Ensure(); err != nil {
		t.Fatal(err)
	}
	svc, node := newTestMediaService(t, db, base)
	userID := newMediaTestUser(t, db, node, 0, 0)
	ctx, cancel := context.WithCancel(context.Background())
	svc.store = &cancelOnCreateStore{Store: base, cancel: cancel}
	if _, err := svc.Upload(ctx, auth.Identity{UserID: userID}, encodeTestPNG(t, 2, 2, false)); !errors.Is(err, context.Canceled) {
		t.Fatalf("上传错误 = %v，期望 context.Canceled", err)
	}
	var status uint8
	var id int64
	if err := db.QueryRow("SELECT id, status FROM post_images WHERE user_id = ?", userID).Scan(&id, &status); err != nil {
		t.Fatal(err)
	}
	if status != uint8(StatusPendingDelete) {
		t.Fatalf("取消后状态 = %d，期望待清理", status)
	}
	if _, err := os.Stat(base.TempPath(id)); !os.IsNotExist(err) {
		t.Fatalf("取消后应清理临时文件，实际错误 = %v", err)
	}
}
