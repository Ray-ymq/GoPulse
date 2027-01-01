package account

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bwmarrin/snowflake"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/modules/user"
)

// Options 是构造扩展账号服务的依赖。
type Options struct {
	Repo       *Repository
	IDs        *snowflake.Node
	Signer     *auth.Signer
	Sessions   *auth.SessionStore
	Limiter    *auth.RateLimiter
	Config     *config.Config
	Redis      redis.Cmdable
	Now        func() time.Time
	HTTPClient *http.Client
	BcryptCost int
}

// Service 实现账号扩展业务逻辑。
type Service struct {
	repo       *Repository
	ids        *snowflake.Node
	signer     *auth.Signer
	sessions   *auth.SessionStore
	limiter    *auth.RateLimiter
	cfg        *config.Config
	codes      *CodeManager
	qr         *QRManager
	oauth      *OAuthManager
	now        func() time.Time
	httpClient *http.Client
	bcryptCost int
}

// NewService 创建扩展账号服务。
func NewService(opts Options) (*Service, error) {
	if opts.Repo == nil || opts.IDs == nil || opts.Signer == nil || opts.Sessions == nil ||
		opts.Limiter == nil || opts.Config == nil {
		return nil, fmt.Errorf("账号服务依赖不完整")
	}
	svc := &Service{
		repo:       opts.Repo,
		ids:        opts.IDs,
		signer:     opts.Signer,
		sessions:   opts.Sessions,
		limiter:    opts.Limiter,
		cfg:        opts.Config,
		now:        opts.Now,
		httpClient: opts.HTTPClient,
		bcryptCost: opts.BcryptCost,
	}
	if svc.now == nil {
		svc.now = time.Now
	}
	if svc.bcryptCost == 0 {
		svc.bcryptCost = bcrypt.DefaultCost
	}
	if svc.httpClient == nil {
		timeout := opts.Config.Auth.OAuth.Timeout
		if timeout <= 0 {
			timeout = 5 * time.Second
		}
		svc.httpClient = &http.Client{Timeout: timeout}
	}
	if len(opts.Config.Auth.Email.Secret) >= 32 {
		manager, err := NewCodeManager(opts.Redis, []byte(opts.Config.Auth.Email.Secret),
			opts.Config.Auth.Email.CodeTTL, opts.Config.Auth.Email.ResendInterval, 5)
		if err != nil {
			return nil, err
		}
		svc.codes = manager
	}
	if opts.Redis != nil {
		svc.qr = NewQRManager(opts.Redis, opts.Config.Auth.QR.TTL)
		if opts.Config.Auth.OAuth.GitHub.Enabled || opts.Config.Auth.OAuth.Google.Enabled {
			oauthSecret := []byte(opts.Config.Auth.JWTSecret)
			manager, err := NewOAuthManager(opts.Redis, oauthSecret, opts.Config.Auth.OAuth.StateTTL, opts.Config.Auth.OAuth.ExchangeTTL)
			if err != nil {
				return nil, err
			}
			svc.oauth = manager
		}
	}
	return svc, nil
}

func (s *Service) nowTime() time.Time {
	return s.now().UTC().Truncate(time.Millisecond)
}

// LoginResult 签发 Token 并创建 session。
func (s *Service) issueLogin(ctx context.Context, a *Account) (*LoginResult, error) {
	token, err := s.signer.Issue(a.ID, a.AuthVersion)
	if err != nil {
		return nil, fmt.Errorf("签发 token: %w", err)
	}
	if err := s.sessions.Create(ctx, a.ID, token.JTI, token.ExpiresAt); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	remaining := token.ExpiresAt.Sub(s.now())
	if remaining <= 0 {
		return nil, errors.New("token 在写入 session 后已过期")
	}
	return &LoginResult{
		Token:     token.Value,
		ExpiresIn: int64(remaining / time.Second),
		User:      newProfile(a),
	}, nil
}

// MethodsData 是登录方式发现响应。
type MethodsData struct {
	Password       bool             `json:"password"`
	EmailCode      bool             `json:"email_code"`
	QR             bool             `json:"qr"`
	OAuthProviders []ProviderOption `json:"oauth_providers"`
}

// ProviderOption 是对前端暴露的已启用 OAuth 提供方。
type ProviderOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Methods 返回当前配置启用的登录方式。
func (s *Service) Methods() MethodsData {
	data := MethodsData{
		Password:       true,
		EmailCode:      s.cfg.Auth.Email.Enabled && s.codes != nil,
		QR:             s.cfg.Auth.QR.Enabled && s.qr != nil,
		OAuthProviders: []ProviderOption{},
	}
	if s.cfg.Auth.OAuth.GitHub.Enabled {
		data.OAuthProviders = append(data.OAuthProviders, ProviderOption{ID: "github", Name: "GitHub"})
	}
	if s.cfg.Auth.OAuth.Google.Enabled {
		data.OAuthProviders = append(data.OAuthProviders, ProviderOption{ID: "google", Name: "Google"})
	}
	return data
}

