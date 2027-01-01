// Package media 实现帖子图片的上传、处理、本地存储、公开读取与清理。
package media

import (
	"errors"
	"fmt"
	"time"
)

// Type 是服务端重新编码后的图片类型，取值与 post_images.media_type 一致。
type Type uint8

const (
	// TypeJPEG 表示 JPEG 图片。
	TypeJPEG Type = 1
	// TypePNG 表示 PNG 图片。
	TypePNG Type = 2
)

// Extension 返回存储文件扩展名。
func (t Type) Extension() string {
	if t == TypePNG {
		return ".png"
	}
	return ".jpg"
}

// ContentType 返回公开读取使用的 Content-Type。
func (t Type) ContentType() string {
	if t == TypePNG {
		return "image/png"
	}
	return "image/jpeg"
}

// Status 是图片关联状态，取值与 post_images.status 一致。
type Status uint8

const (
	// StatusDraft 表示文件已就绪、待关联的图片。
	StatusDraft Status = 0
	// StatusAttached 表示已关联正常帖子。
	StatusAttached Status = 1
	// StatusPendingDelete 表示待物理清理。
	StatusPendingDelete Status = 2
	// StatusUploading 表示上传中，尚未确认文件就绪。
	StatusUploading Status = 3
)

// Image 是 post_images 表的领域对象。
type Image struct {
	ID              int64
	UserID          int64
	PostID          int64
	Position        int
	Type            Type
	Width           int
	Height          int
	ByteSize        int64
	Status          Status
	UploadExpiresAt *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// ServingImage 是公开读取所需的图片元数据。
type ServingImage struct {
	ID        int64
	Type      Type
	ByteSize  int64
	CreatedAt time.Time
}

// StoredFile 是目录扫描识别出的媒体文件。
type StoredFile struct {
	ID   int64
	Type Type
	Temp bool
	Name string
}

// 业务错误。
var (
	// ErrNotFound 表示公开图片不存在或当前不可见。
	ErrNotFound = errors.New("图片不存在")
	// ErrImageUnavailable 表示图片 ID 不存在、不属于当前用户或未被占用。
	ErrImageUnavailable = errors.New("图片不可用")
	// ErrUnavailable 表示数据库或文件存储不可用。
	ErrUnavailable = errors.New("媒体服务不可用")
	// ErrTooLarge 表示上传文件超过大小限制。
	ErrTooLarge = errors.New("图片过大")
	// ErrAccountChanged 表示事务内复核时账号不存在、已注销或版本变化。
	ErrAccountChanged = errors.New("账号状态已变化")
	// ErrAccountDisabled 表示事务内复核时账号已被禁用。
	ErrAccountDisabled = errors.New("账号已禁用")
	// ErrUploadExpired 表示上传请求已超过本次上传的截止时间。
	ErrUploadExpired = errors.New("上传处理超时")
	// ErrCommitUncertain 表示事务提交报错，结果可能未知。
	ErrCommitUncertain = errors.New("提交结果未知")
)

// ValidationError 表示图片内容或上传请求不符合规则，由 handler 映射为 400。
type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

func invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}

// Processed 是处理完成、等待写入存储的图片。
type Processed struct {
	Data     []byte
	Type     Type
	Width    int
	Height   int
	ByteSize int64
}
