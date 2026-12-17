package account

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"gopulse/internal/config"
)

// ErrProviderUnavailable 表示第三方提供方暂时不可用。
var ErrProviderUnavailable = errors.New("第三方登录服务不可用")

// OAuthIdentity 是从提供方获取的稳定身份。
type OAuthIdentity struct {
	Provider      string
	Subject       string
	Name          string
	Email         string
	EmailVerified bool
}

type oauthProvider interface {
	ID() string
	AuthorizeURL(cfg config.ProviderConfig, redirectURI, state, challenge, nonce string) string
	Exchange(ctx context.Context, client *http.Client, cfg config.ProviderConfig, redirectURI, code, verifier, nonce string, now time.Time) (*OAuthIdentity, error)
}

func providerFor(id string) (oauthProvider, error) {
	switch strings.ToLower(id) {
	case "github":
		return githubProvider{}, nil
	case "google":
		return googleProvider{}, nil
	default:
		return nil, ErrProviderDisabled
	}
}

func providerConfig(cfg *config.Config, id string) config.ProviderConfig {
	switch id {
	case "github":
		return cfg.Auth.OAuth.GitHub
	case "google":
		return cfg.Auth.OAuth.Google
	default:
		return config.ProviderConfig{}
	}
}

type githubProvider struct{}

func (githubProvider) ID() string { return "github" }

func (githubProvider) AuthorizeURL(cfg config.ProviderConfig, redirectURI, state, challenge, nonce string) string {
	values := url.Values{}
	values.Set("client_id", cfg.ClientID)
	values.Set("redirect_uri", redirectURI)
	values.Set("scope", "read:user user:email")
	values.Set("state", state)
	values.Set("code_challenge", challenge)
	values.Set("code_challenge_method", "S256")
	return "https://github.com/login/oauth/authorize?" + values.Encode()
}

type oauthTokenResponse struct {
	AccessToken string `json:"access_token"`
	IDToken     string `json:"id_token"`
	Error       string `json:"error"`
	ErrorDesc   string `json:"error_description"`
}

func (githubProvider) Exchange(ctx context.Context, client *http.Client, cfg config.ProviderConfig, redirectURI, code, verifier, nonce string, now time.Time) (*OAuthIdentity, error) {
	form := url.Values{}
	form.Set("client_id", cfg.ClientID)
	form.Set("client_secret", cfg.ClientSecret)
	form.Set("redirect_uri", redirectURI)
	form.Set("code", code)
	form.Set("code_verifier", verifier)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://github.com/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "GoPulse")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: GitHub 令牌端点: %v", ErrProviderUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: 读取 GitHub 令牌响应", ErrProviderUnavailable)
	}
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("%w: GitHub 令牌端点状态 %d", ErrProviderUnavailable, resp.StatusCode)
	}
	var token oauthTokenResponse
	if err := json.Unmarshal(body, &token); err != nil || resp.StatusCode >= 400 {
		return nil, fmt.Errorf("GitHub 令牌交换失败: %s", token.Error)
	}
	if token.Error != "" || token.AccessToken == "" {
		return nil, fmt.Errorf("GitHub 令牌交换失败: %s", token.Error)
	}

	var user struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Name  string `json:"name"`
	}
	if err := githubGet(ctx, client, token.AccessToken, "https://api.github.com/user", &user); err != nil {
		return nil, err
	}
	if user.ID == 0 {
		return nil, errors.New("GitHub 用户缺少 ID")
	}
	display := strings.TrimSpace(user.Name)
	if display == "" {
		display = user.Login
	}

	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := githubGet(ctx, client, token.AccessToken, "https://api.github.com/user/emails", &emails); err != nil {
		return nil, err
	}
	email := ""
	for _, item := range emails {
		if item.Primary && item.Verified && item.Email != "" {
			email = item.Email
			break
		}
	}
	return &OAuthIdentity{
		Provider:      "github",
		Subject:       strconv.FormatInt(user.ID, 10),
		Name:          display,
		Email:         email,
		EmailVerified: email != "",
	}, nil
}

