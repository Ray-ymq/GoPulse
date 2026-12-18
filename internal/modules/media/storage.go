package media

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Store 是图片文件存储抽象。当前只提供本地文件系统实现。
type Store interface {
	Put(ctx context.Context, id int64, typ Type, data []byte) error
	Open(ctx context.Context, id int64, typ Type) (*os.File, error)
	// Delete 必须允许重复删除；文件已不存在时返回 nil。
	Delete(ctx context.Context, id int64, typ Type) error
}

// FSStore 将图片保存到本地根目录，路径只由图片 ID 与类型推导。
type FSStore struct {
	root string
}

// NewFSStore 创建本地文件存储。
func NewFSStore(root string) *FSStore {
	return &FSStore{root: root}
}

// Ensure 创建媒体根目录并验证可写。
func (s *FSStore) Ensure() error {
	if err := os.MkdirAll(s.root, 0o750); err != nil {
		return fmt.Errorf("创建媒体目录: %w", err)
	}
	file, err := os.CreateTemp(s.root, ".write-check-*")
	if err != nil {
		return fmt.Errorf("验证媒体目录可写: %w", err)
	}
	name := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("关闭媒体目录探测文件: %w", err)
	}
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("清理媒体目录探测文件: %w", err)
	}
	return nil
}

// Path 返回图片的存储路径。
func (s *FSStore) Path(id int64, typ Type) string {
	shard := fmt.Sprintf("%02x", uint64(id)&0xff)
	return filepath.Join(s.root, shard, fmt.Sprintf("%d%s", id, typ.Extension()))
}

// Put 通过同目录临时文件和原子重命名写入图片。
func (s *FSStore) Put(_ context.Context, id int64, typ Type, data []byte) error {
	path := s.Path(id, typ)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("创建媒体目录: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return fmt.Errorf("创建临时图片: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o640); err != nil {
		cleanup()
		return fmt.Errorf("设置图片权限: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("写入图片: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("关闭临时图片: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("保存图片: %w", err)
	}
	return nil
}

// Open 打开图片文件；不存在时返回 os.ErrNotExist。
func (s *FSStore) Open(_ context.Context, id int64, typ Type) (*os.File, error) {
	return os.Open(s.Path(id, typ))
}

// Delete 删除图片文件；文件已不存在视为成功。
func (s *FSStore) Delete(_ context.Context, id int64, typ Type) error {
	err := os.Remove(s.Path(id, typ))
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除图片文件: %w", err)
	}
	return nil
}

// ReadFile 供测试或诊断读取完整文件；正式公开读取使用 Open。
func (s *FSStore) ReadFile(id int64, typ Type) ([]byte, error) {
	f, err := s.Open(context.Background(), id, typ)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}