func (s *Service) requireCodes() error {
	if s.codes == nil || s.limiter == nil {
		return ErrUnavailable
	}
	return nil
}

func (s *Service) checkLimit(ctx context.Context, key string, limit int) error {
	if s.limiter == nil {
		return ErrUnavailable
	}
	decision, err := s.limiter.Allow(ctx, key, limit)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !decision.Allowed {
		return &RateLimitedError{RetryAfter: decision.RetryAfter}
	}
	return nil
}

// RequestCode 校验邮箱并写入一条邮件任务。公开场景不查询账号是否存在。
func (s *Service) RequestCode(ctx context.Context, scene, rawEmail string, identity *auth.Identity) error {
	if err := s.requireCodes(); err != nil {
		return err
	}
	email, err := normalizeEmail(rawEmail)
	if err != nil {
		return err
	}
	var (
		userID      *int64
		authVersion *uint64
	)
	if scene == SceneEmailBind || scene == SceneAccountDelete {
		if identity == nil {
			return ErrNotFound
		}
		a, err := s.repo.FindByID(ctx, identity.UserID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return ErrNotFound
			}
			return wrapUnavailable(err)
		}
		if a.Status != user.StatusActive || a.AuthVersion != identity.AuthVersion {
			return ErrConflict
		}
		if scene == SceneEmailBind {
			if a.Email != nil && *a.Email == email {
				return invalid("目标邮箱不能与当前已验证邮箱相同")
			}
		}
		if scene == SceneAccountDelete {
			if a.PasswordHash != "" {
				return ErrConflict
			}
			if a.Email == nil || *a.Email != email {
				return ErrConflict
			}
		}
		uid := a.ID
		ver := a.AuthVersion
		userID = &uid
		authVersion = &ver
	}
	digest := s.codes.EmailDigest(email)
	if err := s.checkLimit(ctx, auth.EmailCodeEmailKey(scene, digest), s.cfg.Auth.RateLimit.CodeRequestEmailLimit); err != nil {
		return err
	}
	ok, retry, err := s.codes.AcquireCooldown(ctx, scene, email)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !ok {
		return &RateLimitedError{RetryAfter: retry}
	}
	now := s.nowTime()
	task := &EmailTask{
		ID:          s.ids.Generate().Int64(),
		Scene:       scene,
		Email:       email,
		UserID:      userID,
		AuthVersion: authVersion,
		AvailableAt: now,
		CreatedAt:   now,
	}
	if err := s.repo.EnqueueEmailTask(ctx, task); err != nil {
		s.codes.ReleaseCooldown(ctx, scene, email)
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func (s *Service) verifyCode(ctx context.Context, scene, email, code string) (CodeSubject, error) {
	if err := s.requireCodes(); err != nil {
		return CodeSubject{}, err
	}
	if err := validateCodeFormat(code); err != nil {
		return CodeSubject{}, err
	}
	digest := s.codes.EmailDigest(email)
	if err := s.checkLimit(ctx, auth.EmailCodeVerifyEmailKey(scene, digest), s.cfg.Auth.RateLimit.CodeVerifyEmailLimit); err != nil {
		return CodeSubject{}, err
	}
	subject, err := s.codes.Verify(ctx, scene, email, code)
	if err != nil {
		if errors.Is(err, ErrInvalidCode) {
			return CodeSubject{}, ErrInvalidCode
		}
		return CodeSubject{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return subject, nil
}

// LoginWithCode 校验邮箱验证码并登录已有账号。
func (s *Service) LoginWithCode(ctx context.Context, rawEmail, code string) (*LoginResult, error) {
	email, err := normalizeEmail(rawEmail)
	if err != nil {
		return nil, err
	}
	subject, err := s.verifyCode(ctx, SceneLogin, email, code)
	if err != nil {
		return nil, err
	}
	a, err := s.repo.FindByID(ctx, subject.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrInvalidCode
		}
		return nil, wrapUnavailable(err)
	}
	if a.Status == user.StatusDeleted || a.AuthVersion != subject.AuthVersion {
		return nil, ErrInvalidCode
	}
	if a.Status != user.StatusActive {
		return nil, ErrAccountDisabled
	}
	return s.issueLogin(ctx, a)
}

// ResetPassword 校验验证码并设置新密码，不自动登录。
func (s *Service) ResetPassword(ctx context.Context, rawEmail, code, newPassword string) error {
	email, err := normalizeEmail(rawEmail)
	if err != nil {
		return err
	}
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	subject, err := s.verifyCode(ctx, ScenePasswordReset, email, code)
	if err != nil {
		return err
	}
	a, err := s.repo.FindByID(ctx, subject.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrInvalidCode
		}
		return wrapUnavailable(err)
	}
	if a.Status != user.StatusActive || a.AuthVersion != subject.AuthVersion {
		return ErrInvalidCode
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), s.bcryptCost)
	if err != nil {
		return fmt.Errorf("生成密码哈希: %w", err)
	}
	if err := s.repo.UpdatePasswordIfVersion(ctx, a.ID, string(hash), a.AuthVersion, s.nowTime()); err != nil {
		if errors.Is(err, ErrConflict) {
			return ErrConflict
		}
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

// RequestBindEmail 为当前账号绑定新邮箱发送验证码。
func (s *Service) RequestBindEmail(ctx context.Context, identity auth.Identity, rawEmail string) error {
	return s.RequestCode(ctx, SceneEmailBind, rawEmail, &identity)
}

// ConfirmBindEmail 校验验证码并更新已验证邮箱。
func (s *Service) ConfirmBindEmail(ctx context.Context, identity auth.Identity, rawEmail, code string) error {
	email, err := normalizeEmail(rawEmail)
	if err != nil {
		return err
	}
	subject, err := s.verifyCode(ctx, SceneEmailBind, email, code)
	if err != nil {
		return err
	}
	if subject.UserID != identity.UserID {
		return ErrInvalidCode
	}
	a, err := s.repo.FindByID(ctx, identity.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return wrapUnavailable(err)
	}
	if a.Status != user.StatusActive || a.AuthVersion != subject.AuthVersion {
		return ErrInvalidCode
	}
	if err := s.repo.UpdateEmailIfVersion(ctx, a.ID, email, a.AuthVersion, s.nowTime()); err != nil {
		switch {
		case errors.Is(err, ErrEmailTaken):
			return ErrEmailTaken
		case errors.Is(err, ErrConflict):
			return ErrConflict
		default:
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
	}
	return nil
}

// Security 返回当前账号安全概览。
func (s *Service) Security(ctx context.Context, userID int64) (*SecurityInfo, error) {
	a, err := s.repo.FindByID(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, wrapUnavailable(err)
	}
	identities, err := s.repo.ListIdentities(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	info := &SecurityInfo{
		Email:       a.Email,
		HasPassword: a.PasswordHash != "",
		Identities:  identities,
	}
	if a.EmailVerifiedAt != nil {
		value := formatTime(*a.EmailVerifiedAt)
		info.EmailVerifiedAt = &value
	}
	return info, nil
}

// RequestDeleteCode 为没有本地密码的账号发送注销验证码。
func (s *Service) RequestDeleteCode(ctx context.Context, identity auth.Identity) error {
	a, err := s.repo.FindByID(ctx, identity.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return wrapUnavailable(err)
	}
	if a.PasswordHash != "" {
		return ErrConflict
	}
	if a.Email == nil {
		return ErrConflict
	}
	return s.RequestCode(ctx, SceneAccountDelete, *a.Email, &identity)
}

// DeleteAccount 完成二次验证并注销账号。
func (s *Service) DeleteAccount(ctx context.Context, identity auth.Identity, password, code *string) error {
	a, err := s.repo.FindByID(ctx, identity.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return wrapUnavailable(err)
	}
	if a.Status != user.StatusActive || a.AuthVersion != identity.AuthVersion {
		return ErrConflict
	}
	if a.PasswordHash != "" {
		if password == nil {
			return ErrInvalidPassword
		}
		if err := bcrypt.CompareHashAndPassword([]byte(a.PasswordHash), []byte(*password)); err != nil {
			return ErrInvalidPassword
		}
	} else {
		if a.Email == nil || code == nil {
			return ErrConflict
		}
		if _, err := normalizeEmail(*a.Email); err != nil {
			return ErrConflict
		}
		subject, err := s.verifyCode(ctx, SceneAccountDelete, *a.Email, *code)
		if err != nil {
			return err
		}
		if subject.UserID != a.ID || subject.AuthVersion != a.AuthVersion {
			return ErrInvalidCode
		}
	}
	if err := s.repo.DeleteAccountIfVersion(ctx, a.ID, a.AuthVersion, s.nowTime()); err != nil {
		switch {
		case errors.Is(err, ErrConflict):
			return ErrConflict
		default:
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
	}
	return nil
}

// UnbindIdentity 解绑第三方身份，保证仍保留至少一种登录方式。
func (s *Service) UnbindIdentity(ctx context.Context, identity auth.Identity, provider string) error {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider != "github" && provider != "google" {
		return ErrNotFound
	}
	if err := s.repo.UnbindIdentity(ctx, identity.UserID, identity.AuthVersion, provider); err != nil {
		switch {
		case errors.Is(err, ErrNotFound), errors.Is(err, ErrLastMethod), errors.Is(err, ErrConflict), errors.Is(err, ErrAccountDisabled):
			return err
		}
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}
