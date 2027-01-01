// Package outbox 负责在业务事务内写入 outbox_events 事件，并定义投递用的消息信封。
//
// 业务模块只构造事件类型与 payload，序列化与 SQL 由本包统一完成；
// Append 只接受 *sql.Tx，保证业务行与事件行同一事务提交。
// 投递由 internal/relay 按 idx_status 顺序取出事件，构造 Envelope 后发往 RabbitMQ。
package outbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// Type 是事件类型，取值与 outbox_events.type 列一致。
type Type string

const (
	// TypePostCreated 表示帖子创建。payload 不携带正文，消费方按 post_id 回查。
	TypePostCreated Type = "post_created"
	// TypeLikeCreated 表示对另一位用户的帖子新增点赞，重复点赞与取消点赞都不写入。
	TypeLikeCreated Type = "like_created"
	// TypeCommentCreated 表示对另一位用户的帖子新增评论。
	TypeCommentCreated Type = "comment_created"
	// TypeFollowCreated 表示新增关注关系，仅在首次关注时写入。
	TypeFollowCreated Type = "follow_created"
	// TypeCommentReplyCreated 表示回复了另一位用户的评论。
	TypeCommentReplyCreated Type = "comment_reply_created"
	// TypeCommentLikeCreated 表示对另一位用户的评论新增点赞，重复点赞与取消点赞都不写入。
	TypeCommentLikeCreated Type = "comment_like_created"
)

// Event 是待写入 outbox_events 的一条事件。
type Event struct {
	// ID 是独立生成的事件 ID，不复用业务行 ID；后续作为 MQ message_id 与通知 ID。
	ID int64
	// Type 是事件类型。
	Type Type
	// Payload 由 json.Marshal 序列化，字段定义见 PostCreated 与 FollowCreated。
	Payload any
	// CreatedAt 与对应业务行的时间一致，写入 outbox_events.created_at。
	CreatedAt time.Time
}

// PostCreated 是 post_created 事件的 payload。
type PostCreated struct {
	PostID        string `json:"post_id"`
	ActorID       string `json:"actor_id"`
	PublishedAtMS int64  `json:"published_at_ms"`
}

// FollowCreated 是 follow_created 事件的 payload。
type FollowCreated struct {
	ActorID    string `json:"actor_id"`
	ReceiverID string `json:"receiver_id"`
}

// LikeCreated 是 like_created 事件的 payload。ReceiverID 是帖子作者。
type LikeCreated struct {
	PostID     string `json:"post_id"`
	ActorID    string `json:"actor_id"`
	ReceiverID string `json:"receiver_id"`
}

// CommentCreated 是 comment_created 事件的 payload。ReceiverID 是帖子作者。
type CommentCreated struct {
	PostID     string `json:"post_id"`
	CommentID  string `json:"comment_id"`
	ActorID    string `json:"actor_id"`
	ReceiverID string `json:"receiver_id"`
}

// CommentReplyCreated 是 comment_reply_created 事件的 payload。
// CommentID 是新回复 ID，RootID 是所属一级评论 ID，ParentID 是直接父评论 ID，
// ReceiverID 是直接父评论作者。
type CommentReplyCreated struct {
	PostID     string `json:"post_id"`
	CommentID  string `json:"comment_id"`
	RootID     string `json:"root_id"`
	ParentID   string `json:"parent_id"`
	ActorID    string `json:"actor_id"`
	ReceiverID string `json:"receiver_id"`
}

// CommentLikeCreated 是 comment_like_created 事件的 payload。
// CommentID 是被点赞评论 ID，RootID 为一级评论时是 "0"，否则是所属一级评论 ID，
// ReceiverID 是被点赞评论作者。
type CommentLikeCreated struct {
	PostID     string `json:"post_id"`
	CommentID  string `json:"comment_id"`
	RootID     string `json:"root_id"`
	ActorID    string `json:"actor_id"`
	ReceiverID string `json:"receiver_id"`
}

// NewPostCreated 构造 post_created 的 payload。
// publishedAtMS 必须等于帖子 created_at 的毫秒值，即帖子 ID 的毫秒时间。
func NewPostCreated(postID, actorID, publishedAtMS int64) PostCreated {
	return PostCreated{
		PostID:        FormatID(postID),
		ActorID:       FormatID(actorID),
		PublishedAtMS: publishedAtMS,
	}
}

// NewFollowCreated 构造 follow_created 的 payload。
func NewFollowCreated(actorID, receiverID int64) FollowCreated {
	return FollowCreated{
		ActorID:    FormatID(actorID),
		ReceiverID: FormatID(receiverID),
	}
}

// NewLikeCreated 构造 like_created 的 payload。receiverID 是帖子作者。
func NewLikeCreated(postID, actorID, receiverID int64) LikeCreated {
	return LikeCreated{
		PostID:     FormatID(postID),
		ActorID:    FormatID(actorID),
		ReceiverID: FormatID(receiverID),
	}
}

// NewCommentCreated 构造 comment_created 的 payload。receiverID 是帖子作者。
func NewCommentCreated(postID, commentID, actorID, receiverID int64) CommentCreated {
	return CommentCreated{
		PostID:     FormatID(postID),
		CommentID:  FormatID(commentID),
		ActorID:    FormatID(actorID),
		ReceiverID: FormatID(receiverID),
	}
}

// NewCommentReplyCreated 构造 comment_reply_created 的 payload。
func NewCommentReplyCreated(postID, commentID, rootID, parentID, actorID, receiverID int64) CommentReplyCreated {
	return CommentReplyCreated{
		PostID:     FormatID(postID),
		CommentID:  FormatID(commentID),
		RootID:     FormatID(rootID),
		ParentID:   FormatID(parentID),
		ActorID:    FormatID(actorID),
		ReceiverID: FormatID(receiverID),
	}
}

// NewCommentLikeCreated 构造 comment_like_created 的 payload。
func NewCommentLikeCreated(postID, commentID, rootID, actorID, receiverID int64) CommentLikeCreated {
	return CommentLikeCreated{
		PostID:     FormatID(postID),
		CommentID:  FormatID(commentID),
		RootID:     FormatID(rootID),
		ActorID:    FormatID(actorID),
		ReceiverID: FormatID(receiverID),
	}
}

// FormatID 把雪花 ID 转成不带前导零的十进制字符串。
// 补零只用于 Redis ZSet member，不用于事件 payload。
func FormatID(id int64) string {
	return strconv.FormatInt(id, 10)
}

// Append 在调用方事务内写入一条待发送事件：status = 0，sent_at = NULL。
// 序列化失败时不执行任何 SQL，由调用方回滚事务。
func Append(ctx context.Context, tx *sql.Tx, ev Event) error {
	payload, err := json.Marshal(ev.Payload)
	if err != nil {
		return fmt.Errorf("序列化 %s 事件: %w", ev.Type, err)
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO outbox_events (id, type, payload, status, created_at, sent_at)
		VALUES (?, ?, ?, 0, ?, NULL)`,
		ev.ID, string(ev.Type), payload, ev.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("写入 %s 事件: %w", ev.Type, err)
	}
	return nil
}
