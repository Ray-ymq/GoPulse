package account

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"time"

	"gopulse/internal/auth"
	"gopulse/internal/modules/user"
)

// OAuthStart 是 OAuth 开始响应及需要设置的绑定 Cookie。
type OAuthStart struct {
	AuthorizeURL string
	CookieValue  string
	CookieMaxAge int
}

func (s *Service) providerEnabled(id string) bool {
	switch id {
	case "github":
		return s.cfg.Auth.OAuth.GitHub.Enabled
	case "google":
		return s.cfg.Auth.OAuth.Google.Enabled
	default:
		return false
	}
}

func (s *Service) oauthRedirectURI(provider string) string {
	return strings.TrimRight(s.cfg.Auth.PublicAPIBaseURL, "/") + "/api/v1/auth/oauth/" + provider + "/callback"
}

// StartOAuth 创建登录或绑定流程的 state，并返回提供方授权地址。
func (s *Service) StartOAuth(ctx context.Context, providerID string, identity *auth.Identity) (*OAuthStart, error) {
	providerID = strings.ToLower(strings.TrimSpace(providerID))
	if !s.providerEnabled(providerID) {
		return nil, ErrProviderDisabled
	}
	if s.oauth == nil {
		return nil, ErrUnavailable
	}
	provider, err := providerFor(providerID)
	if err != nil {
		return nil, ErrProviderDisabled
	}
	mode := "login"
	var (
		bindUserID  int64
		bindVersion uint64
	)
	if identity != nil {
		mode = "bind"
		a, err := s.repo.FindByID(ctx, identity.UserID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, ErrNotFound
			}
			return nil, wrapUnavailable(err)
		}
		if a.Status != user.StatusActive || a.AuthVersion != identity.AuthVersion {
			return nil, ErrConflict
		}
		bindUserID = identity.UserID
		bindVersion = identity.AuthVersion
	}
	cookieToken, err := randomToken(32)
	if err != nil {
		return nil, wrapUnavailable(err)
	}
	verifier, _, err := newPKCE()
	if err != nil {
		return nil, wrapUnavailable(err)
	}
	challenge := PKCEChallenge(verifier)
	nonce := ""
	if providerID == "google" {
		nonce, err = randomToken(32)
		if err != nil {
			return nil, wrapUnavailable(err)
		}
	}
	state := OAuthState{
		Provider:     providerID,
		Mode:         mode,
		CookieHash:   sha256Hex(cookieToken),
		PKCEVerifier: verifier,
		Nonce:        nonce,
		BindUserID:   bindUserID,
		BindVersion:  bindVersion,
	}
	actualState, err := s.oauth.CreateState(ctx, state)
	if err != nil {
		return nil, wrapUnavailable(err)
	}
	cfg := providerConfig(s.cfg, providerID)
	authorize := provider.AuthorizeURL(cfg, s.oauthRedirectURI(providerID), actualState, challenge, nonce)
	return &OAuthStart{
		AuthorizeURL: authorize,
		CookieValue:  cookieToken,
		CookieMaxAge: int((s.oauth.stateTTL + s.oauth.exchangeTTL) / time.Second),
	}, nil
}

func (s *Service) oauthRedirect(provider, mode string, params url.Values) string {
	if mode == "bind" {
		params.Set("mode", "bind")
	}
	if provider != "" {
		params.Set("provider", provider)
	}
	base := strings.TrimRight(s.cfg.Auth.WebBaseURL, "/") + "/auth/oauth/callback"
	if len(params) == 0 {
		return base
	}
	return base + "?" + params.Encode()
}

