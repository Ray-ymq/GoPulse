package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"gopulse/internal/config"
)

func testSigner() *Signer {
	return NewSigner(config.AuthConfig{
		JWTSecret: strings.Repeat("k", config.MinJWTSecretBytes),
		JWTIssuer: "gopulse-test",
		TokenTTL:  time.Hour,
	})
}

func TestIssueAndVerify(t *testing.T) {
	signer := testSigner()
	token, err := signer.Issue(42, 7)
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}

	identity, err := signer.Verify(token.Value)
	if err != nil {
		t.Fatalf("校验失败: %v", err)
	}
	if identity.UserID != 42 {
		t.Errorf("UserID = %d, want 42", identity.UserID)
	}
	if identity.AuthVersion != 7 {
		t.Errorf("AuthVersion = %d, want 7", identity.AuthVersion)
	}
	if identity.JTI != token.JTI {
		t.Errorf("JTI = %q, want %q", identity.JTI, token.JTI)
	}
	if token.ExpiresAt.Sub(token.IssuedAt) != time.Hour {
		t.Errorf("有效期 = %s, want 1h", token.ExpiresAt.Sub(token.IssuedAt))
	}
	if token.ExpiresAt.Nanosecond() != 0 || token.IssuedAt.Nanosecond() != 0 {
		t.Error("iat 与 exp 必须为秒级精度")
	}
}

func TestIssueGeneratesUniqueJTI(t *testing.T) {
	signer := testSigner()
	seen := make(map[string]struct{}, 64)
	for i := 0; i < 64; i++ {
		token, err := signer.Issue(1, 7)
		if err != nil {
			t.Fatalf("签发失败: %v", err)
		}
		if len(token.JTI) < 32 {
			t.Fatalf("jti 过短: %q", token.JTI)
		}
		if _, ok := seen[token.JTI]; ok {
			t.Fatalf("jti 重复: %q", token.JTI)
		}
		seen[token.JTI] = struct{}{}
	}
}

func TestVerifyRejectsInvalidTokens(t *testing.T) {
	signer := testSigner()
	valid, err := signer.Issue(7, 7)
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}

	tests := []struct {
		name  string
		token string
	}{
		{"空 Token", ""},
		{"缺少分段", "abc"},
		{"篡改签名", valid.Value[:len(valid.Value)-2] + "xy"},
		{"篡改载荷", tamperPayload(t, valid.Value, map[string]any{"sub": "8"})},
		{"非允许算法", signWith(t, jwt.SigningMethodHS512, testClaims(), []byte(strings.Repeat("k", 32)))},
		{"无签名算法", signWith(t, jwt.SigningMethodNone, testClaims(), jwt.UnsafeAllowNoneSignatureType)},
		{"错误签发方", signWith(t, jwt.SigningMethodHS256, withClaim("iss", "other"), []byte(strings.Repeat("k", 32)))},
		{"缺少签发方", signWith(t, jwt.SigningMethodHS256, withoutClaim("iss"), []byte(strings.Repeat("k", 32)))},
		{"缺少 exp", signWith(t, jwt.SigningMethodHS256, withoutClaim("exp"), []byte(strings.Repeat("k", 32)))},
		{"缺少 iat", signWith(t, jwt.SigningMethodHS256, withoutClaim("iat"), []byte(strings.Repeat("k", 32)))},
		{"缺少 jti", signWith(t, jwt.SigningMethodHS256, withoutClaim("jti"), []byte(strings.Repeat("k", 32)))},
		{"缺少 sub", signWith(t, jwt.SigningMethodHS256, withoutClaim("sub"), []byte(strings.Repeat("k", 32)))},
		{"sub 非法", signWith(t, jwt.SigningMethodHS256, withClaim("sub", "abc"), []byte(strings.Repeat("k", 32)))},
		{"未来 iat", signWith(t, jwt.SigningMethodHS256, withClaim("iat", time.Now().Add(time.Hour).Unix()), []byte(strings.Repeat("k", 32)))},
		{"exp 早于 iat", signWith(t, jwt.SigningMethodHS256, withClaim("exp", time.Now().Add(-2*time.Hour).Unix()), []byte(strings.Repeat("k", 32)))},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := signer.Verify(tc.token); !errors.Is(err, ErrInvalidToken) {
				t.Fatalf("错误应包装 ErrInvalidToken，实际为 %v", err)
			}
		})
	}
}

