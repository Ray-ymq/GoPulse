package account

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// OAuthState 是一次 OAuth 流程保存的服务端状态。
type OAuthState struct {
	Provider     string `json:"provider"`
	Mode         string `json:"mode"` // login / bind
	CookieHash   string `json:"cookie_hash"`
	PKCEVerifier string `json:"pkce_verifier"`
	Nonce        string `json:"nonce"`
	BindUserID   int64  `json:"bind_user_id,omitempty"`
	BindVersion  uint64 `json:"bind_version,omitempty"`
}

// OAuthExchange 是一次性登录凭证对应的账号信息。
type OAuthExchange struct {
	UserID      int64  `json:"user_id"`
	AuthVersion uint64 `json:"auth_version"`
	Provider    string `json:"provider"`
	CookieHash  string `json:"cookie_hash"`
}

// OAuthManager 保存 OAuth 状态与一次性兑换凭证。
type OAuthManager struct {
	client      redis.Cmdable
	stateKey    []byte
	stateTTL    time.Duration
	exchangeTTL time.Duration
}

// NewOAuthManager 创建 OAuth 状态管理器。状态中的 PKCE verifier 等敏感字段使用 AES-GCM 加密。
func NewOAuthManager(client redis.Cmdable, secret []byte, stateTTL, exchangeTTL time.Duration) (*OAuthManager, error) {
	if len(secret) < 32 {
		return nil, fmt.Errorf("OAuth 状态密钥至少需要 32 字节")
	}
	key, err := deriveKey(secret, "gopulse/oauth-state/v1", 32)
	if err != nil {
		return nil, err
	}
	if stateTTL <= 0 {
		stateTTL = 10 * time.Minute
	}
	if exchangeTTL <= 0 {
		exchangeTTL = time.Minute
	}
	return &OAuthManager{client: client, stateKey: key, stateTTL: stateTTL, exchangeTTL: exchangeTTL}, nil
}

func oauthStateKey(token string) string    { return "oauth:state:" + sha256Hex(token) }
func oauthExchangeKey(token string) string { return "oauth:exchange:" + sha256Hex(token) }

var oauthConsumeScript = redis.NewScript(`
local value = redis.call('GET', KEYS[1])
if value then
  redis.call('DEL', KEYS[1])
  return value
end
return false
`)

// CreateState 生成随机 state 并保存加密后的状态。
func (m *OAuthManager) CreateState(ctx context.Context, state OAuthState) (string, error) {
	token, err := randomToken(32)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	encrypted, err := encryptString(m.stateKey, string(payload))
	if err != nil {
		return "", err
	}
	if err := m.client.Set(ctx, oauthStateKey(token),
		base64.RawURLEncoding.EncodeToString(encrypted), m.stateTTL).Err(); err != nil {
		return "", fmt.Errorf("保存 OAuth 状态: %w", err)
	}
	return token, nil
}

// ConsumeState 单次读取并删除 OAuth 状态。
func (m *OAuthManager) ConsumeState(ctx context.Context, token string) (*OAuthState, error) {
	if token == "" {
		return nil, ErrInvalidState
	}
	value, err := oauthConsumeScript.Run(ctx, m.client, []string{oauthStateKey(token)}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, ErrInvalidState
	}
	if err != nil {
		return nil, fmt.Errorf("读取 OAuth 状态: %w", err)
	}
	raw, ok := value.(string)
	if !ok {
		return nil, ErrInvalidState
	}
	encrypted, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, ErrInvalidState
	}
	plain, err := decryptString(m.stateKey, encrypted)
	if err != nil {
		return nil, ErrInvalidState
	}
	var state OAuthState
	if err := json.Unmarshal([]byte(plain), &state); err != nil {
		return nil, ErrInvalidState
	}
	return &state, nil
}

// CreateExchange 创建一次性登录兑换凭证，只保存摘要。
func (m *OAuthManager) CreateExchange(ctx context.Context, exchange OAuthExchange) (string, error) {
	token, err := randomToken(32)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(exchange)
	if err != nil {
		return "", err
	}
	if err := m.client.Set(ctx, oauthExchangeKey(token), string(payload), m.exchangeTTL).Err(); err != nil {
		return "", fmt.Errorf("保存 OAuth 兑换凭证: %w", err)
	}
	return token, nil
}

var oauthExchangeScript = redis.NewScript(`
local value = redis.call('GET', KEYS[1])
if not value then return false end
local exchange = cjson.decode(value)
if not exchange.cookie_hash or exchange.cookie_hash ~= ARGV[1] then
  return false
end
redis.call('DEL', KEYS[1])
return value
`)

// ConsumeExchange 校验发起浏览器的 Cookie 后，原子读取并删除登录凭证。
func (m *OAuthManager) ConsumeExchange(ctx context.Context, token, cookieToken string) (*OAuthExchange, error) {
	if token == "" || cookieToken == "" {
		return nil, ErrOAuthExchange
	}
	value, err := oauthExchangeScript.Run(ctx, m.client, []string{oauthExchangeKey(token)}, sha256Hex(cookieToken)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, ErrOAuthExchange
	}
	if err != nil {
		return nil, fmt.Errorf("读取 OAuth 兑换凭证: %w", err)
	}
	raw, ok := value.(string)
	if !ok {
		return nil, ErrOAuthExchange
	}
	var exchange OAuthExchange
	if err := json.Unmarshal([]byte(raw), &exchange); err != nil {
		return nil, ErrOAuthExchange
	}
	return &exchange, nil
}

// PKCEChallenge 返回 verifier 对应的 S256 challenge。
func PKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
