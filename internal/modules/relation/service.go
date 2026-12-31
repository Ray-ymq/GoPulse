package relation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bwmarrin/snowflake"
	"go.uber.org/zap"

	"gopulse/internal/auth"
	"gopulse/internal/config"
)

// Store 是 Service 依赖的关系扩展存储能力。
type Store interface {
	Block(ctx context.Context, actorID int64, authVersion uint64, b *Block) (bool, error)
	Unblock(ctx context.Context, actorID int64, authVersion uint64, targetID int64) error
	Mute(ctx context.Context, actorID int64, authVersion uint64, m *Mute) (bool, error)
	Unmute(ctx context.Context, actorID int64, authVersion uint64, targetID int64) error
	ListBlocks(ctx context.Context, userID, cursor int64, limit int) ([]RelationEntry, error)
	ListMutes(ctx context.Context, userID, cursor int64, limit int) ([]RelationEntry, error)
	FindBrief(ctx context.Context, userID int64) (*UserBrief, error)
	Summary(ctx context.Context, viewerID, targetID int64) (*Summary, error)
	SendRequest(ctx context.Context, req *FriendRequest, actorVersion uint64) (*FriendRequest, error)
	ListRequests(ctx context.Context, userID int64, query RequestPageQuery) ([]FriendRequestItem, error)
	AcceptRequest(ctx context.Context, actorID int64, actorVersion uint64, requestID int64, now time.Time,
		senderToActor FollowSeed, actorToSender FollowSeed) (*FriendRequest, error)
	RejectRequest(ctx context.Context, actorID int64, actorVersion uint64, requestID int64, now time.Time) error
	CancelRequest(ctx context.Context, actorID int64, actorVersion uint64, requestID int64, now time.Time) error
	ListFriends(ctx context.Context, userID int64, query FriendPageQuery) ([]FriendItem, error)
	FindGroup(ctx context.Context, userID, groupID int64) (*GroupRef, error)
	ListGroups(ctx context.Context, userID int64) ([]Group, int64, error)
	CreateGroup(ctx context.Context, actorID int64, authVersion uint64, g *Group) error
	RenameGroup(ctx context.Context, actorID int64, authVersion uint64, groupID int64, name string, now time.Time) (*Group, error)
	DeleteGroup(ctx context.Context, actorID int64, authVersion uint64, groupID int64) error
	AssignFriendGroup(ctx context.Context, actorID int64, authVersion uint64, groupID, friendID int64, now time.Time) (*GroupRef, error)
	RemoveFriendGroupMember(ctx context.Context, actorID int64, authVersion uint64, groupID, friendID int64) error
}

// FeedInvalidator 在关注或屏蔽关系变化后失效 Feed 缓存。
type FeedInvalidator interface {
	Invalidate(ctx context.Context, userID int64) error
}

// Options 是构造关系扩展服务所需的依赖。
type Options struct {
	Repo        Store
	IDs         *snowflake.Node
	Page        config.RelationPageConfig
	Invalidator FeedInvalidator
	Logger      *zap.Logger
	Now         func() time.Time
}

// Service 实现关系扩展业务逻辑。
type Service struct {
	repo        Store
	ids         *snowflake.Node
	page        config.RelationPageConfig
	invalidator FeedInvalidator
	log         *zap.Logger
	now         func() time.Time
}

// NewService 创建关系扩展服务。
func NewService(opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	log := opts.Logger
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{
		repo:        opts.Repo,
		ids:         opts.IDs,
		page:        opts.Page,
		invalidator: opts.Invalidator,
		log:         log,
		now:         now,
	}
}

func (s *Service) timestamp() time.Time {
	return s.now().UTC().Truncate(time.Millisecond)
}

