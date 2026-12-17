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
	if len(entries) != 4 {
		t.Fatalf("迁移文件数量 = %d, want 4 (two up + two down): %v", len(entries), entries)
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
}
