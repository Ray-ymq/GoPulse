package media

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
)

func TestFSStoreRoundTrip(t *testing.T) {
	store := NewFSStore(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatalf("Ensure 失败: %v", err)
	}
	const id int64 = 12345
	data := []byte("image-bytes")
	if err := store.Put(context.Background(), id, TypePNG, data); err != nil {
		t.Fatalf("Put 失败: %v", err)
	}
	file, err := store.Open(context.Background(), id, TypePNG)
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	got := make([]byte, len(data))
	if _, err := file.Read(got); err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	_ = file.Close()
	if !bytes.Equal(got, data) {
		t.Errorf("读取内容 = %q, want %q", got, data)
	}
	if err := store.Delete(context.Background(), id, TypePNG); err != nil {
		t.Fatalf("Delete 失败: %v", err)
	}
	if err := store.Delete(context.Background(), id, TypePNG); err != nil {
		t.Fatalf("重复 Delete 应成功: %v", err)
	}
	if _, err := store.Open(context.Background(), id, TypePNG); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("删除后应不存在，实际为 %v", err)
	}
}
