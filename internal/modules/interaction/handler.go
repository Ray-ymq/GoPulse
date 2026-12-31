package interaction

import (
	"errors"
	"io"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/response"
)

// Handler 处理点赞、收藏、评论与评论点赞相关的 HTTP 请求。
type Handler struct {
	svc *Service
}

// NewHandler 创建互动处理器。
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// Like 处理 PUT /api/v1/posts/:postId/like，幂等。
func (h *Handler) Like(c *gin.Context) {
	identity, postID, ok := h.resolve(c)
	if !ok {
		return
	}
	state, err := h.svc.Like(c.Request.Context(), identity.UserID, postID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newLikeStateResponse(*state))
}

// Unlike 处理 DELETE /api/v1/posts/:postId/like，幂等。
func (h *Handler) Unlike(c *gin.Context) {
	identity, postID, ok := h.resolve(c)
	if !ok {
		return
	}
	state, err := h.svc.Unlike(c.Request.Context(), identity.UserID, postID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newLikeStateResponse(*state))
}

// Collect 处理 PUT /api/v1/posts/:postId/collect，幂等。
func (h *Handler) Collect(c *gin.Context) {
	identity, postID, ok := h.resolve(c)
	if !ok {
		return
	}
	state, err := h.svc.Collect(c.Request.Context(), identity.UserID, postID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newCollectStateResponse(*state))
}

// Uncollect 处理 DELETE /api/v1/posts/:postId/collect，幂等。
func (h *Handler) Uncollect(c *gin.Context) {
	identity, postID, ok := h.resolve(c)
	if !ok {
		return
	}
	state, err := h.svc.Uncollect(c.Request.Context(), identity.UserID, postID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newCollectStateResponse(*state))
}

// CreateComment 处理 POST /api/v1/posts/:postId/comments。评论与回复都不幂等。
func (h *Handler) CreateComment(c *gin.Context) {
	_, postID, ok := h.resolve(c)
	if !ok {
		return
	}

	// 请求体已由 BodyLimit 有界读取并写回，这里只做解析。
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		h.fail(c, &ValidationError{Message: "读取请求体失败"})
		return
	}
	in, err := decodeCreateComment(body)
	if err != nil {
		h.fail(c, err)
		return
	}

	result, err := h.svc.CreateComment(c.Request.Context(), postID, in)
	if err != nil {
		h.failComment(c, err, in.ParentID != nil)
		return
	}
	response.OK(c, newCreateCommentResponse(*result))
}

// ListComments 处理 GET /api/v1/posts/:postId/comments，公开接口。
func (h *Handler) ListComments(c *gin.Context) {
	postID, err := parsePathID(c.Param("postId"), "postId")
	if err != nil {
		h.fail(c, err)
		return
	}

	page, err := h.svc.ListComments(c.Request.Context(), postID, pageInput(c))
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newCommentPageResponse(*page))
}

// ListReplies 处理 GET /api/v1/posts/:postId/comments/:commentId/replies，公开接口。
func (h *Handler) ListReplies(c *gin.Context) {
	postID, err := parsePathID(c.Param("postId"), "postId")
	if err != nil {
		h.fail(c, err)
		return
	}
	commentID, err := parsePathID(c.Param("commentId"), "commentId")
	if err != nil {
		h.fail(c, err)
		return
	}
	page, err := h.svc.ListReplies(c.Request.Context(), postID, commentID, pageInput(c))
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newCommentPageResponse(*page))
}

// LikeComment 处理 PUT /api/v1/comments/:commentId/like，幂等。
func (h *Handler) LikeComment(c *gin.Context) {
	if _, ok := h.identity(c); !ok {
		return
	}
	commentID, err := parsePathID(c.Param("commentId"), "commentId")
	if err != nil {
		h.fail(c, err)
		return
	}
	state, err := h.svc.LikeComment(c.Request.Context(), commentID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newLikeStateResponse(*state))
}

// UnlikeComment 处理 DELETE /api/v1/comments/:commentId/like，幂等。
func (h *Handler) UnlikeComment(c *gin.Context) {
	if _, ok := h.identity(c); !ok {
		return
	}
	commentID, err := parsePathID(c.Param("commentId"), "commentId")
	if err != nil {
		h.fail(c, err)
		return
	}
	state, err := h.svc.UnlikeComment(c.Request.Context(), commentID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newLikeStateResponse(*state))
}

