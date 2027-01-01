package post

import (
	"errors"
	"io"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/response"
)

// Handler 处理帖子相关的 HTTP 请求。
type Handler struct {
	svc *Service
}

// NewHandler 创建帖子处理器。
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// Create 处理 POST /api/v1/posts。
func (h *Handler) Create(c *gin.Context) {
	identity, ok := auth.IdentityFromContext(c.Request.Context())
	if !ok {
		response.Fail(c, response.ErrUnauthorized)
		return
	}

	// 请求体已由 BodyLimit 有界读取并写回，这里只做解析。
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		h.fail(c, &ValidationError{Message: "读取请求体失败"})
		return
	}

	in, err := decodeCreatePost(body)
	if err != nil {
		h.fail(c, err)
		return
	}

	item, err := h.svc.Create(c.Request.Context(), identity, in)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, NewItemResponse(*item))
}

// Update 处理 PATCH /api/v1/posts/:postId。
func (h *Handler) Update(c *gin.Context) {
	postID, err := parsePathID(c.Param("postId"), "postId")
	if err != nil {
		h.fail(c, err)
		return
	}
	identity, ok := auth.IdentityFromContext(c.Request.Context())
	if !ok {
		response.Fail(c, response.ErrUnauthorized)
		return
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		h.fail(c, &ValidationError{Message: "读取请求体失败"})
		return
	}
	in, err := decodeUpdatePost(body)
	if err != nil {
		h.fail(c, err)
		return
	}
	item, err := h.svc.Update(c.Request.Context(), identity, postID, in)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, NewItemResponse(*item))
}

// Delete 处理 DELETE /api/v1/posts/:postId。
func (h *Handler) Delete(c *gin.Context) {
	postID, err := parsePathID(c.Param("postId"), "postId")
	if err != nil {
		h.fail(c, err)
		return
	}
	identity, ok := auth.IdentityFromContext(c.Request.Context())
	if !ok {
		response.Fail(c, response.ErrUnauthorized)
		return
	}
	if err := h.svc.Delete(c.Request.Context(), identity, postID); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, struct {
		Deleted bool `json:"deleted"`
	}{Deleted: true})
}

// Get 处理 GET /api/v1/posts/:postId。
func (h *Handler) Get(c *gin.Context) {
	postID, err := parsePathID(c.Param("postId"), "postId")
	if err != nil {
		h.fail(c, err)
		return
	}

	item, err := h.svc.Get(c.Request.Context(), postID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, NewItemResponse(*item))
}

// List 处理 GET /api/v1/posts。
func (h *Handler) List(c *gin.Context) {
	page, err := h.svc.List(c.Request.Context(), pageInput(c))
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newPageResponse(*page))
}

// ListByAuthor 处理 GET /api/v1/users/:userId/posts。
func (h *Handler) ListByAuthor(c *gin.Context) {
	userID, err := parsePathID(c.Param("userId"), "userId")
	if err != nil {
		h.fail(c, err)
		return
	}

	page, err := h.svc.ListByAuthor(c.Request.Context(), userID, pageInput(c))
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newPageResponse(*page))
}

// pageInput 读取分页查询参数，空字符串由 service 按未提供处理。
func pageInput(c *gin.Context) ListInput {
	return ListInput{Cursor: c.Query("cursor"), Limit: c.Query("limit")}
}

// fail 把业务错误映射为统一的响应。
func (h *Handler) fail(c *gin.Context, err error) {
	var validation *ValidationError

	switch {
	case errors.As(err, &validation):
		response.Fail(c, response.ErrBadRequest.WithMessage(validation.Message))
	case errors.Is(err, ErrNotFound):
		response.Fail(c, response.ErrNotFound.WithMessage("帖子不存在"))
	case errors.Is(err, ErrUserNotFound):
		response.Fail(c, response.ErrNotFound.WithMessage("用户不存在"))
	case errors.Is(err, ErrForbidden):
		response.Fail(c, response.ErrForbidden.WithMessage("只有作者可以操作该帖子"))
	case errors.Is(err, ErrAccountChanged):
		response.Fail(c, response.ErrUnauthorized)
	case errors.Is(err, ErrAccountDisabled):
		response.Fail(c, response.ErrForbidden.WithMessage("账号已被禁用"))
	case errors.Is(err, ErrCommitUncertain):
		// 提交报错时结果可能未知，明确提示客户端重试前先确认。
		response.Fail(c, response.ErrUnavailable.WithMessage("提交结果未知，请确认后再重试").WithCause(err))
	case errors.Is(err, ErrUnavailable):
		response.Fail(c, response.ErrUnavailable.WithCause(err))
	default:
		response.Fail(c, response.ErrInternal.WithCause(err))
	}
}
