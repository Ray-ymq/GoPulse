package follow

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bwmarrin/snowflake"
	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// newHandlerEngine 组装与生产路由一致的关注路由。actorID 为 0 时不注入身份。
func newHandlerEngine(t *testing.T, store Store, actorID int64) *gin.Engine {
	t.Helper()

	node, err := snowflake.NewNode(1)
	if err != nil {
		t.Fatalf("创建雪花节点失败: %v", err)
	}
	handler := NewHandler(NewService(Options{Repo: store, IDs: node}))

	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if actorID != 0 {
			ctx := auth.WithIdentity(c.Request.Context(), auth.Identity{UserID: actorID, JTI: "test"})
			c.Request = c.Request.WithContext(ctx)
		}
		c.Next()
	})

	v1 := engine.Group("/api/v1")
	v1.GET("/users/:userId/follow", handler.Following)
	v1.PUT("/users/:userId/follow", handler.Follow)
	v1.DELETE("/users/:userId/follow", handler.Unfollow)
	return engine
}

type envelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func doRequest(t *testing.T, engine *gin.Engine, method, path string) (*httptest.ResponseRecorder, envelope) {
	t.Helper()

	req := httptest.NewRequest(method, path, nil)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)

	var env envelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &env); err != nil {
		t.Fatalf("解析响应失败: %v, body=%s", err, recorder.Body.String())
	}
	return recorder, env
}

func TestFollowHandlerReturnsFollowingTrue(t *testing.T) {
	store := newFakeStore()
	store.statuses[8] = StatusActive
	engine := newHandlerEngine(t, store, 7)

	recorder, env := doRequest(t, engine, http.MethodPut, "/api/v1/users/8/follow")
	if recorder.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("状态码 = %d, code = %d, want 200/0", recorder.Code, env.Code)
	}

	var data struct {
		Following bool `json:"following"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if !data.Following {
		t.Error("关注成功应返回 following=true")
	}
	if _, ok := store.follows[[2]int64{7, 8}]; !ok {
		t.Error("关注关系未写入")
	}
}

func TestUnfollowHandlerReturnsFollowingFalse(t *testing.T) {
	store := newFakeStore()
	store.follows[[2]int64{7, 8}] = Follow{ID: 1, FollowerID: 7, FolloweeID: 8}
	engine := newHandlerEngine(t, store, 7)

	recorder, env := doRequest(t, engine, http.MethodDelete, "/api/v1/users/8/follow")
	if recorder.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("状态码 = %d, code = %d, want 200/0", recorder.Code, env.Code)
	}

	var data struct {
		Following bool `json:"following"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if data.Following {
		t.Error("取关成功应返回 following=false")
	}

	// 重复取关仍返回 200 与 following=false。
	recorder, env = doRequest(t, engine, http.MethodDelete, "/api/v1/users/8/follow")
	if recorder.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("重复取关状态码 = %d, code = %d, want 200/0", recorder.Code, env.Code)
	}
}

func TestFollowHandlerRequiresIdentity(t *testing.T) {
	store := newFakeStore()
	store.statuses[8] = StatusActive
	engine := newHandlerEngine(t, store, 0)

	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		recorder, env := doRequest(t, engine, method, "/api/v1/users/8/follow")
		if recorder.Code != http.StatusUnauthorized || env.Code != 40101 {
			t.Fatalf("%s 状态码 = %d, code = %d, want 401/40101", method, recorder.Code, env.Code)
		}
	}
	if store.createCalls != 0 || store.deleteCalls != 0 || store.existsCalls != 0 {
		t.Error("未登录请求不应访问存储")
	}
}

func TestFollowHandlerRejectsSelf(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 7)

	recorder, env := doRequest(t, engine, http.MethodPut, "/api/v1/users/7/follow")
	if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
		t.Fatalf("状态码 = %d, code = %d, want 400/40001", recorder.Code, env.Code)
	}
	if store.createCalls != 0 {
		t.Error("关注自己不应写入关系")
	}
}

func TestFollowHandlerRejectsInvalidUserID(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 7)

	for _, id := range []string{"abc", "0", "01", "-1"} {
		recorder, env := doRequest(t, engine, http.MethodPut, "/api/v1/users/"+id+"/follow")
		if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
			t.Fatalf("id=%q 状态码 = %d, code = %d, want 400/40001", id, recorder.Code, env.Code)
		}
	}
}

