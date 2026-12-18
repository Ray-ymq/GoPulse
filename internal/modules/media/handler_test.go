package media

import (
	"bytes"
	"errors"
	"mime/multipart"
	"testing"
)

func multipartBody(t *testing.T, fields map[string][]byte) (*multipart.Reader, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for name, data := range fields {
		part, err := writer.CreateFormFile(name, "a.png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return multipart.NewReader(&body, writer.Boundary()), writer.Boundary()
}

func TestReadSingleImage(t *testing.T) {
	reader, _ := multipartBody(t, map[string][]byte{"image": []byte("data")})
	data, err := readSingleImage(reader, 4)
	if err != nil || string(data) != "data" {
		t.Fatalf("读取结果 = %q, %v", data, err)
	}

	reader, _ = multipartBody(t, map[string][]byte{"image": []byte("data")})
	if _, err := readSingleImage(reader, 3); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("超过上限应返回 ErrTooLarge，实际为 %v", err)
	}

	reader, _ = multipartBody(t, map[string][]byte{
		"image": []byte("a"),
		"other": []byte("b"),
	})
	var validation *ValidationError
	if _, err := readSingleImage(reader, 10); !errors.As(err, &validation) {
		t.Fatalf("多余字段应被拒绝，实际为 %v", err)
	}

	noFiles := multipart.NewReader(bytes.NewReader(nil), "boundary")
	if _, err := readSingleImage(noFiles, 10); err == nil {
		t.Fatal("空 multipart 应被拒绝")
	}
}
