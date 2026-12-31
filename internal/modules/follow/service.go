package follow

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bwmarrin/snowflake"
	"go.uber.org/zap"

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
	// Exists 查询关注关系是否存在。
	Exists(ctx context.Context, followerID, followeeID int64) (bool, error)
	// Blocked 查询双方是否存在任一方向的拉黑关系。
	Blocked(ctx context.Context, a, b int64) (bool, error)
}

// FeedInvalidator 是关注关系变化后失效关注者 Feed 缓存的窄接口。
type FeedInvalidator interface {
	Invalidate(ctx context.Context, userID int64) error
}

// Options 是构造 Service 所需的依赖。
type Options struct {
	Repo Store
	IDs  *snowflake.Node
	// Now 为 nil 时使用 time.Now。
	Now func() time.Time
	// Invalidator 为 nil 时跳过 Feed 缓存失效，便于独立测试关注逻辑。
	Invalidator FeedInvalidator
	Logger      *zap.Logger
}

// Service 实现关注业务逻辑。
type Service struct {
	repo Store
	ids  *snowflake.Node
	now  func() time.Time
	// invalidator 在首次关注或取关提交成功后 best-effort 清理关注者 Feed。
	invalidator FeedInvalidator
	log         *zap.Logger
}

// NewService 创建关注服务。
func NewService(opts Options) *Service {
	svc := &Service{repo: opts.Repo, ids: opts.IDs, now: opts.Now}
	if svc.now == nil {
		svc.now = time.Now
	}
	svc.invalidator = opts.Invalidator
	svc.log = opts.Logger
	if svc.log == nil {
		svc.log = zap.NewNop()
	}
	return svc
}

// Follow 关注目标用户。重复关注是幂等的：不新增关系、不重复写事件。
// 目标用户不存在或已禁用统一返回 ErrNotFound。
func (s *Service) Follow(ctx context.Context, followerID, followeeID int64) error {
	if followerID == followeeID {
		return invalid("不能关注自己")
	}
	if err := s.requireActiveTarget(ctx, followeeID); err != nil {
		return err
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
		if errors.Is(err, ErrBlocked) || errors.Is(err, ErrAccountChanged) || errors.Is(err, ErrNotFound) {
			return err
		}
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	s.invalidateFeed(ctx, followerID)
	return nil
}

// Following 查询关注者是否已关注目标用户。
// 关注自己不合法；目标用户不存在、已禁用或双方存在拉黑关系统一返回 ErrNotFound。
func (s *Service) Following(ctx context.Context, followerID, followeeID int64) (bool, error) {
	if followerID == followeeID {
		return false, invalid("不能关注自己")
	}
	if err := s.requireActiveTarget(ctx, followeeID); err != nil {
		return false, err
	}
	blocked, err := s.repo.Blocked(ctx, followerID, followeeID)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if blocked {
		return false, ErrNotFound
	}
	following, err := s.repo.Exists(ctx, followerID, followeeID)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return following, nil
}

// State 返回关注、被关注与互关状态，供关注按钮显示“互相关注”标识。
// 目标不可见规则与 Following 一致。
func (s *Service) State(ctx context.Context, followerID, followeeID int64) (RelationState, error) {
	if followerID == followeeID {
		return RelationState{}, invalid("不能关注自己")
	}
	if err := s.requireActiveTarget(ctx, followeeID); err != nil {
		return RelationState{}, err
	}
	blocked, err := s.repo.Blocked(ctx, followerID, followeeID)
	if err != nil {
		return RelationState{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if blocked {
		return RelationState{}, ErrNotFound
	}
	following, err := s.repo.Exists(ctx, followerID, followeeID)
	if err != nil {
		return RelationState{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	followedBy, err := s.repo.Exists(ctx, followeeID, followerID)
	if err != nil {
		return RelationState{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return RelationState{Following: following, FollowedBy: followedBy, Mutual: following && followedBy}, nil
}

// requireActiveTarget 校验目标用户存在且可被关注。
func (s *Service) requireActiveTarget(ctx context.Context, followeeID int64) error {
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
	return nil
}

// Unfollow 取关。删除不查询目标用户的存在性与状态，关系不存在时同样返回成功。
// 取关不写事件，已产生的通知也不撤回。
func (s *Service) Unfollow(ctx context.Context, followerID, followeeID int64) error {
	if err := s.repo.Delete(ctx, followerID, followeeID); err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	s.invalidateFeed(ctx, followerID)
	return nil
}

// invalidateFeed 在关系写库成功后尽力清理关注者 Feed。
// 缓存失效失败不改变关注/取关结果，只记录告警；就绪标记到期后由读取重建兜底。
func (s *Service) invalidateFeed(ctx context.Context, followerID int64) {
	if s.invalidator == nil {
		return
	}
	if err := s.invalidator.Invalidate(ctx, followerID); err != nil {
		s.log.Warn("失效关注者 Feed 缓存失败",
			zap.Int64("user_id", followerID),
			zap.Error(err),
		)
	}
}
