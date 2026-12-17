// Package user 实现账号注册、登录、登出、资料读取与编辑。
package user

import (
	"errors"
	"fmt"
	"time"
)

// Status 是账号状态，取值与 users.status 列一致。
type Status uint8

const (
	// StatusActive 表示账号可正常使用。
	StatusActive Status = 0
	// StatusDisabled 表示账号已被禁用。
	StatusDisabled Status = 1
	// StatusDeleted 表示账号已注销。
	StatusDeleted Status = 2
)

// AccountState 是鉴权中间件所需的账号状态与登录态版本。
type AccountState struct {
	Status      Status
	AuthVersion uint64
}

// User 是账号资料，不包含密码哈希，也不应出现在任何响应之外的地方。
type User struct {
	ID        int64
	Username  string
	Nickname  string
	AvatarURL string
	Bio       string
	Status    Status
	// AuthVersion 是登录态版本，不对外暴露。
	AuthVersion uint64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// PublicProfile 是公开用户主页展示的资料与统计。
type PublicProfile struct {
	User
	PostCount      int64
	FollowingCount int64
	FollowerCount  int64
}

// ProfilePatch 是编辑资料的增量字段，nil 表示保持原值。
type ProfilePatch struct {
	Nickname  *string
	AvatarURL *string
	Bio       *string
}

// Empty 判断是否没有需要更新的字段。
func (p ProfilePatch) Empty() bool {
	return p.Nickname == nil && p.AvatarURL == nil && p.Bio == nil
}

// 业务错误。对外只暴露统一错误文案，底层原因通过 response.Error 的 cause 记录。
var (
	// ErrNotFound 表示账号不存在。
	ErrNotFound = errors.New("用户不存在")
	// ErrUsernameTaken 表示用户名已存在。
	ErrUsernameTaken = errors.New("用户名已存在")
	// ErrInvalidCredentials 表示用户名或密码错误，两种情况共用同一错误。
	ErrInvalidCredentials = errors.New("用户名或密码错误")
	// ErrAccountDisabled 表示账号已被禁用。
	ErrAccountDisabled = errors.New("账号已被禁用")
	// ErrUnavailable 表示 MySQL 或 Redis 等依赖不可用。
	ErrUnavailable = errors.New("依赖服务不可用")
)

// ValidationError 表示请求字段不符合规则，由 handler 映射为 400。
type ValidationError struct {
	Message string
}

// Error 实现 error 接口。
func (e *ValidationError) Error() string { return e.Message }

// RateLimitedError 表示触发限流，由 handler 映射为 429 并写入 Retry-After。
type RateLimitedError struct {
	RetryAfter time.Duration
}

// Error 实现 error 接口。
func (e *RateLimitedError) Error() string { return "请求过于频繁" }

func invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}
