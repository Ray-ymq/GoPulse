package user

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/bwmarrin/snowflake"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"gopulse/internal/auth"
	"gopulse/internal/config"
)

// fakeRepo 是 AccountStore 的内存实现，用于隔离 MySQL。
type fakeRepo struct {
	mu        sync.Mutex
	byName    map[string]*storedUser
	byID      map[int64]*storedUser
	public    map[int64]PublicProfile
	createErr error
	findErr   error
}

type storedUser struct {
	user User
	hash string
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		byName: map[string]*storedUser{},
		byID:   map[int64]*storedUser{},
		public: map[int64]PublicProfile{},
	}
}

func (f *fakeRepo) Create(_ context.Context, u *User, passwordHash string) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.byName[u.Username]; ok {
		return ErrUsernameTaken
	}
	stored := &storedUser{user: *u, hash: passwordHash}
	f.byName[u.Username] = stored
	f.byID[u.ID] = stored
	return nil
}

func (f *fakeRepo) FindByUsername(_ context.Context, username string) (*User, string, error) {
	if f.findErr != nil {
		return nil, "", f.findErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	stored, ok := f.byName[username]
	if !ok {
		return nil, "", ErrNotFound
	}
	u := stored.user
	return &u, stored.hash, nil
}

func (f *fakeRepo) FindByID(_ context.Context, userID int64) (*User, error) {
	if f.findErr != nil {
		return nil, f.findErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	stored, ok := f.byID[userID]
	if !ok {
		return nil, ErrNotFound
	}
	u := stored.user
	return &u, nil
}

func (f *fakeRepo) FindPublicByID(_ context.Context, userID int64) (*PublicProfile, error) {
	if f.findErr != nil {
		return nil, f.findErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	stored, ok := f.byID[userID]
	if !ok {
		return nil, ErrNotFound
	}
	p := &PublicProfile{User: stored.user}
	if extra, ok := f.public[userID]; ok {
		p.PostCount = extra.PostCount
		p.FollowingCount = extra.FollowingCount
		p.FollowerCount = extra.FollowerCount
	}
	return p, nil
}

func (f *fakeRepo) UpdateProfile(_ context.Context, userID int64, patch ProfilePatch) (*User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	stored, ok := f.byID[userID]
	if !ok {
		return nil, ErrNotFound
	}
	if patch.Nickname != nil {
		stored.user.Nickname = *patch.Nickname
	}
	if patch.AvatarURL != nil {
		stored.user.AvatarURL = *patch.AvatarURL
	}
	if patch.Bio != nil {
		stored.user.Bio = *patch.Bio
	}
	u := stored.user
	return &u, nil
}

type testEnv struct {
	svc      *Service
	repo     *fakeRepo
	redis    *miniredis.Miniredis
	client   *redis.Client
	limits   config.RateLimitConfig
	signer   *auth.Signer
	sessions *auth.SessionStore
}

func newTestEnv(t *testing.T, mutate ...func(*Options)) *testEnv {
	t.Helper()

	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	node, err := snowflake.NewNode(1)
	if err != nil {
		t.Fatalf("创建雪花节点失败: %v", err)
	}

	limits := config.RateLimitConfig{
		Window:             time.Minute,
		RegisterIPLimit:    5,
		LoginIPLimit:       30,
		LoginUsernameLimit: 10,
	}
	signer := auth.NewSigner(config.AuthConfig{
		JWTSecret: strings.Repeat("s", config.MinJWTSecretBytes),
		JWTIssuer: "gopulse-test",
		TokenTTL:  time.Hour,
	})

	repo := newFakeRepo()
	opts := Options{
		Repo:       repo,
		IDs:        node,
		Signer:     signer,
		Sessions:   auth.NewSessionStore(client),
		Limiter:    auth.NewRateLimiter(client, limits.Window),
		Limits:     limits,
		BcryptCost: bcrypt.MinCost,
	}
	for _, fn := range mutate {
		fn(&opts)
	}

	return &testEnv{
		svc:      NewService(opts),
		repo:     repo,
		redis:    server,
		client:   client,
		limits:   opts.Limits,
		signer:   opts.Signer,
		sessions: opts.Sessions,
	}
}

func strPtr(v string) *string { return &v }

func TestRegisterStoresBcryptHashOnly(t *testing.T) {
	env := newTestEnv(t)

	u, err := env.svc.Register(context.Background(), RegisterInput{
		Username: "  Alice_01 ",
		Password: "  pass word  ",
	})
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	if u.Username != "alice_01" {
		t.Errorf("用户名 = %q, want alice_01（应去空白并转小写）", u.Username)
	}
	if u.Nickname != "alice_01" {
		t.Errorf("昵称 = %q, want alice_01（省略时使用用户名）", u.Nickname)
	}
	if u.ID <= 0 {
		t.Errorf("用户 ID = %d，应为雪花 ID", u.ID)
	}

	stored, ok := env.repo.byName["alice_01"]
	if !ok {
		t.Fatal("账号未写入存储")
	}
	if stored.hash == "  pass word  " || strings.Contains(stored.hash, "pass word") {
		t.Fatal("不得保存明文密码")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(stored.hash), []byte("  pass word  ")); err != nil {
		t.Errorf("密码中的空白不应被改写: %v", err)
	}
}

func TestRegisterUsesProvidedNickname(t *testing.T) {
	env := newTestEnv(t)

	u, err := env.svc.Register(context.Background(), RegisterInput{
		Username: "bob",
		Password: "12345678",
		Nickname: strPtr("  小明  "),
	})
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	if u.Nickname != "小明" {
		t.Errorf("昵称 = %q, want 小明", u.Nickname)
	}
}

func TestRegisterValidation(t *testing.T) {
	cases := []struct {
		name  string
		input RegisterInput
	}{
		{"用户名过短", RegisterInput{Username: "ab", Password: "12345678"}},
		{"用户名过长", RegisterInput{Username: strings.Repeat("a", 33), Password: "12345678"}},
		{"用户名含非法字符", RegisterInput{Username: "alice-01", Password: "12345678"}},
		{"用户名为空", RegisterInput{Username: "   ", Password: "12345678"}},
		{"密码过短", RegisterInput{Username: "alice", Password: "1234567"}},
		{"密码超过 72 字节", RegisterInput{Username: "alice", Password: strings.Repeat("p", 73)}},
		{"昵称为空", RegisterInput{Username: "alice", Password: "12345678", Nickname: strPtr("   ")}},
		{"昵称过长", RegisterInput{Username: "alice", Password: "12345678", Nickname: strPtr(strings.Repeat("名", 33))}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			_, err := env.svc.Register(context.Background(), tc.input)

			var validation *ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("错误应为 ValidationError，实际为 %v", err)
			}
			if len(env.repo.byName) != 0 {
				t.Fatal("参数错误时不应写入账号")
			}
		})
	}
}

func TestRegisterAcceptsMaxLengthPassword(t *testing.T) {
	env := newTestEnv(t)
	password := strings.Repeat("密", 24) // 72 字节
	if _, err := env.svc.Register(context.Background(), RegisterInput{Username: "carol", Password: password}); err != nil {
		t.Fatalf("72 字节密码应被接受: %v", err)
	}
}

func TestRegisterRejectsDuplicateUsername(t *testing.T) {
	env := newTestEnv(t)
	input := RegisterInput{Username: "dave", Password: "12345678"}

	if _, err := env.svc.Register(context.Background(), input); err != nil {
		t.Fatalf("首次注册失败: %v", err)
	}
	// 大小写与首尾空白变体归一化后同样冲突。
	input.Username = " Dave "
	_, err := env.svc.Register(context.Background(), input)
	if !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("重复注册应返回 ErrUsernameTaken，实际为 %v", err)
	}
}

