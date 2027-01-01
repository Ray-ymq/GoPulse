// Package post 实现发帖、帖子详情与帖子列表。
//
// 发帖在单个事务内写入 posts 与 outbox_events，事件由 internal/outbox 统一序列化；
// 读取只返回 status = 0 的帖子，列表使用游标分页并一次 JOIN 取回作者。
package post

import (
	"errors"
	"fmt"
	"time"

	"gopulse/internal/modules/media"
)

// Status 是帖子状态，取值与 posts.status 列一致。
type Status uint8

const (
	// StatusNormal 表示帖子正常可见。
	StatusNormal Status = 0
	// StatusDeleted 表示帖子已删除。本次不产生该状态，读取时一律过滤。
	StatusDeleted Status = 1
)

// Post 是帖子领域对象。
type Post struct {
	ID           int64
	AuthorID     int64
	Content      string
	LikeCount    int64
	CommentCount int64
	CollectCount int64
	Status       Status
	CreatedAt    time.Time
	UpdatedAt    time.Time
	EditedAt     *time.Time
	// Images 是按 position 排序的已关联图片，不参与物理表字段映射。
	Images []media.Image
}

// Author 是随帖子返回的作者信息，只包含展示所需字段。
type Author struct {
	ID        int64
	Username  string
	Nickname  string
	AvatarURL string
}

// Item 是帖子与作者的组合，详情与列表元素结构一致。
type Item struct {
	Post   Post
	Author Author
}

// 业务错误。对外只暴露统一文案，底层原因通过 response.Error 的 cause 记录。
var (
	// ErrNotFound 表示帖子不存在、已删除或作者行缺失。
	ErrNotFound = errors.New("帖子不存在")
	// ErrUserNotFound 表示请求的用户不存在。
	ErrUserNotFound = errors.New("用户不存在")
	// ErrForbidden 表示当前用户不是帖子作者。
	ErrForbidden = errors.New("无权操作该帖子")
	// ErrAccountChanged 表示事务内复核时账号已不可写（注销或版本变化）。
	ErrAccountChanged = errors.New("账号状态已变化")
	// ErrAccountDisabled 表示事务内复核时账号已被禁用。
	ErrAccountDisabled = errors.New("账号已禁用")
	// ErrUnavailable 表示 MySQL 不可用等依赖故障。
	ErrUnavailable = errors.New("依赖服务不可用")
	// ErrCommitUncertain 表示事务提交报错，结果可能未知：数据库可能已提交，
	// 不能据此认定帖子与事件未落库，客户端重试可能创建重复帖子。
	ErrCommitUncertain = errors.New("提交结果未知")
)

// UpdatePatch 是编辑帖子的增量字段。Content 为 nil 表示保留正文；
// ImageIDsSet 为 true 时 ImageIDs 是完整有序替换列表。
type UpdatePatch struct {
	Content     *string
	ImageIDs    []int64
	ImageIDsSet bool
}

// ValidationError 表示请求字段不符合规则，由 handler 映射为 400。
type ValidationError struct {
	Message string
}

// Error 实现 error 接口。
func (e *ValidationError) Error() string { return e.Message }

func invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}
