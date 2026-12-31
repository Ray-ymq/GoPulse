package notification

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/config"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// fakeStore 是通知存储桩，实现 Service 依赖的 Store。
type fakeStore struct {
	items     []Item
	listErr   error
	unread    int64
	unreadErr error
	markErr   error
	allErr    error
	updated   int64

	listParams []ListParams
	markCalls  [][2]int64
	allCalls   []int64
}

func (s *fakeStore) List(_ context.Context, params ListParams) ([]Item, error) {
	s.listParams = append(s.listParams, params)
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.items, nil
}

func (s *fakeStore) UnreadCount(_ context.Context, _ int64) (int64, error) {
	return s.unread, s.unreadErr
}

func (s *fakeStore) MarkRead(_ context.Context, notificationID, receiverID int64) error {
	s.markCalls = append(s.markCalls, [2]int64{notificationID, receiverID})
	return s.markErr
}

func (s *fakeStore) MarkAllRead(_ context.Context, receiverID int64) (int64, error) {
	s.allCalls = append(s.allCalls, receiverID)
	return s.updated, s.allErr
}

func newHandlerEngine(t *testing.T, store Store, userID int64) *gin.Engine {
	t.Helper()

	handler := NewHandler(NewService(Options{
		Repo: store,
		Page: config.NotificationPageConfig{DefaultLimit: 20, MaxLimit: 50},
	}))

	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if userID != 0 {
			ctx := auth.WithIdentity(c.Request.Context(), auth.Identity{UserID: userID, JTI: "test"})
			c.Request = c.Request.WithContext(ctx)
		}
		c.Next()
	})

	v1 := engine.Group("/api/v1/notifications")
	v1.GET("", handler.List)
	v1.GET("/unread-count", handler.UnreadCount)
	v1.POST("/read-all", handler.MarkAllRead)
	v1.POST("/:notificationId/read", handler.MarkRead)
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

func testItem(id, actorID int64) Item {
	return Item{
		Notification: Notification{
			ID:         id,
			ReceiverID: 7,
			ActorID:    actorID,
			Type:       TypeFollow,
			CreatedAt:  time.UnixMilli(1797147882000).UTC(),
		},
		Actor: Author{ID: actorID, Username: "alice", Nickname: "Alice"},
	}
}

func TestListReturnsNotifications(t *testing.T) {
	store := &fakeStore{items: []Item{testItem(9001, 11)}}
	engine := newHandlerEngine(t, store, 7)

	recorder, env := doRequest(t, engine, http.MethodGet, "/api/v1/notifications")
	if recorder.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("状态码 = %d, code = %d, want 200/0", recorder.Code, env.Code)
	}

	var page struct {
		Items []struct {
			ID    string `json:"id"`
			Type  int    `json:"type"`
			Actor struct {
				ID       string `json:"id"`
				Username string `json:"username"`
				Nickname string `json:"nickname"`
			} `json:"actor"`
			PostID    *string `json:"post_id"`
			CommentID *string `json:"comment_id"`
			IsRead    bool    `json:"is_read"`
			CreatedAt string  `json:"created_at"`
		} `json:"items"`
		NextCursor *string `json:"next_cursor"`
	}
	if err := json.Unmarshal(env.Data, &page); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}

	if len(page.Items) != 1 {
		t.Fatalf("items 条数 = %d, want 1", len(page.Items))
	}
	item := page.Items[0]
	if item.ID != "9001" || item.Type != int(TypeFollow) {
		t.Errorf("通知字段不符: %+v", item)
	}
	if item.Actor.ID != "11" || item.Actor.Username != "alice" {
		t.Errorf("触发者字段不符: %+v", item.Actor)
	}
	// 关注通知没有关联帖子与评论，字段应省略。
	if item.PostID != nil || item.CommentID != nil {
		t.Errorf("关注通知不应返回 post_id/comment_id: %+v", item)
	}
	if strings.Contains(string(env.Data), `"root_id"`) {
		t.Errorf("root_id 为 0 时应省略: %s", env.Data)
	}
	if item.IsRead {
		t.Error("新通知应为未读")
	}
	if item.CreatedAt != "2026-12-13T07:44:42Z" {
		t.Errorf("created_at = %q", item.CreatedAt)
	}
	if page.NextCursor != nil {
		t.Errorf("末页 next_cursor 应为 null，实际为 %v", *page.NextCursor)
	}

	// 仓储按 limit + 1 查询，接收者 ID 来自鉴权上下文。
	if len(store.listParams) != 1 || store.listParams[0].Limit != 21 || store.listParams[0].ReceiverID != 7 {
		t.Errorf("查询参数不符: %+v", store.listParams)
	}
}

