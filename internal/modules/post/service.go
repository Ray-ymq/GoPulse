package post

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bwmarrin/snowflake"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/modules/media"
	"gopulse/internal/outbox"
)

// Store 是 Service 依赖的帖子存储能力，便于替换实现与测试。
type Store interface {
	// Create 在单个事务内写入帖子与事件。
	Create(ctx context.Context, actorID int64, authVersion uint64, p *Post, imageIDs []int64, ev outbox.Event) error
	// Update 在单个事务内编辑正文和/或完整替换图片列表。
	Update(ctx context.Context, actorID int64, authVersion uint64, postID int64, patch UpdatePatch) (*Post, error)
	// Delete 在单个事务内软删除帖子并使图片失效。
	Delete(ctx context.Context, actorID int64, authVersion uint64, postID int64) error
	// FindByID 读取可见帖子及其作者。
	FindByID(ctx context.Context, postID int64) (*Item, error)
	// List 按 ID 倒序返回最多 params.Limit 条可见帖子。
	List(ctx context.Context, params ListParams) ([]Item, error)
	// FindAuthor 读取作者信息，不存在时返回 ErrNotFound。
	FindAuthor(ctx context.Context, userID int64) (*Author, error)
	// UserExists 判断用户是否存在，不区分账号状态。
	UserExists(ctx context.Context, userID int64) (bool, error)
}

// Options 是构造 Service 所需的依赖。
type Options struct {
	Repo Store
	IDs  *snowflake.Node
	Page config.PostPageConfig
	// MaxImages 是单帖图片上限；缺省为 9。
	MaxImages int
	// Now 用于编辑时间，测试可注入。
	Now func() time.Time
}

// Service 实现帖子业务逻辑。
type Service struct {
	repo      Store
	ids       *snowflake.Node
	page      config.PostPageConfig
	maxImages int
	now       func() time.Time
}

