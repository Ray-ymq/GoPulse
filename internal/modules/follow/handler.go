package follow

import (
	"errors"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/response"
)

// Handler 处理关注相关的 HTTP 请求。
type Handler struct {
	svc *Service
}

// NewHandler 创建关注处理器。
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// Follow 处理 PUT /api/v1/users/:userId/follow，幂等。
func (h *Handler) Follow(c *gin.Context) {
	identity, targetID, ok := h.resolve(c)
	if !ok {
		return
	}
	if err := h.svc.Follow(c.Request.Context(), identity.UserID, targetID); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, followState{Following: true})
}

// Unfollow 处理 DELETE /api/v1/users/:userId/follow，幂等。
func (h *Handler) Unfollow(c *gin.Context) {
	identity, targetID, ok := h.resolve(c)
	if !ok {
		return
	}
	if err := h.svc.Unfollow(c.Request.Context(), identity.UserID, targetID); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, followState{Following: false})
}

// Following 处理 GET /api/v1/users/:userId/follow，返回当前用户是否已关注目标用户。
func (h *Handler) Following(c *gin.Context) {
	identity, targetID, ok := h.resolve(c)
	if !ok {
		return
	}
	following, err := h.svc.Following(c.Request.Context(), identity.UserID, targetID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, followState{Following: following})
}

// resolve 读取鉴权身份与路径中的目标用户 ID，失败时已写入响应。
func (h *Handler) resolve(c *gin.Context) (auth.Identity, int64, bool) {
	identity, ok := auth.IdentityFromContext(c.Request.Context())
	if !ok {
		response.Fail(c, response.ErrUnauthorized)
		return auth.Identity{}, 0, false
	}

	targetID, err := parsePathID(c.Param("userId"))
	if err != nil {
		h.fail(c, err)
		return auth.Identity{}, 0, false
	}
	return identity, targetID, true
}

// fail 把业务错误映射为统一的响应。
func (h *Handler) fail(c *gin.Context, err error) {
	var validation *ValidationError

	switch {
	case errors.As(err, &validation):
		response.Fail(c, response.ErrBadRequest.WithMessage(validation.Message))
	case errors.Is(err, ErrNotFound):
		response.Fail(c, response.ErrNotFound.WithMessage("用户不存在"))
	case errors.Is(err, ErrUnavailable):
		response.Fail(c, response.ErrUnavailable.WithCause(err))
	default:
		response.Fail(c, response.ErrInternal.WithCause(err))
	}
}

// followState 是关注与取关的成功响应，本次不返回计数。
type followState struct {
	Following bool `json:"following"`
}
