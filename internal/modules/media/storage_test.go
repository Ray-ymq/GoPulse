package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestFSStoreStagedUploadRoundTrip(t *testing.T) {
	store := NewFSStore(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatalf("Ensure 失败: %v", err)
	}
	const id int64 = 12345
	data := []byte("image-bytes")
	ctx := context.Background()
	file, err := store.CreateTemp(ctx, id)
	if err != nil {
		t.Fatalf("CreateTemp 失败: %v", err)
	}
	if _, err := file.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(store.TempPath(id)); err != nil {
		t.Fatalf("临时文件应存在: %v", err)
	}
	if _, err := store.CreateTemp(ctx, id); err == nil {
		t.Fatal("临时路径已存在时排他创建应失败")
	}
	if err := store.Finalize(ctx, id, TypePNG); err != nil {
		t.Fatalf("Finalize 失败: %v", err)
	}
	if _, err := os.Stat(store.TempPath(id)); !os.IsNotExist(err) {
		t.Fatalf("改名后临时文件应消失，实际错误 = %v", err)
	}
	info, err := os.Stat(store.Path(id, TypePNG))
	if err != nil {
		t.Fatalf("最终文件不存在: %v", err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("最终文件权限 = %o, want 640", info.Mode().Perm())
	}
	opened, err := store.Open(ctx, id, TypePNG)
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	got := make([]byte, len(data))
	if _, err := opened.Read(got); err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	_ = opened.Close()
	if string(got) != string(data) {
		t.Errorf("读取内容 = %q, want %q", got, data)
	}
	// 再次创建临时文件并改名不能覆盖已有最终文件。
	file, err = store.CreateTemp(ctx, id)
	if err != nil {
		t.Fatalf("创建临时文件失败: %v", err)
	}
	_ = file.Close()
	if err := store.Finalize(ctx, id, TypePNG); !errors.Is(err, os.ErrExist) {
		t.Fatalf("覆盖最终文件应失败，实际为 %v", err)
	}
	if err := store.Delete(ctx, id, TypePNG); err != nil {
		t.Fatalf("Delete 失败: %v", err)
	}
	if err := store.Delete(ctx, id, TypePNG); err != nil {
		t.Fatalf("重复 Delete 应成功: %v", err)
	}
	if _, err := store.Open(ctx, id, TypePNG); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("删除后应不存在，实际为 %v", err)
	}
	if _, err := os.Stat(store.TempPath(id)); !os.IsNotExist(err) {
		t.Fatalf("Delete 应同时删除临时文件，实际错误 = %v", err)
	}
}

func TestFSStoreScanBoundsDirectoryEntriesAndResumes(t *testing.T) {
	root := t.TempDir()
	store := NewFSStore(root)
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// 分片包含媒体文件、无关文件和子目录，全部计入扫描预算。
	dir := filepath.Join(root, "01")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"257.jpg", ".upload-513.tmp", "readme.txt", "01.jpg"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "769.jpg"), 0o750); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 130; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("notes-%03d.txt", i)), nil, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	scanner, err := store.OpenScan(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = scanner.Close() })
	seen := make(map[int64]StoredFile)
	scanned := 0
	for calls := 0; ; calls++ {
		if calls > 135 {
			t.Fatal("扫描未到达目录末尾")
		}
		files, count, err := scanner.Read(ctx, 3)
		if err != nil && !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
		if count > 3 || len(files) > count || (count == 0 && err == nil) {
			t.Fatalf("扫描未遵守目录项预算: count=%d files=%+v err=%v", count, files, err)
		}
		scanned += count
		for _, file := range files {
			if _, ok := seen[file.ID]; ok {
				t.Fatalf("跨批次重复读取图片 %d", file.ID)
			}
			seen[file.ID] = file
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if scanned != 135 || len(seen) != 2 || seen[257].Type != TypeJPEG || !seen[513].Temp {
		t.Fatalf("扫描遗漏或误识别目录项: scanned=%d files=%+v", scanned, seen)
	}
	if _, err := store.OpenScan(ctx, 2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("缺失分片错误 = %v，期望 os.ErrNotExist", err)
	}
	if _, _, err := scanner.Read(ctx, 0); err == nil {
		t.Fatal("扫描批次必须大于 0")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := scanner.Read(canceled, 3); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消后扫描错误 = %v", err)
	}
	// 非法文件名不被识别。
	if _, ok := parseStoredFileName("01.jpg"); ok {
		t.Error("前导零文件名不应被识别")
	}
	if err := store.RemoveStored(ctx, StoredFile{ID: 257, Type: TypeJPEG, Name: "257.jpg"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "257.jpg")); !os.IsNotExist(err) {
		t.Fatalf("RemoveStored 应删除文件，实际错误 = %v", err)
	}
}