// HandleOAuthCallback 处理提供方回调并返回前端重定向地址。
func (s *Service) HandleOAuthCallback(ctx context.Context, providerID, providerErr, code, stateToken, cookieToken string) (string, error) {
	providerID = strings.ToLower(strings.TrimSpace(providerID))
	if !s.providerEnabled(providerID) || s.oauth == nil {
		return s.oauthRedirect(providerID, "", url.Values{"error": {"invalid_state"}}), nil
	}
	state, err := s.oauth.ConsumeState(ctx, stateToken)
	if err != nil {
		if errors.Is(err, ErrInvalidState) {
			return s.oauthRedirect(providerID, "", url.Values{"error": {"invalid_state"}}), nil
		}
		return "", wrapUnavailable(err)
	}
	if state.Provider != providerID || state.CookieHash != sha256Hex(cookieToken) ||
		(state.Mode != "login" && state.Mode != "bind") {
		return s.oauthRedirect(providerID, state.Mode, url.Values{"error": {"invalid_state"}}), nil
	}
	if providerErr != "" {
		return s.oauthRedirect(providerID, state.Mode, url.Values{"error": {"provider_error"}}), nil
	}
	provider, err := providerFor(providerID)
	if err != nil {
		return s.oauthRedirect(providerID, state.Mode, url.Values{"error": {"invalid_state"}}), nil
	}
	now := s.nowTime()
	identity, err := provider.Exchange(ctx, s.httpClient, providerConfig(s.cfg, providerID),
		s.oauthRedirectURI(providerID), code, state.PKCEVerifier, state.Nonce, now)
	if err != nil {
		errorCode := "provider_error"
		if errors.Is(err, ErrProviderUnavailable) {
			errorCode = "provider_unavailable"
		}
		return s.oauthRedirect(providerID, state.Mode, url.Values{"error": {errorCode}}), nil
	}
	if state.Mode == "bind" {
		return s.finishOAuthBind(ctx, providerID, state, identity, now)
	}
	return s.finishOAuthLogin(ctx, providerID, state.CookieHash, identity, now)
}

func (s *Service) finishOAuthLogin(ctx context.Context, providerID, cookieHash string, identity *OAuthIdentity, now time.Time) (string, error) {
	account, errCode, err := s.resolveOAuthAccount(ctx, providerID, identity, now)
	if err != nil {
		return "", err
	}
	if errCode != "" {
		return s.oauthRedirect(providerID, "login", url.Values{"error": {errCode}}), nil
	}
	exchangeCode, err := s.oauth.CreateExchange(ctx, OAuthExchange{
		UserID:      account.ID,
		AuthVersion: account.AuthVersion,
		Provider:    providerID,
		CookieHash:  cookieHash,
	})
	if err != nil {
		return "", wrapUnavailable(err)
	}
	values := url.Values{}
	values.Set("code", exchangeCode)
	return s.oauthRedirect(providerID, "login", values), nil
}

// resolveOAuthAccount 解析提供方身份对应账号，必要时创建账号。
// 返回的 errCode 表示应重定向给前端的非敏感错误码。
func (s *Service) resolveOAuthAccount(ctx context.Context, providerID string, identity *OAuthIdentity, now time.Time) (*Account, string, error) {
	userID, err := s.repo.FindIdentity(ctx, providerID, identity.Subject)
	if err == nil {
		a, err := s.repo.FindByID(ctx, userID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, "provider_error", nil
			}
			return nil, "", wrapUnavailable(err)
		}
		if a.Status == user.StatusDeleted {
			return nil, "provider_error", nil
		}
		if a.Status != user.StatusActive {
			return nil, "account_disabled", nil
		}
		_ = s.repo.TouchIdentityLogin(ctx, providerID, identity.Subject, now)
		return a, "", nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, "", wrapUnavailable(err)
	}

	var email *string
	var verifiedAt *time.Time
	if identity.EmailVerified && identity.Email != "" {
		normalized, err := normalizeEmail(identity.Email)
		if err == nil {
			exists, checkErr := s.repo.EmailExists(ctx, normalized)
			if checkErr != nil {
				return nil, "", wrapUnavailable(checkErr)
			}
			if exists {
				return nil, "email_conflict", nil
			}
			email = &normalized
			verifiedAt = &now
		}
	}
	for attempt := 0; attempt < 5; attempt++ {
		username, err := s.generateOAuthUsername(providerID)
		if err != nil {
			return nil, "", wrapUnavailable(err)
		}
		a := &Account{
			ID:              s.ids.Generate().Int64(),
			Username:        username,
			Nickname:        sanitizeOAuthNickname(identity.Name),
			Email:           email,
			EmailVerifiedAt: verifiedAt,
			Status:          user.StatusActive,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		identityID := s.ids.Generate().Int64()
		err = s.repo.CreateOAuthAccount(ctx, a, providerID, identity.Subject, identityID, now)
		if err == nil {
			return a, "", nil
		}
		switch {
		case errors.Is(err, ErrConflict):
			continue
		case errors.Is(err, ErrEmailTaken):
			return nil, "email_conflict", nil
		case errors.Is(err, ErrIdentityConflict):
			existingUserID, lookupErr := s.repo.FindIdentity(ctx, providerID, identity.Subject)
			if lookupErr != nil {
				if errors.Is(lookupErr, ErrNotFound) {
					continue
				}
				return nil, "", wrapUnavailable(lookupErr)
			}
			a, findErr := s.repo.FindByID(ctx, existingUserID)
			if findErr != nil {
				if errors.Is(findErr, ErrNotFound) {
					continue
				}
				return nil, "", wrapUnavailable(findErr)
			}
			if a.Status == user.StatusDeleted {
				return nil, "provider_error", nil
			}
			if a.Status != user.StatusActive {
				return nil, "account_disabled", nil
			}
			return a, "", nil
		default:
			return nil, "", wrapUnavailable(err)
		}
	}
	return nil, "provider_error", nil
}

