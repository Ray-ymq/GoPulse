package post

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/snowflake"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/outbox"
)

// fakeStore 是 Store 的内存实现，用于隔离 MySQL。
type fakeStore struct {
	mu          sync.Mutex
	authors     map[int64]Author
	items       map[int64]Item
	created     []outbox.Event
	exists      map[int64]bool
	createErr   error
	findErr     error
	listErr     error
	existsErr   error
	createCalls int
	listCalls   int
	lastImages  []int64
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		authors: map[int64]Author{},
		items:   map[int64]Item{},
		exists:  map[int64]bool{},
	}
}

func (f *fakeStore) Create(
	_ context.Context, _ int64, _ uint64, p *Post, imageIDs []int64, ev outbox.Event,
) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls++
	if f.createErr != nil {
		return f.createErr
	}
	f.lastImages = append([]int64(nil), imageIDs...)
	f.items[p.ID] = Item{Post: *p, Author: f.authors[p.AuthorID]}
	f.created = append(f.created, ev)
	return nil
}

func (f *fakeStore) Update(
	_ context.Context, actorID int64, _ uint64, postID int64, patch UpdatePatch,
) (*Post, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	item, ok := f.items[postID]
	if !ok || item.Post.Status != StatusNormal {
		return nil, ErrNotFound
	}
	if item.Post.AuthorID != actorID {
		return nil, ErrForbidden
	}
	p := item.Post
	if patch.Content != nil {
		p.Content = *patch.Content
	}
	if p.Content == "" && len(p.Images) == 0 && (!patch.ImageIDsSet || len(patch.ImageIDs) == 0) {
		return nil, invalid("正文和图片不能同时为空")
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	p.UpdatedAt = now
	p.EditedAt = &now
	f.items[postID] = Item{Post: p, Author: item.Author}
	return &p, nil
}

func (f *fakeStore) Delete(_ context.Context, actorID int64, _ uint64, postID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	item, ok := f.items[postID]
	if !ok || item.Post.Status != StatusNormal {
		return ErrNotFound
	}
	if item.Post.AuthorID != actorID {
		return ErrForbidden
	}
	delete(f.items, postID)
	return nil
}

func (f *fakeStore) FindByID(_ context.Context, postID int64) (*Item, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.findErr != nil {
		return nil, f.findErr
	}
	item, ok := f.items[postID]
	if !ok {
		return nil, ErrNotFound
	}
	return &item, nil
}

func (f *fakeStore) List(_ context.Context, params ListParams) ([]Item, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	if f.listErr != nil {
		return nil, f.listErr
	}

	ids := make([]int64, 0, len(f.items))
	for id, item := range f.items {
		if params.AuthorID != 0 && item.Post.AuthorID != params.AuthorID {
			continue
		}
		if params.Cursor != 0 && id >= params.Cursor {
			continue
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] > ids[j] })

	if params.Limit < len(ids) {
		ids = ids[:params.Limit]
	}
	items := make([]Item, 0, len(ids))
	for _, id := range ids {
		items = append(items, f.items[id])
	}
	return items, nil
}

func (f *fakeStore) FindAuthor(_ context.Context, userID int64) (*Author, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	author, ok := f.authors[userID]
	if !ok {
		return nil, ErrNotFound
	}
	return &author, nil
}

func (f *fakeStore) UserExists(_ context.Context, userID int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.existsErr != nil {
		return false, f.existsErr
	}
	return f.exists[userID], nil
}

// addPost 直接写入一条帖子，用于构造分页与读取场景。
func (f *fakeStore) addPost(id, authorID int64) {
	f.items[id] = Item{
		Post:   Post{ID: id, AuthorID: authorID, Content: "帖子", Status: StatusNormal},
		Author: f.authors[authorID],
	}
}

func newTestService(t *testing.T, mutate ...func(*fakeStore)) (*Service, *fakeStore) {
	t.Helper()

	node, err := snowflake.NewNode(1)
	if err != nil {
		t.Fatalf("创建雪花节点失败: %v", err)
	}
	store := newFakeStore()
	store.authors[7] = Author{ID: 7, Username: "alice", Nickname: "爱丽丝", AvatarURL: "https://example.com/a.png"}
	store.exists[7] = true

	for _, fn := range mutate {
		fn(store)
	}

	return NewService(Options{
		Repo: store,
		IDs:  node,
		Page: config.PostPageConfig{DefaultLimit: 20, MaxLimit: 50},
	}), store
}