func TestRegisterMapsRepositoryFailure(t *testing.T) {
	env := newTestEnv(t)
	env.repo.createErr = errors.New("connection refused")

	_, err := env.svc.Register(context.Background(), RegisterInput{Username: "erin", Password: "12345678"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("依赖失败应返回 ErrUnavailable，实际为 %v", err)
	}
}

func TestLoginCreatesSession(t *testing.T) {
	env := newTestEnv(t)
	if _, err := env.svc.Register(context.Background(), RegisterInput{Username: "frank", Password: "12345678"}); err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	result, err := env.svc.Login(context.Background(), LoginInput{Username: " Frank ", Password: "12345678"})
	if err != nil {
		t.Fatalf("登录失败: %v", err)
	}
	if result.Token.Value == "" {
		t.Fatal("登录成功应返回 Token")
	}
	if result.ExpiresIn <= 0 || result.ExpiresIn > int64(time.Hour/time.Second) {
		t.Errorf("expires_in = %d，应在 (0, 3600] 内", result.ExpiresIn)
	}

	exists, err := env.sessions.Exists(context.Background(), result.User.ID, result.Token.JTI)
	if err != nil {
		t.Fatalf("读取 session 失败: %v", err)
	}
	if !exists {
		t.Fatal("登录后应存在对应 session")
	}

	key := auth.SessionKey(result.User.ID, result.Token.JTI)
	if ttl := env.redis.TTL(key); ttl <= 0 || ttl > time.Hour {
		t.Errorf("session TTL = %s，应与 exp 一致", ttl)
	}

	identity, err := env.signer.Verify(result.Token.Value)
	if err != nil {
		t.Fatalf("Token 校验失败: %v", err)
	}
	if identity.UserID != result.User.ID || identity.JTI != result.Token.JTI {
		t.Error("Token 中的 sub/jti 与登录结果不一致")
	}
}

func TestLoginUsesSameErrorForUnknownUserAndWrongPassword(t *testing.T) {
	env := newTestEnv(t)
	if _, err := env.svc.Register(context.Background(), RegisterInput{Username: "grace", Password: "12345678"}); err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	wrongPassword, err := env.svc.Login(context.Background(), LoginInput{Username: "grace", Password: "87654321"})
	if !errors.Is(err, ErrInvalidCredentials) || wrongPassword != nil {
		t.Fatalf("密码错误应返回 ErrInvalidCredentials，实际为 %v", err)
	}

	unknownUser, err := env.svc.Login(context.Background(), LoginInput{Username: "nobody", Password: "12345678"})
	if !errors.Is(err, ErrInvalidCredentials) || unknownUser != nil {
		t.Fatalf("用户不存在应返回 ErrInvalidCredentials，实际为 %v", err)
	}
}

func TestLoginRejectsDisabledAccount(t *testing.T) {
	env := newTestEnv(t)
	u, err := env.svc.Register(context.Background(), RegisterInput{Username: "heidi", Password: "12345678"})
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	env.repo.byID[u.ID].user.Status = StatusDisabled

	_, err = env.svc.Login(context.Background(), LoginInput{Username: "heidi", Password: "12345678"})
	if !errors.Is(err, ErrAccountDisabled) {
		t.Fatalf("账号禁用应返回 ErrAccountDisabled，实际为 %v", err)
	}
	for _, key := range env.redis.Keys() {
		if strings.HasPrefix(key, "session:") {
			t.Errorf("账号禁用时不应创建 session，实际存在 %s", key)
		}
	}
}

func TestLoginRateLimitsUsernameAcrossVariants(t *testing.T) {
	env := newTestEnv(t, func(o *Options) { o.Limits.LoginUsernameLimit = 2 })

	ctx := context.Background()
	for _, username := range []string{"ivan", " IVAN "} {
		if _, err := env.svc.Login(ctx, LoginInput{Username: username, Password: "12345678"}); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("%q 首次登录应返回凭据错误，实际为 %v", username, err)
		}
	}

	_, err := env.svc.Login(ctx, LoginInput{Username: "Ivan", Password: "12345678"})
	var limited *RateLimitedError
	if !errors.As(err, &limited) {
		t.Fatalf("超过用户名配额应返回 RateLimitedError，实际为 %v", err)
	}
	if limited.RetryAfter <= 0 || limited.RetryAfter > time.Minute {
		t.Errorf("RetryAfter = %s，应在 (0, 1m] 内", limited.RetryAfter)
	}
}

