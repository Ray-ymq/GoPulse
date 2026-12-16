package notification

import (
	"errors"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/response"
)

// Handler 处理通知相关的 HTTP 请求。
type Handler struct {
	svc *Service
}

// NewHandler 创建通知处理器。
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// List 处理 GET /api/v1/notifications。
func (h *Handler) List(c *gin.Context) {
	receiverID, ok := h.receiver(c)
	if !ok {
		return
	}

	page, err := h.svc.List(c.Request.Context(), receiverID, ListInput{
		Cursor: c.Query("cursor"),
		Limit:  c.Query("limit"),
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newPageResponse(*page))
}

// UnreadCount 处理 GET /api/v1/notifications/unread-count。
func (h *Handler) UnreadCount(c *gin.Context) {
	receiverID, ok := h.receiver(c)
	if !ok {
		return
	}

	count, err := h.svc.UnreadCount(c.Request.Context(), receiverID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, unreadCountResponse{UnreadCount: count})
}

// MarkRead 处理 POST /api/v1/notifications/:notificationId/read，幂等。
func (h *Handler) MarkRead(c *gin.Context) {
	receiverID, ok := h.receiver(c)
	if !ok {
		return
	}

	notificationID, err := parseNotificationID(c.Param("notificationId"))
	if err != nil {
		h.fail(c, err)
		return
	}
	if err := h.svc.MarkRead(c.Request.Context(), receiverID, notificationID); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, nil)
}

// MarkAllRead 处理 POST /api/v1/notifications/read-all，幂等。
func (h *Handler) MarkAllRead(c *gin.Context) {
	receiverID, ok := h.receiver(c)
	if !ok {
		return
	}

	updated, err := h.svc.MarkAllRead(c.Request.Context(), receiverID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, readAllResponse{UpdatedCount: updated})
}

// receiver 读取鉴权身份中的接收者 ID，失败时已写入响应。
// 接收者 ID 只来自鉴权上下文，不接受查询参数或请求体指定。
func (h *Handler) receiver(c *gin.Context) (int64, bool) {
	identity, ok := auth.IdentityFromContext(c.Request.Context())
	if !ok {
		response.Fail(c, response.ErrUnauthorized)
		return 0, false
	}
	return identity.UserID, true
}

// fail 把业务错误映射为统一的响应。
func (h *Handler) fail(c *gin.Context, err error) {
	var validation *ValidationError

	switch {
	case errors.As(err, &validation):
		response.Fail(c, response.ErrBadRequest.WithMessage(validation.Message))
	case errors.Is(err, ErrNotFound):
		// 不区分「不存在」与「别人的通知」。
		response.Fail(c, response.ErrNotFound.WithMessage("通知不存在"))
	case errors.Is(err, ErrUnavailable):
		response.Fail(c, response.ErrUnavailable.WithCause(err))
	default:
		response.Fail(c, response.ErrInternal.WithCause(err))
	}
}