func TestFollowHandlerTargetNotFound(t *testing.T) {
	store := newFakeStore()
	store.statuses[9] = StatusDisabled
	engine := newHandlerEngine(t, store, 7)

	// 不存在与已禁用统一返回 404。
	for _, id := range []string{"404", "9"} {
		recorder, env := doRequest(t, engine, http.MethodPut, "/api/v1/users/"+id+"/follow")
		if recorder.Code != http.StatusNotFound || env.Code != 40401 {
			t.Fatalf("id=%q 状态码 = %d, code = %d, want 404/40401", id, recorder.Code, env.Code)
		}
	}
}

func TestUnfollowHandlerIgnoresTargetStatus(t *testing.T) {
	store := newFakeStore()
	store.follows[[2]int64{7, 9}] = Follow{ID: 1, FollowerID: 7, FolloweeID: 9}
	store.statuses[9] = StatusDisabled
	engine := newHandlerEngine(t, store, 7)

	// 目标已禁用仍可取关。
	recorder, env := doRequest(t, engine, http.MethodDelete, "/api/v1/users/9/follow")
	if recorder.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("状态码 = %d, code = %d, want 200/0", recorder.Code, env.Code)
	}
	if _, ok := store.follows[[2]int64{7, 9}]; ok {
		t.Error("关注关系应被删除")
	}
}

func TestFollowHandlerMapsStoreFailure(t *testing.T) {
	store := newFakeStore()
	store.statuses[8] = StatusActive
	store.createErr = errors.New("connection refused")
	engine := newHandlerEngine(t, store, 7)

	recorder, env := doRequest(t, engine, http.MethodPut, "/api/v1/users/8/follow")
	if recorder.Code != http.StatusServiceUnavailable || env.Code != 50301 {
		t.Fatalf("状态码 = %d, code = %d, want 503/50301", recorder.Code, env.Code)
	}
}

func TestFollowingHandlerReturnsState(t *testing.T) {
	store := newFakeStore()
	store.statuses[8] = StatusActive
	engine := newHandlerEngine(t, store, 7)

	recorder, env := doRequest(t, engine, http.MethodGet, "/api/v1/users/8/follow")
	if recorder.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("未关注状态码 = %d, code = %d, want 200/0", recorder.Code, env.Code)
	}
	var data struct {
		Following bool `json:"following"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if data.Following {
		t.Error("未关注时 following 应为 false")
	}

	store.follows[[2]int64{7, 8}] = Follow{ID: 1, FollowerID: 7, FolloweeID: 8}
	recorder, env = doRequest(t, engine, http.MethodGet, "/api/v1/users/8/follow")
	if recorder.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("已关注状态码 = %d, code = %d, want 200/0", recorder.Code, env.Code)
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if !data.Following {
		t.Error("已关注时 following 应为 true")
	}
}

func TestFollowingHandlerRejectsSelfAndInvalidUserID(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 7)

	recorder, env := doRequest(t, engine, http.MethodGet, "/api/v1/users/7/follow")
	if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
		t.Fatalf("状态码 = %d, code = %d, want 400/40001", recorder.Code, env.Code)
	}
	for _, id := range []string{"abc", "0", "01", "-1"} {
		recorder, env := doRequest(t, engine, http.MethodGet, "/api/v1/users/"+id+"/follow")
		if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
			t.Fatalf("id=%q 状态码 = %d, code = %d, want 400/40001", id, recorder.Code, env.Code)
		}
	}
}

func TestFollowingHandlerTargetNotFound(t *testing.T) {
	store := newFakeStore()
	store.statuses[9] = StatusDisabled
	engine := newHandlerEngine(t, store, 7)

	for _, id := range []string{"404", "9"} {
		recorder, env := doRequest(t, engine, http.MethodGet, "/api/v1/users/"+id+"/follow")
		if recorder.Code != http.StatusNotFound || env.Code != 40401 {
			t.Fatalf("id=%q 状态码 = %d, code = %d, want 404/40401", id, recorder.Code, env.Code)
		}
	}
}

func TestFollowingHandlerMapsStoreFailure(t *testing.T) {
	store := newFakeStore()
	store.statuses[8] = StatusActive
	store.existsErr = errors.New("connection refused")
	engine := newHandlerEngine(t, store, 7)

	recorder, env := doRequest(t, engine, http.MethodGet, "/api/v1/users/8/follow")
	if recorder.Code != http.StatusServiceUnavailable || env.Code != 50301 {
		t.Fatalf("状态码 = %d, code = %d, want 503/50301", recorder.Code, env.Code)
	}
}
