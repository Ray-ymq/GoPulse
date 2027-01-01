package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

func TestMigrationsEmbedded(t *testing.T) {
	entries, err := fs.Glob(FS, "*.sql")
	if err != nil {
		t.Fatalf("读取迁移文件失败: %v", err)
	}
	if len(entries) != 14 {
		t.Fatalf("迁移文件数量 = %d, want 14 (seven up + seven down): %v", len(entries), entries)
	}

	up, err := FS.ReadFile("000001_init.up.sql")
	if err != nil {
		t.Fatalf("读取 up 迁移失败: %v", err)
	}
	if got := strings.Count(string(up), "CREATE TABLE"); got != 8 {
		t.Errorf("up 迁移包含 %d 个 CREATE TABLE, want 8", got)
	}

	down, err := FS.ReadFile("000001_init.down.sql")
	if err != nil {
		t.Fatalf("读取 down 迁移失败: %v", err)
	}
	if got := strings.Count(string(down), "DROP TABLE"); got != 8 {
		t.Errorf("down 迁移包含 %d 个 DROP TABLE, want 8", got)
	}

	up2, err := FS.ReadFile("000002_account_extensions.up.sql")
	if err != nil {
		t.Fatalf("读取 000002 up 迁移失败: %v", err)
	}
	if got := strings.Count(string(up2), "CREATE TABLE"); got != 2 {
		t.Errorf("000002 up 迁移包含 %d 个 CREATE TABLE, want 2", got)
	}
	down2, err := FS.ReadFile("000002_account_extensions.down.sql")
	if err != nil {
		t.Fatalf("读取 000002 down 迁移失败: %v", err)
	}
	if got := strings.Count(string(down2), "DROP TABLE"); got != 2 {
		t.Errorf("000002 down 迁移包含 %d 个 DROP TABLE, want 2", got)
	}
	up3, err := FS.ReadFile("000003_post_extensions.up.sql")
	if err != nil {
		t.Fatalf("读取 000003 up 迁移失败: %v", err)
	}
	if got := strings.Count(string(up3), "CREATE TABLE"); got != 1 {
		t.Errorf("000003 up 迁移包含 %d 个 CREATE TABLE, want 1", got)
	}
	for _, want := range []string{
		"edited_at", "post_images",
		"status      TINYINT UNSIGNED NOT NULL DEFAULT 0",
		"idx_owner_status", "idx_status_updated",
		"uk_post_position", "COMMENT '0 待关联 1 已关联 2 待清理'",
	} {
		if !strings.Contains(string(up3), want) {
			t.Errorf("000003 up 迁移缺少 %s", want)
		}
	}
	if strings.Contains(string(up3), "upload_expires_at") {
		t.Error("000003 应保留原结构，上传截止时间由 000007 增加")
	}
	down3, err := FS.ReadFile("000003_post_extensions.down.sql")
	if err != nil {
		t.Fatalf("读取 000003 down 迁移失败: %v", err)
	}
	if got := strings.Count(string(down3), "DROP TABLE"); got != 1 {
		t.Errorf("000003 down 迁移包含 %d 个 DROP TABLE, want 1", got)
	}
	up4, err := FS.ReadFile("000004_relation_extensions.up.sql")
	if err != nil {
		t.Fatalf("读取 000004 up 迁移失败: %v", err)
	}
	if got := strings.Count(string(up4), "CREATE TABLE"); got != 5 {
		t.Errorf("000004 up 迁移包含 %d 个 CREATE TABLE, want 5", got)
	}
	for _, table := range []string{"user_blocks", "user_mutes", "friend_groups", "friend_group_members", "friend_requests"} {
		if !strings.Contains(string(up4), table) {
			t.Errorf("000004 up 迁移缺少 %s", table)
		}
	}
	down4, err := FS.ReadFile("000004_relation_extensions.down.sql")
	if err != nil {
		t.Fatalf("读取 000004 down 迁移失败: %v", err)
	}
	if got := strings.Count(string(down4), "DROP TABLE"); got != 5 {
		t.Errorf("000004 down 迁移包含 %d 个 DROP TABLE, want 5", got)
	}

	up5, err := FS.ReadFile("000005_interaction_extensions.up.sql")
	if err != nil {
		t.Fatalf("读取 000005 up 迁移失败: %v", err)
	}
	if got := strings.Count(string(up5), "CREATE TABLE"); got != 1 {
		t.Errorf("000005 up 迁移包含 %d 个 CREATE TABLE, want 1", got)
	}
	for _, want := range []string{
		"root_id", "parent_id", "reply_to_user_id", "like_count", "reply_count",
		"idx_post_root", "idx_root", "comment_likes", "uk_user_comment", "idx_comment",
		"notifications", "root_id BIGINT UNSIGNED NOT NULL DEFAULT 0",
	} {
		if !strings.Contains(string(up5), want) {
			t.Errorf("000005 up 迁移缺少 %s", want)
		}
	}
	down5, err := FS.ReadFile("000005_interaction_extensions.down.sql")
	if err != nil {
		t.Fatalf("读取 000005 down 迁移失败: %v", err)
	}
	if got := strings.Count(string(down5), "DROP TABLE"); got != 1 {
		t.Errorf("000005 down 迁移包含 %d 个 DROP TABLE, want 1", got)
	}
	for _, want := range []string{
		"DROP TABLE IF EXISTS comment_likes",
		"DROP COLUMN root_id", "DROP COLUMN parent_id", "DROP COLUMN reply_to_user_id",
		"DROP COLUMN like_count", "DROP COLUMN reply_count",
		"DROP KEY idx_root", "DROP KEY idx_post_root",
	} {
		if !strings.Contains(string(down5), want) {
			t.Errorf("000005 down 迁移缺少 %s", want)
		}
	}

	up6, err := FS.ReadFile("000006_discovery_extensions.up.sql")
	if err != nil {
		t.Fatalf("读取 000006 up 迁移失败: %v", err)
	}
	if got := strings.Count(string(up6), "CREATE TABLE"); got != 1 {
		t.Errorf("000006 up 迁移包含 %d 个 CREATE TABLE, want 1", got)
	}
	for _, want := range []string{
		"CREATE TABLE search_term_buckets",
		"keyword", "bucket_start", "search_count", "updated_at",
		"idx_bucket", "utf8mb4_bin",
	} {
		if !strings.Contains(string(up6), want) {
			t.Errorf("000006 up 迁移缺少 %s", want)
		}
	}
	down6, err := FS.ReadFile("000006_discovery_extensions.down.sql")
	if err != nil {
		t.Fatalf("读取 000006 down 迁移失败: %v", err)
	}
	if !strings.Contains(string(down6), "DROP TABLE IF EXISTS search_term_buckets") {
		t.Error("000006 down 迁移缺少 DROP TABLE IF EXISTS search_term_buckets")
	}

	up7, err := FS.ReadFile("000007_media_upload_lifecycle.up.sql")
	if err != nil {
		t.Fatalf("读取 000007 up 迁移失败: %v", err)
	}
	for _, want := range []string{
		"ALTER TABLE post_images",
		"MODIFY COLUMN status TINYINT UNSIGNED NOT NULL DEFAULT 3",
		"COMMENT '0 待关联 1 已关联 2 待清理 3 上传中'",
		"ADD COLUMN upload_expires_at DATETIME(3) NULL",
		"ADD KEY idx_status_upload_deadline (status, upload_expires_at)",
	} {
		if !strings.Contains(string(up7), want) {
			t.Errorf("000007 up 迁移缺少 %s", want)
		}
	}
	down7, err := FS.ReadFile("000007_media_upload_lifecycle.down.sql")
	if err != nil {
		t.Fatalf("读取 000007 down 迁移失败: %v", err)
	}
	for _, want := range []string{
		"UPDATE post_images SET status = 2 WHERE status = 3",
		"DROP KEY idx_status_upload_deadline",
		"DROP COLUMN upload_expires_at",
		"MODIFY COLUMN status TINYINT UNSIGNED NOT NULL DEFAULT 0",
		"COMMENT '0 待关联 1 已关联 2 待清理'",
	} {
		if !strings.Contains(string(down7), want) {
			t.Errorf("000007 down 迁移缺少 %s", want)
		}
	}
}
