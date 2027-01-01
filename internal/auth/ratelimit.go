package auth

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// rateLimitScript 原子完成计数、首次计数设置 TTL 与是否超限的判断。
// KEYS[1] 为计数 Key；ARGV[1] 为窗口毫秒数，ARGV[2] 为窗口内允许通过的请求数。
// 返回 {是否放行(1/0), 窗口剩余毫秒数}。
// 仅在计数结果为 1 时设置 TTL，因此窗口从首次计数开始，后续请求不会延长窗口。
const rateLimitScript = `
local current = redis.call('INCR', KEYS[1])
if current == 1 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
end
local ttl = redis.call('PTTL', KEYS[1])
if ttl < 0 then
  ttl = tonumber(ARGV[1])
end
if current > tonumber(ARGV[2]) then
  return {0, ttl}
end
return {1, ttl}
`

// RateLimiter 使用 Redis 计数实现跨实例共享的固定窗口限流。
type RateLimiter struct {
	client redis.Scripter
	window time.Duration
	script *redis.Script
}

// RateLimitDecision 是一次限流检查的结果。
type RateLimitDecision struct {
	// Allowed 表示本次请求是否在配额内。
	Allowed bool
	// RetryAfter 是当前窗口的剩余时间，供 429 响应的 Retry-After 使用。
	RetryAfter time.Duration
}

// NewRateLimiter 创建限流器。
func NewRateLimiter(client redis.Scripter, window time.Duration) *RateLimiter {
	return &RateLimiter{
		client: client,
		window: window,
		script: redis.NewScript(rateLimitScript),
	}
}

// RegisterIPKey 是注册接口按来源 IP 计数的 Key。
func RegisterIPKey(ip string) string { return "ratelimit:auth:register:ip:" + ip }

// LoginIPKey 是登录接口按来源 IP 计数的 Key。
func LoginIPKey(ip string) string { return "ratelimit:auth:login:ip:" + ip }

// LoginUsernameKey 是登录接口按处理后用户名计数的 Key，不与 IP 组合。
func LoginUsernameKey(username string) string { return "ratelimit:auth:login:username:" + username }

// EmailCodeIPKey 是验证码请求按来源 IP 计数的 Key。
func EmailCodeIPKey(scene, ip string) string {
	return "ratelimit:auth:email-code:" + scene + ":ip:" + ip
}

// EmailCodeEmailKey 是验证码请求按邮箱摘要计数的 Key。
func EmailCodeEmailKey(scene, digest string) string {
	return "ratelimit:auth:email-code:" + scene + ":email:" + digest
}

// EmailCodeVerifyIPKey 是验证码校验按来源 IP 计数的 Key。
func EmailCodeVerifyIPKey(scene, ip string) string {
	return "ratelimit:auth:email-code-verify:" + scene + ":ip:" + ip
}

// EmailCodeVerifyEmailKey 是验证码校验按邮箱摘要计数的 Key。
func EmailCodeVerifyEmailKey(scene, digest string) string {
	return "ratelimit:auth:email-code-verify:" + scene + ":email:" + digest
}

// OAuthStartIPKey 是 OAuth 开始/绑定发起按 IP 计数的 Key。
func OAuthStartIPKey(ip string) string { return "ratelimit:auth:oauth:start:ip:" + ip }

// OAuthCallbackIPKey 是 OAuth 回调按 IP 计数的 Key。
func OAuthCallbackIPKey(ip string) string { return "ratelimit:auth:oauth:callback:ip:" + ip }

// OAuthExchangeIPKey 是 OAuth 一次性凭证兑换按 IP 计数的 Key。
func OAuthExchangeIPKey(ip string) string { return "ratelimit:auth:oauth:exchange:ip:" + ip }

// QRCreateIPKey 是扫码票据创建按 IP 计数的 Key。
func QRCreateIPKey(ip string) string { return "ratelimit:auth:qr:create:ip:" + ip }

// QRPollIPKey 是扫码轮询按 IP 计数的 Key。
func QRPollIPKey(ip string) string { return "ratelimit:auth:qr:poll:ip:" + ip }

// QRConfirmIPKey 是扫码登记/确认按 IP 计数的 Key。
func QRConfirmIPKey(ip string) string { return "ratelimit:auth:qr:confirm:ip:" + ip }

// MediaUploadIPKey 是图片上传按来源 IP 计数的 Key。
func MediaUploadIPKey(ip string) string { return "ratelimit:media:upload:ip:" + ip }

// MediaUploadUserKey 是图片上传按当前用户计数的 Key。
func MediaUploadUserKey(userID int64) string {
	return "ratelimit:media:upload:user:" + strconv.FormatInt(userID, 10)
}

// SearchIPKey 是搜索接口按来源 IP 计数的 Key。
func SearchIPKey(ip string) string { return "ratelimit:search:ip:" + ip }

// Allow 对 key 计数一次并判断是否超限。
// Redis 不可用时返回错误，调用方不得跳过限流。
func (l *RateLimiter) Allow(ctx context.Context, key string, limit int) (RateLimitDecision, error) {
	if limit <= 0 {
		return RateLimitDecision{}, fmt.Errorf("限流上限必须为正整数，当前为 %d", limit)
	}

	values, err := l.script.Run(ctx, l.client, []string{key}, l.window.Milliseconds(), limit).Int64Slice()
	if err != nil {
		return RateLimitDecision{}, fmt.Errorf("限流计数: %w", err)
	}
	if len(values) != 2 {
		return RateLimitDecision{}, fmt.Errorf("限流脚本返回了 %d 个值，期望 2 个", len(values))
	}

	decision := RateLimitDecision{
		Allowed:    values[0] == 1,
		RetryAfter: time.Duration(values[1]) * time.Millisecond,
	}
	if decision.RetryAfter <= 0 {
		decision.RetryAfter = l.window
	}
	return decision, nil
}
