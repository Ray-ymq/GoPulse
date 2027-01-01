// Package relation 实现关系扩展：拉黑、屏蔽、互关好友分组与好友申请。
//
// 互关（好友）由 follows 的双向关系推导，不保存冗余好友表；好友分组与好友申请
// 都以互关为最终状态。拉黑会解除双方关注、好友分组归属并取消待处理好友申请；
// 屏蔽只隐藏内容，不改变关注与好友关系。
package relation

import (
	"errors"
	"fmt"
	"time"
)

// 好友申请状态，取值与 friend_requests.status 一致。
const (
	RequestPending   uint8 = 0
	RequestAccepted  uint8 = 1
	RequestRejected  uint8 = 2
	RequestCancelled uint8 = 3
)

// 好友关系状态，用于关系摘要与好友申请列表。
const (
	FriendStatusNone     = "none"
	FriendStatusIncoming = "incoming"
	FriendStatusOutgoing = "outgoing"
	FriendStatusFriends  = "friends"
)

// 分组限制。
const (
	// MaxGroupsPerUser 是单个用户可创建的好友分组上限。
	MaxGroupsPerUser = 20
	// MaxGroupNameRunes 是分组名称的码点上限。
	MaxGroupNameRunes = 16
)

// UserBrief 是关系接口中返回的用户展示信息。
type UserBrief struct {
	ID        int64
	Username  string
	Nickname  string
	AvatarURL string
}

// GroupRef 是分组的最小引用，用于好友列表与关系摘要。
type GroupRef struct {
	ID   int64
	Name string
}

// Group 是好友分组及其成员数。
type Group struct {
	ID          int64
	UserID      int64
	Name        string
	MemberCount int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Summary 是当前用户对目标用户的关系摘要。
type Summary struct {
	User            UserBrief
	Following       bool
	FollowedBy      bool
	Mutual          bool
	Muted           bool
	FriendStatus    string
	FriendRequestID *int64
	Group           *GroupRef
}

// RelationEntry 是拉黑或屏蔽列表中的一行。
type RelationEntry struct {
	ID        int64
	User      UserBrief
	CreatedAt time.Time
}

// FriendRequest 是一条好友申请。
type FriendRequest struct {
	ID         int64
	FromUserID int64
	ToUserID   int64
	Status     uint8
	CreatedAt  time.Time
	UpdatedAt  time.Time
	HandledAt  *time.Time
}

// FriendRequestItem 是好友申请列表元素：申请与对方用户信息。
type FriendRequestItem struct {
	Request   FriendRequest
	Other     UserBrief
	Direction string
}

// FriendItem 是互关好友与所属分组。
type FriendItem struct {
	User  UserBrief
	Group *GroupRef
}

// 业务错误。对外只暴露统一文案，底层原因通过 response.Error 的 cause 记录。
var (
	// ErrNotFound 表示目标用户或关系不存在。
	ErrNotFound = errors.New("用户不存在")
	// ErrForbidden 表示当前用户无权处理该好友申请。
	ErrForbidden = errors.New("无权处理该好友申请")
	// ErrBlocked 表示双方存在拉黑关系，操作被拒绝。
	ErrBlocked = errors.New("存在拉黑关系")
	// ErrAlreadyFriends 表示双方已经互相关注。
	ErrAlreadyFriends = errors.New("已经是好友")
	// ErrRequestPending 表示对方已向当前用户发出待处理申请。
	ErrRequestPending = errors.New("对方已发送好友申请")
	// ErrRequestHandled 表示好友申请已被处理，不能再次操作。
	ErrRequestHandled = errors.New("好友申请已处理")
	// ErrGroupNotFound 表示好友分组不存在或不属于当前用户。
	ErrGroupNotFound = errors.New("好友分组不存在")
	// ErrGroupNameTaken 表示同一用户下分组名称重复。
	ErrGroupNameTaken = errors.New("分组名称已存在")
	// ErrGroupLimit 表示好友分组数量达到上限。
	ErrGroupLimit = errors.New("好友分组数量已达上限")
	// ErrNotFriends 表示目标用户不是当前用户的互关好友。
	ErrNotFriends = errors.New("只能将互关好友加入分组")
	// ErrAccountChanged 表示事务内复核时操作者账号已不可写。
	ErrAccountChanged = errors.New("账号状态已变化")
	// ErrCommitUncertain 表示事务提交报错，结果可能未知。
	ErrCommitUncertain = errors.New("提交结果未知")
	// ErrUnavailable 表示 MySQL 不可用等依赖故障。
	ErrUnavailable = errors.New("依赖服务不可用")
)

// ValidationError 表示请求字段不符合规则，由 handler 映射为 400。
type ValidationError struct {
	Message string
}

// Error 实现 error 接口。
func (e *ValidationError) Error() string { return e.Message }

func invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}

// Block 是一条拉黑关系。
type Block struct {
	ID        int64
	BlockerID int64
	BlockedID int64
	CreatedAt time.Time
}

// Mute 是一条屏蔽关系。
type Mute struct {
	ID        int64
	MuterID   int64
	MutedID   int64
	CreatedAt time.Time
}

// FollowSeed 是接受好友申请时用于补齐关注边的关系与事件参数。
type FollowSeed struct {
	FollowID int64
	EventID  int64
}
