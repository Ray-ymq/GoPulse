package search

import (
	"errors"
	"net"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/response"
)

// Handler 处理搜索与热搜词相关的 HTTP 请求。
type Handler struct {
	svc *Service
}

// NewHandler 创建搜索处理器。
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// SearchPosts 处理 GET /api/v1/search/posts。
func (h *Handler) SearchPosts(c *gin.Context) {
	page, err := h.svc.SearchPosts(c.Request.Context(), SearchInput{
		Query:  c.Query("q"),
		Cursor: c.Query("cursor"),
		Limit:  c.Query("limit"),
	}, subjectFromRequest(c))
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newPostPageResponse(page))
}

// SearchUsers 处理 GET /api/v1/search/users。
func (h *Handler) SearchUsers(c *gin.Context) {
	page, err := h.svc.SearchUsers(c.Request.Context(), SearchInput{
		Query:  c.Query("q"),
		Cursor: c.Query("cursor"),
		Limit:  c.Query("limit"),
	}, subjectFromRequest(c))
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newUserPageResponse(page))
}

// HotTerms 处理 GET /api/v1/search/hot。
func (h *Handler) HotTerms(c *gin.Context) {
	list, err := h.svc.HotTerms(c.Request.Context(), HotTermsInput{Limit: c.Query("limit")})
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newHotTermListResponse(list))
}

// subjectFromRequest 从可选鉴权结果与来源 IP 生成热搜词计数主体。
func subjectFromRequest(c *gin.Context) SearchSubject {
	if identity, ok := auth.IdentityFromContext(c.Request.Context()); ok && identity.UserID > 0 {
		return SearchSubject{UserID: identity.UserID}
	}
	clientIP := c.ClientIP()
	if ip := net.ParseIP(clientIP); ip != nil {
		clientIP = ip.String()
	}
	return SearchSubject{ClientIP: clientIP}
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