// mapErr 把未知仓储错误统一映射为 ErrUnavailable，业务错误原样返回。
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrForbidden), errors.Is(err, ErrBlocked),
		errors.Is(err, ErrAlreadyFriends), errors.Is(err, ErrRequestPending), errors.Is(err, ErrRequestHandled),
		errors.Is(err, ErrGroupNotFound), errors.Is(err, ErrGroupNameTaken), errors.Is(err, ErrGroupLimit),
		errors.Is(err, ErrNotFriends), errors.Is(err, ErrAccountChanged), errors.Is(err, ErrCommitUncertain):
		return err
	case errors.Is(err, ErrUnavailable):
		return err
	default:
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
}

// Block 拉黑目标用户；重复拉黑幂等。成功后解除双方关注与好友分组归属，并失效双方 Feed。
func (s *Service) Block(ctx context.Context, actor auth.Identity, targetID int64) error {
	if actor.UserID == targetID {
		return invalid("不能拉黑自己")
	}
	now := s.timestamp()
	changed, err := s.repo.Block(ctx, actor.UserID, actor.AuthVersion, &Block{
		ID:        s.ids.Generate().Int64(),
		BlockerID: actor.UserID,
		BlockedID: targetID,
		CreatedAt: now,
	})
	if err != nil {
		return mapErr(err)
	}
	if changed {
		s.invalidateFeeds(ctx, actor.UserID, targetID)
	}
	return nil
}

// Unblock 解除拉黑；关系不存在也返回成功。
func (s *Service) Unblock(ctx context.Context, actor auth.Identity, targetID int64) error {
	if actor.UserID == targetID {
		return invalid("不能拉黑自己")
	}
	return mapErr(s.repo.Unblock(ctx, actor.UserID, actor.AuthVersion, targetID))
}

// Mute 屏蔽目标用户，只影响当前用户看到的内容与通知；重复屏蔽幂等。
func (s *Service) Mute(ctx context.Context, actor auth.Identity, targetID int64) error {
	if actor.UserID == targetID {
		return invalid("不能屏蔽自己")
	}
	now := s.timestamp()
	_, err := s.repo.Mute(ctx, actor.UserID, actor.AuthVersion, &Mute{
		ID:        s.ids.Generate().Int64(),
		MuterID:   actor.UserID,
		MutedID:   targetID,
		CreatedAt: now,
	})
	return mapErr(err)
}

// Unmute 解除屏蔽并失效当前用户的 Feed 缓存；关系不存在也返回成功。
func (s *Service) Unmute(ctx context.Context, actor auth.Identity, targetID int64) error {
	if actor.UserID == targetID {
		return invalid("不能屏蔽自己")
	}
	if err := s.repo.Unmute(ctx, actor.UserID, actor.AuthVersion, targetID); err != nil {
		return mapErr(err)
	}
	s.invalidateFeeds(ctx, actor.UserID)
	return nil
}

// ListBlocks 返回当前用户的拉黑列表。
func (s *Service) ListBlocks(ctx context.Context, userID int64, in ListInput) (*EntryPage, error) {
	query, err := parsePage(in.Cursor, in.Limit, s.page)
	if err != nil {
		return nil, err
	}
	items, err := s.repo.ListBlocks(ctx, userID, query.Cursor, query.Limit+1)
	if err != nil {
		return nil, mapErr(err)
	}
	return newEntryPage(items, query.Limit), nil
}

// ListMutes 返回当前用户的屏蔽列表。
func (s *Service) ListMutes(ctx context.Context, userID int64, in ListInput) (*EntryPage, error) {
	query, err := parsePage(in.Cursor, in.Limit, s.page)
	if err != nil {
		return nil, err
	}
	items, err := s.repo.ListMutes(ctx, userID, query.Cursor, query.Limit+1)
	if err != nil {
		return nil, mapErr(err)
	}
	return newEntryPage(items, query.Limit), nil
}

// EntryPage 是一页拉黑或屏蔽记录。
type EntryPage struct {
	Items      []RelationEntry
	NextCursor *int64
}

