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

func TestServiceUploadIsDraftUntilVisiblePostAttachesIt(t *testing.T) {
	db := openMediaTestDB(t)
	node, err := snowflake.NewNode(1004)
	if err != nil {
		t.Fatalf("创建雪花节点失败: %v", err)
	}
	store := NewFSStore(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := testMediaConfig()
	cfg.MaxImagesPerPost = 9
	svc := NewService(Options{
		Repo: NewRepository(db), Store: store, Processor: NewProcessor(cfg),
		IDs: node, Config: cfg,
	})
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	userID := node.Generate().Int64()
	postID := node.Generate().Int64()
	if _, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, status, created_at, updated_at)
		VALUES (?, ?, 'hash', '媒体测试', 0, ?, ?)`,
		userID, "media_"+strconv.FormatInt(userID, 10), now, now,
	); err != nil {
		t.Fatalf("写入测试用户失败: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM post_images WHERE user_id = ?", userID)
		_, _ = db.Exec("DELETE FROM posts WHERE id = ?", postID)
		_, _ = db.Exec("DELETE FROM users WHERE id = ?", userID)
	})

	uploaded, err := svc.Upload(ctx, userID, encodeTestPNG(t, 4, 3, true))
	if err != nil {
		t.Fatalf("上传失败: %v", err)
	}
	if uploaded.Status != StatusDraft || uploaded.Width != 4 || uploaded.Height != 3 {
		t.Fatalf("上传结果 = %+v", uploaded)
	}
	if _, _, err := svc.OpenVisible(ctx, uploaded.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("待关联图片不应公开可见，实际为 %v", err)
	}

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
	if _, err := os.Stat(store.Path(uploaded.ID, uploaded.Type)); err != nil {
		t.Fatalf("处理后文件不存在: %v", err)
	}

	if _, err := db.Exec("UPDATE posts SET status = 1 WHERE id = ?", postID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.OpenVisible(ctx, uploaded.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("帖子删除后图片应不可见，实际为 %v", err)
	}
}
