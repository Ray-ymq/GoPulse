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
	if len(entries) != 8 {
		t.Fatalf("迁移文件数量 = %d, want 8 (four up + four down): %v", len(entries), entries)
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
	if !strings.Contains(string(up3), "edited_at") || !strings.Contains(string(up3), "post_images") {
		t.Error("000003 up 迁移缺少 edited_at 或 post_images")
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
}
