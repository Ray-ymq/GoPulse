package middleware

import (
	"context"
	"errors"
	"strings"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/modules/user"
	"gopulse/internal/response"
)

// AccountLookup 查询账号状态，供鉴权中间件确认账号仍存在且未被禁用。
type AccountLookup interface {
	AccountState(ctx context.Context, userID int64) (user.AccountState, error)
}

// RequireToken 只校验 JWT，不访问 session 与账号状态，用于登出。
// 登出需要在 session 已不存在时仍能成功，因此不能复用完整鉴权链。
func RequireToken(signer *auth.Signer) gin.HandlerFunc {
	return func(c *gin.Context) {
		identity, ok := verifyBearer(c, signer)
		if !ok {
			return
		}
		c.Request = c.Request.WithContext(auth.WithIdentity(c.Request.Context(), identity))
		c.Next()
	}
}

// Authenticate 组合 JWT、session 与账号状态校验，任一步失败即终止处理链。
// Redis 不可用时返回 503，不会仅凭 JWT 放行，也不会重建 session。
func Authenticate(signer *auth.Signer, sessions *auth.SessionStore, accounts AccountLookup) gin.HandlerFunc {
	return func(c *gin.Context) {
		identity, ok := verifyBearer(c, signer)
		if !ok {
			return
		}

		ctx := c.Request.Context()
		exists, err := sessions.Exists(ctx, identity.UserID, identity.JTI)
		if err != nil {
			response.Abort(c, response.ErrUnavailable.WithCause(err))
			return
		}
		if !exists {
			response.Abort(c, response.ErrUnauthorized)
			return
		}

		state, err := accounts.AccountState(ctx, identity.UserID)
		switch {
		case errors.Is(err, user.ErrNotFound):
			response.Abort(c, response.ErrUnauthorized)
			return
		case err != nil:
			response.Abort(c, response.ErrUnavailable.WithCause(err))
			return
		case state.Status == user.StatusDeleted:
			response.Abort(c, response.ErrUnauthorized)
			return
		case state.Status != user.StatusActive:
			response.Abort(c, response.ErrForbidden)
			return
		case state.AuthVersion != identity.AuthVersion:
			response.Abort(c, response.ErrUnauthorized)
			return
		}

		c.Request = c.Request.WithContext(auth.WithIdentity(ctx, identity))
		c.Next()
	}
}

// verifyBearer 从 Authorization 头解析并校验 Token，失败时已写入响应。
func verifyBearer(c *gin.Context, signer *auth.Signer) (auth.Identity, bool) {
	token, ok := bearerToken(c.GetHeader("Authorization"))
	if !ok {
		response.Abort(c, response.ErrUnauthorized)
		return auth.Identity{}, false
	}
	identity, err := signer.Verify(token)
	if err != nil {
		response.Abort(c, response.ErrUnauthorized)
		return auth.Identity{}, false
	}
	return identity, true
}

// bearerToken 解析 Authorization: Bearer <token>。不支持从查询参数读取 Token。
func bearerToken(header string) (string, bool) {
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, " \t") {
		return "", false
	}
	return token, true
}
