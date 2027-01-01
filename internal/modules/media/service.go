package media

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/bwmarrin/snowflake"
	"go.uber.org/zap"

	"gopulse/internal/auth"
	"gopulse/internal/config"
)

const (
	defaultUploadTimeout = 60 * time.Second
	abortCleanupTimeout  = 5 * time.Second
	writeChunkSize       = 64 * 1024
)

// Options 是构造媒体服务的依赖。
type Options struct {
	Repo      *Repository
	Store     Store
	Processor *Processor
	IDs       *snowflake.Node
	Config    config.MediaConfig
}

// Service 实现图片上传与公开读取。
type Service struct {
	repo          *Repository
	store         Store
	processor     *Processor
	ids           *snowflake.Node
	cfg           config.MediaConfig
	uploadTimeout time.Duration
	now           func() time.Time
}

// NewService 创建媒体服务。
func NewService(opts Options) *Service {
	uploadTimeout := opts.Config.UploadTimeout
	if uploadTimeout <= 0 {
		uploadTimeout = defaultUploadTimeout
	}
	return &Service{
		repo:          opts.Repo,
		store:         opts.Store,
		processor:     opts.Processor,
		ids:           opts.IDs,
		cfg:           opts.Config,
		uploadTimeout: uploadTimeout,
		now:           time.Now,
	}
}

// MaxFileBytes 返回单张上传文件上限。
func (s *Service) MaxFileBytes() int64 { return s.cfg.MaxFileBytes }

// Upload 校验并处理图片，按“准备上传中记录 → 创建临时路径 → 写入文件 → 完成并改名”
// 分阶段提交，成功时返回待关联图片。待关联图片尚不可公开读取。
func (s *Service) Upload(ctx context.Context, identity auth.Identity, raw []byte) (*Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	processed, err := s.processor.Process(ctx, raw)
	if err != nil {
		return nil, mapUploadError(err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	now := s.now().UTC().Truncate(time.Millisecond)
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = now.Add(s.uploadTimeout)
	}
	expiresAt := deadline.UTC().Truncate(time.Millisecond)
	img := &Image{
		ID:              s.ids.Generate().Int64(),
		UserID:          identity.UserID,
		Type:            processed.Type,
		Width:           processed.Width,
		Height:          processed.Height,
		ByteSize:        processed.ByteSize,
		Status:          StatusUploading,
		UploadExpiresAt: &expiresAt,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.repo.PrepareUpload(ctx, identity.UserID, identity.AuthVersion, img); err != nil {
		return nil, mapUploadError(err)
	}

	file, err := s.repo.CreateUploadPath(
		ctx, identity.UserID, identity.AuthVersion, img.ID,
		s.now().UTC().Truncate(time.Millisecond),
		func() (*os.File, error) { return s.store.CreateTemp(ctx, img.ID) },
	)
	if err != nil {
		// 路径创建事务没有业务写入，提交失败或结果未知时关闭句柄并进入收尾。
		return nil, s.abortUpload(img.ID, img.Type, mapUploadError(err))
	}

	if err := writeAll(ctx, file, processed.Data); err != nil {
		_ = file.Close()
		return nil, s.abortUpload(img.ID, img.Type, mapUploadError(err))
	}
	if err := file.Close(); err != nil {
		return nil, s.abortUpload(img.ID, img.Type,
			fmt.Errorf("%w: 关闭临时图片: %w", ErrUnavailable, err))
	}
	if err := ctx.Err(); err != nil {
		return nil, s.abortUpload(img.ID, img.Type, err)
	}

	completionNow := s.now().UTC().Truncate(time.Millisecond)
	err = s.repo.CompleteUpload(
		ctx, identity.UserID, identity.AuthVersion, img.ID, completionNow,
		func() error { return s.store.Finalize(ctx, img.ID, processed.Type) },
	)
	if err != nil {
		mapped := mapUploadError(err)
		// 完成事务提交结果未知时不得直接删除文件或撤销可能已提交的待关联状态。
		if errors.Is(mapped, ErrCommitUncertain) {
			return nil, mapped
		}
		return nil, s.abortUpload(img.ID, img.Type, mapped)
	}

	img.Status = StatusDraft
	img.UploadExpiresAt = nil
	img.UpdatedAt = completionNow
	return img, nil
}

// abortUpload 使用独立、有限时长的上下文尝试把仍为上传中的记录改为待清理；
// 只有确认状态已提交为待清理后才删除临时与最终文件。收尾失败时由后台清理兜底。
func (s *Service) abortUpload(imageID int64, typ Type, cause error) error {
	ctx, cancel := context.WithTimeout(context.Background(), abortCleanupTimeout)
	defer cancel()
	marked, err := s.repo.AbortUpload(ctx, imageID, s.now().UTC().Truncate(time.Millisecond))
	if err != nil {
		zap.L().Warn("上传失败收尾未完成，等待后台清理",
			zap.Int64("image_id", imageID),
			zap.String("category", "upload_abort"),
			zap.Error(err),
		)
		return cause
	}
	if !marked {
		return cause
	}
	if err := s.store.Delete(ctx, imageID, typ); err != nil {
		zap.L().Warn("删除失败上传文件失败，等待后台清理",
			zap.Int64("image_id", imageID),
			zap.String("category", "storage_delete"),
			zap.Error(err),
		)
	}
	return cause
}

func writeAll(ctx context.Context, file *os.File, data []byte) error {
	for offset := 0; offset < len(data); {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := offset + writeChunkSize
		if end > len(data) {
			end = len(data)
		}
		written, err := file.Write(data[offset:end])
		if err != nil {
			return fmt.Errorf("%w: 写入图片: %w", ErrUnavailable, err)
		}
		if written != end-offset {
			return fmt.Errorf("%w: 写入图片不完整", ErrUnavailable)
		}
		offset = end
	}
	return ctx.Err()
}

func mapUploadError(err error) error {
	if err == nil {
		return nil
	}
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		return err
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, ErrTooLarge), errors.Is(err, ErrAccountChanged),
		errors.Is(err, ErrAccountDisabled), errors.Is(err, ErrUploadExpired),
		errors.Is(err, ErrCommitUncertain), errors.Is(err, ErrUnavailable):
		return err
	default:
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
}

// OpenVisible 返回当前可见图片的文件与元数据。
func (s *Service) OpenVisible(ctx context.Context, id int64) (*os.File, *ServingImage, error) {
	meta, err := s.repo.FindVisible(ctx, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	file, err := s.store.Open(ctx, id, meta.Type)
	if err != nil {
		// 删除提交后清理 worker 可能先于本次读取删除文件；再次确认可见性，
		// 已不可见时返回 404，仍可见但文件缺失才按存储异常处理。
		if errors.Is(err, os.ErrNotExist) {
			if _, checkErr := s.repo.FindVisible(ctx, id); errors.Is(checkErr, ErrNotFound) {
				return nil, nil, ErrNotFound
			}
		}
		return nil, nil, fmt.Errorf("%w: 图片文件不可读: %w", ErrUnavailable, err)
	}
	return file, meta, nil
}
