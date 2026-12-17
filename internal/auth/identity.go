// Package auth 提供 JWT 签发与校验、Redis session 存取、登录限流计数
// 以及鉴权通过后的调用者身份。
package auth

import "context"

// Identity 是鉴权通过后的调用者身份。
// 后续帖子、关注和互动模块统一通过 IdentityFromContext 读取。
type Identity struct {
	// UserID 是 Token 中的 sub，来自服务端签发的 JWT，不接受客户端指定。
	UserID int64
	// JTI 是当前 Token 的唯一标识，用于定位对应的 session。
	JTI string
	// AuthVersion 是 Token 中的 ver，用于在密码重置、邮箱变更或注销后使旧 Token 失效。
	AuthVersion uint64
}

type identityKey struct{}

// WithIdentity 将调用者身份写入上下文。
func WithIdentity(ctx context.Context, identity Identity) context.Context {
	return context.WithValue(ctx, identityKey{}, identity)
}

// IdentityFromContext 读取鉴权身份，未经过鉴权时返回 false。
func IdentityFromContext(ctx context.Context) (Identity, bool) {
	identity, ok := ctx.Value(identityKey{}).(Identity)
	return identity, ok
}