func newEntryPage(items []RelationEntry, limit int) *EntryPage {
	page := &EntryPage{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		cursor := items[limit-1].ID
		page.NextCursor = &cursor
	}
	return page
}

// Summary 返回当前用户对目标用户的关系摘要。
func (s *Service) Summary(ctx context.Context, viewerID, targetID int64) (*Summary, error) {
	if viewerID == targetID {
		return nil, invalid("不能查看自己的关系摘要")
	}
	summary, err := s.repo.Summary(ctx, viewerID, targetID)
	if err != nil {
		return nil, mapErr(err)
	}
	return summary, nil
}

// SendFriendRequest 发送好友申请。同一方向重复发送返回已有待处理申请。
func (s *Service) SendFriendRequest(ctx context.Context, actor auth.Identity, targetID int64) (*FriendRequestItem, error) {
	if actor.UserID == targetID {
		return nil, invalid("不能向自己发送好友申请")
	}
	now := s.timestamp()
	req, err := s.repo.SendRequest(ctx, &FriendRequest{
		ID:         s.ids.Generate().Int64(),
		FromUserID: actor.UserID,
		ToUserID:   targetID,
		Status:     RequestPending,
		CreatedAt:  now,
		UpdatedAt:  now,
	}, actor.AuthVersion)
	if err != nil {
		return nil, mapErr(err)
	}
	other, err := s.repo.FindBrief(ctx, targetID)
	if err != nil {
		return nil, mapErr(err)
	}
	return &FriendRequestItem{Request: *req, Other: *other, Direction: "outgoing"}, nil
}