func TestLoginRateLimitsUnknownUsername(t *testing.T) {
	env := newTestEnv(t, func(o *Options) { o.Limits.LoginUsernameLimit = 1 })
	ctx := context.Background()

	if _, err := env.svc.Login(ctx, LoginInput{Username: "ghost", Password: "12345678"}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("首次请求应返回凭据错误，实际为 %v", err)
	}
	_, err := env.svc.Login(ctx, LoginInput{Username: "ghost", Password: "12345678"})
	var limited *RateLimitedError
	if !errors.As(err, &limited) {
		t.Fatalf("不存在的用户名同样应被限流，实际为 %v", err)
	}
}

func TestLoginReportsUnavailableLimiter(t *testing.T) {
	env := newTestEnv(t)
	_ = env.client.Close()

	_, err := env.svc.Login(context.Background(), LoginInput{Username: "judy", Password: "12345678"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("限流不可用应返回 ErrUnavailable，实际为 %v", err)
	}
}

func TestLoginReportsUnavailableSessionStore(t *testing.T) {
	env := newTestEnv(t)
	if _, err := env.svc.Register(context.Background(), RegisterInput{Username: "ken", Password: "12345678"}); err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	_ = env.client.Close()

	result, err := env.svc.Login(context.Background(), LoginInput{Username: "ken", Password: "12345678"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("session 写入失败应返回 ErrUnavailable，实际为 %v", err)
	}
	if result != nil {
		t.Fatal("session 写入失败时不得返回 Token")
	}
}

func TestLogoutRemovesOnlyCurrentSession(t *testing.T) {
	env := newTestEnv(t)
	if _, err := env.svc.Register(context.Background(), RegisterInput{Username: "laura", Password: "12345678"}); err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	ctx := context.Background()

	first, err := env.svc.Login(ctx, LoginInput{Username: "laura", Password: "12345678"})
	if err != nil {
		t.Fatalf("首次登录失败: %v", err)
	}
	second, err := env.svc.Login(ctx, LoginInput{Username: "laura", Password: "12345678"})
	if err != nil {
		t.Fatalf("第二次登录失败: %v", err)
	}

	if err := env.svc.Logout(ctx, auth.Identity{UserID: first.User.ID, JTI: first.Token.JTI}); err != nil {
		t.Fatalf("登出失败: %v", err)
	}

	exists, err := env.sessions.Exists(ctx, first.User.ID, first.Token.JTI)
	if err != nil {
		t.Fatalf("读取 session 失败: %v", err)
	}
	if exists {
		t.Error("登出后当前 session 应不存在")
	}
	exists, err = env.sessions.Exists(ctx, second.User.ID, second.Token.JTI)
	if err != nil {
		t.Fatalf("读取 session 失败: %v", err)
	}
	if !exists {
		t.Error("其他 Token 的 session 不应受影响")
	}

	// 重复登出仍应成功。
	if err := env.svc.Logout(ctx, auth.Identity{UserID: first.User.ID, JTI: first.Token.JTI}); err != nil {
		t.Fatalf("重复登出应成功: %v", err)
	}
}

func TestUpdateProfileAppliesPartialPatch(t *testing.T) {
	env := newTestEnv(t)
	u, err := env.svc.Register(context.Background(), RegisterInput{Username: "mike", Password: "12345678"})
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	ctx := context.Background()

	updated, err := env.svc.UpdateProfile(ctx, u.ID, ProfilePatch{Nickname: strPtr(" 麦克 ")})
	if err != nil {
		t.Fatalf("更新昵称失败: %v", err)
	}
	if updated.Nickname != "麦克" {
		t.Errorf("昵称 = %q, want 麦克", updated.Nickname)
	}
	if updated.Bio != "" || updated.AvatarURL != "" {
		t.Error("未提供的字段应保持原值")
	}

	updated, err = env.svc.UpdateProfile(ctx, u.ID, ProfilePatch{
		AvatarURL: strPtr("https://example.com/a.png"),
		Bio:       strPtr("你好"),
	})
	if err != nil {
		t.Fatalf("更新头像与简介失败: %v", err)
	}
	if updated.Nickname != "麦克" {
		t.Errorf("昵称应保持不变，实际为 %q", updated.Nickname)
	}
	if updated.AvatarURL != "https://example.com/a.png" || updated.Bio != "你好" {
		t.Errorf("资料未更新: %+v", updated)
	}

	// 清空头像与简介。
	updated, err = env.svc.UpdateProfile(ctx, u.ID, ProfilePatch{
		AvatarURL: strPtr(""),
		Bio:       strPtr(""),
	})
	if err != nil {
		t.Fatalf("清空失败: %v", err)
	}
	if updated.AvatarURL != "" || updated.Bio != "" {
		t.Errorf("头像与简介应被清空: %+v", updated)
	}

	// 提交与原值相同的资料也应成功。
	if _, err := env.svc.UpdateProfile(ctx, u.ID, ProfilePatch{Nickname: strPtr("麦克")}); err != nil {
		t.Fatalf("提交原值应成功: %v", err)
	}
}

func TestUpdateProfileValidation(t *testing.T) {
	env := newTestEnv(t)
	u, err := env.svc.Register(context.Background(), RegisterInput{Username: "nina", Password: "12345678"})
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	cases := []struct {
		name  string
		patch ProfilePatch
	}{
		{"空昵称", ProfilePatch{Nickname: strPtr("   ")}},
		{"昵称过长", ProfilePatch{Nickname: strPtr(strings.Repeat("名", 33))}},
		{"头像非绝对地址", ProfilePatch{AvatarURL: strPtr("/a.png")}},
		{"头像协议非法", ProfilePatch{AvatarURL: strPtr("ftp://example.com/a.png")}},
		{"头像缺少主机", ProfilePatch{AvatarURL: strPtr("https:///a.png")}},
		{"头像只有端口", ProfilePatch{AvatarURL: strPtr("https://:443/a.png")}},
		{"头像只有用户信息和端口", ProfilePatch{AvatarURL: strPtr("http://user@:80/a.png")}},
		{"头像过长", ProfilePatch{AvatarURL: strPtr("https://example.com/" + strings.Repeat("a", 250))}},
		{"简介过长", ProfilePatch{Bio: strPtr(strings.Repeat("字", 256))}},
		{"没有可编辑字段", ProfilePatch{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := env.svc.UpdateProfile(context.Background(), u.ID, tc.patch)
			var validation *ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("错误应为 ValidationError，实际为 %v", err)
			}
		})
	}
}

func TestProfileReturnsNotFound(t *testing.T) {
	env := newTestEnv(t)
	_, err := env.svc.Profile(context.Background(), 404)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("错误应为 ErrNotFound，实际为 %v", err)
	}
}

