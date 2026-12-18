package media

import (
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"gopulse/internal/auth"
	"gopulse/internal/response"
)

// Handler 处理图片上传与公开读取。
type Handler struct {
	svc *Service
}

// NewHandler 创建媒体处理器。
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

type uploadResponse struct {
	ID     string `json:"id"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Size   int64  `json:"size"`
}

// Upload 处理 POST /api/v1/images。
func (h *Handler) Upload(c *gin.Context) {
	identity, ok := auth.IdentityFromContext(c.Request.Context())
	if !ok {
		response.Fail(c, response.ErrUnauthorized)
		return
	}
	reader, err := c.Request.MultipartReader()
	if err != nil {
		h.fail(c, invalid("请求必须是 multipart/form-data"))
		return
	}
	data, err := readSingleImage(reader, h.svc.MaxFileBytes())
	if err != nil {
		h.fail(c, err)
		return
	}
	img, err := h.svc.Upload(c.Request.Context(), identity.UserID, data)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, uploadResponse{
		ID:     strconv.FormatInt(img.ID, 10),
		Width:  img.Width,
		Height: img.Height,
		Size:   img.ByteSize,
	})
}

func readSingleImage(reader *multipart.Reader, maxBytes int64) ([]byte, error) {
	var (
		data  []byte
		count int
	)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, invalid("multipart 请求格式错误")
		}
		count++
		if count > 1 || part.FormName() != "image" {
			_ = part.Close()
			return nil, invalid("只允许一个名为 image 的文件字段")
		}
		limited := io.LimitReader(part, maxBytes+1)
		read, readErr := io.ReadAll(limited)
		_ = part.Close()
		if readErr != nil {
			return nil, invalid("读取上传图片失败")
		}
		if int64(len(read)) > maxBytes {
			return nil, ErrTooLarge
		}
		data = read
	}
	if count == 0 {
		return nil, invalid("缺少 image 文件字段")
	}
	if len(data) == 0 {
		return nil, invalid("上传图片为空")
	}
	return data, nil
}

// Get 处理 GET /api/v1/images/{imageId}。
func (h *Handler) Get(c *gin.Context) {
	id, err := parsePositiveID(c.Param("imageId"))
	if err != nil {
		h.fail(c, invalid("imageId 必须是正整数"))
		return
	}
	file, meta, err := h.svc.OpenVisible(c.Request.Context(), id)
	if err != nil {
		h.fail(c, err)
		return
	}
	defer func() { _ = file.Close() }()

	c.Header("Content-Type", meta.Type.ContentType())
	c.Header("Cache-Control", "private, no-cache")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("ETag", `"img-`+strconv.FormatInt(meta.ID, 10)+`"`)
	http.ServeContent(c.Writer, c.Request, strconv.FormatInt(meta.ID, 10), meta.CreatedAt, file)
}

func parsePositiveID(raw string) (int64, error) {
	if raw == "" || raw[0] < '1' || raw[0] > '9' {
		return 0, errors.New("not positive")
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, errors.New("not positive")
		}
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (h *Handler) fail(c *gin.Context, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		response.Fail(c, response.ErrBadRequest.WithMessage(validation.Message))
	case errors.Is(err, ErrTooLarge):
		response.Fail(c, response.ErrTooLarge.WithMessage("图片超过大小限制"))
	case errors.Is(err, ErrNotFound):
		response.Fail(c, response.ErrNotFound.WithMessage("图片不存在"))
	case errors.Is(err, ErrUnavailable):
		zap.L().Error("媒体存储不可用",
			zap.Error(err),
			zap.String("request_id", response.RequestID(c)),
			zap.String("path", c.Request.URL.Path),
		)
		response.Fail(c, response.ErrUnavailable)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		response.Fail(c, response.ErrUnavailable)
	default:
		response.Fail(c, response.ErrInternal.WithCause(err))
	}
}
