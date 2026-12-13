package notification

import (
	"context"
	"errors"
	"fmt"

	"gopulse/internal/config"
)

// Store 是 Service 依赖的通知存储能力，便于替换实现与测试。
type Store interface {
	// List 按 ID 倒序返回当前用户的通知。
	List(ctx context.Context, params ListParams) ([]Item, error)
	// UnreadCount 统计当前用户的未读通知数。
	UnreadCount(ctx context.Context, receiverID int64) (int64, error)
	// MarkRead 把单条通知标记为已读，不存在或不属于当前用户返回 ErrNotFound。
	MarkRead(ctx context.Context, notificationID, receiverID int64) error
	// MarkAllRead 把当前用户的全部未读通知标记为已读，返回实际更新条数。
	MarkAllRead(ctx context.Context, receiverID int64) (int64, error)
}

// Options 是构造 Service 所需的依赖。
type Options struct {
	Repo Store
	Page config.NotificationPageConfig
}

// Service 实现通知查询与已读逻辑。
type Service struct {
	repo Store
	page config.NotificationPageConfig
}

// NewService 创建通知服务。
func NewService(opts Options) *Service {
	return &Service{repo: opts.Repo, page: opts.Page}
}

// List 返回当前用户的通知列表。接收者 ID 只来自鉴权上下文。
func (s *Service) List(ctx context.Context, receiverID int64, in ListInput) (*Page, error) {
	query, err := parsePage(in, s.page)
	if err != nil {
		return nil, err
	}

	// 多取一条判断是否还有下一页。
	items, err := s.repo.List(ctx, ListParams{
		ReceiverID: receiverID,
		Cursor:     query.Cursor,
		Limit:      query.Limit + 1,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	page := &Page{Items: items}
	if len(items) > query.Limit {
		page.Items = items[:query.Limit]
		cursor := items[query.Limit-1].Notification.ID
		page.NextCursor = &cursor
	}
	return page, nil
}

// UnreadCount 返回当前用户的未读通知数。
func (s *Service) UnreadCount(ctx context.Context, receiverID int64) (int64, error) {
	count, err := s.repo.UnreadCount(ctx, receiverID)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return count, nil
}

// MarkRead 把单条通知标记为已读，幂等：已读的通知再次调用返回成功。
func (s *Service) MarkRead(ctx context.Context, receiverID, notificationID int64) error {
	if err := s.repo.MarkRead(ctx, notificationID, receiverID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

// MarkAllRead 把当前用户的全部未读通知标记为已读，返回实际更新条数。
func (s *Service) MarkAllRead(ctx context.Context, receiverID int64) (int64, error) {
	updated, err := s.repo.MarkAllRead(ctx, receiverID)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return updated, nil
}