func (s *Service) finishOAuthBind(ctx context.Context, providerID string, state *OAuthState, identity *OAuthIdentity, now time.Time) (string, error) {
	if state.BindUserID <= 0 {
		return s.oauthRedirect(providerID, "bind", url.Values{"error": {"invalid_state"}}), nil
	}
	identityID := s.ids.Generate().Int64()
	if err := s.repo.BindIdentity(ctx, state.BindUserID, state.BindVersion, providerID, identity.Subject, identityID, now); err != nil {
		switch {
		case errors.Is(err, ErrNotFound), errors.Is(err, ErrConflict):
			return s.oauthRedirect(providerID, "bind", url.Values{"error": {"invalid_state"}}), nil
		case errors.Is(err, ErrAccountDisabled):
			return s.oauthRedirect(providerID, "bind", url.Values{"error": {"account_disabled"}}), nil
		case errors.Is(err, ErrIdentityConflict):
			return s.oauthRedirect(providerID, "bind", url.Values{"error": {"identity_conflict"}}), nil
		}
		return "", wrapUnavailable(err)
	}
	values := url.Values{}
	values.Set("linked", providerID)
	return s.oauthRedirect(providerID, "bind", values), nil
}

// ExchangeOAuth 用一次性凭证换取登录数据。
func (s *Service) ExchangeOAuth(ctx context.Context, code, cookieToken string) (*LoginResult, error) {
	if s.oauth == nil {
		return nil, ErrUnavailable
	}
	exchange, err := s.oauth.ConsumeExchange(ctx, code, cookieToken)
	if err != nil {
		if errors.Is(err, ErrOAuthExchange) {
			return nil, ErrOAuthExchange
		}
		return nil, wrapUnavailable(err)
	}
	a, err := s.repo.FindByID(ctx, exchange.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrOAuthExchange
		}
		return nil, wrapUnavailable(err)
	}
	if a.Status == user.StatusDeleted || a.AuthVersion != exchange.AuthVersion {
		return nil, ErrOAuthExchange
	}
	if a.Status != user.StatusActive {
		return nil, ErrAccountDisabled
	}
	return s.issueLogin(ctx, a)
}

func (s *Service) generateOAuthUsername(providerID string) (string, error) {
	prefix := "gh_"
	if providerID == "google" {
		prefix = "go_"
	}
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf[:]), nil
}

func sanitizeOAuthNickname(name string) string {
	name = strings.TrimSpace(name)
	name = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	runes := []rune(name)
	if len(runes) == 0 {
		return "GoPulse 用户"
	}
	if len(runes) > 32 {
		runes = runes[:32]
	}
	return string(runes)
}
