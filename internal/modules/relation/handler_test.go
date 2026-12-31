package relation

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bwmarrin/snowflake"
	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/config"
)

func init() {
	gin.SetMode(gin.TestMode)
}

type stubStore struct {
	Store
	summary       *Summary
	summaryErr    error
	blockChanged  bool
	blockErr      error
	blockedTarget int64
	groups        []Group
	ungrouped     int64
	groupsErr     error
	createErr     error
	created       *Group
	sendErr       error
	findErr       error
}

func (s *stubStore) Summary(context.Context, int64, int64) (*Summary, error) {
	return s.summary, s.summaryErr
}

func (s *stubStore) Block(_ context.Context, _ int64, _ uint64, b *Block) (bool, error) {
	s.blockedTarget = b.BlockedID
	return s.blockChanged, s.blockErr
}

func (s *stubStore) ListGroups(context.Context, int64) ([]Group, int64, error) {
	return s.groups, s.ungrouped, s.groupsErr
}

func (s *stubStore) CreateGroup(_ context.Context, _ int64, _ uint64, g *Group) error {
	if s.createErr != nil {
		return s.createErr
	}
	s.created = g
	return nil
}

func (s *stubStore) SendRequest(_ context.Context, req *FriendRequest, _ uint64) (*FriendRequest, error) {
	if s.sendErr != nil {
		return nil, s.sendErr
	}
	return req, nil
}

func (s *stubStore) FindBrief(_ context.Context, userID int64) (*UserBrief, error) {
	if s.findErr != nil {
		return nil, s.findErr
	}
	return &UserBrief{ID: userID, Username: "bob", Nickname: "Bob"}, nil
}

type recordingInvalidator struct{ ids []int64 }

func (r *recordingInvalidator) Invalidate(_ context.Context, userID int64) error {
	r.ids = append(r.ids, userID)
	return nil
}

func testService(t *testing.T, store Store, invalidation FeedInvalidator) *Service {
	t.Helper()
	node, err := snowflake.NewNode(1)
	if err != nil {
		t.Fatalf("创建雪花节点失败: %v", err)
	}
	return NewService(Options{
		Repo:        store,
		IDs:         node,
		Page:        config.RelationPageConfig{DefaultLimit: 20, MaxLimit: 50},
		Invalidator: invalidation,
	})
}

func handlerEngine(t *testing.T, svc *Service, actorID int64) *gin.Engine {
	t.Helper()
	h := NewHandler(svc)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if actorID != 0 {
			ctx := auth.WithIdentity(c.Request.Context(), auth.Identity{UserID: actorID, JTI: "test"})
			c.Request = c.Request.WithContext(ctx)
		}
		c.Next()
	})
	v1 := engine.Group("/api/v1")
	users := v1.Group("/users")
	users.GET("/me/friend-groups", h.ListGroups)
	users.POST("/me/friend-groups", h.CreateGroup)
	users.GET("/:userId/relation", h.Summary)
	users.PUT("/:userId/block", h.Block)
	users.POST("/:userId/friend-requests", h.SendFriendRequest)
	return engine
}

type testEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func doJSON(t *testing.T, engine *gin.Engine, method, path, body string) (*httptest.ResponseRecorder, testEnvelope) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	var env testEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("解析响应失败: %v, body=%s", err, rec.Body.String())
	}
	return rec, env
}

func TestRelationHandlerAuthAndValidation(t *testing.T) {
	store := &stubStore{}
	engine := handlerEngine(t, testService(t, store, nil), 0)
	rec, env := doJSON(t, engine, http.MethodGet, "/api/v1/users/8/relation", "")
	if rec.Code != http.StatusUnauthorized || env.Code != 40101 {
		t.Fatalf("未登录状态 = %d/%d, want 401/40101", rec.Code, env.Code)
	}

	engine = handlerEngine(t, testService(t, store, nil), 7)
	for _, path := range []string{"/api/v1/users/0/relation", "/api/v1/users/08/relation", "/api/v1/users/abc/relation"} {
		rec, env := doJSON(t, engine, http.MethodGet, path, "")
		if rec.Code != http.StatusBadRequest || env.Code != 40001 {
			t.Fatalf("path=%s 状态 = %d/%d, want 400/40001", path, rec.Code, env.Code)
		}
	}
	rec, env = doJSON(t, engine, http.MethodGet, "/api/v1/users/7/relation", "")
	if rec.Code != http.StatusBadRequest || env.Code != 40001 {
		t.Fatalf("查看自己关系摘要状态 = %d/%d, want 400/40001", rec.Code, env.Code)
	}
}

func TestRelationSummaryResponse(t *testing.T) {
	reqID := int64(99)
	store := &stubStore{summary: &Summary{
		User:         UserBrief{ID: 8, Username: "bob", Nickname: "Bob"},
		Following:    true,
		FollowedBy:   true,
		Mutual:       true,
		FriendStatus: FriendStatusFriends,
		Group:        &GroupRef{ID: 5, Name: "同学"},
	}}
	// 非互关状态才携带待处理申请 ID，这里单独验证互关摘要中的分组。
	store.summary.FriendRequestID = &reqID
	engine := handlerEngine(t, testService(t, store, nil), 7)
	rec, env := doJSON(t, engine, http.MethodGet, "/api/v1/users/8/relation", "")
	if rec.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("状态 = %d/%d, want 200/0", rec.Code, env.Code)
	}
	var data struct {
		Mutual          bool   `json:"mutual"`
		FollowedBy      bool   `json:"followed_by"`
		Muted           bool   `json:"muted"`
		FriendStatus    string `json:"friend_status"`
		FriendRequestID string `json:"friend_request_id"`
		Group           *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"group"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if !data.Mutual || !data.FollowedBy || data.Muted || data.FriendStatus != "friends" {
		t.Errorf("摘要字段 = %+v", data)
	}
	if data.Group == nil || data.Group.ID != "5" || data.Group.Name != "同学" {
		t.Errorf("分组 = %+v", data.Group)
	}
	if data.FriendRequestID != "99" {
		t.Errorf("friend_request_id = %q, want 99", data.FriendRequestID)
	}
}

