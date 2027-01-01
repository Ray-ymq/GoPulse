// Package notification 实现通知的异步入库与查询接口。
//
// follow_created、like_created、comment_created、comment_reply_created 与 comment_like_created
// 事件由消费者按事件 ID 幂等写入 notifications；
// HTTP 接口只读取当前用户的通知，已读状态只由接口修改。
package notification

import (
	"errors"
	"fmt"
	"time"
)

// Type 是通知类型，取值与 notifications.type 列一致。
type Type uint8

const (
	// TypeLike 表示点赞通知，由 like_created 事件产生。
	TypeLike Type = 1
	// TypeComment 表示评论通知，由 comment_created 事件产生。
	TypeComment Type = 2
	// TypeFollow 表示关注通知，由 follow_created 事件产生。
	TypeFollow Type = 3
	// TypeReply 表示回复评论通知，由 comment_reply_created 事件产生。
	TypeReply Type = 4
	// TypeCommentLike 表示评论点赞通知，由 comment_like_created 事件产生。
	TypeCommentLike Type = 5
)

// Notification 是一条通知明细。
type Notification struct {
	// ID 复用通知类 outbox 事件 ID，重复投递沿用同一主键。
	ID         int64
	ReceiverID int64
	ActorID    int64
	Type       Type
	// PostID 为 0 表示没有关联帖子。
	PostID int64
	// CommentID 为 0 表示没有关联评论。
	CommentID int64
	// RootID 为关联评论所属一级评论 ID；0 表示无或本身为一级评论。
	RootID    int64
	IsRead    bool
	CreatedAt time.Time
}

// Author 是随通知返回的触发者信息，字段与帖子作者一致。
type Author struct {
	ID        int64
	Username  string
	Nickname  string
	AvatarURL string
}

// Item 是通知与触发者的组合，列表元素结构。
type Item struct {
	Notification Notification
	Actor        Author
}

// ListParams 是列表查询参数。
type ListParams struct {
	// ReceiverID 只来自鉴权上下文。
	ReceiverID int64
	// Cursor 非 0 时只返回 ID 小于它的通知，0 表示第一页。
	Cursor int64
	// Limit 是期望返回的最大条数，由 service 负责多取一条判断下一页。
	Limit int
}

// 业务错误。对外只暴露统一文案，底层原因通过 response.Error 的 cause 记录。
var (
	// ErrNotFound 表示通知不存在或不属于当前用户，两者对外不区分。
	ErrNotFound = errors.New("通知不存在")
	// ErrUnavailable 表示 MySQL 不可用等依赖故障。
	ErrUnavailable = errors.New("依赖服务不可用")
)

// ValidationError 表示请求参数不符合规则，由 handler 映射为 400。
type ValidationError struct {
	Message string
}

// Error 实现 error 接口。
func (e *ValidationError) Error() string { return e.Message }

func invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}
