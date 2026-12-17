package account

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/response"
)

const oauthCookieName = "gopulse_oauth"

// Handler 处理账号扩展接口。
type Handler struct {
	svc *Service
}

// NewHandler 创建账号扩展处理器。
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

type emailRequest struct {
	Email string `json:"email"`
}

type emailCodeRequest struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

type passwordResetRequest struct {
	Email       string `json:"email"`
	Code        string `json:"code"`
	NewPassword string `json:"new_password"`
}

type deleteRequest struct {
	Password *string `json:"password"`
	Code     *string `json:"code"`
}

type oauthExchangeRequest struct {
	Code string `json:"code"`
}

type qrScanRequest struct {
	ScanToken string `json:"scan_token"`
}

type qrConfirmRequest struct {
	ScanToken string `json:"scan_token"`
	Action    string `json:"action"`
}

type qrPollRequest struct {
	PollToken string `json:"poll_token"`
}

type qrCancelRequest struct {
	PollToken string `json:"poll_token"`
}

type loginData struct {
	AccessToken string  `json:"access_token"`
	TokenType   string  `json:"token_type"`
	ExpiresIn   int64   `json:"expires_in"`
	User        Profile `json:"user"`
}

func newLoginData(result *LoginResult) loginData {
	return loginData{
		AccessToken: result.Token,
		TokenType:   "Bearer",
		ExpiresIn:   result.ExpiresIn,
		User:        result.User,
	}
}

func readBody(c *gin.Context) ([]byte, error) {
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return nil, &ValidationError{Message: "读取请求体失败"}
	}
	return body, nil
}

func decodeJSON(c *gin.Context, dst any) error {
	body, err := readBody(c)
	if err != nil {
		return err
	}
	return decodeBody(body, dst)
}

func identity(c *gin.Context) (auth.Identity, bool) {
	id, ok := auth.IdentityFromContext(c.Request.Context())
	if !ok {
		response.Fail(c, response.ErrUnauthorized)
		return auth.Identity{}, false
	}
	return id, true
}

// Methods 处理 GET /auth/methods。
func (h *Handler) Methods(c *gin.Context) {
	response.OK(c, h.svc.Methods())
}

// RequestLoginCode 处理 POST /auth/login/code。
func (h *Handler) RequestLoginCode(c *gin.Context) {
	var req emailRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	if err := h.svc.RequestCode(c.Request.Context(), SceneLogin, req.Email, nil); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, nil)
}

// VerifyLoginCode 处理 POST /auth/login/code/verify。
func (h *Handler) VerifyLoginCode(c *gin.Context) {
	var req emailCodeRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	result, err := h.svc.LoginWithCode(c.Request.Context(), req.Email, req.Code)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.OK(c, newLoginData(result))
}

// RequestPasswordResetCode 处理 POST /auth/password-reset/code。
func (h *Handler) RequestPasswordResetCode(c *gin.Context) {
	var req emailRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	if err := h.svc.RequestCode(c.Request.Context(), ScenePasswordReset, req.Email, nil); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, nil)
}

// ResetPassword 处理 POST /auth/password-reset。
func (h *Handler) ResetPassword(c *gin.Context) {
	var req passwordResetRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	if err := h.svc.ResetPassword(c.Request.Context(), req.Email, req.Code, req.NewPassword); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, nil)
}

// RequestBindEmailCode 处理 POST /users/me/email/code。
func (h *Handler) RequestBindEmailCode(c *gin.Context) {
	id, ok := identity(c)
	if !ok {
		return
	}
	var req emailRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	if err := h.svc.RequestBindEmail(c.Request.Context(), id, req.Email); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, nil)
}

// BindEmail 处理 PUT /users/me/email。
func (h *Handler) BindEmail(c *gin.Context) {
	id, ok := identity(c)
	if !ok {
		return
	}
	var req emailCodeRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	if err := h.svc.ConfirmBindEmail(c.Request.Context(), id, req.Email, req.Code); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, nil)
}

// Security 处理 GET /users/me/security。
func (h *Handler) Security(c *gin.Context) {
	id, ok := identity(c)
	if !ok {
		return
	}
	info, err := h.svc.Security(c.Request.Context(), id.UserID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, info)
}

// RequestDeleteCode 处理 POST /users/me/deletion/code。
func (h *Handler) RequestDeleteCode(c *gin.Context) {
	id, ok := identity(c)
	if !ok {
		return
	}
	if err := h.svc.RequestDeleteCode(c.Request.Context(), id); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, nil)
}

// DeleteAccount 处理 POST /users/me/deletion。
func (h *Handler) DeleteAccount(c *gin.Context) {
	id, ok := identity(c)
	if !ok {
		return
	}
	var req deleteRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	if err := h.svc.DeleteAccount(c.Request.Context(), id, req.Password, req.Code); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, nil)
}

// UnbindIdentity 处理 DELETE /users/me/identities/:provider。
func (h *Handler) UnbindIdentity(c *gin.Context) {
	id, ok := identity(c)
	if !ok {
		return
	}
	if err := h.svc.UnbindIdentity(c.Request.Context(), id, c.Param("provider")); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, nil)
}

// OAuthStart 处理 POST /auth/oauth/:provider/start。
func (h *Handler) OAuthStart(c *gin.Context) {
	start, err := h.svc.StartOAuth(c.Request.Context(), c.Param("provider"), nil)
	if err != nil {
		h.fail(c, err)
		return
	}
	h.writeAuthorize(c, start)
}

