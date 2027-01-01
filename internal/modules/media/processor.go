package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"

	"github.com/disintegration/imaging"

	"gopulse/internal/config"
)

// Processor 校验并重新编码上传图片。
type Processor struct {
	cfg  config.MediaConfig
	sema chan struct{}
}

// NewProcessor 创建图片处理器；并发解码数由信号量限制。
func NewProcessor(cfg config.MediaConfig) *Processor {
	concurrency := cfg.DecodeConcurrency
	if concurrency < 1 {
		concurrency = 1
	}
	return &Processor{cfg: cfg, sema: make(chan struct{}, concurrency)}
}

// Process 校验格式、尺寸与像素上限，应用方向、缩放并重新编码。
// 返回值只包含重新编码后的图片，不包含任何原始元数据。
func (p *Processor) Process(ctx context.Context, raw []byte) (Processed, error) {
	if err := ctx.Err(); err != nil {
		return Processed{}, err
	}
	select {
	case p.sema <- struct{}{}:
		defer func() { <-p.sema }()
	case <-ctx.Done():
		return Processed{}, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return Processed{}, err
	}

	cfgImage, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return Processed{}, invalid("不是有效的 JPEG 或 PNG 图片")
	}
	var mediaType Type
	switch format {
	case "jpeg":
		mediaType = TypeJPEG
	case "png":
		mediaType = TypePNG
	default:
		return Processed{}, invalid("只支持 JPEG 和 PNG 图片")
	}
	if cfgImage.Width <= 0 || cfgImage.Height <= 0 {
		return Processed{}, invalid("图片尺寸无效")
	}
	if cfgImage.Width > p.cfg.MaxSourceDimension || cfgImage.Height > p.cfg.MaxSourceDimension {
		return Processed{}, invalid("图片单边不能超过 %d 像素", p.cfg.MaxSourceDimension)
	}
	if int64(cfgImage.Width) > p.cfg.MaxSourcePixels/int64(cfgImage.Height) {
		return Processed{}, invalid("图片像素不能超过 %d", p.cfg.MaxSourcePixels)
	}
	if err := ctx.Err(); err != nil {
		return Processed{}, err
	}

	img, err := imaging.Decode(bytes.NewReader(raw), imaging.AutoOrientation(true))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Processed{}, ctxErr
		}
		return Processed{}, invalid("图片解码失败")
	}
	if err := ctx.Err(); err != nil {
		return Processed{}, err
	}
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 {
		return Processed{}, invalid("图片尺寸无效")
	}
	if width > p.cfg.MaxEdge || height > p.cfg.MaxEdge {
		if width >= height {
			width = p.cfg.MaxEdge
			height = 0
		} else {
			width = 0
			height = p.cfg.MaxEdge
		}
		img = imaging.Resize(img, width, height, imaging.Lanczos)
		bounds = img.Bounds()
	}
	width, height = bounds.Dx(), bounds.Dy()
	if err := ctx.Err(); err != nil {
		return Processed{}, err
	}

	var out bytes.Buffer
	if mediaType == TypeJPEG {
		err = imaging.Encode(&out, img, imaging.JPEG, imaging.JPEGQuality(p.cfg.JPEGQuality))
	} else {
		err = imaging.Encode(&out, img, imaging.PNG)
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Processed{}, ctxErr
		}
		return Processed{}, errors.New("图片编码失败")
	}
	// 编码本身不支持取消：返回后再检查一次上下文，超时则丢弃结果，不进入持久化。
	if err := ctx.Err(); err != nil {
		return Processed{}, err
	}
	return Processed{
		Data:     out.Bytes(),
		Type:     mediaType,
		Width:    width,
		Height:   height,
		ByteSize: int64(out.Len()),
	}, nil
}
