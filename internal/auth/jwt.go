package auth

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"gopulse/internal/config"
)

// ErrInvalidToken 表示 Token 缺失、签名无效、声明不合法或已过期。
var ErrInvalidToken = errors.New("token 无效")

// jtiBytes 是 jti 的随机字节数，满足至少 128 位随机数据的要求。
const jtiBytes = 32

// Token 是一次签发的结果，JTI 与 ExpiresAt 同时用于写入 session。
type Token struct {
	Value     string
	JTI       string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// Signer 使用 HS256 签发与校验 JWT，算法由服务端固定，不随客户端声明变化。
type Signer struct {
	secret []byte
	issuer string
	ttl    time.Duration
	now    func() time.Time
}

// NewSigner 创建 JWT 签发器。密钥与有效期的合法性由 config.ValidateAuth 负责。
func NewSigner(cfg config.AuthConfig) *Signer {
	return &Signer{
		secret: []byte(cfg.JWTSecret),
		issuer: cfg.JWTIssuer,
		ttl:    cfg.TokenTTL,
		now:    time.Now,
	}
}

// tokenClaims 在标准声明之外携带登录态版本。
type tokenClaims struct {
	jwt.RegisteredClaims
	Ver string `json:"ver"`
}

// Issue 为用户签发新 Token。每次签发都生成新的 jti，同一用户可同时保留多个 session。
func (s *Signer) Issue(userID int64, authVersion uint64) (Token, error) {
	issuedAt := s.now().UTC().Truncate(time.Second)
	expiresAt := issuedAt.Add(s.ttl).Truncate(time.Second)
	if !expiresAt.After(issuedAt) {
		return Token{}, fmt.Errorf("token 有效期过短：%s", s.ttl)
	}

	jti, err := newJTI()
	if err != nil {
		return Token{}, err
	}

	claims := tokenClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.issuer,
			Subject:   strconv.FormatInt(userID, 10),
			ID:        jti,
			IssuedAt:  jwt.NewNumericDate(issuedAt),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
		Ver: strconv.FormatUint(authVersion, 10),
	}
	value, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(s.secret)
	if err != nil {
		return Token{}, fmt.Errorf("签发 token: %w", err)
	}

	return Token{Value: value, JTI: jti, IssuedAt: issuedAt, ExpiresAt: expiresAt}, nil
}

// Verify 校验签名、算法、签发方与必需 Claim，返回调用者身份。
// 任一项不满足都返回包装了 ErrInvalidToken 的错误。
func (s *Signer) Verify(value string) (Identity, error) {
	if value == "" {
		return Identity{}, fmt.Errorf("%w: token 为空", ErrInvalidToken)
	}

	claims := &tokenClaims{}
	_, err := jwt.ParseWithClaims(value, claims, func(*jwt.Token) (any, error) {
		return s.secret, nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(s.issuer),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(s.now),
	)
	if err != nil {
		return Identity{}, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}

	// 显式复核必需 Claim，避免依赖库的默认行为。
	if claims.Issuer != s.issuer {
		return Identity{}, fmt.Errorf("%w: 签发方不匹配", ErrInvalidToken)
	}
	userID, err := strconv.ParseInt(claims.Subject, 10, 64)
	if err != nil || userID <= 0 {
		return Identity{}, fmt.Errorf("%w: sub 不是有效的用户 ID", ErrInvalidToken)
	}
	if claims.ID == "" {
		return Identity{}, fmt.Errorf("%w: 缺少 jti", ErrInvalidToken)
	}
	if claims.Ver == "" {
		return Identity{}, fmt.Errorf("%w: 缺少 ver", ErrInvalidToken)
	}
	authVersion, err := strconv.ParseUint(claims.Ver, 10, 64)
	if err != nil {
		return Identity{}, fmt.Errorf("%w: ver 不是有效的版本号", ErrInvalidToken)
	}
	if claims.IssuedAt == nil || claims.ExpiresAt == nil {
		return Identity{}, fmt.Errorf("%w: 缺少 iat 或 exp", ErrInvalidToken)
	}
	if claims.IssuedAt.After(s.now()) {
		return Identity{}, fmt.Errorf("%w: iat 晚于当前时间", ErrInvalidToken)
	}
	if !claims.ExpiresAt.After(claims.IssuedAt.Time) {
		return Identity{}, fmt.Errorf("%w: exp 必须晚于 iat", ErrInvalidToken)
	}
	if !s.now().Before(claims.ExpiresAt.Time) {
		return Identity{}, fmt.Errorf("%w: token 已过期", ErrInvalidToken)
	}

	return Identity{UserID: userID, JTI: claims.ID, AuthVersion: authVersion}, nil
}

func newJTI() (string, error) {
	var buf [jtiBytes]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("生成 jti: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}
