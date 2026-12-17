package user

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// newProfileEngine 组装公开用户主页路由。
func newProfileEngine(svc *Service) *gin.Engine {
	engine := gin.New()
	engine.GET("/api/v1/users/:userId", NewHandler(svc).Profile)
	return engine
}

type profileEnvelope struct {
	Code int             `json:"code"`
	Data json.RawMessage `json:"data"`
}

func getProfile(t *testing.T, engine *gin.Engine, path string) (*httptest.ResponseRecorder, profileEnvelope) {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, path, nil)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)

	var env profileEnvelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &env); err != nil {
		t.Fatalf("解析响应失败: %v, body=%s", err, recorder.Body.String())
	}
	return recorder, env
}

func TestProfileHandlerReturnsPublicProfile(t *testing.T) {
	env := newTestEnv(t)
	u, err := env.svc.Register(context.Background(), RegisterInput{Username: "public_user", Password: "12345678"})
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	engine := newProfileEngine(env.svc)

	recorder, body := getProfile(t, engine, "/api/v1/users/"+formatID(u.ID))
	if recorder.Code != http.StatusOK || body.Code != 0 {
		t.Fatalf("状态码 = %d, code = %d, want 200/0", recorder.Code, body.Code)
	}

	var data map[string]any
	if err := json.Unmarshal(body.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if data["username"] != u.Username || data["nickname"] != u.Nickname {
		t.Errorf("资料字段不匹配: %v", data)
	}
	for _, field := range []string{"post_count", "following_count", "follower_count"} {
		if _, ok := data[field]; !ok {
			t.Errorf("响应缺少 %s 字段", field)
		}
	}
	if _, leaked := data["password_hash"]; leaked {
		t.Error("响应不得包含 password_hash")
	}
}

func TestProfileHandlerRejectsInvalidUserID(t *testing.T) {
	env := newTestEnv(t)
	engine := newProfileEngine(env.svc)

	for _, id := range []string{"abc", "0", "01", "-1"} {
		recorder, body := getProfile(t, engine, "/api/v1/users/"+id)
		if recorder.Code != http.StatusBadRequest || body.Code != 40001 {
			t.Fatalf("id=%q 状态码 = %d, code = %d, want 400/40001", id, recorder.Code, body.Code)
		}
	}
}

func TestProfileHandlerNotFoundAndDisabled(t *testing.T) {
	env := newTestEnv(t)
	u, err := env.svc.Register(context.Background(), RegisterInput{Username: "public_user", Password: "12345678"})
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	env.repo.mu.Lock()
	env.repo.byID[u.ID].user.Status = StatusDisabled
	env.repo.mu.Unlock()
	engine := newProfileEngine(env.svc)

	// 不存在与已禁用统一返回 404。
	for _, id := range []string{"404", formatID(u.ID)} {
		recorder, body := getProfile(t, engine, "/api/v1/users/"+id)
		if recorder.Code != http.StatusNotFound || body.Code != 40401 {
			t.Fatalf("id=%q 状态码 = %d, code = %d, want 404/40401", id, recorder.Code, body.Code)
		}
	}
}

func TestProfileHandlerMapsStoreFailure(t *testing.T) {
	env := newTestEnv(t)
	env.repo.findErr = errors.New("connection refused")
	engine := newProfileEngine(env.svc)

	recorder, body := getProfile(t, engine, "/api/v1/users/1")
	if recorder.Code != http.StatusServiceUnavailable || body.Code != 50301 {
		t.Fatalf("状态码 = %d, code = %d, want 503/50301", recorder.Code, body.Code)
	}
}
