// Package interaction 实现点赞、收藏与一级评论。
//
// 三个功能共用同一套“目标帖子校验 + 计数维护 + 计数回读”逻辑，因此放在同一个包：
// 关系行/评论行、posts 冗余计数与 outbox 事件在同一个事务内提交，
// 计数回读统一使用 FOR SHARE 当前读，提交成功后不再为拼装响应访问数据库。
//
// 点赞与评论在目标作者不是自己时写入 like_created / comment_created 事件；
// 收藏没有对应事件类型，任何分支都不写 outbox。
package interaction

import (
	"errors"
	"fmt"
	"time"

	"gopulse/internal/modules/post"
)

// Status 是评论状态，取值与 comments.status 列一致。
type Status uint8

const (
	// StatusNormal 表示评论正常可见。
	StatusNormal Status = 0
	// StatusDeleted 表示评论已删除。本次不产生该状态，读取时一律过滤。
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

// Comment 是一条一级评论。
type Comment struct {
	ID        int64
	PostID    int64
	AuthorID  int64
	Content   string
	Status    Status
	CreatedAt time.Time
}

// CommentItem 是评论与作者的组合，列表元素结构。
type CommentItem struct {
	Comment Comment
	Author  post.Author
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

// CommentResult 是发表评论的结果，含评论对象与写入后的帖子评论数。
type CommentResult struct {
	Comment      CommentItem
	CommentCount int64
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

// 业务错误。对外只暴露统一文案，底层原因通过 response.Error 的 cause 记录。
var (
	// ErrNotFound 表示帖子不存在、已删除或作者行缺失；取消点赞/收藏时也表示 posts 行不存在。
	ErrNotFound = errors.New("帖子不存在")
	// ErrUserNotFound 表示调用者的用户行缺失。鉴权已确认账号存在，仅用于兜底。
	ErrUserNotFound = errors.New("用户不存在")
	// ErrUnavailable 表示 MySQL 不可用、锁等待超时或死锁等依赖故障。
	ErrUnavailable = errors.New("依赖服务不可用")
	// ErrCommitUncertain 表示事务提交报错，结果可能未知：数据库可能已提交，
	// 不能据此认定业务行与事件未落库。点赞与收藏幂等，重试安全；评论重试可能重复。
	ErrCommitUncertain = errors.New("提交结果未知")

	// errRelationExists 表示点赞或收藏关系已存在，由 uk_user_post 的 1062 裁决并确认。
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
