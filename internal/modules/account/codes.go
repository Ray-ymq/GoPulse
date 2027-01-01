package account

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// 验证码场景。
const (
	SceneLogin         = "login"
	ScenePasswordReset = "password_reset"
	SceneEmailBind     = "email_bind"
	SceneAccountDelete = "account_delete"
)

// CodeSubject 是成功校验验证码后返回的账号上下文。
type CodeSubject struct {
	UserID      int64
	AuthVersion uint64
}

// CodeManager 使用 Redis 保存验证码摘要、尝试次数与账号版本。
type CodeManager struct {
	client      redis.Cmdable
	ttl         time.Duration
	maxAttempts int
	hmacKey     []byte
	emailKey    []byte
	cooldown    time.Duration
}

// NewCodeManager 创建验证码存储组件。
func NewCodeManager(client redis.Cmdable, secret []byte, ttl, cooldown time.Duration, maxAttempts int) (*CodeManager, error) {
	if len(secret) < 32 {
		return nil, fmt.Errorf("验证码密钥至少需要 32 字节")
	}
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	hmacKey, err := deriveKey(secret, "gopulse/email-code-hmac/v1", 32)
	if err != nil {
		return nil, err
	}
	emailKey, err := deriveKey(secret, "gopulse/email-index/v1", 32)
	if err != nil {
		return nil, err
	}
	return &CodeManager{
		client:      client,
		ttl:         ttl,
		maxAttempts: maxAttempts,
		hmacKey:     hmacKey,
		emailKey:    emailKey,
		cooldown:    cooldown,
	}, nil
}

// EmailDigest 返回规范化邮箱的 HMAC 摘要，用于 Key 中避免出现原始邮箱。
func (m *CodeManager) EmailDigest(email string) string {
	mac := hmac.New(sha256.New, m.emailKey)
	_, _ = mac.Write([]byte(email))
	return hex.EncodeToString(mac.Sum(nil))
}

func (m *CodeManager) codeDigest(code string) string {
	mac := hmac.New(sha256.New, m.hmacKey)
	_, _ = mac.Write([]byte(code))
	return hex.EncodeToString(mac.Sum(nil))
}

func emailCodeKey(scene, digest string) string {
	return "email:code:" + scene + ":" + digest
}

func emailCooldownKey(scene, digest string) string {
	return "email:cooldown:" + scene + ":" + digest
}

func emailTaskIssueKey(taskID int64) string {
	return "email:issued:" + strconv.FormatInt(taskID, 10)
}

// GenerateCode 生成 6 位密码学随机验证码。
func GenerateCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", fmt.Errorf("生成验证码: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

var issueCodeScript = redis.NewScript(`
redis.call('DEL', KEYS[1])
redis.call('HSET', KEYS[1],
  'code_hmac', ARGV[1],
  'attempts', '0',
  'user_id', ARGV[2],
  'auth_version', ARGV[3])
redis.call('PEXPIRE', KEYS[1], ARGV[4])
return 1
`)

// Issue 写入或替换一个场景内的验证码。旧验证码与失败次数会被重置。
func (m *CodeManager) Issue(ctx context.Context, scene, email string, userID int64, authVersion uint64, code string) error {
	return m.IssueWithTTL(ctx, scene, email, userID, authVersion, code, m.ttl)
}

// IssueWithTTL 写入验证码并指定有效期。此方法会替换旧值，不用于邮件重试。
func (m *CodeManager) IssueWithTTL(ctx context.Context, scene, email string, userID int64, authVersion uint64, code string, ttl time.Duration) error {
	if ttl <= 0 {
		return ErrInvalidCode
	}
	digest := m.EmailDigest(email)
	err := issueCodeScript.Run(ctx, m.client, []string{emailCodeKey(scene, digest)},
		m.codeDigest(code), strconv.FormatInt(userID, 10), strconv.FormatUint(authVersion, 10),
		ttl.Milliseconds(),
	).Err()
	if err != nil {
		return fmt.Errorf("写入验证码: %w", err)
	}
	return nil
}

// PrepareTask 在持久化首次验证码前创建待签发标记，不覆盖已有标记。
func (m *CodeManager) PrepareTask(ctx context.Context, taskID int64, snapshotID string, ttl time.Duration) error {
	if ttl <= 0 {
		return ErrInvalidCode
	}
	if err := m.client.SetNX(ctx, emailTaskIssueKey(taskID), "pending:"+snapshotID, ttl).Err(); err != nil {
		return fmt.Errorf("准备任务验证码: %w", err)
	}
	return nil
}

var issueTaskCodeScript = redis.NewScript(`
local state = redis.call('GET', KEYS[2])
if state == 'issued' then
  if redis.call('HGET', KEYS[1], 'task_id') == ARGV[5] then return 1 end
  return 0
end
if state ~= 'pending:' .. ARGV[6] then return 0 end
redis.call('SET', KEYS[2], 'issued', 'PX', ARGV[4])
redis.call('DEL', KEYS[1])
redis.call('HSET', KEYS[1],
  'code_hmac', ARGV[1], 'attempts', '0',
  'user_id', ARGV[2], 'auth_version', ARGV[3], 'task_id', ARGV[5])
redis.call('PEXPIRE', KEYS[1], ARGV[4])
return 1
`)

