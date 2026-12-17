package user

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bwmarrin/snowflake"
	"golang.org/x/crypto/bcrypt"

	"gopulse/internal/auth"
	"gopulse/internal/config"
)

// dummyPasswordHash 在用户名不存在时执行一次等价耗时的校验，
// 使“用户名不存在”与“密码错误”的响应时间保持一致。
// 该哈希对应一个固定的无效口令，不对应任何真实账号。
const dummyPasswordHash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

// AccountStore 是 Service 依赖的账号存储能力，便于替换实现与测试。
type AccountStore interface {
	Create(ctx context.Context, u *User, passwordHash string) error
	FindByUsername(ctx context.Context, username string) (*User, string, error)
	FindByID(ctx context.Context, userID int64) (*User, error)
	FindPublicByID(ctx context.Context, userID int64) (*PublicProfile, error)
	UpdateProfile(ctx context.Context, userID int64, patch ProfilePatch) (*User, error)
}

// Options 是构造 Service 所需的依赖。
type Options struct {
	Repo     AccountStore
	IDs      *snowflake.Node
	Signer   *auth.Signer
	Sessions *auth.SessionStore
	Limiter  *auth.RateLimiter
	Limits   config.RateLimitConfig
	// BcryptCost 为 0 时使用 bcrypt.DefaultCost。
	BcryptCost int
	// Now 为 nil 时使用 time.Now。
	Now func() time.Time
}

// Service 实现账号业务逻辑。
type Service struct {
	repo     AccountStore
	ids      *snowflake.Node
	signer   *auth.Signer
	sessions *auth.SessionStore
	limiter  *auth.RateLimiter
	limits   config.RateLimitConfig
	cost     int
	now      func() time.Time
}

// NewService 创建账号服务。
func NewService(opts Options) *Service {
	svc := &Service{
		repo:     opts.Repo,
		ids:      opts.IDs,
		signer:   opts.Signer,
		sessions: opts.Sessions,
		limiter:  opts.Limiter,
		limits:   opts.Limits,
		cost:     opts.BcryptCost,
		now:      opts.Now,
	}
	if svc.cost == 0 {
		svc.cost = bcrypt.DefaultCost
	}
	if svc.now == nil {
		svc.now = time.Now
	}
	return svc
}

// Register 创建账号，不自动登录。用户名冲突由唯一索引判定并返回 ErrUsernameTaken。
func (s *Service) Register(ctx context.Context, in RegisterInput) (*User, error) {
	username, err := validateUsername(in.Username)
	if err != nil {
		return nil, err
	}
	if err := validatePassword(in.Password); err != nil {
		return nil, err
	}

	nickname := username
	if in.Nickname != nil {
		nickname, err = validateNickname(*in.Nickname)
		if err != nil {
			return nil, err
		}
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), s.cost)
	if err != nil {
		return nil, fmt.Errorf("生成密码哈希: %w", err)
	}

	now := s.now().UTC().Truncate(time.Millisecond)
	u := &User{
		ID:        s.ids.Generate().Int64(),
		Username:  username,
		Nickname:  nickname,
		Status:    StatusActive,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.repo.Create(ctx, u, string(hash)); err != nil {
		if errors.Is(err, ErrUsernameTaken) {
			return nil, ErrUsernameTaken
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return u, nil
}

// Login 校验账号密码并创建登录态。
// 用户名维度限流在查询用户与校验密码前完成，对存在和不存在的用户名采用相同规则。
func (s *Service) Login(ctx context.Context, in LoginInput) (*LoginResult, error) {
	username, err := validateUsername(in.Username)
	if err != nil {
		return nil, err
	}
	if err := validatePassword(in.Password); err != nil {
		return nil, err
	}

	decision, err := s.limiter.Allow(ctx, auth.LoginUsernameKey(username), s.limits.LoginUsernameLimit)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !decision.Allowed {
		return nil, &RateLimitedError{RetryAfter: decision.RetryAfter}
	}

	u, hash, err := s.repo.FindByUsername(ctx, username)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// 与密码错误保持相同的处理路径与响应时间。
			_ = bcrypt.CompareHashAndPassword([]byte(dummyPasswordHash), []byte(in.Password))
			return nil, ErrInvalidCredentials
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)); err != nil {
		return nil, ErrInvalidCredentials
	}
	if u.Status != StatusActive {
		if u.Status == StatusDeleted {
			return nil, ErrInvalidCredentials
		}
		return nil, ErrAccountDisabled
	}

	token, err := s.signer.Issue(u.ID, u.AuthVersion)
	if err != nil {
		return nil, fmt.Errorf("签发 token: %w", err)
	}
	// session 与 JWT 使用同一个 exp，写入失败时不返回可用 Token。
	if err := s.sessions.Create(ctx, u.ID, token.JTI, token.ExpiresAt); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	remaining := token.ExpiresAt.Sub(s.now())
	if remaining <= 0 {
		return nil, errors.New("token 在写入 session 后已过期")
	}

	return &LoginResult{
		Token: token,
		User:  u,
		// 向下取整，保证不超过实际剩余有效期。
		ExpiresIn: int64(remaining / time.Second),
	}, nil
}

// Logout 撤销当前 Token 对应的 session。Key 已不存在时同样返回成功。
func (s *Service) Logout(ctx context.Context, identity auth.Identity) error {
	if err := s.sessions.Delete(ctx, identity.UserID, identity.JTI); err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

// Profile 返回当前用户资料。
func (s *Service) Profile(ctx context.Context, userID int64) (*User, error) {
	u, err := s.repo.FindByID(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return u, nil
}

// PublicProfile 返回公开用户主页的资料与统计。
// 已禁用账号与不存在账号统一返回 ErrNotFound，不对外暴露账号状态。
func (s *Service) PublicProfile(ctx context.Context, userID int64) (*PublicProfile, error) {
	p, err := s.repo.FindPublicByID(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if p.Status != StatusActive {
		return nil, ErrNotFound
	}
	return p, nil
}

// UpdateProfile 校验并更新当前用户的资料字段，返回更新后的资料。
func (s *Service) UpdateProfile(ctx context.Context, userID int64, patch ProfilePatch) (*User, error) {
	normalized := ProfilePatch{}

	if patch.Nickname != nil {
		nickname, err := validateNickname(*patch.Nickname)
		if err != nil {
			return nil, err
		}
		normalized.Nickname = &nickname
	}
	if patch.AvatarURL != nil {
		avatarURL, err := validateAvatarURL(*patch.AvatarURL)
		if err != nil {
			return nil, err
		}
		normalized.AvatarURL = &avatarURL
	}
	if patch.Bio != nil {
		bio, err := validateBio(*patch.Bio)
		if err != nil {
			return nil, err
		}
		normalized.Bio = &bio
	}
	if normalized.Empty() {
		return nil, invalid("至少需要提供一个可编辑字段")
	}

	u, err := s.repo.UpdateProfile(ctx, userID, normalized)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return u, nil
}
