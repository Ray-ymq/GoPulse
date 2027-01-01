// Package follow 实现关注与取关。
//
// 关注在单个事务内写入 follows 与 outbox_events，重复关注由唯一索引 uk_pair 裁决；
// 取关物理删除关系、不写事件，关系不存在时同样返回成功。
package follow

import (
	"errors"
	"fmt"
	"time"
)

// Status 是账号状态，取值与 users.status 列一致。
type Status uint8

const (
	// StatusActive 表示账号可正常使用，只有该状态可被关注。
	StatusActive Status = 0
	// StatusDisabled 表示账号已被禁用。
	StatusDisabled Status = 1
)

// Follow 是一条关注关系。
type Follow struct {
	ID         int64
	FollowerID int64
	FolloweeID int64
	CreatedAt  time.Time
}

// RelationState 是当前用户对目标用户的关注关系状态。
// Following 表示我关注对方，FollowedBy 表示对方关注我，Mutual 表示互相关注（好友）。
type RelationState struct {
	Following  bool
	FollowedBy bool
	Mutual     bool
}

// 业务错误。对外只暴露统一文案，底层原因通过 response.Error 的 cause 记录。
var (
	// ErrAlreadyFollowing 表示关注关系已存在，由唯一索引 uk_pair 判定。
	ErrAlreadyFollowing = errors.New("已关注")
	// ErrNotFound 表示目标用户不存在或已禁用，两者对外不区分。
	ErrNotFound = errors.New("用户不存在")
	// ErrBlocked 表示双方存在拉黑关系，不能关注或查看关注状态。
	ErrBlocked = errors.New("存在拉黑关系")
	// ErrAccountChanged 表示事务内复核时操作者账号已不可写。
	ErrAccountChanged = errors.New("账号状态已变化")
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
