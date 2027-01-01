package user

import (
	"errors"
	"io"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/response"
)

// Handler 处理账号相关的 HTTP 请求。
type Handler struct {
	svc *Service
}

// NewHandler 创建账号处理器。
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// Register 处理 POST /api/v1/auth/register。
func (h *Handler) Register(c *gin.Context) {
	body, err := readBody(c)
	if err != nil {
		h.fail(c, err)
		return
	}

	var req registerRequest
	if err := decodeBody(body, &req); err != nil {
		h.fail(c, err)
		return
	}

	u, err := h.svc.Register(c.Request.Context(), RegisterInput{
		Username: req.Username,
		Password: req.Password,
		Nickname: req.Nickname,
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newProfile(u))
}

// Login 处理 POST /api/v1/auth/login。
func (h *Handler) Login(c *gin.Context) {
	body, err := readBody(c)
	if err != nil {
		h.fail(c, err)
		return
	}

	var req loginRequest
	if err := decodeBody(body, &req); err != nil {
		h.fail(c, err)
		return
	}

	result, err := h.svc.Login(c.Request.Context(), LoginInput{
		Username: req.Username,
		Password: req.Password,
	})
	if err != nil {
		h.fail(c, err)
		return
	}

	response.OK(c, loginData{
		AccessToken: result.Token.Value,
		TokenType:   tokenType,
		ExpiresIn:   result.ExpiresIn,
		User:        newProfile(result.User),
	})
}

// Logout 处理 POST /api/v1/auth/logout，只撤销当前 Token 对应的 session。
func (h *Handler) Logout(c *gin.Context) {
	identity, ok := auth.IdentityFromContext(c.Request.Context())
	if !ok {
		response.Fail(c, response.ErrUnauthorized)
		return
	}
	if err := h.svc.Logout(c.Request.Context(), identity); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, nil)
}

// Me 处理 GET /api/v1/users/me。
func (h *Handler) Me(c *gin.Context) {
	identity, ok := auth.IdentityFromContext(c.Request.Context())
	if !ok {
		response.Fail(c, response.ErrUnauthorized)
		return
	}

	u, err := h.svc.Profile(c.Request.Context(), identity.UserID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newProfile(u))
}

// Profile 处理 GET /api/v1/users/:userId，返回公开用户资料与统计。
func (h *Handler) Profile(c *gin.Context) {
	userID, err := parseUserID(c.Param("userId"))
	if err != nil {
		h.fail(c, err)
		return
	}

	p, err := h.svc.PublicProfile(c.Request.Context(), userID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			response.Fail(c, response.ErrNotFound.WithMessage("用户不存在"))
			return
		}
		h.fail(c, err)
		return
	}
	response.OK(c, newPublicProfile(p))
}

// UpdateMe 处理 PATCH /api/v1/users/me。
func (h *Handler) UpdateMe(c *gin.Context) {
	identity, ok := auth.IdentityFromContext(c.Request.Context())
	if !ok {
		response.Fail(c, response.ErrUnauthorized)
		return
	}

	body, err := readBody(c)
	if err != nil {
		h.fail(c, err)
		return
	}

	patch, err := decodeProfilePatch(body)
	if err != nil {
		h.fail(c, err)
		return
	}

	u, err := h.svc.UpdateProfile(c.Request.Context(), identity.UserID, patch)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newProfile(u))
}

// readBody 读取已由 BodyLimit 有界读取并写回请求体的内容。
func readBody(c *gin.Context) ([]byte, error) {
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return nil, &ValidationError{Message: "读取请求体失败"}
	}
	return body, nil
}

// fail 把业务错误映射为统一的响应。
func (h *Handler) fail(c *gin.Context, err error) {
	var (
		validation *ValidationError
		limited    *RateLimitedError
	)

	switch {
	case errors.As(err, &validation):
		response.Fail(c, response.ErrBadRequest.WithMessage(validation.Message))
	case errors.As(err, &limited):
		response.SetRetryAfter(c, limited.RetryAfter)
		response.Fail(c, response.ErrTooMany)
	case errors.Is(err, ErrUsernameTaken):
		response.Fail(c, response.ErrConflict.WithMessage("用户名已存在"))
	case errors.Is(err, ErrInvalidCredentials):
		response.Fail(c, response.ErrUnauthorized.WithMessage("用户名或密码错误"))
	case errors.Is(err, ErrAccountDisabled):
		response.Fail(c, response.ErrForbidden.WithMessage("账号已被禁用"))
	case errors.Is(err, ErrNotFound):
		response.Fail(c, response.ErrUnauthorized)
	case errors.Is(err, ErrUnavailable):
		response.Fail(c, response.ErrUnavailable.WithCause(err))
	default:
		response.Fail(c, response.ErrInternal.WithCause(err))
	}
}