func TestPublicProfileReturnsStats(t *testing.T) {
	env := newTestEnv(t)
	u, err := env.svc.Register(context.Background(), RegisterInput{Username: "public_user", Password: "12345678"})
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	env.repo.mu.Lock()
	env.repo.public[u.ID] = PublicProfile{PostCount: 2, FollowingCount: 1, FollowerCount: 3}
	env.repo.mu.Unlock()

	p, err := env.svc.PublicProfile(context.Background(), u.ID)
	if err != nil {
		t.Fatalf("查询公开资料失败: %v", err)
	}
	if p.Username != u.Username || p.Nickname != u.Nickname {
		t.Errorf("公开资料与注册资料不一致: %+v", p)
	}
	if p.PostCount != 2 || p.FollowingCount != 1 || p.FollowerCount != 3 {
		t.Errorf("统计 = %d/%d/%d, want 2/1/3", p.PostCount, p.FollowingCount, p.FollowerCount)
	}
}

func TestPublicProfileHidesDisabledAndMissing(t *testing.T) {
	env := newTestEnv(t)
	u, err := env.svc.Register(context.Background(), RegisterInput{Username: "public_user", Password: "12345678"})
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	env.repo.mu.Lock()
	env.repo.byID[u.ID].user.Status = StatusDisabled
	env.repo.mu.Unlock()

	if _, err := env.svc.PublicProfile(context.Background(), u.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("已禁用账号应返回 ErrNotFound，实际为 %v", err)
	}
	if _, err := env.svc.PublicProfile(context.Background(), 404); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在账号应返回 ErrNotFound，实际为 %v", err)
	}
}

