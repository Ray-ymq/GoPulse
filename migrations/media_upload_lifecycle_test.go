package migrations

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"gopulse/internal/config"
)

func TestMediaUploadLifecycleUpgradeAndRollback(t *testing.T) {
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("mysql", cfg.MySQL.DSN(true))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		t.Skipf("MySQL 不可用，跳过媒体迁移集成测试: %v", err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	up3, err := FS.ReadFile("000003_post_extensions.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, create, ok := strings.Cut(string(up3), "CREATE TABLE post_images")
	if !ok {
		t.Fatal("000003 缺少 post_images 建表语句")
	}
	// 临时表遮蔽当前连接中的同名表，按原始 000003 结构验证升级。
	if _, err := conn.ExecContext(ctx, "CREATE TEMPORARY TABLE post_images"+create); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "DROP TEMPORARY TABLE post_images") }()
	for id, status := range []int{0, 1, 2} {
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO post_images
				(id, user_id, position, media_type, width, height, byte_size, status, created_at, updated_at)
			VALUES (?, 1, 0, 1, 1, 1, 5, ?, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`, id+1, status); err != nil {
			t.Fatal(err)
		}
	}

	apply := func(name string) {
		t.Helper()
		query, err := FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, string(query)); err != nil {
			t.Fatalf("执行 %s 失败: %v", name, err)
		}
	}
	assertStatuses := func(want []int) {
		t.Helper()
		var count int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM post_images").Scan(&count); err != nil || count != len(want) {
			t.Fatalf("迁移后记录数量 = %d，期望 %d: %v", count, len(want), err)
		}
		for id, status := range want {
			var got int
			if err := conn.QueryRowContext(ctx, "SELECT status FROM post_images WHERE id = ?", id+1).Scan(&got); err != nil || got != status {
				t.Fatalf("图片 %d 状态 = %d，期望 %d: %v", id+1, got, status, err)
			}
		}
	}
	insertDefault := func(id int) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO post_images
				(id, user_id, position, media_type, width, height, byte_size, created_at, updated_at)
			VALUES (?, 1, 0, 1, 1, 1, 5, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`, id); err != nil {
			t.Fatal(err)
		}
	}
	assertMissingDeadline := func() {
		t.Helper()
		var expires sql.NullTime
		err := conn.QueryRowContext(ctx, "SELECT upload_expires_at FROM post_images LIMIT 1").Scan(&expires)
		var mysqlErr *mysql.MySQLError
		if !errors.As(err, &mysqlErr) || mysqlErr.Number != 1054 {
			t.Fatalf("旧结构应缺少上传截止时间列: %v", err)
		}
	}
	assertMissingDeadline()
	apply("000007_media_upload_lifecycle.up.sql")
	assertStatuses([]int{0, 1, 2})
	var deadlines int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM post_images WHERE upload_expires_at IS NOT NULL").Scan(&deadlines); err != nil || deadlines != 0 {
		t.Fatalf("既有记录的上传截止时间应为 NULL: count=%d err=%v", deadlines, err)
	}
	insertDefault(4)
	if _, err := conn.ExecContext(ctx, "UPDATE post_images SET upload_expires_at = UTC_TIMESTAMP(3) WHERE id = 4"); err != nil {
		t.Fatal(err)
	}
	assertStatuses([]int{0, 1, 2, 3})
	var id int
	if err := conn.QueryRowContext(ctx, `
		SELECT id FROM post_images FORCE INDEX (idx_status_upload_deadline)
		WHERE status = 3 AND upload_expires_at IS NOT NULL`).Scan(&id); err != nil || id != 4 {
		t.Fatalf("上传截止时间索引不可用: id=%d err=%v", id, err)
	}

	apply("000007_media_upload_lifecycle.down.sql")
	assertMissingDeadline()
	insertDefault(5)
	assertStatuses([]int{0, 1, 2, 2, 0})
	apply("000007_media_upload_lifecycle.up.sql")
	assertStatuses([]int{0, 1, 2, 2, 0})
}
