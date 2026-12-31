// Package interaction 实现帖子点赞/收藏、评论、楼中楼回复与评论点赞。
//
// 各功能共用同一套“目标校验 + 计数维护 + 计数回读”逻辑，因此放在同一个包：
// 关系行/评论行、posts/comments 冗余计数与 outbox 事件在同一个事务内提交，
// 计数回读统一使用 FOR SHARE 当前读，提交成功后不再为拼装响应访问数据库。
//
// 点赞、评论、回复与评论点赞在目标作者不是自己时写入对应事件；
// 收藏没有对应事件类型，任何分支都不写 outbox。
package interaction

import (
	"errors"
	"fmt"
	"time"

	"gopulse/internal/modules/post"
	"gopulse/internal/outbox"
)

// Status 是评论状态，取值与 comments.status 列一致。
type Status uint8

const (
	// StatusNormal 表示评论正常可见。
	StatusNormal Status = 0
	// StatusDeleted 表示评论已删除。本次不提供删除接口，读取与计数只认 StatusNormal。
	StatusDeleted Status = 1
)

// Like 是一条有效点赞关系。
type Like struct {
	ID        int64
	UserID    int64
	PostID    int64
	CreatedAt time.Time
}

// Collect 是一条有效收藏关系。
type Collect struct {
	ID        int64
	UserID    int64
	PostID    int64
	CreatedAt time.Time
}

// Comment 是一条一级评论或回复。
type Comment struct {
	ID            int64
	PostID        int64
	RootID        int64
	ParentID      int64
	ReplyToUserID int64
	AuthorID      int64
	Content       string
	Status        Status
	LikeCount     int64
	ReplyCount    int64
	CreatedAt     time.Time
}

// CommentItem 是评论与作者、浏览者状态、关系的组合，列表元素结构。
type CommentItem struct {
	Comment        Comment
	Author         post.Author
	AuthorStatus   uint8
	ReplyTo        *post.Author
	Liked          bool
	Relation       *CommentRelation
	PreviewReplies []CommentItem
}

// CommentGroupRef 是评论区展示的仅自己可见的好友分组引用。
type CommentGroupRef struct {
	ID   int64
	Name string
}

// CommentRelation 是评论作者相对当前浏览者的关系信息。
type CommentRelation struct {
	Mutual       bool
	FriendStatus string
	Group        *CommentGroupRef
}

// RootRef 是回复写入后所属一级评论的引用。
type RootRef struct {
	ID         int64
	ReplyCount int64
}

// PostItem 是互动列表元素：关系 ID 与帖子。关系 ID 只用于下一页游标。
type PostItem struct {
	RelationID int64
	Item       post.Item
}

// LikeState 是点赞与取消点赞的结果，只含状态与最新计数。
type LikeState struct {
	Liked     bool
	LikeCount int64
}

// CollectState 是收藏与取消收藏的结果，只含状态与最新计数。
type CollectState struct {
	Collected    bool
	CollectCount int64
}

// State 是当前用户对单帖的互动状态，不返回计数：详情与列表已包含。
type State struct {
	Liked     bool
	Collected bool
}

// CommentResult 是发表评论的结果，含评论对象、写入后的帖子评论数与回复所属楼层。
type CommentResult struct {
	Comment      CommentItem
	CommentCount int64
	Root         *RootRef
}

// CommentPage 是一页评论，按评论 ID 正序。
type CommentPage struct {
	Items []CommentItem
	// NextCursor 为 nil 表示已到末页。
	NextCursor *int64
}

// PostPage 是一页帖子，按关系 ID 倒序。
type PostPage struct {
	Items []post.Item
	// NextCursor 为 nil 表示已到末页。
	NextCursor *int64
}

// ParentTarget 是回复预检读取到的直接父评论信息。
type ParentTarget struct {
	ID       int64
	RootID   int64 // 原始 root_id，0 表示父评论本身是一级评论
	AuthorID int64
	Author   post.Author
}

// CommentTarget 是评论点赞预检读取到的目标评论信息。
type CommentTarget struct {
	PostID       int64
	PostAuthorID int64
	AuthorID     int64
	RootID       int64
}

// CreateCommentParams 是仓储创建评论/回复事务所需的参数。
type CreateCommentParams struct {
	Comment        *Comment
	Event          *outbox.Event
	ActorVersion   uint64
	PostAuthorID   int64
	ParentAuthorID int64
}

// CreateCommentOutcome 是创建评论事务返回的写入后计数。
type CreateCommentOutcome struct {
	CommentCount   int64
	RootReplyCount int64
}

// CommentLike 是一条评论点赞关系。
type CommentLike struct {
	ID        int64
	UserID    int64
	CommentID int64
	CreatedAt time.Time
}

// 业务错误。对外只暴露统一文案，底层原因通过 response.Error 的 cause 记录。
var (
	// ErrNotFound 表示帖子不存在、已删除或作者行缺失；取消点赞/收藏时也表示 posts 行不存在。
	ErrNotFound = errors.New("帖子不存在")
	// ErrCommentNotFound 表示评论、父评论不存在、已删除、跨帖或被拉黑/屏蔽过滤。
	ErrCommentNotFound = errors.New("评论不存在")
	// ErrUserNotFound 表示调用者的用户行缺失。鉴权已确认账号存在，仅用于兜底。
	ErrUserNotFound = errors.New("用户不存在")
	// ErrAccountUnauthorized 表示事务内复核时操作者账号缺失、已注销或版本不匹配。
	ErrAccountUnauthorized = errors.New("登录状态已失效")
	// ErrAccountForbidden 表示事务内复核时操作者账号被禁用。
	ErrAccountForbidden = errors.New("账号不可用")
	// ErrUnavailable 表示 MySQL 不可用、锁等待超时或死锁等依赖故障。
	ErrUnavailable = errors.New("依赖服务不可用")
	// ErrCommitUncertain 表示事务提交报错，结果可能未知：数据库可能已提交，
	// 不能据此认定业务行与事件未落库。点赞与收藏幂等，重试安全；评论重试可能重复。
	ErrCommitUncertain = errors.New("提交结果未知")

	// errRelationExists 表示点赞或收藏关系已存在，由唯一索引的 1062 裁决并确认。
	// 仓储层用它区分“重复请求”与真正的写入失败，service 将其视为幂等成功。
	errRelationExists = errors.New("互动关系已存在")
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