func TestCreateWritesPostAndEvent(t *testing.T) {
	svc, store := newTestService(t)

	item, err := svc.Create(context.Background(), auth.Identity{UserID: 7}, CreateInput{Content: strPtr("  你好，GoPulse  ")})
	if err != nil {
		t.Fatalf("发帖失败: %v", err)
	}

	if item.Post.Content != "你好，GoPulse" {
		t.Errorf("正文 = %q，应去除首尾空白", item.Post.Content)
	}
	if item.Post.AuthorID != 7 {
		t.Errorf("作者 ID = %d, want 7", item.Post.AuthorID)
	}
	if item.Post.Status != StatusNormal {
		t.Errorf("status = %d, want %d", item.Post.Status, StatusNormal)
	}
	if item.Post.LikeCount != 0 || item.Post.CommentCount != 0 || item.Post.CollectCount != 0 {
		t.Errorf("新建帖子的计数应为 0: %+v", item.Post)
	}
	if !item.Post.CreatedAt.Equal(item.Post.UpdatedAt) {
		t.Errorf("updated_at (%s) 应等于 created_at (%s)", item.Post.UpdatedAt, item.Post.CreatedAt)
	}
	// created_at 取帖子 ID 的毫秒时间，不另外调用 time.Now()。
	wantTime := time.UnixMilli(snowflake.ID(item.Post.ID).Time()).UTC()
	if !item.Post.CreatedAt.Equal(wantTime) {
		t.Errorf("created_at = %s, want %s（帖子 ID 的毫秒时间）", item.Post.CreatedAt, wantTime)
	}
	if item.Author.Username != "alice" {
		t.Errorf("响应中的作者 = %+v，应为写入前读取的作者信息", item.Author)
	}

	if len(store.created) != 1 {
		t.Fatalf("事件数 = %d, want 1", len(store.created))
	}
	event := store.created[0]
	if event.Type != outbox.TypePostCreated {
		t.Errorf("事件类型 = %q, want post_created", event.Type)
	}
	if event.ID == item.Post.ID {
		t.Error("事件 ID 不得复用帖子 ID")
	}
	payload, ok := event.Payload.(outbox.PostCreated)
	if !ok {
		t.Fatalf("payload 类型 = %T, want outbox.PostCreated", event.Payload)
	}
	if payload.PostID != formatID(item.Post.ID) || payload.ActorID != "7" {
		t.Errorf("payload = %+v，ID 应为十进制字符串", payload)
	}
	if payload.PublishedAtMS != item.Post.CreatedAt.UnixMilli() {
		t.Errorf("published_at_ms = %d, want %d", payload.PublishedAtMS, item.Post.CreatedAt.UnixMilli())
	}
	if !event.CreatedAt.Equal(item.Post.CreatedAt) {
		t.Errorf("事件 created_at = %s, 应与帖子一致", event.CreatedAt)
	}
}

func TestCreateRejectsInvalidContent(t *testing.T) {
	svc, store := newTestService(t)

	cases := map[string]*string{
		"缺少字段或 null": nil,
		"空字符串":       strPtr(""),
		"全空白":        strPtr(" \t\n"),
		"超长":         strPtr(strings.Repeat("字", 2001)),
		"含 NUL":      strPtr("a\x00b"),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			var validation *ValidationError
			if _, err := svc.Create(context.Background(), auth.Identity{UserID: 7}, CreateInput{Content: content}); !errors.As(err, &validation) {
				t.Fatalf("应返回 ValidationError，实际为 %v", err)
			}
		})
	}
	if store.createCalls != 0 {
		t.Errorf("参数错误时不应写入，实际调用 %d 次", store.createCalls)
	}
}

func TestCreateRequiresExistingAuthor(t *testing.T) {
	svc, store := newTestService(t)

	_, err := svc.Create(context.Background(), auth.Identity{UserID: 404}, CreateInput{Content: strPtr("hi")})
	if !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("作者不存在应返回 ErrUserNotFound，实际为 %v", err)
	}
	if store.createCalls != 0 {
		t.Error("作者行缺失时不应写入帖子")
	}
}

