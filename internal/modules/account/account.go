// Package account 实现账号扩展功能：邮箱验证码登录、OAuth、扫码登录、
// 找回密码、邮箱绑定和注销账号。
package account

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gopulse/internal/modules/user"
)

const (
	passwordMinLen = 8
	passwordMaxLen = 72
	nicknameMaxLen = 32
	longFieldMax   = 255
	emailMaxLen    = 254
)

// Account 是扩展账号领域对象，不包含任何响应中直接暴露的敏感字段。
type Account struct {
	ID              int64
	Username        string
	PasswordHash    string
	AuthVersion     uint64
	Nickname        string
	AvatarURL       string
	Bio             string
	Email           *string
	EmailVerifiedAt *time.Time
	Status          user.Status
	CreatedAt       time.Time
	UpdatedAt       time.Time
	DeletedAt       *time.Time
}

// Profile 是用户资料响应结构，与基线账号接口保持一致。
type Profile struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatar_url"`
	Bio       string `json:"bio"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// LoginResult 是登录成功的结果。
type LoginResult struct {
	Token     string
	ExpiresIn int64
	User      Profile
}

// Identity 是第三方登录身份。
type Identity struct {
	Provider  string    `json:"provider"`
	LinkedAt  time.Time `json:"linked_at"`
	LastLogin *time.Time
}

// SecurityInfo 是当前账号的安全概览。
type SecurityInfo struct {
	Email           *string    `json:"email"`
	EmailVerifiedAt *string    `json:"email_verified_at"`
	HasPassword     bool       `json:"has_password"`
	Identities      []Identity `json:"identities"`
}

// ValidationError 表示输入字段不符合规则。
type ValidationError struct{ Message string }

func (e *ValidationError) Error() string { return e.Message }

// RateLimitedError 表示触发限流或验证码冷却。
type RateLimitedError struct{ RetryAfter time.Duration }

func (e *RateLimitedError) Error() string { return "请求过于频繁" }

// 业务错误。
var (
	ErrNotFound         = errors.New("账号不存在")
	ErrEmailTaken       = errors.New("邮箱已被使用")
	ErrInvalidCode      = errors.New("验证码无效或已过期")
	ErrAccountDisabled  = errors.New("账号已被禁用")
	ErrInvalidPassword  = errors.New("密码错误")
	ErrConflict         = errors.New("状态已变化")
	ErrUnavailable      = errors.New("依赖服务不可用")
	ErrLastMethod       = errors.New("不能解绑最后一个登录方式")
	ErrIdentityConflict = errors.New("第三方身份冲突")
	ErrEmailConflict    = errors.New("邮箱冲突")
	ErrProviderDisabled = errors.New("登录方式未启用")
	ErrInvalidState     = errors.New("登录状态无效")
	ErrTicketInvalid    = errors.New("二维码已失效")
	ErrTicketConflict   = errors.New("二维码状态已变化")
	ErrOAuthExchange    = errors.New("登录凭证无效或已过期")
)

func invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}

func normalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" || len(email) > emailMaxLen {
		return "", invalid("邮箱格式不正确")
	}
	for i, r := range email {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", invalid("邮箱格式不正确")
		}
		if r == '@' && i == 0 {
			return "", invalid("邮箱格式不正确")
		}
	}
	if strings.Count(email, "@") != 1 {
		return "", invalid("邮箱格式不正确")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Name != "" || addr.Address != email {
		return "", invalid("邮箱格式不正确")
	}
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || domain == "" || strings.HasPrefix(local, ".") ||
		strings.HasSuffix(local, ".") || strings.Contains(local, "..") ||
		strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") ||
		strings.Contains(domain, "..") {
		return "", invalid("邮箱格式不正确")
	}
	return email, nil
}

func validatePassword(raw string) error {
	if n := len(raw); n < passwordMinLen || n > passwordMaxLen {
		return invalid("密码长度需为 %d-%d 个字节", passwordMinLen, passwordMaxLen)
	}
	return nil
}

func normalizeNickname(raw string) (string, error) {
	nickname := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(nickname); n < 1 || n > nicknameMaxLen {
		return "", invalid("昵称长度需为 1-%d 个字符", nicknameMaxLen)
	}
	return nickname, nil
}

func validateCodeFormat(code string) error {
	if len(code) != 6 {
		return invalid("验证码需为 6 位数字")
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return invalid("验证码需为 6 位数字")
		}
	}
	return nil
}

func decodeBody(body []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return describeDecodeError(err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return invalid("请求体只能包含一个 JSON 对象")
	}
	return nil
}

func describeDecodeError(err error) error {
	if errors.Is(err, io.EOF) {
		return invalid("请求体不能为空")
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		if typeErr.Field == "" {
			return invalid("请求体字段类型错误")
		}
		return invalid("字段 %s 类型错误", typeErr.Field)
	}
	if strings.HasPrefix(err.Error(), "json: unknown field ") {
		return invalid("请求体包含未定义的字段")
	}
	return invalid("请求体不是合法的 JSON 对象")
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func newProfile(a *Account) Profile {
	return Profile{
		ID:        fmt.Sprintf("%d", a.ID),
		Username:  a.Username,
		Nickname:  a.Nickname,
		AvatarURL: a.AvatarURL,
		Bio:       a.Bio,
		CreatedAt: formatTime(a.CreatedAt),
		UpdatedAt: formatTime(a.UpdatedAt),
	}
}

func (a *Account) emailValue() string {
	if a.Email == nil {
		return ""
	}
	return *a.Email
}
