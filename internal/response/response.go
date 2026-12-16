// Package response 定义统一的 HTTP 响应结构与业务错误码。
package response

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// 业务错误码：前三位与 HTTP 状态码对齐，后两位区分具体错误。
const (
	CodeOK           = 0
	CodeBadRequest   = 40001
	CodeUnauthorized = 40101
	CodeForbidden    = 40301
	CodeNotFound     = 40401
	CodeMethod       = 40501
	CodeConflict     = 40901
	CodeTooLarge     = 41301
	CodeTooMany      = 42901
	CodeInternal     = 50001
	CodeUnavailable  = 50301
)

const requestIDKey = "request_id"

// HeaderRetryAfter 是限流响应中返回窗口剩余时间的响应头。
const HeaderRetryAfter = "Retry-After"

// Envelope 是所有接口的统一响应体。
type Envelope struct {
	Code      int    `json:"code"`
	Message   string `json:"message"`
	Data      any    `json:"data,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// Error 是可映射为 HTTP 响应的业务错误。
type Error struct {
	Code    int
	Message string
	Status  int
	Data    any
	Cause   error
}

// Error 实现 error 接口。
func (e *Error) Error() string {
	if e.Cause != nil {
		return e.Message + ": " + e.Cause.Error()
	}
	return e.Message
}

// Unwrap 暴露底层错误，便于 errors.Is/As 判断。
func (e *Error) Unwrap() error { return e.Cause }

// WithData 返回携带附加数据的副本，避免修改共享错误实例。
func (e *Error) WithData(data any) *Error {
	clone := *e
	clone.Data = data
	return &clone
}

// WithCause 返回携带底层错误的副本。
func (e *Error) WithCause(err error) *Error {
	clone := *e
	clone.Cause = err
	return &clone
}

// WithMessage 返回替换对外文案的副本，用于在保留错误码的前提下给出具体原因。
func (e *Error) WithMessage(message string) *Error {
	clone := *e
	clone.Message = message
	return &clone
}

// 预定义错误。
var (
	ErrBadRequest   = &Error{Code: CodeBadRequest, Message: "请求参数错误", Status: http.StatusBadRequest}
	ErrUnauthorized = &Error{Code: CodeUnauthorized, Message: "未登录或登录已过期", Status: http.StatusUnauthorized}
	ErrForbidden    = &Error{Code: CodeForbidden, Message: "没有访问权限", Status: http.StatusForbidden}
	ErrNotFound     = &Error{Code: CodeNotFound, Message: "资源不存在", Status: http.StatusNotFound}
	ErrMethod       = &Error{Code: CodeMethod, Message: "请求方法不被支持", Status: http.StatusMethodNotAllowed}
	ErrConflict     = &Error{Code: CodeConflict, Message: "资源已存在", Status: http.StatusConflict}
	ErrTooLarge     = &Error{Code: CodeTooLarge, Message: "请求体过大", Status: http.StatusRequestEntityTooLarge}
	ErrTooMany      = &Error{Code: CodeTooMany, Message: "请求过于频繁", Status: http.StatusTooManyRequests}
	ErrInternal     = &Error{Code: CodeInternal, Message: "服务器内部错误", Status: http.StatusInternalServerError}
	ErrUnavailable  = &Error{Code: CodeUnavailable, Message: "依赖服务不可用", Status: http.StatusServiceUnavailable}
)

// OK 返回成功响应。
func OK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, Envelope{
		Code:      CodeOK,
		Message:   "ok",
		Data:      data,
		RequestID: RequestID(c),
	})
}

// Fail 返回失败响应。非业务错误统一按内部错误处理并记录日志。
func Fail(c *gin.Context, err error) {
	var appErr *Error
	if !errors.As(err, &appErr) {
		zap.L().Error("未处理的内部错误",
			zap.Error(err),
			zap.String("request_id", RequestID(c)),
			zap.String("path", c.Request.URL.Path),
		)
		appErr = ErrInternal
	} else if appErr.Status >= http.StatusInternalServerError && appErr.Cause != nil {
		zap.L().Error("服务端错误",
			zap.Error(appErr.Cause),
			zap.String("request_id", RequestID(c)),
			zap.String("path", c.Request.URL.Path),
		)
	}

	c.JSON(appErr.Status, Envelope{
		Code:      appErr.Code,
		Message:   appErr.Message,
		Data:      appErr.Data,
		RequestID: RequestID(c),
	})
}

// Abort 返回失败响应并终止后续处理链。
func Abort(c *gin.Context, err error) {
	Fail(c, err)
	c.Abort()
}

// SetRequestID 将请求 ID 写入上下文。
func SetRequestID(c *gin.Context, id string) {
	c.Set(requestIDKey, id)
}

// RequestID 读取当前请求 ID。
func RequestID(c *gin.Context) string {
	return c.GetString(requestIDKey)
}

// SetRetryAfter 按剩余时间向上取整写入 Retry-After，至少为 1 秒。
func SetRetryAfter(c *gin.Context, remaining time.Duration) {
	seconds := int64(math.Ceil(remaining.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	c.Header(HeaderRetryAfter, strconv.FormatInt(seconds, 10))
}