func TestVerifyRejectsExpiredToken(t *testing.T) {
	signer := testSigner()
	now := time.Now()
	signer.now = func() time.Time { return now }

	token, err := signer.Issue(9, 7)
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}

	// 到期时刻本身即拒绝。
	signer.now = func() time.Time { return token.ExpiresAt }
	if _, err := signer.Verify(token.Value); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("到期时刻应拒绝，实际为 %v", err)
	}

	signer.now = func() time.Time { return token.ExpiresAt.Add(-time.Second) }
	if _, err := signer.Verify(token.Value); err != nil {
		t.Fatalf("到期前 1 秒应通过，实际为 %v", err)
	}
}

func TestIssueRejectsTooShortTTL(t *testing.T) {
	signer := NewSigner(config.AuthConfig{
		JWTSecret: strings.Repeat("k", config.MinJWTSecretBytes),
		JWTIssuer: "gopulse-test",
		TokenTTL:  500 * time.Millisecond,
	})
	if _, err := signer.Issue(1, 7); err == nil {
		t.Fatal("有效期不足 1 秒时不应签发成功")
	}
}

func testClaims() jwt.RegisteredClaims {
	now := time.Now()
	return jwt.RegisteredClaims{
		Issuer:    "gopulse-test",
		Subject:   "7",
		ID:        strings.Repeat("a", 64),
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
	}
}

func signWith(t *testing.T, method jwt.SigningMethod, claims jwt.Claims, key any) string {
	t.Helper()
	value, err := jwt.NewWithClaims(method, claims).SignedString(key)
	if err != nil {
		t.Fatalf("构造 Token 失败: %v", err)
	}
	return value
}

func withClaim(name string, value any) jwt.RegisteredClaims {
	claims := testClaims()
	setClaim(&claims, name, value)
	return claims
}

func withoutClaim(name string) jwt.RegisteredClaims {
	claims := testClaims()
	switch name {
	case "iss":
		claims.Issuer = ""
	case "sub":
		claims.Subject = ""
	case "jti":
		claims.ID = ""
	case "iat":
		claims.IssuedAt = nil
	case "exp":
		claims.ExpiresAt = nil
	}
	return claims
}

func setClaim(claims *jwt.RegisteredClaims, name string, value any) {
	switch name {
	case "iss":
		claims.Issuer, _ = value.(string)
	case "sub":
		claims.Subject, _ = value.(string)
	case "jti":
		claims.ID, _ = value.(string)
	case "iat":
		if seconds, ok := value.(int64); ok {
			claims.IssuedAt = jwt.NewNumericDate(time.Unix(seconds, 0))
		}
	case "exp":
		if seconds, ok := value.(int64); ok {
			claims.ExpiresAt = jwt.NewNumericDate(time.Unix(seconds, 0))
		}
	}
}

// tamperPayload 修改载荷后保留原签名，用于验证签名校验生效。
func tamperPayload(t *testing.T, token string, changes map[string]any) string {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("Token 分段数异常: %d", len(parts))
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("解码载荷失败: %v", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatalf("解析载荷失败: %v", err)
	}
	for k, v := range changes {
		claims[k] = v
	}
	updated, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("序列化载荷失败: %v", err)
	}
	return parts[0] + "." + base64.RawURLEncoding.EncodeToString(updated) + "." + parts[2]
}

func TestVerifyRejectsMissingVersionClaim(t *testing.T) {
	signer := testSigner()
	claims := testClaims()
	token := signWith(t, jwt.SigningMethodHS256, claims, []byte(strings.Repeat("k", config.MinJWTSecretBytes)))
	if _, err := signer.Verify(token); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("缺少 ver 的 Token 应无效，实际为 %v", err)
	}
}