// ListFriendRequests 返回当前用户收到或发出的待处理好友申请。
func (s *Service) ListFriendRequests(ctx context.Context, userID int64, in RequestListInput) (*RequestPage, error) {
	query, err := parseRequestPage(in, s.page)
	if err != nil {
		return nil, err
	}
	items, err := s.repo.ListRequests(ctx, userID, RequestPageQuery{
		Cursor: query.Cursor, Limit: query.Limit + 1, Direction: query.Direction,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	page := &RequestPage{Items: items}
	if len(items) > query.Limit {
		page.Items = items[:query.Limit]
		cursor := items[query.Limit-1].Request.ID
		page.NextCursor = &cursor
	}
	return page, nil
}

// RequestPage 是一页好友申请。
type RequestPage struct {
	Items      []FriendRequestItem
	NextCursor *int64
}

// AcceptFriendRequest 接受收到的好友申请，补齐双向关注并失效双方 Feed。
func (s *Service) AcceptFriendRequest(ctx context.Context, actor auth.Identity, requestID int64) error {
	now := s.timestamp()
	req, err := s.repo.AcceptRequest(ctx, actor.UserID, actor.AuthVersion, requestID, now,
		FollowSeed{FollowID: s.ids.Generate().Int64(), EventID: s.ids.Generate().Int64()},
		FollowSeed{FollowID: s.ids.Generate().Int64(), EventID: s.ids.Generate().Int64()},
	)
	if err != nil {
		return mapErr(err)
	}
	s.invalidateFeeds(ctx, req.FromUserID, req.ToUserID)
	return nil
}

// RejectFriendRequest 拒绝收到的好友申请。
func (s *Service) RejectFriendRequest(ctx context.Context, actor auth.Identity, requestID int64) error {
	return mapErr(s.repo.RejectRequest(ctx, actor.UserID, actor.AuthVersion, requestID, s.timestamp()))
}

// CancelFriendRequest 撤回自己发出的待处理好友申请。
func (s *Service) CancelFriendRequest(ctx context.Context, actor auth.Identity, requestID int64) error {
	return mapErr(s.repo.CancelRequest(ctx, actor.UserID, actor.AuthVersion, requestID, s.timestamp()))
}

// ListFriends 返回当前用户的互关好友，可按分组或未分组筛选。
func (s *Service) ListFriends(ctx context.Context, userID int64, in FriendListInput) (*FriendPage, error) {
	query, err := parseFriendPage(in, s.page)
	if err != nil {
		return nil, err
	}
	if query.GroupID != 0 {
		if _, err := s.repo.FindGroup(ctx, userID, query.GroupID); err != nil {
			return nil, mapErr(err)
		}
	}
	items, err := s.repo.ListFriends(ctx, userID, FriendPageQuery{
		Cursor: query.Cursor, Limit: query.Limit + 1, GroupID: query.GroupID, Ungrouped: query.Ungrouped,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	page := &FriendPage{Items: items}
	if len(items) > query.Limit {
		page.Items = items[:query.Limit]
		cursor := items[query.Limit-1].User.ID
		page.NextCursor = &cursor
	}
	return page, nil
}

// FriendPage 是一页互关好友。
type FriendPage struct {
	Items      []FriendItem
	NextCursor *int64
}

// GroupList 是好友分组列表与未分组好友数。
type GroupList struct {
	Items          []Group
	UngroupedCount int64
}

// ListGroups 返回当前用户的好友分组。
func (s *Service) ListGroups(ctx context.Context, userID int64) (*GroupList, error) {
	groups, ungrouped, err := s.repo.ListGroups(ctx, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	return &GroupList{Items: groups, UngroupedCount: ungrouped}, nil
}

// CreateGroup 创建好友分组。
func (s *Service) CreateGroup(ctx context.Context, actor auth.Identity, rawName string) (*Group, error) {
	name, err := validateGroupName(rawName)
	if err != nil {
		return nil, err
	}
	now := s.timestamp()
	g := &Group{
		ID:        s.ids.Generate().Int64(),
		UserID:    actor.UserID,
		Name:      name,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.repo.CreateGroup(ctx, actor.UserID, actor.AuthVersion, g); err != nil {
		return nil, mapErr(err)
	}
	return g, nil
}

// RenameGroup 重命名好友分组。
func (s *Service) RenameGroup(ctx context.Context, actor auth.Identity, groupID int64, rawName string) (*Group, error) {
	name, err := validateGroupName(rawName)
	if err != nil {
		return nil, err
	}
	g, err := s.repo.RenameGroup(ctx, actor.UserID, actor.AuthVersion, groupID, name, s.timestamp())
	if err != nil {
		return nil, mapErr(err)
	}
	return g, nil
}

// DeleteGroup 删除好友分组，组内好友回到未分组。
func (s *Service) DeleteGroup(ctx context.Context, actor auth.Identity, groupID int64) error {
	return mapErr(s.repo.DeleteGroup(ctx, actor.UserID, actor.AuthVersion, groupID))
}

// AssignFriendGroup 将互关好友放入分组。
func (s *Service) AssignFriendGroup(ctx context.Context, actor auth.Identity, groupID, friendID int64) (*GroupRef, error) {
	if actor.UserID == friendID {
		return nil, invalid("不能把自己加入好友分组")
	}
	group, err := s.repo.AssignFriendGroup(ctx, actor.UserID, actor.AuthVersion, groupID, friendID, s.timestamp())
	if err != nil {
		return nil, mapErr(err)
	}
	return group, nil
}

// RemoveFriendGroupMember 将好友移出指定分组。
func (s *Service) RemoveFriendGroupMember(ctx context.Context, actor auth.Identity, groupID, friendID int64) error {
	return mapErr(s.repo.RemoveFriendGroupMember(ctx, actor.UserID, actor.AuthVersion, groupID, friendID))
}

func (s *Service) invalidateFeeds(ctx context.Context, userIDs ...int64) {
	if s.invalidator == nil {
		return
	}
	for _, userID := range userIDs {
		if err := s.invalidator.Invalidate(ctx, userID); err != nil {
			s.log.Warn("失效用户 Feed 缓存失败", zap.Int64("user_id", userID), zap.Error(err))
		}
	}
}
