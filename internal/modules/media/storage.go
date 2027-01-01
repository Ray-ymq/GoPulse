package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Store 是图片文件存储抽象。当前只提供本地文件系统实现。
type Store interface {
	// CreateTemp 排他创建并打开上传临时文件；已存在时返回错误。
	CreateTemp(ctx context.Context, id int64) (*os.File, error)
	// Finalize 把临时文件原子重命名为最终文件，不覆盖已有最终文件。
	Finalize(ctx context.Context, id int64, typ Type) error
	// Open 打开最终图片文件。
	Open(ctx context.Context, id int64, typ Type) (*os.File, error)
	// Delete 删除临时文件和最终文件；文件已不存在时视为成功。
	Delete(ctx context.Context, id int64, typ Type) error
	// OpenScan 打开分片扫描器；分片不存在时返回 os.ErrNotExist。
	OpenScan(ctx context.Context, shard int) (StoredFileScanner, error)
	// RemoveStored 删除扫描到的无记录文件；文件不存在视为成功。
	RemoveStored(ctx context.Context, file StoredFile) error
}

// StoredFileScanner 保留目录读取位置，调用方必须在扫描结束时关闭。
type StoredFileScanner interface {
	// Read 最多枚举 limit 个目录项，返回媒体文件及实际枚举数。
	// 无关文件和子目录也计入枚举数；到达末尾时返回 io.EOF。
	Read(ctx context.Context, limit int) ([]StoredFile, int, error)
	Close() error
}

type fsScanner struct {
	dir *os.File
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

// Path 返回图片最终文件的存储路径。
func (s *FSStore) Path(id int64, typ Type) string {
	shard := fmt.Sprintf("%02x", uint64(id)&0xff)
	return filepath.Join(s.root, shard, fmt.Sprintf("%d%s", id, typ.Extension()))
}

// TempPath 返回图片上传临时文件的固定路径。
func (s *FSStore) TempPath(id int64) string {
	shard := fmt.Sprintf("%02x", uint64(id)&0xff)
	return filepath.Join(s.root, shard, fmt.Sprintf(".upload-%d.tmp", id))
}

// CreateTemp 排他创建并打开临时文件，权限为 0640。
func (s *FSStore) CreateTemp(ctx context.Context, id int64) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir := filepath.Dir(s.Path(id, TypeJPEG))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("创建媒体目录: %w", err)
	}
	file, err := os.OpenFile(s.TempPath(id), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return nil, fmt.Errorf("创建临时图片: %w", err)
	}
	if err := file.Chmod(0o640); err != nil {
		_ = file.Close()
		_ = os.Remove(s.TempPath(id))
		return nil, fmt.Errorf("设置临时图片权限: %w", err)
	}
	return file, nil
}

// Finalize 把临时文件原子重命名为最终文件；不覆盖已有最终文件。
func (s *FSStore) Finalize(ctx context.Context, id int64, typ Type) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	temp := s.TempPath(id)
	final := s.Path(id, typ)
	if _, err := os.Lstat(final); err == nil {
		return fmt.Errorf("最终图片已存在: %w", os.ErrExist)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("检查最终图片: %w", err)
	}
	if err := os.Rename(temp, final); err != nil {
		return fmt.Errorf("保存图片: %w", err)
	}
	if err := os.Chmod(final, 0o640); err != nil {
		return fmt.Errorf("设置图片权限: %w", err)
	}
	return nil
}

// Open 打开图片文件；不存在时返回 os.ErrNotExist。
func (s *FSStore) Open(_ context.Context, id int64, typ Type) (*os.File, error) {
	return os.Open(s.Path(id, typ))
}

// Delete 删除临时文件和最终文件；任一文件不存在视为已删除。
func (s *FSStore) Delete(ctx context.Context, id int64, typ Type) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var errs []error
	if err := os.Remove(s.TempPath(id)); err != nil && !os.IsNotExist(err) {
		errs = append(errs, fmt.Errorf("删除临时图片: %w", err))
	}
	if err := os.Remove(s.Path(id, typ)); err != nil && !os.IsNotExist(err) {
		errs = append(errs, fmt.Errorf("删除图片文件: %w", err))
	}
	return errors.Join(errs...)
}

// OpenScan 打开分片目录，后续批次沿用同一个句柄读取。
func (s *FSStore) OpenScan(ctx context.Context, shard int) (StoredFileScanner, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if shard < 0 || shard > 255 {
		return nil, errors.New("无效的媒体扫描分片")
	}
	dir, err := os.Open(filepath.Join(s.root, fmt.Sprintf("%02x", shard)))
	if err != nil {
		return nil, fmt.Errorf("打开媒体分片: %w", err)
	}
	return &fsScanner{dir: dir}, nil
}

func (s *fsScanner) Read(ctx context.Context, limit int) ([]StoredFile, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if limit <= 0 {
		return nil, 0, errors.New("无效的媒体扫描批次大小")
	}
	entries, err := s.dir.ReadDir(limit)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, len(entries), fmt.Errorf("读取媒体分片: %w", err)
	}
	files := make([]StoredFile, 0, len(entries))
	for _, entry := range entries {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, len(entries), ctxErr
		}
		if entry.IsDir() {
			continue
		}
		if file, ok := parseStoredFileName(entry.Name()); ok {
			files = append(files, file)
		}
	}
	return files, len(entries), err
}

func (s *fsScanner) Close() error {
	return s.dir.Close()
}

// RemoveStored 删除扫描到的文件；文件不存在视为成功。
func (s *FSStore) RemoveStored(ctx context.Context, file StoredFile) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if filepath.Base(file.Name) != file.Name {
		return errors.New("非法文件名")
	}
	shard := fmt.Sprintf("%02x", uint64(file.ID)&0xff)
	path := filepath.Join(s.root, shard, file.Name)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除遗留文件: %w", err)
	}
	return nil
}

func parseStoredFileName(name string) (StoredFile, bool) {
	if strings.HasPrefix(name, ".upload-") && strings.HasSuffix(name, ".tmp") {
		raw := strings.TrimSuffix(strings.TrimPrefix(name, ".upload-"), ".tmp")
		id, ok := parseStoredID(raw)
		if !ok {
			return StoredFile{}, false
		}
		return StoredFile{ID: id, Temp: true, Name: name}, true
	}
	ext := filepath.Ext(name)
	var typ Type
	switch ext {
	case ".jpg":
		typ = TypeJPEG
	case ".png":
		typ = TypePNG
	default:
		return StoredFile{}, false
	}
	raw := strings.TrimSuffix(name, ext)
	id, ok := parseStoredID(raw)
	if !ok {
		return StoredFile{}, false
	}
	return StoredFile{ID: id, Type: typ, Name: name}, true
}

func parseStoredID(raw string) (int64, bool) {
	if raw == "" || raw[0] < '1' || raw[0] > '9' {
		return 0, false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, false
		}
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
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
