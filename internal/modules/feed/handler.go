package feed

import (
	"errors"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/response"
)

// Handler 处理 Feed 相关的 HTTP 请求。
type Handler struct {
	svc *Service
}

// NewHandler 创建 Feed 处理器。
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// List 处理 GET /api/v1/feed。
func (h *Handler) List(c *gin.Context) {
	identity, ok := auth.IdentityFromContext(c.Request.Context())
	if !ok {
		response.Fail(c, response.ErrUnauthorized)
		return
	}

	page, err := h.svc.List(c.Request.Context(), identity.UserID, ListInput{
		Cursor: c.Query("cursor"),
		Limit:  c.Query("limit"),
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newPageResponse(*page))
}

func (h *Handler) fail(c *gin.Context, err error) {
	var validation *ValidationError

	switch {
	case errors.As(err, &validation):
		response.Fail(c, response.ErrBadRequest.WithMessage(validation.Message))
	case errors.Is(err, ErrUnavailable):
		response.Fail(c, response.ErrUnavailable.WithCause(err))
	default:
		response.Fail(c, response.ErrInternal.WithCause(err))
	}
}