func TestPublicProfileMapsStoreFailure(t *testing.T) {
	env := newTestEnv(t)
	env.repo.findErr = errors.New("connection refused")

	if _, err := env.svc.PublicProfile(context.Background(), 1); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("依赖失败应返回 ErrUnavailable，实际为 %v", err)
	}
}

func TestDecodeProfilePatchDistinguishesNullAndMissing(t *testing.T) {
	patch, err := decodeProfilePatch([]byte(`{"bio":"hi"}`))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if patch.Nickname != nil || patch.AvatarURL != nil {
		t.Error("未提供的字段应为 nil")
	}
	if patch.Bio == nil || *patch.Bio != "hi" {
		t.Errorf("bio = %v, want hi", patch.Bio)
	}

	// 空字符串表示清空，与未提供不同。
	patch, err = decodeProfilePatch([]byte(`{"avatar_url":""}`))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if patch.AvatarURL == nil || *patch.AvatarURL != "" {
		t.Error("空字符串应被识别为清空")
	}

	invalidBodies := map[string]string{
		"null 字段":    `{"nickname":null}`,
		"类型错误":       `{"nickname":123}`,
		"未定义字段":      `{"username":"other"}`,
		"空对象":        `{}`,
		"数组":         `[1,2]`,
		"空请求体":       ``,
		"多个 JSON 对象": `{"bio":"a"}{"bio":"b"}`,
		"尾随内容":       `{"bio":"a"} trailing`,
	}
	for name, body := range invalidBodies {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeProfilePatch([]byte(body)); err == nil {
				t.Fatal("应返回参数错误")
			}
		})
	}
}