func TestRelationBlockAndFriendRequestErrors(t *testing.T) {
	store := &stubStore{blockChanged: true}
	inv := &recordingInvalidator{}
	engine := handlerEngine(t, testService(t, store, inv), 7)
	rec, env := doJSON(t, engine, http.MethodPut, "/api/v1/users/8/block", "")
	if rec.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("拉黑状态 = %d/%d, want 200/0", rec.Code, env.Code)
	}
	if store.blockedTarget != 8 || len(inv.ids) != 2 {
		t.Errorf("blockedTarget=%d invalidated=%v", store.blockedTarget, inv.ids)
	}

	store.blockErr = ErrBlocked
	rec, env = doJSON(t, engine, http.MethodPut, "/api/v1/users/8/block", "")
	if rec.Code != http.StatusForbidden || env.Code != 40301 {
		t.Fatalf("拉黑错误映射 = %d/%d, want 403/40301", rec.Code, env.Code)
	}

	store.blockErr = nil
	store.sendErr = ErrRequestPending
	rec, env = doJSON(t, engine, http.MethodPost, "/api/v1/users/8/friend-requests", "")
	if rec.Code != http.StatusConflict || env.Code != 40901 {
		t.Fatalf("反向好友申请映射 = %d/%d, want 409/40901", rec.Code, env.Code)
	}

	store.sendErr = nil
	rec, env = doJSON(t, engine, http.MethodPost, "/api/v1/users/8/friend-requests", "")
	if rec.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("发送好友申请状态 = %d/%d, want 200/0", rec.Code, env.Code)
	}
	var item struct {
		ID        string `json:"id"`
		Direction string `json:"direction"`
		Status    string `json:"status"`
		User      struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal(env.Data, &item); err != nil {
		t.Fatalf("解析申请失败: %v", err)
	}
	if item.ID == "" || item.Direction != "outgoing" || item.Status != "pending" || item.User.ID != "8" {
		t.Errorf("申请响应 = %+v", item)
	}
}

func TestRelationGroupHandlers(t *testing.T) {
	now := time.Now().UTC()
	store := &stubStore{
		groups:    []Group{{ID: 11, UserID: 7, Name: "同学", MemberCount: 2, CreatedAt: now, UpdatedAt: now}},
		ungrouped: 3,
	}
	engine := handlerEngine(t, testService(t, store, nil), 7)
	rec, env := doJSON(t, engine, http.MethodGet, "/api/v1/users/me/friend-groups", "")
	if rec.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("分组列表状态 = %d/%d", rec.Code, env.Code)
	}
	var list struct {
		Items []struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			MemberCount int64  `json:"member_count"`
		} `json:"items"`
		UngroupedCount int64 `json:"ungrouped_count"`
	}
	if err := json.Unmarshal(env.Data, &list); err != nil {
		t.Fatalf("解析分组列表失败: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].ID != "11" || list.Items[0].MemberCount != 2 || list.UngroupedCount != 3 {
		t.Errorf("分组列表 = %+v", list)
	}

	for _, body := range []string{`{"name":"  "}`, `{"name":null}`, `{"name":"a","extra":1}`, `{"name":"12345678901234567"}`} {
		rec, env := doJSON(t, engine, http.MethodPost, "/api/v1/users/me/friend-groups", body)
		if rec.Code != http.StatusBadRequest || env.Code != 40001 {
			t.Fatalf("body=%s 状态 = %d/%d, want 400/40001", body, rec.Code, env.Code)
		}
	}
	rec, env = doJSON(t, engine, http.MethodPost, "/api/v1/users/me/friend-groups", `{"name":"  同学  "}`)
	if rec.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("创建分组状态 = %d/%d, body=%s", rec.Code, env.Code, rec.Body.String())
	}
	if store.created == nil || store.created.Name != "同学" {
		t.Errorf("创建分组名称 = %+v, want trimmed 同学", store.created)
	}

	store.createErr = ErrGroupLimit
	rec, env = doJSON(t, engine, http.MethodPost, "/api/v1/users/me/friend-groups", `{"name":"新分组"}`)
	if rec.Code != http.StatusConflict || env.Code != 40901 {
		t.Fatalf("分组上限映射 = %d/%d, want 409/40901", rec.Code, env.Code)
	}
	store.createErr = ErrGroupNameTaken
	rec, env = doJSON(t, engine, http.MethodPost, "/api/v1/users/me/friend-groups", `{"name":"新分组"}`)
	if rec.Code != http.StatusConflict || env.Code != 40901 {
		t.Fatalf("重名分组映射 = %d/%d, want 409/40901", rec.Code, env.Code)
	}
}
