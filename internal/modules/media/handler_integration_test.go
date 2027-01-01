package media

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/bwmarrin/snowflake"
	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
)

func TestHandlerUploadAndServeVisibility(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := openMediaTestDB(t)
	node, err := snowflake.NewNode(1005)
	if err != nil {
		t.Fatal(err)
	}
	store := NewFSStore(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := testMediaConfig()
	svc := NewService(Options{
		Repo: NewRepository(db), Store: store, Processor: NewProcessor(cfg),
		IDs: node, Config: cfg,
	})
	handler := NewHandler(svc)
	now := time.Now().UTC().Truncate(time.Millisecond)
	userID := node.Generate().Int64()
	if _, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, status, created_at, updated_at)
		VALUES (?, ?, 'hash', '媒体处理器测试', 0, ?, ?)`,
		userID, "mh_"+strconv.FormatInt(userID, 10), now, now,
	); err != nil {
		t.Fatalf("写入测试用户失败: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM post_images WHERE user_id = ?", userID)
		_, _ = db.Exec("DELETE FROM posts WHERE user_id = ?", userID)
		_, _ = db.Exec("DELETE FROM users WHERE id = ?", userID)
	})
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithIdentity(
			c.Request.Context(), auth.Identity{UserID: userID, JTI: "test"},
		))
		c.Next()
	})
	engine.POST("/images", handler.Upload)
	engine.GET("/images/:imageId", handler.Get)

	raw := encodeTestPNG(t, 3, 2, true)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("image", "photo.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(raw)
	_ = writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/images", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("上传状态码 = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	var envelope struct {
		Data struct {
			ID     string `json:"id"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Data.Width != 3 || envelope.Data.Height != 2 || envelope.Data.ID == "" {
		t.Fatalf("上传响应 = %+v", envelope.Data)
	}
	id, err := strconv.ParseInt(envelope.Data.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}

	get := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/images/"+envelope.Data.ID, nil))
		return rec
	}
	if rec := get(); rec.Code != http.StatusNotFound {
		t.Fatalf("待关联图片应返回 404，实际 %d", rec.Code)
	}

	postID := node.Generate().Int64()
	if _, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, '', 0, 0, 0, 0, ?, ?)`,
		postID, userID, now, now,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE post_images SET post_id = ?, position = 0, status = 1 WHERE id = ?", postID, id); err != nil {
		t.Fatal(err)
	}
	rec := get()
	if rec.Code != http.StatusOK {
		t.Fatalf("关联后读取状态码 = %d, body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "image/png" {
		t.Errorf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	etag := rec.Header().Get("ETag")
	if etag == "" || rec.Header().Get("Cache-Control") != "private, no-cache" {
		t.Errorf("缓存头 = ETag %q, Cache-Control %q", etag, rec.Header().Get("Cache-Control"))
	}
	stored, err := store.ReadFile(id, TypePNG)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rec.Body.Bytes(), stored) {
		t.Error("公开读取内容应为重新编码后的文件")
	}

	conditional := httptest.NewRequest(http.MethodGet, "/images/"+envelope.Data.ID, nil)
	conditional.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, conditional)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("条件读取状态码 = %d, want 304", rec.Code)
	}
	if _, err := db.Exec("UPDATE posts SET status = 1 WHERE id = ?", postID); err != nil {
		t.Fatal(err)
	}
	conditional = httptest.NewRequest(http.MethodGet, "/images/"+envelope.Data.ID, nil)
	conditional.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, conditional)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("删除后带旧 ETag 状态码 = %d, want 404", rec.Code)
	}
}