func TestCreateMapsStoreFailure(t *testing.T) {
	svc, _ := newTestService(t, func(f *fakeStore) { f.createErr = errors.New("connection refused") })

	_, err := svc.Create(context.Background(), auth.Identity{UserID: 7}, CreateInput{Content: strPtr("hi")})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("依赖失败应返回 ErrUnavailable，实际为 %v", err)
	}
}

func TestCreateReportsCommitUncertain(t *testing.T) {
	commitErr := errors.New("bad connection")
	svc, _ := newTestService(t, func(f *fakeStore) {
		f.createErr = errors.Join(ErrCommitUncertain, commitErr)
	})

	_, err := svc.Create(context.Background(), auth.Identity{UserID: 7}, CreateInput{Content: strPtr("hi")})
	if !errors.Is(err, ErrCommitUncertain) {
		t.Fatalf("提交报错应返回 ErrCommitUncertain，实际为 %v", err)
	}
	if !errors.Is(err, commitErr) {
		t.Fatalf("提交报错应保留底层错误，实际为 %v", err)
	}
}

func TestCreateAllowsImageOnlyPostAndPassesOrderedIDs(t *testing.T) {
	svc, store := newTestService(t)
	item, err := svc.Create(context.Background(), auth.Identity{UserID: 7}, CreateInput{
		ImageIDs: []string{"12", "11"},
	})
	if err != nil {
		t.Fatalf("纯图片帖失败: %v", err)
	}
	if item.Post.Content != "" {
		t.Errorf("纯图片帖正文 = %q, want 空字符串", item.Post.Content)
	}
	if len(store.lastImages) != 2 || store.lastImages[0] != 12 || store.lastImages[1] != 11 {
		t.Errorf("图片 ID = %v, want [12 11]（保持请求顺序）", store.lastImages)
	}
}

func TestCreateRejectsInvalidImageIDs(t *testing.T) {
	svc, store := newTestService(t)
	ten := make([]string, 10)
	for i := range ten {
		ten[i] = strings.Repeat("1", i+1)
	}
	cases := [][]string{
		{"1", "1"},
		{"0"},
		{"01"},
		{"1.0"},
		{"abc"},
		ten,
	}
	for _, ids := range cases {
		var validation *ValidationError
		if _, err := svc.Create(context.Background(), auth.Identity{UserID: 7}, CreateInput{
			ImageIDs: ids,
		}); !errors.As(err, &validation) {
			t.Fatalf("图片 ID %v 应返回 ValidationError，实际为 %v", ids, err)
		}
	}
	if store.createCalls != 0 {
		t.Errorf("参数错误时不应写入，实际 %d 次", store.createCalls)
	}
}

