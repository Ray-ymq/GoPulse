package media

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/bwmarrin/snowflake"

	"gopulse/internal/config"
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
	repo      *Repository
	store     Store
	processor *Processor
	ids       *snowflake.Node
	cfg       config.MediaConfig
	now       func() time.Time
}

// NewService 创建媒体服务。
func NewService(opts Options) *Service {
	return &Service{
		repo:      opts.Repo,
		store:     opts.Store,
		processor: opts.Processor,
		ids:       opts.IDs,
		cfg:       opts.Config,
		now:       time.Now,
	}
}

// MaxFileBytes 返回单张上传文件上限。
func (s *Service) MaxFileBytes() int64 { return s.cfg.MaxFileBytes }

// Upload 校验并处理图片，写入待关联记录与文件。成功时图片尚不可公开读取。
func (s *Service) Upload(ctx context.Context, userID int64, raw []byte) (*Image, error) {
	processed, err := s.processor.Process(ctx, raw)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC().Truncate(time.Millisecond)
	img := &Image{
		ID:        s.ids.Generate().Int64(),
		UserID:    userID,
		Type:      processed.Type,
		Width:     processed.Width,
		Height:    processed.Height,
		ByteSize:  processed.ByteSize,
		Status:    StatusDraft,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.repo.InsertDraft(ctx, img); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if err := s.store.Put(ctx, img.ID, img.Type, processed.Data); err != nil {
		if cleanupErr := s.repo.DeleteDraft(ctx, img.ID); cleanupErr != nil {
			// 清理失败时保留待关联行，由 TTL worker 兜底删除。
			err = errors.Join(err, cleanupErr)
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return img, nil
}

// OpenVisible 返回当前可见图片的文件与元数据。
func (s *Service) OpenVisible(ctx context.Context, id int64) (*os.File, *ServingImage, error) {
	meta, err := s.repo.FindVisible(ctx, id)
	if err != nil {
		return nil, nil, err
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
