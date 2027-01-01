package interaction

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bwmarrin/snowflake"
	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/middleware"
)

// testBodyLimit 是处理器测试使用的评论请求体上限，便于精确构造边界请求。
const testBodyLimit = 16384

func init() {
	gin.SetMode(gin.TestMode)
}

// newHandlerEngine 组装与生产路由一致的测试引擎。
// actorID 为 0 时不注入身份，用于验证未登录请求。
func newHandlerEngine(t *testing.T, store Store, actorID int64, bodyLimit int64) *gin.Engine {
	t.Helper()

	node, err := snowflake.NewNode(1)
	if err != nil {
		t.Fatalf("创建雪花节点失败: %v", err)
	}
	handler := NewHandler(NewService(Options{
		Repo: store,
		IDs:  node,
		Page: testPageConfig,
	}))

	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if actorID != 0 {
			ctx := auth.WithIdentity(c.Request.Context(), auth.Identity{UserID: actorID, JTI: "test"})
			c.Request = c.Request.WithContext(ctx)
		}
		c.Next()
	})

	authMW := func(c *gin.Context) {
		if _, ok := auth.IdentityFromContext(c.Request.Context()); !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 40101, "message": "未登录"})
			return
		}
		c.Next()
	}

	v1 := engine.Group("/api/v1")
	// 与 router/v1.go 保持同一中间件顺序：评论先限制请求体再鉴权。
	v1.PUT("/posts/:postId/like", authMW, handler.Like)
	v1.DELETE("/posts/:postId/like", authMW, handler.Unlike)
	v1.PUT("/posts/:postId/collect", authMW, handler.Collect)
	v1.DELETE("/posts/:postId/collect", authMW, handler.Uncollect)
	v1.POST("/posts/:postId/comments", middleware.BodyLimit(bodyLimit), authMW, handler.CreateComment)
	v1.GET("/posts/:postId/comments", handler.ListComments)
	v1.GET("/posts/:postId/comments/:commentId/replies", handler.ListReplies)
	v1.PUT("/comments/:commentId/like", authMW, handler.LikeComment)
	v1.DELETE("/comments/:commentId/like", authMW, handler.UnlikeComment)
	v1.GET("/posts/:postId/interaction", authMW, handler.State)
	v1.GET("/users/me/likes", authMW, handler.LikedPosts)
	v1.GET("/users/me/collects", authMW, handler.CollectedPosts)
	return engine
}

type envelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func doJSON(t *testing.T, engine *gin.Engine, method, path, body string) (*httptest.ResponseRecorder, envelope) {
	t.Helper()

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)

	var env envelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &env); err != nil {
		t.Fatalf("解析响应失败: %v, body=%s", err, recorder.Body.String())
	}
	return recorder, env
}

func TestWriteRoutesRequireIdentity(t *testing.T) {
	store := newFakeStore()
	store.addPost(100, 8)
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPut, "/api/v1/posts/100/like", ""},
		{http.MethodDelete, "/api/v1/posts/100/like", ""},
		{http.MethodPut, "/api/v1/posts/100/collect", ""},
		{http.MethodDelete, "/api/v1/posts/100/collect", ""},
		{http.MethodPost, "/api/v1/posts/100/comments", `{"content":"hi"}`},
		{http.MethodPut, "/api/v1/comments/1/like", ""},
		{http.MethodDelete, "/api/v1/comments/1/like", ""},
		{http.MethodGet, "/api/v1/posts/100/interaction", ""},
		{http.MethodGet, "/api/v1/users/me/likes", ""},
		{http.MethodGet, "/api/v1/users/me/collects", ""},
	}
	for _, tc := range cases {
		recorder, env := doJSON(t, engine, tc.method, tc.path, tc.body)
		if recorder.Code != http.StatusUnauthorized || env.Code != 40101 {
			t.Fatalf("%s %s 状态码 = %d, code = %d, want 401/40101",
				tc.method, tc.path, recorder.Code, env.Code)
		}
	}
	if store.likeCalls != 0 || store.commentCalls != 0 {
		t.Error("未登录请求不应访问存储")
	}
}

func TestCreateCommentRejectsOversizedBodyBeforeAuth(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	// 未携带身份且请求体超限：应先返回 413，不进入鉴权与业务处理。
	body := `{"content":"` + strings.Repeat("a", testBodyLimit) + `"}`
	recorder, env := doJSON(t, engine, http.MethodPost, "/api/v1/posts/100/comments", body)

	if recorder.Code != http.StatusRequestEntityTooLarge || env.Code != 41301 {
		t.Fatalf("状态码 = %d, code = %d, want 413/41301", recorder.Code, env.Code)
	}
	if store.commentCalls != 0 {
		t.Error("超限请求不应访问存储")
	}
}

