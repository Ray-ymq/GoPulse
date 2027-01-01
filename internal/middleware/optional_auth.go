package middleware

import (
	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/viewer"
)

// OptionalAuthenticate 用于公开读接口：没有 Authorization 头时按匿名继续；
// 携带凭据时尝试完成与 Authenticate 相同的校验，成功则写入身份与浏览者 ID，
// 任何校验失败（Token 过期、session 不存在、账号不可用或依赖故障）都静默按匿名继续，
// 不阻断公开内容读取，也不改写客户端登录态。
func OptionalAuthenticate(signer *auth.Signer, sessions *auth.SessionStore, accounts AccountLookup) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.GetHeader("Authorization")
		if header == "" {
			c.Next()
			return
		}
		token, ok := bearerToken(header)
		if !ok {
			c.Next()
			return
		}
		identity, err := signer.Verify(token)
		if err != nil {
			c.Next()
			return
		}
		ctx := c.Request.Context()
		exists, err := sessions.Exists(ctx, identity.UserID, identity.JTI)
		if err != nil || !exists {
			c.Next()
			return
		}
		state, err := accounts.AccountState(ctx, identity.UserID)
		if err != nil || state.Status != 0 || state.AuthVersion != identity.AuthVersion {
			c.Next()
			return
		}
		ctx = auth.WithIdentity(ctx, identity)
		ctx = viewer.WithID(ctx, identity.UserID)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}
