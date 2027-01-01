package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
	"time"

	"gopulse/internal/config"
)

func testMediaConfig() config.MediaConfig {
	return config.MediaConfig{
		MaxFileBytes:       5 << 20,
		MaxSourcePixels:    25_000_000,
		MaxSourceDimension: 8192,
		MaxEdge:            2048,
		JPEGQuality:        85,
		DecodeConcurrency:  1,
	}
}

func encodeTestPNG(t *testing.T, width, height int, transparent bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	fill := color.NRGBA{R: 20, G: 120, B: 240, A: 255}
	if transparent {
		fill.A = 128
	}
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, fill)
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func encodeTestJPEG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(40 + x*10), G: uint8(80 + y*10), B: 180, A: 255,
			})
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// withExifOrientation 在 JPEG 的 SOI 后插入只含 Orientation 的最小 APP1 Exif 段。
func withExifOrientation(jpegData []byte, orientation uint16) []byte {
	tiff := []byte{
		'I', 'I', 0x2a, 0x00, 0x08, 0x00, 0x00, 0x00,
		0x01, 0x00,
		0x12, 0x01, 0x03, 0x00, 0x01, 0x00, 0x00, 0x00,
	}
	value := make([]byte, 4)
	binary.LittleEndian.PutUint16(value[:2], orientation)
	tiff = append(tiff, value...)
	tiff = append(tiff, 0, 0, 0, 0)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	length := len(payload) + 2
	segment := []byte{0xff, 0xe1, byte(length >> 8), byte(length)}
	out := append([]byte{}, jpegData[:2]...)
	out = append(out, segment...)
	out = append(out, payload...)
	out = append(out, jpegData[2:]...)
	return out
}

func TestProcessNormalizesJPEGAndStripsMetadata(t *testing.T) {
	raw := withExifOrientation(encodeTestJPEG(t, 2, 1), 6)
	if !bytes.Contains(raw, []byte("Exif")) {
		t.Fatal("测试数据缺少 Exif")
	}
	out, err := NewProcessor(testMediaConfig()).Process(context.Background(), raw)
	if err != nil {
		t.Fatalf("处理失败: %v", err)
	}
	if out.Type != TypeJPEG || out.Width != 1 || out.Height != 2 {
		t.Fatalf("处理后类型/尺寸 = %d %dx%d, want JPEG 1x2（应用方向 6）", out.Type, out.Width, out.Height)
	}
	if bytes.Contains(out.Data, []byte("Exif")) || bytes.Contains(out.Data, []byte("GPS")) {
		t.Error("重新编码后的图片不应保留 Exif/GPS 元数据")
	}
	if out.ByteSize != int64(len(out.Data)) {
		t.Errorf("ByteSize = %d, want %d", out.ByteSize, len(out.Data))
	}
}

func TestProcessResizesWithoutUpscaling(t *testing.T) {
	cfg := testMediaConfig()
	cfg.MaxEdge = 10
	processor := NewProcessor(cfg)
	out, err := processor.Process(context.Background(), encodeTestPNG(t, 20, 10, false))
	if err != nil {
		t.Fatalf("处理失败: %v", err)
	}
	if out.Width != 10 || out.Height != 5 {
		t.Errorf("缩放后尺寸 = %dx%d, want 10x5", out.Width, out.Height)
	}
	small, err := processor.Process(context.Background(), encodeTestPNG(t, 4, 2, false))
	if err != nil {
		t.Fatalf("处理小图失败: %v", err)
	}
	if small.Width != 4 || small.Height != 2 {
		t.Errorf("小图不应放大: %dx%d", small.Width, small.Height)
	}
}

func TestProcessPreservesPNGTransparency(t *testing.T) {
	out, err := NewProcessor(testMediaConfig()).Process(
		context.Background(), encodeTestPNG(t, 2, 2, true),
	)
	if err != nil {
		t.Fatalf("处理失败: %v", err)
	}
	if out.Type != TypePNG {
		t.Fatalf("类型 = %d, want PNG", out.Type)
	}
	decoded, err := png.Decode(bytes.NewReader(out.Data))
	if err != nil {
		t.Fatalf("解码输出失败: %v", err)
	}
	_, _, _, alpha := decoded.At(0, 0).RGBA()
	if alpha == 0xffff {
		t.Error("PNG 透明通道应保留")
	}
}

func TestProcessRejectsUnsupportedAndOversizedImages(t *testing.T) {
	var gifData bytes.Buffer
	if err := gif.Encode(&gifData, image.NewPaletted(image.Rect(0, 0, 2, 2), []color.Color{
		color.Black, color.White,
	}), nil); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{
		"GIF":  gifData.Bytes(),
		"伪图片":  []byte("not an image"),
		"像素超限": encodeTestPNG(t, 11, 10, false),
		"单边超限": encodeTestPNG(t, 101, 1, false),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := testMediaConfig()
			cfg.MaxSourcePixels = 100
			cfg.MaxSourceDimension = 100
			if _, err := NewProcessor(cfg).Process(context.Background(), raw); err == nil {
				t.Fatal("应拒绝不合法图片")
			}
		})
	}
}

func TestProcessHonorsContextWhileWaitingForSemaphore(t *testing.T) {
	cfg := testMediaConfig()
	processor := NewProcessor(cfg)
	// 占满唯一信号量，模拟并发大图处理中。
	processor.sema <- struct{}{}
	defer func() { <-processor.sema }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := processor.Process(ctx, encodeTestPNG(t, 2, 2, false))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("等待信号量应被上下文取消，实际错误 = %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("等待信号量取消耗时 %s，过长", elapsed)
	}
}

func TestProcessRejectsCanceledContextBeforePersistence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewProcessor(testMediaConfig()).Process(ctx, encodeTestPNG(t, 2, 2, false))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消上下文应返回取消错误，实际为 %v", err)
	}
}