func TestListReturnsRootIDWhenPresent(t *testing.T) {
	item := testItem(9001, 11)
	item.Notification.Type = TypeReply
	item.Notification.PostID = 500
	item.Notification.CommentID = 600
	item.Notification.RootID = 700
	store := &fakeStore{items: []Item{item}}
	engine := newHandlerEngine(t, store, 7)

	_, env := doRequest(t, engine, http.MethodGet, "/api/v1/notifications")
	var page struct {
		Items []struct {
			Type      int     `json:"type"`
			PostID    *string `json:"post_id"`
			CommentID *string `json:"comment_id"`
			RootID    *string `json:"root_id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(env.Data, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("items = %+v", page.Items)
	}
	got := page.Items[0]
	if got.Type != int(TypeReply) || got.PostID == nil || *got.PostID != "500" ||
		got.CommentID == nil || *got.CommentID != "600" || got.RootID == nil || *got.RootID != "700" {
		t.Errorf("item = %+v", got)
	}
}

func TestListEmptyReturnsArrayAndNullCursor(t *testing.T) {
	engine := newHandlerEngine(t, &fakeStore{}, 7)

	_, env := doRequest(t, engine, http.MethodGet, "/api/v1/notifications")
	if !strings.Contains(string(env.Data), `"items":[]`) {
		t.Errorf("空列表应序列化为 []，实际为 %s", env.Data)
	}
	if !strings.Contains(string(env.Data), `"next_cursor":null`) {
		t.Errorf("末页 next_cursor 应为 null，实际为 %s", env.Data)
	}
}

func TestListPagination(t *testing.T) {
	items := make([]Item, 0, 21)
	for i := 0; i < 21; i++ {
		items = append(items, testItem(int64(9000-i), 11))
	}
	store := &fakeStore{items: items}
	engine := newHandlerEngine(t, store, 7)

	_, env := doRequest(t, engine, http.MethodGet, "/api/v1/notifications?limit=20")
	var page struct {
		Items      []json.RawMessage `json:"items"`
		NextCursor *string           `json:"next_cursor"`
	}
	if err := json.Unmarshal(env.Data, &page); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if len(page.Items) != 20 {
		t.Fatalf("items 条数 = %d, want 20", len(page.Items))
	}
	// 多取一条用于判断下一页，游标是本页最后一条。
	if page.NextCursor == nil || *page.NextCursor != "8981" {
		t.Fatalf("next_cursor = %v, want 8981", page.NextCursor)
	}

	// 游标透传给仓储。
	doRequest(t, engine, http.MethodGet, "/api/v1/notifications?cursor=8981&limit=5")
	if got := store.listParams[len(store.listParams)-1]; got.Cursor != 8981 || got.Limit != 6 {
		t.Errorf("游标查询参数不符: %+v", got)
	}
}

func TestListRejectsInvalidPaging(t *testing.T) {
	store := &fakeStore{}
	engine := newHandlerEngine(t, store, 7)

	paths := []string{
		"/api/v1/notifications?limit=0",
		"/api/v1/notifications?limit=51",
		"/api/v1/notifications?limit=abc",
		"/api/v1/notifications?limit=01",
		"/api/v1/notifications?limit=-1",
		"/api/v1/notifications?cursor=0",
		"/api/v1/notifications?cursor=abc",
		"/api/v1/notifications?cursor=%201",
	}
	for _, path := range paths {
		recorder, env := doRequest(t, engine, http.MethodGet, path)
		if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
			t.Errorf("%s 状态码 = %d, code = %d, want 400/40001", path, recorder.Code, env.Code)
		}
	}
	if len(store.listParams) != 0 {
		t.Error("非法参数不应访问存储")
	}
}

func TestUnreadCount(t *testing.T) {
	engine := newHandlerEngine(t, &fakeStore{unread: 12}, 7)

	recorder, env := doRequest(t, engine, http.MethodGet, "/api/v1/notifications/unread-count")
	if recorder.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("状态码 = %d, code = %d, want 200/0", recorder.Code, env.Code)
	}
	var data struct {
		UnreadCount int64 `json:"unread_count"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if data.UnreadCount != 12 {
		t.Errorf("unread_count = %d, want 12", data.UnreadCount)
	}
}

func TestMarkRead(t *testing.T) {
	store := &fakeStore{}
	engine := newHandlerEngine(t, store, 7)

	recorder, env := doRequest(t, engine, http.MethodPost, "/api/v1/notifications/9001/read")
	if recorder.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("状态码 = %d, code = %d, want 200/0", recorder.Code, env.Code)
	}
	if len(store.markCalls) != 1 || store.markCalls[0] != [2]int64{9001, 7} {
		t.Errorf("已读调用参数不符: %+v", store.markCalls)
	}
	// 成功响应不返回 data。
	if len(env.Data) != 0 {
		t.Errorf("成功响应不应返回 data: %s", env.Data)
	}
}

func TestMarkReadRejectsInvalidID(t *testing.T) {
	store := &fakeStore{}
	engine := newHandlerEngine(t, store, 7)

	for _, id := range []string{"0", "01", "-1", "abc"} {
		recorder, env := doRequest(t, engine, http.MethodPost, "/api/v1/notifications/"+id+"/read")
		if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
			t.Errorf("id=%q 状态码 = %d, code = %d, want 400/40001", id, recorder.Code, env.Code)
		}
	}
	if len(store.markCalls) != 0 {
		t.Error("非法 ID 不应访问存储")
	}
}