// NewService 创建帖子服务。
func NewService(opts Options) *Service {
	maxImages := opts.MaxImages
	if maxImages <= 0 {
		maxImages = 9
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Service{repo: opts.Repo, ids: opts.IDs, page: opts.Page, maxImages: maxImages, now: now}
}

// Create 校验正文并写入帖子与 post_created 事件。
// 作者 ID 只来自鉴权上下文；作者信息在写入前读取，提交成功后不再查询数据库。
func (s *Service) Create(ctx context.Context, actor auth.Identity, in CreateInput) (*Item, error) {
	content := ""
	var err error
	if in.Content != nil {
		content, err = normalizeContent(*in.Content)
		if err != nil {
			return nil, err
		}
	}
	imageIDs, err := normalizeImageIDs(in.ImageIDs, s.maxImages)
	if err != nil {
		return nil, err
	}
	if content == "" && len(imageIDs) == 0 {
		return nil, invalid("正文和图片不能同时为空")
	}

	author, err := s.repo.FindAuthor(ctx, actor.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// 鉴权已确认账号存在，这里只用于兜底：作者行缺失时不落库。
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	// created_at 取帖子 ID 的毫秒时间，updated_at 与之相同，不另外调用 time.Now()。
	// 这样列表按 ID 排序与按发布时间排序一致，published_at_ms 也能由 ID 推导。
	id := s.ids.Generate()
	createdAt := time.UnixMilli(id.Time()).UTC()
	p := &Post{
		ID:        id.Int64(),
		AuthorID:  actor.UserID,
		Content:   content,
		Status:    StatusNormal,
		CreatedAt: createdAt,
		UpdatedAt: createdAt,
	}

	// 事件 ID 单独生成，不复用帖子 ID。
	event := outbox.Event{
		ID:        s.ids.Generate().Int64(),
		Type:      outbox.TypePostCreated,
		Payload:   outbox.NewPostCreated(p.ID, actor.UserID, createdAt.UnixMilli()),
		CreatedAt: createdAt,
	}
	if err := s.repo.Create(ctx, actor.UserID, actor.AuthVersion, p, imageIDs, event); err != nil {
		var validation *ValidationError
		if errors.As(err, &validation) {
			return nil, err
		}
		if errors.Is(err, media.ErrImageUnavailable) {
			return nil, invalid("图片不存在或不可用")
		}
		if errors.Is(err, ErrAccountChanged) || errors.Is(err, ErrAccountDisabled) {
			return nil, err
		}
		if errors.Is(err, ErrCommitUncertain) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	return &Item{Post: *p, Author: *author}, nil
}

// Update 编辑正文和/或完整替换图片列表。
func (s *Service) Update(ctx context.Context, actor auth.Identity, postID int64, in UpdateInput) (*Item, error) {
	if in.Content == nil && !in.ImageIDsSet {
		return nil, invalid("至少提供 content 或 image_ids")
	}
	var content *string
	if in.Content != nil {
		normalized, err := normalizeContent(*in.Content)
		if err != nil {
			return nil, err
		}
		content = &normalized
	}
	var imageIDs []int64
	if in.ImageIDsSet {
		ids, err := normalizeImageIDs(in.ImageIDs, s.maxImages)
		if err != nil {
			return nil, err
		}
		imageIDs = ids
	}

	author, err := s.repo.FindAuthor(ctx, actor.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	post, err := s.repo.Update(ctx, actor.UserID, actor.AuthVersion, postID, UpdatePatch{
		Content:     content,
		ImageIDs:    imageIDs,
		ImageIDsSet: in.ImageIDsSet,
	})
	if err != nil {
		var validation *ValidationError
		if errors.As(err, &validation) {
			return nil, err
		}
		if errors.Is(err, media.ErrImageUnavailable) {
			return nil, invalid("图片不存在或不可用")
		}
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) ||
			errors.Is(err, ErrAccountChanged) || errors.Is(err, ErrAccountDisabled) ||
			errors.Is(err, ErrCommitUncertain) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return &Item{Post: *post, Author: *author}, nil
}

// Delete 软删除帖子并使关联图片失效。
func (s *Service) Delete(ctx context.Context, actor auth.Identity, postID int64) error {
	err := s.repo.Delete(ctx, actor.UserID, actor.AuthVersion, postID)
	if err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) ||
			errors.Is(err, ErrAccountChanged) || errors.Is(err, ErrAccountDisabled) ||
			errors.Is(err, ErrCommitUncertain) {
			return err
		}
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

// Get 返回可见帖子的详情。
func (s *Service) Get(ctx context.Context, postID int64) (*Item, error) {
	item, err := s.repo.FindByID(ctx, postID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return item, nil
}

// List 返回全局最新帖子列表。
func (s *Service) List(ctx context.Context, in ListInput) (*Page, error) {
	query, err := parsePage(in, s.page)
	if err != nil {
		return nil, err
	}
	return s.list(ctx, ListParams{Cursor: query.Cursor}, query.Limit)
}

// ListByAuthor 返回某人的帖子列表。作者不存在返回 ErrUserNotFound，
// 避免把无效 ID 当成空列表。
func (s *Service) ListByAuthor(ctx context.Context, authorID int64, in ListInput) (*Page, error) {
	query, err := parsePage(in, s.page)
	if err != nil {
		return nil, err
	}

	exists, err := s.repo.UserExists(ctx, authorID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !exists {
		return nil, ErrUserNotFound
	}
	return s.list(ctx, ListParams{AuthorID: authorID, Cursor: query.Cursor}, query.Limit)
}

// list 多取一条判断是否还有下一页，返回 limit 条时丢弃多出的那条。
func (s *Service) list(ctx context.Context, params ListParams, limit int) (*Page, error) {
	params.Limit = limit + 1
	items, err := s.repo.List(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	page := &Page{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		cursor := items[limit-1].Post.ID
		page.NextCursor = &cursor
	}
	return page, nil
}

// normalizeImageIDs 校验图片 ID 的格式、数量与重复项，保持传入顺序。
func normalizeImageIDs(raw []string, max int) ([]int64, error) {
	if len(raw) > max {
		return nil, invalid("最多添加 %d 张图片", max)
	}
	ids := make([]int64, 0, len(raw))
	seen := make(map[int64]struct{}, len(raw))
	for _, value := range raw {
		id, err := parsePositiveDecimal(value)
		if err != nil {
			return nil, invalid("图片 ID 必须是正整数")
		}
		if _, ok := seen[id]; ok {
			return nil, invalid("图片 ID 不能重复")
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, nil
}