// OAuthBindStart 处理 POST /auth/oauth/:provider/bind。
func (h *Handler) OAuthBindStart(c *gin.Context) {
	id, ok := identity(c)
	if !ok {
		return
	}
	start, err := h.svc.StartOAuth(c.Request.Context(), c.Param("provider"), &id)
	if err != nil {
		h.fail(c, err)
		return
	}
	h.writeAuthorize(c, start)
}

func (h *Handler) secureCookies() bool {
	return strings.HasPrefix(strings.ToLower(h.svc.cfg.Auth.WebBaseURL), "https://")
}

func (h *Handler) writeAuthorize(c *gin.Context, start *OAuthStart) {
	secure := h.secureCookies()
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(oauthCookieName, start.CookieValue, start.CookieMaxAge, "/api/v1/auth/oauth", "", secure, true)
	c.Header("Cache-Control", "no-store")
	response.OK(c, gin.H{"authorize_url": start.AuthorizeURL})
}

// OAuthCallback 处理 GET /auth/oauth/:provider/callback。
func (h *Handler) OAuthCallback(c *gin.Context) {
	provider := c.Param("provider")
	cookie, _ := c.Cookie(oauthCookieName)
	redirectURL, err := h.svc.HandleOAuthCallback(c.Request.Context(), provider,
		c.Query("error"), c.Query("code"), c.Query("state"), cookie)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Redirect(http.StatusFound, redirectURL)
}

// OAuthExchange 处理 POST /auth/oauth/exchange。
func (h *Handler) OAuthExchange(c *gin.Context) {
	var req oauthExchangeRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	cookie, _ := c.Cookie(oauthCookieName)
	result, err := h.svc.ExchangeOAuth(c.Request.Context(), req.Code, cookie)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(oauthCookieName, "", -1, "/api/v1/auth/oauth", "", h.secureCookies(), true)
	c.Header("Cache-Control", "no-store")
	response.OK(c, newLoginData(result))
}

// QRCreate 处理 POST /auth/qr。
func (h *Handler) QRCreate(c *gin.Context) {
	data, err := h.svc.CreateQR(c.Request.Context(), c.ClientIP(), c.GetHeader("User-Agent"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.OK(c, data)
}

// QRScan 处理 POST /auth/qr/:qrId/scan。
func (h *Handler) QRScan(c *gin.Context) {
	id, ok := identity(c)
	if !ok {
		return
	}
	var req qrScanRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	data, err := h.svc.ScanQR(c.Request.Context(), id, c.Param("qrId"), req.ScanToken)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, data)
}

// QRConfirm 处理 POST /auth/qr/:qrId/confirm。
func (h *Handler) QRConfirm(c *gin.Context) {
	id, ok := identity(c)
	if !ok {
		return
	}
	var req qrConfirmRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	if err := h.svc.ConfirmQR(c.Request.Context(), id, c.Param("qrId"), req.ScanToken, req.Action); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, nil)
}

// QRPollResponse 是扫码轮询响应。
type QRPollResponse struct {
	Status    string     `json:"status"`
	ExpiresIn int64      `json:"expires_in"`
	Login     *loginData `json:"login,omitempty"`
}

// QRPoll 处理 POST /auth/qr/:qrId/poll。
func (h *Handler) QRPoll(c *gin.Context) {
	var req qrPollRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	data, err := h.svc.PollQR(c.Request.Context(), c.Param("qrId"), req.PollToken)
	if err != nil {
		h.fail(c, err)
		return
	}
	out := QRPollResponse{Status: data.Status, ExpiresIn: data.ExpiresIn}
	if data.Login != nil {
		login := newLoginData(data.Login)
		out.Login = &login
		c.Header("Cache-Control", "no-store")
	}
	response.OK(c, out)
}

// QRCancel 处理 POST /auth/qr/:qrId/cancel。
func (h *Handler) QRCancel(c *gin.Context) {
	var req qrCancelRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	if err := h.svc.CancelQR(c.Request.Context(), c.Param("qrId"), req.PollToken); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, nil)
}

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
	case errors.Is(err, ErrInvalidCode):
		response.Fail(c, response.ErrBadRequest.WithMessage("验证码无效或已过期"))
	case errors.Is(err, ErrOAuthExchange):
		response.Fail(c, response.ErrBadRequest.WithMessage("登录凭证无效或已过期"))
	case errors.Is(err, ErrEmailTaken):
		response.Fail(c, response.ErrConflict.WithMessage("邮箱已被使用"))
	case errors.Is(err, ErrLastMethod):
		response.Fail(c, response.ErrConflict.WithMessage("不能解绑最后一个登录方式"))
	case errors.Is(err, ErrConflict):
		response.Fail(c, response.ErrConflict.WithMessage("账号状态已变化，请重试"))
	case errors.Is(err, ErrInvalidPassword):
		response.Fail(c, response.ErrForbidden.WithMessage("密码错误"))
	case errors.Is(err, ErrAccountDisabled):
		response.Fail(c, response.ErrForbidden.WithMessage("账号已被禁用"))
	case errors.Is(err, ErrTicketConflict):
		response.Fail(c, response.ErrConflict.WithMessage("二维码状态已变化"))
	case errors.Is(err, ErrTicketInvalid), errors.Is(err, ErrNotFound), errors.Is(err, ErrProviderDisabled), errors.Is(err, ErrIdentityConflict):
		response.Fail(c, response.ErrNotFound)
	case errors.Is(err, ErrInvalidState):
		response.Fail(c, response.ErrBadRequest.WithMessage("登录状态无效"))
	case errors.Is(err, ErrUnavailable):
		response.Fail(c, response.ErrUnavailable.WithCause(err))
	default:
		response.Fail(c, response.ErrInternal.WithCause(err))
	}
}