func githubGet(ctx context.Context, client *http.Client, token, endpoint string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "GoPulse")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: GitHub 用户接口: %v", ErrProviderUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("%w: 读取 GitHub 用户接口", ErrProviderUnavailable)
	}
	if resp.StatusCode >= 500 {
		return fmt.Errorf("%w: GitHub 用户接口状态 %d", ErrProviderUnavailable, resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("GitHub 用户接口状态 %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("解析 GitHub 用户接口: %w", err)
	}
	return nil
}

type googleProvider struct{}

func (googleProvider) ID() string { return "google" }

func (googleProvider) AuthorizeURL(cfg config.ProviderConfig, redirectURI, state, challenge, nonce string) string {
	values := url.Values{}
	values.Set("client_id", cfg.ClientID)
	values.Set("redirect_uri", redirectURI)
	values.Set("response_type", "code")
	values.Set("scope", "openid email profile")
	values.Set("state", state)
	values.Set("code_challenge", challenge)
	values.Set("code_challenge_method", "S256")
	values.Set("nonce", nonce)
	return "https://accounts.google.com/o/oauth2/v2/auth?" + values.Encode()
}

func (googleProvider) Exchange(ctx context.Context, client *http.Client, cfg config.ProviderConfig, redirectURI, code, verifier, nonce string, now time.Time) (*OAuthIdentity, error) {
	form := url.Values{}
	form.Set("client_id", cfg.ClientID)
	form.Set("client_secret", cfg.ClientSecret)
	form.Set("redirect_uri", redirectURI)
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("code_verifier", verifier)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: Google 令牌端点: %v", ErrProviderUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: 读取 Google 令牌响应", ErrProviderUnavailable)
	}
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("%w: Google 令牌端点状态 %d", ErrProviderUnavailable, resp.StatusCode)
	}
	var token oauthTokenResponse
	if err := json.Unmarshal(body, &token); err != nil || resp.StatusCode >= 400 {
		return nil, fmt.Errorf("Google 令牌交换失败: %s", token.Error)
	}
	if token.Error != "" || token.IDToken == "" {
		return nil, fmt.Errorf("Google 令牌交换失败: %s", token.Error)
	}
	return verifyGoogleIDToken(ctx, client, cfg.ClientID, token.IDToken, nonce, now)
}

func verifyGoogleIDToken(ctx context.Context, client *http.Client, clientID, rawToken, nonce string, now time.Time) (*OAuthIdentity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.googleapis.com/oauth2/v3/certs", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: Google 公钥: %v", ErrProviderUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: 读取 Google 公钥", ErrProviderUnavailable)
	}
	var jwks struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &jwks); err != nil {
		return nil, fmt.Errorf("解析 Google 公钥: %w", err)
	}
	keys := make(map[string]*rsa.PublicKey, len(jwks.Keys))
	for _, key := range jwks.Keys {
		if key.Kty != "RSA" || key.Kid == "" {
			continue
		}
		nBytes, errN := base64.RawURLEncoding.DecodeString(key.N)
		eBytes, errE := base64.RawURLEncoding.DecodeString(key.E)
		if errN != nil || errE != nil || len(eBytes) == 0 {
			continue
		}
		e := 0
		for _, b := range eBytes {
			e = e<<8 | int(b)
		}
		if e == 0 {
			continue
		}
		keys[key.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: e}
	}
	token, err := jwt.Parse(rawToken, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		key, ok := keys[kid]
		if !ok {
			return nil, fmt.Errorf("未知 Google 签名密钥")
		}
		return key, nil
	}, jwt.WithValidMethods([]string{"RS256"}))
	if err != nil || !token.Valid {
		return nil, fmt.Errorf("Google ID Token 无效: %v", err)
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return nil, errors.New("Google ID Token Claims 无效")
	}
	issuer, _ := claims["iss"].(string)
	if issuer != "https://accounts.google.com" && issuer != "accounts.google.com" {
		return nil, errors.New("Google ID Token 签发方无效")
	}
	if !audienceContains(claims["aud"], clientID) {
		return nil, errors.New("Google ID Token 受众无效")
	}
	if exp, ok := claims["exp"].(float64); ok && now.Unix() >= int64(exp) {
		return nil, errors.New("Google ID Token 已过期")
	}
	if claimNonce, _ := claims["nonce"].(string); claimNonce == "" || claimNonce != nonce {
		return nil, errors.New("Google ID Token nonce 无效")
	}
	subject, _ := claims["sub"].(string)
	if subject == "" {
		return nil, errors.New("Google ID Token 缺少 subject")
	}
	verified, _ := claims["email_verified"].(bool)
	email, _ := claims["email"].(string)
	if !verified {
		email = ""
	}
	name, _ := claims["name"].(string)
	return &OAuthIdentity{
		Provider:      "google",
		Subject:       subject,
		Name:          name,
		Email:         email,
		EmailVerified: verified && email != "",
	}, nil
}

func audienceContains(aud any, clientID string) bool {
	switch value := aud.(type) {
	case string:
		return value == clientID
	case []any:
		for _, item := range value {
			if s, ok := item.(string); ok && s == clientID {
				return true
			}
		}
	}
	return false
}

// newPKCE 生成 PKCE verifier 和 S256 challenge。
func newPKCE() (string, string, error) {
	verifier, err := randomToken(32)
	if err != nil {
		return "", "", err
	}
	return verifier, PKCEChallenge(verifier), nil
}
