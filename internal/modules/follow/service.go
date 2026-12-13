package follow

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bwmarrin/snowflake"

	"gopulse/internal/outbox"
)

// Store 是 Service 依赖的关注存储能力，便于替换实现与测试。
type Store interface {
	// Create 在单个事务内写入关注关系与事件，重复关注返回 ErrAlreadyFollowing。
	Create(ctx context.Context, f *Follow, ev outbox.Event) error
	// Delete 物理删除关注关系，关系不存在也算成功。
	Delete(ctx context.Context, followerID, followeeID int64) error
	// TargetStatus 查询目标账号状态，账号不存在返回 ErrNotFound。
	TargetStatus(ctx context.Context, userID int64) (Status, error)
}

// Options 是构造 Service 所需的依赖。
type Options struct {
	Repo Store
	IDs  *snowflake.Node
	// Now 为 nil 时使用 time.Now。
	Now func() time.Time
}

// Service 实现关注业务逻辑。
type Service struct {
	repo Store
	ids  *snowflake.Node
	now  func() time.Time
}

// NewService 创建关注服务。
func NewService(opts Options) *Service {
	svc := &Service{repo: opts.Repo, ids: opts.IDs, now: opts.Now}
	if svc.now == nil {
		svc.now = time.Now
	}
	return svc
}

// Follow 关注目标用户。重复关注是幂等的：不新增关系、不重复写事件。
// 目标用户不存在或已禁用统一返回 ErrNotFound。
func (s *Service) Follow(ctx context.Context, followerID, followeeID int64) error {
	if followerID == followeeID {
		return invalid("不能关注自己")
	}

	status, err := s.repo.TargetStatus(ctx, followeeID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if status != StatusActive {
		return ErrNotFound
	}

	// 关系 ID 与事件 ID 各自生成；created_at 显式写入当前 UTC 毫秒时间。
	now := s.now().UTC().Truncate(time.Millisecond)
	f := &Follow{
		ID:         s.ids.Generate().Int64(),
		FollowerID: followerID,
		FolloweeID: followeeID,
		CreatedAt:  now,
	}
	event := outbox.Event{
		ID:        s.ids.Generate().Int64(),
		Type:      outbox.TypeFollowCreated,
		Payload:   outbox.NewFollowCreated(followerID, followeeID),
		CreatedAt: now,
	}
	if err := s.repo.Create(ctx, f, event); err != nil {
		if errors.Is(err, ErrAlreadyFollowing) {
			// 重复关注返回成功：唯一索引已裁决，没有写入新的关系与事件。
			return nil
		}
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

// Unfollow 取关。删除不查询目标用户的存在性与状态，关系不存在时同样返回成功。
// 取关不写事件，已产生的通知也不撤回。
func (s *Service) Unfollow(ctx context.Context, followerID, followeeID int64) error {
	if err := s.repo.Delete(ctx, followerID, followeeID); err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}