func TestMarkReadNotFound(t *testing.T) {
	store := &fakeStore{markErr: ErrNotFound}
	engine := newHandlerEngine(t, store, 7)

	recorder, env := doRequest(t, engine, http.MethodPost, "/api/v1/notifications/9001/read")
	if recorder.Code != http.StatusNotFound || env.Code != 40401 {
		t.Fatalf("状态码 = %d, code = %d, want 404/40401", recorder.Code, env.Code)
	}
	// 不区分「不存在」与「别人的通知」。
	if !strings.Contains(env.Message, "通知不存在") {
		t.Errorf("message = %q", env.Message)
	}
}

func TestMarkAllRead(t *testing.T) {
	store := &fakeStore{updated: 3}
	engine := newHandlerEngine(t, store, 7)

	recorder, env := doRequest(t, engine, http.MethodPost, "/api/v1/notifications/read-all")
	if recorder.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("状态码 = %d, code = %d, want 200/0", recorder.Code, env.Code)
	}
	var data struct {
		UpdatedCount int64 `json:"updated_count"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if data.UpdatedCount != 3 {
		t.Errorf("updated_count = %d, want 3", data.UpdatedCount)
	}
	if len(store.allCalls) != 1 || store.allCalls[0] != 7 {
		t.Errorf("全部已读调用参数不符: %+v", store.allCalls)
	}
}

func TestHandlersRequireIdentity(t *testing.T) {
	store := &fakeStore{}
	engine := newHandlerEngine(t, store, 0)

	cases := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/notifications"},
		{http.MethodGet, "/api/v1/notifications/unread-count"},
		{http.MethodPost, "/api/v1/notifications/9001/read"},
		{http.MethodPost, "/api/v1/notifications/read-all"},
	}
	for _, tc := range cases {
		recorder, env := doRequest(t, engine, tc.method, tc.path)
		if recorder.Code != http.StatusUnauthorized || env.Code != 40101 {
			t.Errorf("%s %s 状态码 = %d, code = %d, want 401/40101",
				tc.method, tc.path, recorder.Code, env.Code)
		}
	}
	if len(store.listParams) != 0 || len(store.markCalls) != 0 || len(store.allCalls) != 0 {
		t.Error("未登录请求不应访问存储")
	}
}

func TestHandlersMapStoreFailure(t *testing.T) {
	store := &fakeStore{
		listErr:   errors.New("connection refused"),
		unreadErr: errors.New("connection refused"),
		markErr:   errors.New("connection refused"),
		allErr:    errors.New("connection refused"),
	}
	engine := newHandlerEngine(t, store, 7)

	cases := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/notifications"},
		{http.MethodGet, "/api/v1/notifications/unread-count"},
		{http.MethodPost, "/api/v1/notifications/9001/read"},
		{http.MethodPost, "/api/v1/notifications/read-all"},
	}
	for _, tc := range cases {
		recorder, env := doRequest(t, engine, tc.method, tc.path)
		if recorder.Code != http.StatusServiceUnavailable || env.Code != 50301 {
			t.Errorf("%s %s 状态码 = %d, code = %d, want 503/50301",
				tc.method, tc.path, recorder.Code, env.Code)
		}
	}
}