// IssueForTask 仅激活待签发任务。重试保留消费状态、失败次数、账号版本和过期时间。
// 标记缺失时拒绝签发，防止 Redis 数据丢失后恢复旧验证码。
func (m *CodeManager) IssueForTask(ctx context.Context, taskID int64, scene, email string, userID int64, authVersion uint64, code, snapshotID string, ttl time.Duration) (bool, error) {
	if ttl <= 0 {
		return false, ErrInvalidCode
	}
	active, err := issueTaskCodeScript.Run(ctx, m.client,
		[]string{emailCodeKey(scene, m.EmailDigest(email)), emailTaskIssueKey(taskID)},
		m.codeDigest(code), strconv.FormatInt(userID, 10), strconv.FormatUint(authVersion, 10),
		ttl.Milliseconds(), strconv.FormatInt(taskID, 10), snapshotID,
	).Int()
	if err != nil {
		return false, fmt.Errorf("签发任务验证码: %w", err)
	}
	return active == 1, nil
}

var verifyCodeScript = redis.NewScript(`
local key = KEYS[1]
local expected = redis.call('HGET', key, 'code_hmac')
if not expected then
  return {-1}
end
local attempts = tonumber(redis.call('HGET', key, 'attempts') or '0')
if expected == ARGV[1] then
  local uid = redis.call('HGET', key, 'user_id')
  local ver = redis.call('HGET', key, 'auth_version')
  redis.call('DEL', key)
  return {1, uid, ver}
end
attempts = attempts + 1
if attempts >= tonumber(ARGV[2]) then
  redis.call('DEL', key)
else
  redis.call('HSET', key, 'attempts', attempts)
end
return {0}
`)

// Verify 原子校验并消费验证码。失败达到上限时立即删除验证码。
func (m *CodeManager) Verify(ctx context.Context, scene, email, code string) (CodeSubject, error) {
	digest := m.EmailDigest(email)
	result, err := verifyCodeScript.Run(ctx, m.client, []string{emailCodeKey(scene, digest)},
		m.codeDigest(code), m.maxAttempts,
	).Result()
	if err != nil {
		return CodeSubject{}, fmt.Errorf("校验验证码: %w", err)
	}
	values, ok := result.([]any)
	if !ok || len(values) == 0 {
		return CodeSubject{}, fmt.Errorf("验证码脚本返回异常")
	}
	status, ok := values[0].(int64)
	if !ok {
		return CodeSubject{}, fmt.Errorf("验证码脚本返回异常")
	}
	if status <= 0 {
		return CodeSubject{}, ErrInvalidCode
	}
	if len(values) < 3 {
		return CodeSubject{}, fmt.Errorf("验证码脚本返回字段不足")
	}
	uid, err := strconv.ParseInt(fmt.Sprint(values[1]), 10, 64)
	if err != nil || uid <= 0 {
		return CodeSubject{}, fmt.Errorf("验证码用户 ID 无效")
	}
	ver, err := strconv.ParseUint(fmt.Sprint(values[2]), 10, 64)
	if err != nil {
		return CodeSubject{}, fmt.Errorf("验证码版本无效")
	}
	return CodeSubject{UserID: uid, AuthVersion: ver}, nil
}

// AcquireCooldown 获取同场景邮箱的重发冷却；返回是否获取成功与剩余等待时间。
func (m *CodeManager) AcquireCooldown(ctx context.Context, scene, email string) (bool, time.Duration, error) {
	key := emailCooldownKey(scene, m.EmailDigest(email))
	ok, err := m.client.SetNX(ctx, key, "1", m.cooldown).Result()
	if err != nil {
		return false, 0, fmt.Errorf("设置验证码冷却: %w", err)
	}
	if ok {
		return true, 0, nil
	}
	ttl, err := m.client.PTTL(ctx, key).Result()
	if err != nil {
		return false, 0, fmt.Errorf("读取验证码冷却: %w", err)
	}
	if ttl <= 0 {
		ttl = m.cooldown
	}
	return false, ttl, nil
}

// ReleaseCooldown 在任务入队失败时释放刚设置的冷却。
func (m *CodeManager) ReleaseCooldown(ctx context.Context, scene, email string) {
	_ = m.client.Del(ctx, emailCooldownKey(scene, m.EmailDigest(email))).Err()
}

// CodeTTL 返回验证码有效期。
func (m *CodeManager) CodeTTL() time.Duration { return m.ttl }

// IsInvalidCode 判断是否为验证码无效错误（不包含 Redis 依赖错误）。
func IsInvalidCode(err error) bool { return errors.Is(err, ErrInvalidCode) }