func TestCreateCommentAcceptsEscapedEmojiAtDefaultLimit(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = authorFor(7)
	store.addPost(100, 8)
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	// 1000 个非 BMP 字符全部使用 JSON Unicode 转义：每个码点 12 字节，共 12014 字节。
	body := `{"content":"` + strings.Repeat(`\ud83d\ude00`, 1000) + `"}`
	if len(body) != 12014 {
		t.Fatalf("请求体长度 = %d, want 12014", len(body))
	}

	recorder, _ := doJSON(t, engine, http.MethodPost, "/api/v1/posts/100/comments", body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200, body=%s", recorder.Code, recorder.Body.String())
	}
	if store.commentCalls != 1 {
		t.Fatalf("写入次数 = %d, want 1", store.commentCalls)
	}
	if got := len([]rune(store.comments[0].Content)); got != 1000 {
		t.Errorf("评论码点数 = %d, want 1000", got)
	}
}

func TestCreateCommentRejectsInvalidContent(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = authorFor(7)
	store.addPost(100, 8)
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	cases := map[string]string{
		"null":    `{"content":null}`,
		"缺失字段":    `{}`,
		"空字符串":    `{"content":"   "}`,
		"含 NUL":   `{"content":"a\u0000b"}`,
		"超长":      `{"content":"` + strings.Repeat("好", 1001) + `"}`,
		"未定义字段":   `{"content":"a","user_id":"9"}`,
		"非法 JSON": `{"content":`,
		"尾随内容":    `{"content":"a"}{}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			recorder, env := doJSON(t, engine, http.MethodPost, "/api/v1/posts/100/comments", body)
			if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
				t.Fatalf("状态码 = %d, code = %d, want 400/40001", recorder.Code, env.Code)
			}
		})
	}
	if store.commentCalls != 0 {
		t.Errorf("参数错误时不应写入，实际调用 %d 次", store.commentCalls)
	}
}

func TestCreateCommentMapsCommitUncertainTo503(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = authorFor(7)
	store.addPost(100, 8)
	store.commentErr = errors.Join(ErrCommitUncertain, errors.New("bad connection"))
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodPost, "/api/v1/posts/100/comments", `{"content":"hi"}`)
	if recorder.Code != http.StatusServiceUnavailable || env.Code != 50301 {
		t.Fatalf("状态码 = %d, code = %d, want 503/50301", recorder.Code, env.Code)
	}
	if !strings.Contains(env.Message, "评论可能已创建") {
		t.Errorf("message = %q，应提示评论可能已创建", env.Message)
	}
}

func TestLikeRoutesRejectInvalidPostID(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	for _, id := range []string{"abc", "0", "01", "-1", "1.0"} {
		recorder, env := doJSON(t, engine, http.MethodPut, "/api/v1/posts/"+id+"/like", "")
		if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
			t.Fatalf("id=%q 状态码 = %d, code = %d, want 400/40001", id, recorder.Code, env.Code)
		}
	}
	if store.likeCalls != 0 {
		t.Error("非法 postId 不应访问存储")
	}
}

func TestLikeRouteReturnsStateAndCount(t *testing.T) {
	store := newFakeStore()
	store.addPost(100, 8)
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodPut, "/api/v1/posts/100/like", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200, body=%s", recorder.Code, recorder.Body.String())
	}
	var data struct {
		Liked     bool  `json:"liked"`
		LikeCount int64 `json:"like_count"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if !data.Liked || data.LikeCount != 1 {
		t.Errorf("data = %+v, want liked=true like_count=1", data)
	}

	// 取消点赞返回 liked=false 与最新计数。
	recorder, env = doJSON(t, engine, http.MethodDelete, "/api/v1/posts/100/like", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", recorder.Code)
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if data.Liked || data.LikeCount != 0 {
		t.Errorf("data = %+v, want liked=false like_count=0", data)
	}
}

func TestCollectRouteReturnsStateAndCount(t *testing.T) {
	store := newFakeStore()
	store.addPost(100, 8)
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodPut, "/api/v1/posts/100/collect", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", recorder.Code)
	}
	var data struct {
		Collected    bool  `json:"collected"`
		CollectCount int64 `json:"collect_count"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if !data.Collected || data.CollectCount != 1 {
		t.Errorf("data = %+v, want collected=true collect_count=1", data)
	}
}

func TestInteractionRoutesReturnNotFound(t *testing.T) {
	store := newFakeStore()
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPut, "/api/v1/posts/999/like", ""},
		{http.MethodDelete, "/api/v1/posts/999/like", ""},
		{http.MethodPut, "/api/v1/posts/999/collect", ""},
		{http.MethodDelete, "/api/v1/posts/999/collect", ""},
		{http.MethodPost, "/api/v1/posts/999/comments", `{"content":"hi"}`},
		{http.MethodGet, "/api/v1/posts/999/comments", ""},
		{http.MethodGet, "/api/v1/posts/999/interaction", ""},
	}
	for _, tc := range cases {
		recorder, env := doJSON(t, engine, tc.method, tc.path, tc.body)
		if recorder.Code != http.StatusNotFound || env.Code != 40401 {
			t.Fatalf("%s %s 状态码 = %d, code = %d, want 404/40401",
				tc.method, tc.path, recorder.Code, env.Code)
		}
	}
}

func TestInteractionStateResponse(t *testing.T) {
	store := newFakeStore()
	store.addPost(100, 8)
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	if _, env := doJSON(t, engine, http.MethodPut, "/api/v1/posts/100/like", ""); env.Code != 0 {
		t.Fatalf("点赞失败: %+v", env)
	}

	recorder, env := doJSON(t, engine, http.MethodGet, "/api/v1/posts/100/interaction", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", recorder.Code)
	}
	var data map[string]any
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if data["liked"] != true || data["collected"] != false {
		t.Errorf("data = %v, want liked=true collected=false", data)
	}
	// 互动状态不返回计数，避免与详情、列表两处数据口径。
	if _, ok := data["like_count"]; ok {
		t.Error("互动状态不应返回计数")
	}
}

func TestCreateCommentHandlerRejectsInvalidParentID(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = authorFor(7)
	store.addPost(100, 8)
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	for _, body := range []string{
		`{"content":"hi","parent_id":123}`,
		`{"content":"hi","parent_id":""}`,
		`{"content":"hi","parent_id":"0"}`,
		`{"content":"hi","parent_id":"01"}`,
		`{"content":"hi","parent_id":"-1"}`,
		`{"content":"hi","parent_id":"abc"}`,
		`{"content":"hi","parent_id":" 1"}`,
	} {
		recorder, env := doJSON(t, engine, http.MethodPost, "/api/v1/posts/100/comments", body)
		if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
			t.Errorf("body=%s 状态码 = %d, code = %d, want 400/40001", body, recorder.Code, env.Code)
		}
	}
	if store.commentCalls != 0 {
		t.Error("非法 parent_id 不应写入评论")
	}
	// parent_id 为 null 等价于一级评论。
	recorder, _ := doJSON(t, engine, http.MethodPost, "/api/v1/posts/100/comments", `{"content":"hi","parent_id":null}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("parent_id=null 应成功，状态码 = %d, body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestCreateReplyResponseIncludesRootAndReplyToUser(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = authorFor(7)
	store.authors[8] = authorFor(8)
	store.addPost(100, 8)
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodPost, "/api/v1/posts/100/comments", `{"content":"楼层"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("创建一级评论失败: %s", recorder.Body.String())
	}
	var rootData struct {
		Comment struct {
			ID string `json:"id"`
		} `json:"comment"`
		Root *struct {
			ID string `json:"id"`
		} `json:"root"`
	}
	if err := json.Unmarshal(env.Data, &rootData); err != nil {
		t.Fatal(err)
	}
	if rootData.Root != nil {
		t.Errorf("一级评论 root 应为 null: %s", env.Data)
	}
	parentID := rootData.Comment.ID
	recorder, env = doJSON(t, engine, http.MethodPost, "/api/v1/posts/100/comments",
		`{"content":"回复","parent_id":"`+parentID+`"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("创建回复失败: %s", recorder.Body.String())
	}
	var data struct {
		Comment struct {
			RootID      *string `json:"root_id"`
			ParentID    *string `json:"parent_id"`
			ReplyToUser *struct {
				ID string `json:"id"`
			} `json:"reply_to_user"`
			ReplyCount int  `json:"reply_count"`
			LikeCount  int  `json:"like_count"`
			Liked      bool `json:"liked"`
			Relation   any  `json:"relation"`
		} `json:"comment"`
		CommentCount int64 `json:"comment_count"`
		Root         *struct {
			ID         string `json:"id"`
			ReplyCount int64  `json:"reply_count"`
		} `json:"root"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatal(err)
	}
	if data.Root == nil || data.Root.ID != parentID || data.Root.ReplyCount != 1 {
		t.Errorf("root = %+v", data.Root)
	}
	if data.Comment.RootID == nil || *data.Comment.RootID != parentID ||
		data.Comment.ParentID == nil || *data.Comment.ParentID != parentID {
		t.Errorf("reply root/parent 缺失: %s", env.Data)
	}
	if data.Comment.ReplyToUser == nil || data.Comment.ReplyToUser.ID != "7" {
		t.Errorf("reply_to_user 缺失: %s", env.Data)
	}
	if data.Comment.ReplyCount != 0 || data.Comment.LikeCount != 0 || data.Comment.Liked || data.Comment.Relation != nil {
		t.Errorf("reply 默认字段不符: %s", env.Data)
	}
}

func TestCommentLikeRoutes(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = authorFor(7)
	store.authors[8] = authorFor(8)
	store.addPost(100, 8)
	store.comments = append(store.comments, Comment{
		ID: 50, PostID: 100, AuthorID: 8, Content: "评论", Status: StatusNormal,
	})
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodPut, "/api/v1/comments/50/like", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("点赞评论失败: %s", recorder.Body.String())
	}
	var data struct {
		Liked     bool  `json:"liked"`
		LikeCount int64 `json:"like_count"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatal(err)
	}
	if !data.Liked || data.LikeCount != 1 {
		t.Errorf("like data = %+v", data)
	}
	// 重复点赞幂等。
	recorder, env = doJSON(t, engine, http.MethodPut, "/api/v1/comments/50/like", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("重复点赞失败: %d", recorder.Code)
	}
	if err := json.Unmarshal(env.Data, &data); err != nil || !data.Liked || data.LikeCount != 1 {
		t.Errorf("重复点赞 data = %+v err=%v", data, err)
	}
	recorder, env = doJSON(t, engine, http.MethodDelete, "/api/v1/comments/50/like", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("取消点赞失败: %d", recorder.Code)
	}
	if err := json.Unmarshal(env.Data, &data); err != nil || data.Liked || data.LikeCount != 0 {
		t.Errorf("取消点赞 data = %+v err=%v", data, err)
	}
}

func TestCommentRoutesMapAuthErrors(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = authorFor(7)
	store.authors[8] = authorFor(8)
	store.addPost(100, 8)
	store.commentErr = ErrAccountUnauthorized
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodPost, "/api/v1/posts/100/comments", `{"content":"hi"}`)
	if recorder.Code != http.StatusUnauthorized || env.Code != 40101 {
		t.Fatalf("未授权 = %d/%d, want 401/40101", recorder.Code, env.Code)
	}
	store.commentErr = ErrAccountForbidden
	recorder, env = doJSON(t, engine, http.MethodPost, "/api/v1/posts/100/comments", `{"content":"hi"}`)
	if recorder.Code != http.StatusForbidden || env.Code != 40301 {
		t.Fatalf("禁用 = %d/%d, want 403/40301", recorder.Code, env.Code)
	}
	store.commentErr = nil
	store.comments = append(store.comments, Comment{ID: 50, PostID: 100, AuthorID: 8, Status: StatusNormal})
	store.commentTargetErr = ErrCommentNotFound
	recorder, env = doJSON(t, engine, http.MethodPut, "/api/v1/comments/50/like", "")
	if recorder.Code != http.StatusNotFound || env.Code != 40401 || !strings.Contains(env.Message, "评论不存在") {
		t.Fatalf("点赞不存在 = %d/%d %q", recorder.Code, env.Code, env.Message)
	}
	store.commentTargetErr = nil
	store.likeCommentErr = ErrAccountForbidden
	recorder, env = doJSON(t, engine, http.MethodPut, "/api/v1/comments/50/like", "")
	if recorder.Code != http.StatusForbidden || env.Code != 40301 {
		t.Fatalf("点赞禁用 = %d/%d, want 403/40301", recorder.Code, env.Code)
	}
}

func TestCreateReplyMapsCommitUncertainTo503(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = authorFor(7)
	store.authors[8] = authorFor(8)
	store.addPost(100, 8)
	store.comments = append(store.comments, Comment{ID: 50, PostID: 100, AuthorID: 8, Status: StatusNormal})
	store.commentErr = ErrCommitUncertain
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodPost, "/api/v1/posts/100/comments", `{"content":"hi","parent_id":"50"}`)
	if recorder.Code != http.StatusServiceUnavailable || env.Code != 50301 {
		t.Fatalf("状态码 = %d, code = %d, want 503/50301", recorder.Code, env.Code)
	}
	if !strings.Contains(env.Message, "回复可能已创建") {
		t.Errorf("message = %q，应提示回复可能已创建", env.Message)
	}
}

func TestListRepliesRoute(t *testing.T) {
	store := newFakeStore()
	store.authors[7] = authorFor(7)
	store.addPost(100, 8)
	store.comments = append(store.comments,
		Comment{ID: 50, PostID: 100, AuthorID: 7, Status: StatusNormal},
		Comment{ID: 60, PostID: 100, RootID: 50, ParentID: 50, ReplyToUserID: 7, AuthorID: 7, Status: StatusNormal},
	)
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodGet, "/api/v1/posts/100/comments/50/replies", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	var page struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(env.Data, &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != "60" {
		t.Fatalf("page = %+v err=%v", page, err)
	}
	recorder, env = doJSON(t, engine, http.MethodGet, "/api/v1/posts/100/comments/404/replies", "")
	if recorder.Code != http.StatusNotFound || env.Code != 40401 || !strings.Contains(env.Message, "评论不存在") {
		t.Fatalf("楼层不存在 = %d/%d %q", recorder.Code, env.Code, env.Message)
	}
	for _, id := range []string{"0", "01", "-1", "abc"} {
		recorder, _ := doJSON(t, engine, http.MethodGet, "/api/v1/posts/100/comments/"+id+"/replies", "")
		if recorder.Code != http.StatusBadRequest {
			t.Errorf("commentId=%q 状态码 = %d, want 400", id, recorder.Code)
		}
	}
}

func TestListCommentsReturnsEmptyArrayAndCursor(t *testing.T) {
	store := newFakeStore()
	store.addPost(100, 8)
	// 评论列表是公开接口：不注入身份也能读取。
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	recorder, env := doJSON(t, engine, http.MethodGet, "/api/v1/posts/100/comments", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", recorder.Code)
	}
	var data struct {
		Items      []json.RawMessage `json:"items"`
		NextCursor *string           `json:"next_cursor"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if data.Items == nil {
		t.Fatal("items 为空时应返回 []，不能是 null")
	}
	if len(data.Items) != 0 || data.NextCursor != nil {
		t.Errorf("空列表 = %+v", data)
	}

	// 有下一页时 next_cursor 是本页最后一条评论 ID。
	store.comments = append(store.comments,
		Comment{ID: 10, PostID: 100, AuthorID: 7, Content: "a"},
		Comment{ID: 20, PostID: 100, AuthorID: 7, Content: "b"},
		Comment{ID: 30, PostID: 100, AuthorID: 7, Content: "c"},
	)
	_, env = doJSON(t, engine, http.MethodGet, "/api/v1/posts/100/comments?limit=2", "")
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if len(data.Items) != 2 || data.NextCursor == nil || *data.NextCursor != "20" {
		t.Fatalf("第一页 = %+v, next_cursor = %v", data.Items, data.NextCursor)
	}
}

func TestListCommentsRejectsInvalidPaging(t *testing.T) {
	store := newFakeStore()
	store.addPost(100, 8)
	engine := newHandlerEngine(t, store, 0, testBodyLimit)

	for _, query := range []string{"?limit=0", "?limit=51", "?limit=abc", "?cursor=0", "?cursor=abc", "?cursor=01"} {
		recorder, env := doJSON(t, engine, http.MethodGet, "/api/v1/posts/100/comments"+query, "")
		if recorder.Code != http.StatusBadRequest || env.Code != 40001 {
			t.Fatalf("%s 状态码 = %d, code = %d, want 400/40001", query, recorder.Code, env.Code)
		}
	}
}

func TestLikedPostsReturnsPostObjects(t *testing.T) {
	store := newFakeStore()
	store.authors[8] = authorFor(8)
	store.addPost(100, 8)
	engine := newHandlerEngine(t, store, 7, testBodyLimit)

	if _, env := doJSON(t, engine, http.MethodPut, "/api/v1/posts/100/like", ""); env.Code != 0 {
		t.Fatalf("点赞失败: %+v", env)
	}

	recorder, env := doJSON(t, engine, http.MethodGet, "/api/v1/users/me/likes", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", recorder.Code)
	}
	var data struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if len(data.Items) != 1 {
		t.Fatalf("items = %+v, want 1 条", data.Items)
	}
	item := data.Items[0]
	// 元素结构与帖子列表一致：id/content/author/三个计数/时间。
	for _, field := range []string{"id", "content", "author", "like_count", "comment_count", "collect_count", "created_at", "updated_at"} {
		if _, ok := item[field]; !ok {
			t.Errorf("帖子对象缺少字段 %q: %v", field, item)
		}
	}
	if item["id"] != "100" {
		t.Errorf("id = %v, want \"100\"", item["id"])
	}
}