// State 处理 GET /api/v1/posts/:postId/interaction，返回当前用户的点赞与收藏状态。
func (h *Handler) State(c *gin.Context) {
	identity, postID, ok := h.resolve(c)
	if !ok {
		return
	}
	state, err := h.svc.State(c.Request.Context(), identity.UserID, postID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newStateResponse(*state))
}

// LikedPosts 处理 GET /api/v1/users/me/likes，返回当前用户赞过的帖子。
func (h *Handler) LikedPosts(c *gin.Context) {
	identity, ok := h.identity(c)
	if !ok {
		return
	}
	page, err := h.svc.LikedPosts(c.Request.Context(), identity.UserID, pageInput(c))
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newPostPageResponse(*page))
}

// CollectedPosts 处理 GET /api/v1/users/me/collects，返回当前用户收藏的帖子。
func (h *Handler) CollectedPosts(c *gin.Context) {
	identity, ok := h.identity(c)
	if !ok {
		return
	}
	page, err := h.svc.CollectedPosts(c.Request.Context(), identity.UserID, pageInput(c))
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newPostPageResponse(*page))
}

// identity 读取鉴权身份，失败时已写入响应。
func (h *Handler) identity(c *gin.Context) (auth.Identity, bool) {
	identity, ok := auth.IdentityFromContext(c.Request.Context())
	if !ok {
		response.Fail(c, response.ErrUnauthorized)
		return auth.Identity{}, false
	}
	return identity, true
}

// resolve 读取鉴权身份与路径中的帖子 ID，失败时已写入响应。
func (h *Handler) resolve(c *gin.Context) (auth.Identity, int64, bool) {
	identity, ok := h.identity(c)
	if !ok {
		return auth.Identity{}, 0, false
	}
	postID, err := parsePathID(c.Param("postId"), "postId")
	if err != nil {
		h.fail(c, err)
		return auth.Identity{}, 0, false
	}
	return identity, postID, true
}

// pageInput 读取分页查询参数，空字符串由 service 按未提供处理。
func pageInput(c *gin.Context) ListInput {
	return ListInput{Cursor: c.Query("cursor"), Limit: c.Query("limit")}
}

// fail 把业务错误映射为统一的响应。
func (h *Handler) fail(c *gin.Context, err error) {
	h.failWith(c, err, "提交结果未知，请确认后再重试")
}

// failComment 与 fail 相同，但提交结果未知时额外提示评论或回复可能已创建：
// 发表评论不幂等，重试可能产生重复内容与重复通知。
func (h *Handler) failComment(c *gin.Context, err error, reply bool) {
	message := "提交结果未知，评论可能已创建，请确认后再重试"
	if reply {
		message = "提交结果未知，回复可能已创建，请确认后再重试"
	}
	h.failWith(c, err, message)
}

func (h *Handler) failWith(c *gin.Context, err error, uncertainMessage string) {
	var validation *ValidationError

	switch {
	case errors.As(err, &validation):
		response.Fail(c, response.ErrBadRequest.WithMessage(validation.Message))
	case errors.Is(err, ErrNotFound):
		response.Fail(c, response.ErrNotFound.WithMessage("帖子不存在"))
	case errors.Is(err, ErrCommentNotFound):
		response.Fail(c, response.ErrNotFound.WithMessage("评论不存在"))
	case errors.Is(err, ErrUserNotFound):
		response.Fail(c, response.ErrNotFound.WithMessage("用户不存在"))
	case errors.Is(err, ErrAccountUnauthorized):
		response.Fail(c, response.ErrUnauthorized)
	case errors.Is(err, ErrAccountForbidden):
		response.Fail(c, response.ErrForbidden.WithMessage("账号不可用或没有操作权限"))
	case errors.Is(err, ErrCommitUncertain):
		// 提交报错时结果可能未知，明确提示客户端重试前先确认。
		response.Fail(c, response.ErrUnavailable.WithMessage(uncertainMessage).WithCause(err))
	case errors.Is(err, ErrUnavailable):
		response.Fail(c, response.ErrUnavailable.WithCause(err))
	default:
		response.Fail(c, response.ErrInternal.WithCause(err))
	}
}