func TestUpdateValidatesFieldsAndOwnership(t *testing.T) {
	svc, store := newTestService(t)
	store.addPost(100, 7)
	store.addPost(101, 8)

	var validation *ValidationError
	if _, err := svc.Update(context.Background(), auth.Identity{UserID: 7}, 100, UpdateInput{}); !errors.As(err, &validation) {
		t.Fatalf("空更新应返回 ValidationError，实际为 %v", err)
	}
	if _, err := svc.Update(context.Background(), auth.Identity{UserID: 7}, 101, UpdateInput{
		Content: strPtr("hello"),
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("非作者编辑应返回 ErrForbidden，实际为 %v", err)
	}
	if _, err := svc.Update(context.Background(), auth.Identity{UserID: 7}, 999, UpdateInput{
		Content: strPtr("hello"),
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在帖子应返回 ErrNotFound，实际为 %v", err)
	}
	updated, err := svc.Update(context.Background(), auth.Identity{UserID: 7}, 100, UpdateInput{
		Content: strPtr("  new  "),
	})
	if err != nil {
		t.Fatalf("编辑失败: %v", err)
	}
	if updated.Post.Content != "new" || updated.Post.EditedAt == nil {
		t.Errorf("编辑结果 = %+v", updated.Post)
	}
}

func TestDeleteMapsOwnershipAndMissing(t *testing.T) {
	svc, store := newTestService(t)
	store.addPost(100, 7)
	store.addPost(101, 8)

	if err := svc.Delete(context.Background(), auth.Identity{UserID: 7}, 101); !errors.Is(err, ErrForbidden) {
		t.Fatalf("非作者删除应返回 ErrForbidden，实际为 %v", err)
	}
	if err := svc.Delete(context.Background(), auth.Identity{UserID: 7}, 100); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	if err := svc.Delete(context.Background(), auth.Identity{UserID: 7}, 100); !errors.Is(err, ErrNotFound) {
		t.Fatalf("重复删除应返回 ErrNotFound，实际为 %v", err)
	}
}

func TestGetReturnsNotFound(t *testing.T) {
	svc, _ := newTestService(t)

	if _, err := svc.Get(context.Background(), 404); !errors.Is(err, ErrNotFound) {
		t.Fatalf("应返回 ErrNotFound，实际为 %v", err)
	}
}

func TestListPaginatesWithExtraRow(t *testing.T) {
	svc, store := newTestService(t)
	store.addPost(30, 7)
	store.addPost(20, 7)
	store.addPost(10, 7)

	first, err := svc.List(context.Background(), ListInput{Limit: "2"})
	if err != nil {
		t.Fatalf("第一页失败: %v", err)
	}
	if len(first.Items) != 2 || first.Items[0].Post.ID != 30 || first.Items[1].Post.ID != 20 {
		t.Fatalf("第一页 = %+v，应按 ID 倒序返回 30、20", first.Items)
	}
	if first.NextCursor == nil || *first.NextCursor != 20 {
		t.Fatalf("next_cursor = %v, want 20（本页最后一条）", first.NextCursor)
	}

	second, err := svc.List(context.Background(), ListInput{Cursor: "20", Limit: "2"})
	if err != nil {
		t.Fatalf("第二页失败: %v", err)
	}
	if len(second.Items) != 1 || second.Items[0].Post.ID != 10 {
		t.Fatalf("第二页 = %+v，应只返回 10", second.Items)
	}
	if second.NextCursor != nil {
		t.Errorf("末页 next_cursor 应为 nil，实际为 %v", *second.NextCursor)
	}
}

func TestListEmptyResult(t *testing.T) {
	svc, _ := newTestService(t)

	page, err := svc.List(context.Background(), ListInput{})
	if err != nil {
		t.Fatalf("空列表不应报错: %v", err)
	}
	if len(page.Items) != 0 || page.NextCursor != nil {
		t.Errorf("空列表 = %+v, want 空且无游标", page)
	}
}

func TestListRejectsInvalidPaging(t *testing.T) {
	svc, store := newTestService(t)

	for _, in := range []ListInput{{Limit: "0"}, {Limit: "51"}, {Cursor: "abc"}} {
		var validation *ValidationError
		if _, err := svc.List(context.Background(), in); !errors.As(err, &validation) {
			t.Fatalf("%+v 应返回 ValidationError，实际为 %v", in, err)
		}
	}
	if store.listCalls != 0 {
		t.Errorf("参数错误时不应查询存储，实际调用 %d 次", store.listCalls)
	}
}

func TestListByAuthorRequiresExistingUser(t *testing.T) {
	svc, store := newTestService(t)

	if _, err := svc.ListByAuthor(context.Background(), 404, ListInput{}); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("作者不存在应返回 ErrUserNotFound，实际为 %v", err)
	}
	if store.listCalls != 0 {
		t.Error("作者不存在时不应查询帖子列表")
	}
}

func TestListByAuthorFiltersByAuthor(t *testing.T) {
	svc, store := newTestService(t)
	store.authors[8] = Author{ID: 8, Username: "bob"}
	store.exists[8] = true
	store.addPost(10, 7)
	store.addPost(11, 8)

	page, err := svc.ListByAuthor(context.Background(), 7, ListInput{})
	if err != nil {
		t.Fatalf("作者列表失败: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Post.ID != 10 {
		t.Fatalf("作者列表 = %+v，应只包含作者 7 的帖子", page.Items)
	}
}

func strPtr(v string) *string { return &v }
