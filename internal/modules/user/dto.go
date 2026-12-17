package user

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gopulse/internal/auth"
)

// 字段长度限制，与 users 表列宽保持一致。
const (
	usernameMinLen  = 3
	usernameMaxLen  = 32
	passwordMinLen  = 8
	passwordMaxLen  = 72
	nicknameMaxLen  = 32
	longFieldMaxLen = 255
)

// usernamePattern 是注册与登录共用的用户名格式。
var usernamePattern = regexp.MustCompile(`^[a-z0-9_]{3,32}$`)

// RegisterInput 是注册所需的已校验输入。
type RegisterInput struct {
	Username string
	Password string
	Nickname *string
}

// LoginInput 是登录所需的已校验输入。
type LoginInput struct {
	Username string
	Password string
}

// LoginResult 是登录成功的结果。
type LoginResult struct {
	Token auth.Token
	User  *User
	// ExpiresIn 是返回时距离 JWT 过期的剩余秒数，向下取整。
	ExpiresIn int64
}

// registerRequest 是注册请求体。
type registerRequest struct {
	Username string  `json:"username"`
	Password string  `json:"password"`
	Nickname *string `json:"nickname"`
}

// loginRequest 是登录请求体。
type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// decodeBody 解析单个 JSON 对象，拒绝未知字段、类型错误与尾随内容。
func decodeBody(body []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return describeDecodeError(err)
	}
	// 只允许一个 JSON 对象：尾随内容（包括空白之外的任何字节）都视为非法。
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

// normalizeUsername 去除首尾空白并转为小写，注册与登录使用同一规则。
func normalizeUsername(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// validateUsername 按统一规则处理并校验用户名。
func validateUsername(raw string) (string, error) {
	username := normalizeUsername(raw)
	if !usernamePattern.MatchString(username) {
		return "", invalid("用户名需为 %d-%d 位小写字母、数字或下划线", usernameMinLen, usernameMaxLen)
	}
	return username, nil
}

// validatePassword 校验密码。密码不去除空白、不截断、不改写字符。
func validatePassword(raw string) error {
	// bcrypt 的输入上限为 72 字节，这里按 UTF-8 字节数校验，与哈希实现一致。
	if n := len(raw); n < passwordMinLen || n > passwordMaxLen {
		return invalid("密码长度需为 %d-%d 个字节", passwordMinLen, passwordMaxLen)
	}
	return nil
}

// validateNickname 校验昵称，返回去除首尾空白后的值。
func validateNickname(raw string) (string, error) {
	nickname := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(nickname); n < 1 || n > nicknameMaxLen {
		return "", invalid("昵称长度需为 1-%d 个字符", nicknameMaxLen)
	}
	return nickname, nil
}

// validateAvatarURL 校验头像地址。空字符串表示清空，非空时必须是带主机名的绝对 HTTP(S) 地址。
func validateAvatarURL(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if utf8.RuneCountInString(raw) > longFieldMaxLen {
		return "", invalid("头像地址最多 %d 个字符", longFieldMaxLen)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", invalid("头像地址不是合法的 URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", invalid("头像地址必须是 http 或 https 绝对地址")
	}
	if parsed.Hostname() == "" {
		return "", invalid("头像地址缺少主机名")
	}
	return raw, nil
}

// validateBio 校验个人简介。空字符串表示清空。
func validateBio(raw string) (string, error) {
	if utf8.RuneCountInString(raw) > longFieldMaxLen {
		return "", invalid("个人简介最多 %d 个字符", longFieldMaxLen)
	}
	return raw, nil
}

// parseUserID 解析路径中的用户 ID：只接受正十进制整数，
// 不接受符号、空白与前导零，避免把无效 ID 当成合法用户。
func parseUserID(raw string) (int64, error) {
	if raw == "" || raw[0] < '1' || raw[0] > '9' {
		return 0, invalid("userId 必须是正整数")
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, invalid("userId 必须是正整数")
		}
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, invalid("userId 必须是正整数")
	}
	return id, nil
}

// profileFields 是编辑资料允许出现的字段，其余字段一律拒绝。
var profileFields = map[string]struct{}{
	"nickname":   {},
	"avatar_url": {},
	"bio":        {},
}

// decodeProfilePatch 解析编辑资料请求，区分字段未提供、空字符串与 null。
func decodeProfilePatch(body []byte) (ProfilePatch, error) {
	var fields map[string]json.RawMessage
	if err := decodeBody(body, &fields); err != nil {
		return ProfilePatch{}, err
	}
	if len(fields) == 0 {
		return ProfilePatch{}, invalid("至少需要提供一个可编辑字段")
	}

	var patch ProfilePatch
	for name, raw := range fields {
		if _, ok := profileFields[name]; !ok {
			return ProfilePatch{}, invalid("请求体包含未定义的字段")
		}
		value, err := decodeStringField(name, raw)
		if err != nil {
			return ProfilePatch{}, err
		}
		switch name {
		case "nickname":
			patch.Nickname = &value
		case "avatar_url":
			patch.AvatarURL = &value
		case "bio":
			patch.Bio = &value
		}
	}
	return patch, nil
}

// decodeStringField 读取字符串字段，null 与类型错误都视为参数错误。
func decodeStringField(name string, raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return "", invalid("字段 %s 不能为 null", name)
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", invalid("字段 %s 必须是字符串", name)
	}
	return value, nil
}

// profile 是用户资料的响应结构，ID 使用十进制字符串，时间使用 UTC 的 RFC 3339。
type profile struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatar_url"`
	Bio       string `json:"bio"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// newProfile 将领域对象转换为响应结构，永远不会带出密码哈希。
func newProfile(u *User) profile {
	return profile{
		ID:        formatID(u.ID),
		Username:  u.Username,
		Nickname:  u.Nickname,
		AvatarURL: u.AvatarURL,
		Bio:       u.Bio,
		CreatedAt: formatTime(u.CreatedAt),
		UpdatedAt: formatTime(u.UpdatedAt),
	}
}

// publicProfile 是公开用户主页的响应结构，在资料之外返回帖子、关注与粉丝计数。
type publicProfile struct {
	profile
	PostCount      int64 `json:"post_count"`
	FollowingCount int64 `json:"following_count"`
	FollowerCount  int64 `json:"follower_count"`
}

// newPublicProfile 将公开主页资料转换为响应结构。
func newPublicProfile(p *PublicProfile) publicProfile {
	return publicProfile{
		profile:        newProfile(&p.User),
		PostCount:      p.PostCount,
		FollowingCount: p.FollowingCount,
		FollowerCount:  p.FollowerCount,
	}
}

func formatID(id int64) string {
	return fmt.Sprintf("%d", id)
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// loginData 是登录成功的响应数据。
type loginData struct {
	AccessToken string  `json:"access_token"`
	TokenType   string  `json:"token_type"`
	ExpiresIn   int64   `json:"expires_in"`
	User        profile `json:"user"`
}

// tokenType 是固定的 Token 类型。
const tokenType = "Bearer"
