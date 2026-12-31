package interaction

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
	"gopulse/internal/modules/post"
	"gopulse/internal/outbox"
)

// authCtx 为 service 写操作注入操作者身份。
func authCtx(userID int64) context.Context {
	return auth.WithIdentity(context.Background(), auth.Identity{UserID: userID, JTI: "test"})
}

// fakeStore 是 Store 的内存实现，用于隔离 MySQL。
type fakeStore struct {
	mu sync.Mutex

	authors      map[int64]post.Author
	posts        map[int64]int64 // 帖子 ID → 作者 ID，只保存可见帖子
	likes        map[[2]int64]Like
	collects     map[[2]int64]Collect
	commentLikes map[[2]int64]CommentLike
	comments     []Comment
	events       []outbox.Event

	counts map[int64]*counts // 帖子 ID → 三个计数

	targetErr        error
	authorErr        error
	likeErr          error
	unlikeErr        error
	collectErr       error
	commentErr       error
	listErr          error
	stateErr         error
	commentTargetErr error
	parentErr        error
	listRepliesErr   error
	likeCommentErr   error
	unlikeCommentErr error

	likeCalls         int
	unlikeCalls       int
	collectCalls      int
	commentCalls      int
	commentLikeCalls  int
	unlikeCommentCall int
}

type counts struct {
	like, collect, comment int64
}

// authorFor 构造测试作者，字段与帖子作者一致。
func authorFor(id int64) post.Author {
	return post.Author{ID: id, Username: "user", Nickname: "用户"}
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		authors:      map[int64]post.Author{},
		posts:        map[int64]int64{},
		likes:        map[[2]int64]Like{},
		collects:     map[[2]int64]Collect{},
		commentLikes: map[[2]int64]CommentLike{},
		counts:       map[int64]*counts{},
	}
}

// addPost 注册一条可见帖子。
func (f *fakeStore) addPost(postID, authorID int64) {
	f.posts[postID] = authorID
	if _, ok := f.counts[postID]; !ok {
		f.counts[postID] = &counts{}
	}
}

func (f *fakeStore) TargetAuthor(_ context.Context, postID int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.targetErr != nil {
		return 0, f.targetErr
	}
	authorID, ok := f.posts[postID]
	if !ok {
		return 0, ErrNotFound
	}
	return authorID, nil
}

func (f *fakeStore) FindAuthor(_ context.Context, userID int64) (*post.Author, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.authorErr != nil {
		return nil, f.authorErr
	}
	author, ok := f.authors[userID]
	if !ok {
		return nil, ErrNotFound
	}
	return &author, nil
}

func (f *fakeStore) Like(_ context.Context, l *Like, ev *outbox.Event) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.likeCalls++
	if f.likeErr != nil {
		return 0, f.likeErr
	}
	key := [2]int64{l.UserID, l.PostID}
	c, ok := f.counts[l.PostID]
	if !ok {
		return 0, ErrNotFound
	}
	if _, exists := f.likes[key]; exists {
		return c.like, errRelationExists
	}
	f.likes[key] = *l
	c.like++
	if ev != nil {
		f.events = append(f.events, *ev)
	}
	return c.like, nil
}

func (f *fakeStore) Unlike(_ context.Context, userID, postID int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unlikeCalls++
	if f.unlikeErr != nil {
		return 0, f.unlikeErr
	}
	c, ok := f.counts[postID]
	if !ok {
		return 0, ErrNotFound
	}
	key := [2]int64{userID, postID}
	if _, exists := f.likes[key]; exists {
		delete(f.likes, key)
		if c.like > 0 {
			c.like--
		}
	}
	return c.like, nil
}

func (f *fakeStore) Collect(_ context.Context, co *Collect) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.collectCalls++
	if f.collectErr != nil {
		return 0, f.collectErr
	}
	c, ok := f.counts[co.PostID]
	if !ok {
		return 0, ErrNotFound
	}
	key := [2]int64{co.UserID, co.PostID}
	if _, exists := f.collects[key]; exists {
		return c.collect, errRelationExists
	}
	f.collects[key] = *co
	c.collect++
	return c.collect, nil
}

func (f *fakeStore) Uncollect(_ context.Context, userID, postID int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.counts[postID]
	if !ok {
		return 0, ErrNotFound
	}
	key := [2]int64{userID, postID}
	if _, exists := f.collects[key]; exists {
		delete(f.collects, key)
		if c.collect > 0 {
			c.collect--
		}
	}
	return c.collect, nil
}

func (f *fakeStore) ParentTarget(_ context.Context, postID, parentID int64) (*ParentTarget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.parentErr != nil {
		return nil, f.parentErr
	}
	for _, c := range f.comments {
		if c.ID == parentID && c.PostID == postID && c.Status == StatusNormal {
			return &ParentTarget{
				ID:       c.ID,
				RootID:   c.RootID,
				AuthorID: c.AuthorID,
				Author:   f.authors[c.AuthorID],
			}, nil
		}
	}
	return nil, ErrCommentNotFound
}

func (f *fakeStore) CommentTarget(_ context.Context, commentID int64) (*CommentTarget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.commentTargetErr != nil {
		return nil, f.commentTargetErr
	}
	for _, c := range f.comments {
		if c.ID == commentID && c.Status == StatusNormal {
			postAuthorID, ok := f.posts[c.PostID]
			if !ok {
				break
			}
			return &CommentTarget{
				PostID:       c.PostID,
				PostAuthorID: postAuthorID,
				AuthorID:     c.AuthorID,
				RootID:       c.RootID,
			}, nil
		}
	}
	return nil, ErrCommentNotFound
}

func (f *fakeStore) CreateComment(_ context.Context, params CreateCommentParams) (*CreateCommentOutcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commentCalls++
	if f.commentErr != nil {
		return nil, f.commentErr
	}
	c := params.Comment
	counter, ok := f.counts[c.PostID]
	if !ok {
		return nil, ErrNotFound
	}
	var rootReplyCount int64
	if c.RootID != 0 {
		found := false
		for i := range f.comments {
			if f.comments[i].ID == c.RootID && f.comments[i].RootID == 0 && f.comments[i].Status == StatusNormal {
				f.comments[i].ReplyCount++
				rootReplyCount = f.comments[i].ReplyCount
				found = true
				break
			}
		}
		if !found {
			return nil, ErrCommentNotFound
		}
	}
	f.comments = append(f.comments, *c)
	counter.comment++
	if params.Event != nil {
		f.events = append(f.events, *params.Event)
	}
	return &CreateCommentOutcome{CommentCount: counter.comment, RootReplyCount: rootReplyCount}, nil
}

func (f *fakeStore) ListComments(_ context.Context, postID, cursor int64, limit int) ([]CommentItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	items := make([]CommentItem, 0, limit)
	for _, c := range f.comments {
		if c.PostID != postID || c.RootID != 0 || c.ID <= cursor || c.Status != StatusNormal {
			continue
		}
		item := CommentItem{Comment: c, Author: f.authors[c.AuthorID], PreviewReplies: []CommentItem{}}
		for _, r := range f.comments {
			if r.RootID == c.ID && r.Status == StatusNormal && len(item.PreviewReplies) < 2 {
				item.PreviewReplies = append(item.PreviewReplies, CommentItem{
					Comment: r, Author: f.authors[r.AuthorID], PreviewReplies: []CommentItem{},
				})
			}
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Comment.ID < items[j].Comment.ID })
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func (f *fakeStore) ListReplies(_ context.Context, postID, rootID, cursor int64, limit int) ([]CommentItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listRepliesErr != nil {
		return nil, f.listRepliesErr
	}
	foundRoot := false
	for _, c := range f.comments {
		if c.ID == rootID && c.PostID == postID && c.RootID == 0 && c.Status == StatusNormal {
			foundRoot = true
			break
		}
	}
	if !foundRoot {
		return nil, ErrCommentNotFound
	}
	items := make([]CommentItem, 0, limit)
	for _, c := range f.comments {
		if c.PostID != postID || c.RootID != rootID || c.ID <= cursor || c.Status != StatusNormal {
			continue
		}
		items = append(items, CommentItem{Comment: c, Author: f.authors[c.AuthorID], PreviewReplies: []CommentItem{}})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Comment.ID < items[j].Comment.ID })
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func (f *fakeStore) LikeComment(_ context.Context, like *CommentLike, ev *outbox.Event, _ uint64, target CommentTarget) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commentLikeCalls++
	if f.likeCommentErr != nil {
		return 0, f.likeCommentErr
	}
	var idx = -1
	for i := range f.comments {
		if f.comments[i].ID == like.CommentID {
			idx = i
			break
		}
	}
	if idx < 0 || f.comments[idx].Status != StatusNormal || f.comments[idx].PostID != target.PostID {
		return 0, ErrCommentNotFound
	}
	key := [2]int64{like.UserID, like.CommentID}
	if _, exists := f.commentLikes[key]; exists {
		return f.comments[idx].LikeCount, errRelationExists
	}
	f.commentLikes[key] = *like
	f.comments[idx].LikeCount++
	if ev != nil {
		f.events = append(f.events, *ev)
	}
	return f.comments[idx].LikeCount, nil
}

func (f *fakeStore) UnlikeComment(_ context.Context, userID, commentID int64, _ uint64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unlikeCommentCall++
	if f.unlikeCommentErr != nil {
		return 0, f.unlikeCommentErr
	}
	idx := -1
	for i := range f.comments {
		if f.comments[i].ID == commentID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return 0, ErrCommentNotFound
	}
	key := [2]int64{userID, commentID}
	if _, exists := f.commentLikes[key]; exists {
		delete(f.commentLikes, key)
		if f.comments[idx].LikeCount > 0 {
			f.comments[idx].LikeCount--
		}
	}
	return f.comments[idx].LikeCount, nil
}

func (f *fakeStore) State(_ context.Context, userID, postID int64) (bool, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stateErr != nil {
		return false, false, f.stateErr
	}
	_, liked := f.likes[[2]int64{userID, postID}]
	_, collected := f.collects[[2]int64{userID, postID}]
	return liked, collected, nil
}

func (f *fakeStore) LikedPosts(_ context.Context, userID, cursor int64, limit int) ([]PostItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	items := make([]PostItem, 0, limit)
	for key, like := range f.likes {
		if key[0] != userID || (cursor != 0 && like.ID >= cursor) {
			continue
		}
		items = append(items, PostItem{RelationID: like.ID, Item: post.Item{
			Post:   post.Post{ID: like.PostID, AuthorID: f.posts[like.PostID]},
			Author: f.authors[f.posts[like.PostID]],
		}})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].RelationID > items[j].RelationID })
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func (f *fakeStore) CollectedPosts(_ context.Context, userID, cursor int64, limit int) ([]PostItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	items := make([]PostItem, 0, limit)
	for key, collect := range f.collects {
		if key[0] != userID || (cursor != 0 && collect.ID >= cursor) {
			continue
		}
		items = append(items, PostItem{RelationID: collect.ID, Item: post.Item{
			Post:   post.Post{ID: collect.PostID, AuthorID: f.posts[collect.PostID]},
			Author: f.authors[f.posts[collect.PostID]],
		}})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].RelationID > items[j].RelationID })
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

// newTestService 构造使用内存 store 的 service，并注册两个账号与一条帖子。
// actor 7 是互动发起人，8 是帖子作者。
func newTestService(t *testing.T, mutate ...func(*fakeStore)) (*Service, *fakeStore) {
	t.Helper()

	node, err := snowflake.NewNode(1)
	if err != nil {
		t.Fatalf("创建雪花节点失败: %v", err)
	}
	store := newFakeStore()
	store.authors[7] = post.Author{ID: 7, Username: "actor", Nickname: "发起人"}
	store.authors[8] = post.Author{ID: 8, Username: "author", Nickname: "作者"}
	store.addPost(100, 8)

	for _, fn := range mutate {
		fn(store)
	}
	return NewService(Options{Repo: store, IDs: node, Page: testPageConfig}), store
}

func TestLikeWritesRelationCountAndEvent(t *testing.T) {
	svc, store := newTestService(t)

	state, err := svc.Like(context.Background(), 7, 100)
	if err != nil {
		t.Fatalf("点赞失败: %v", err)
	}
	if !state.Liked || state.LikeCount != 1 {
		t.Errorf("state = %+v, want liked=true like_count=1", state)
	}

	relation, ok := store.likes[[2]int64{7, 100}]
	if !ok {
		t.Fatal("点赞关系未写入")
	}
	if relation.ID <= 0 {
		t.Errorf("关系 ID = %d，应为雪花 ID", relation.ID)
	}
	if relation.CreatedAt.IsZero() || relation.CreatedAt.Location() != time.UTC {
		t.Errorf("created_at = %s，应显式写入 UTC 时间", relation.CreatedAt)
	}
	if relation.CreatedAt != relation.CreatedAt.Truncate(time.Millisecond) {
		t.Errorf("created_at = %s，应截断到毫秒", relation.CreatedAt)
	}

	if len(store.events) != 1 {
		t.Fatalf("事件数 = %d, want 1", len(store.events))
	}
	event := store.events[0]
	if event.Type != outbox.TypeLikeCreated {
		t.Errorf("事件类型 = %q, want like_created", event.Type)
	}
	if event.ID == relation.ID {
		t.Error("事件 ID 不得复用关系 ID")
	}
	payload, ok := event.Payload.(outbox.LikeCreated)
	if !ok {
		t.Fatalf("payload 类型 = %T, want outbox.LikeCreated", event.Payload)
	}
	// actor_id 是点赞人，receiver_id 是帖子作者。
	if payload.PostID != "100" || payload.ActorID != "7" || payload.ReceiverID != "8" {
		t.Errorf("payload = %+v, want post_id=100 actor_id=7 receiver_id=8", payload)
	}
	if !event.CreatedAt.Equal(relation.CreatedAt) {
		t.Errorf("事件 created_at = %s, 应与关系一致", event.CreatedAt)
	}
}

func TestLikeSelfWritesNoEvent(t *testing.T) {
	svc, store := newTestService(t)
	// 帖子作者自己点赞：允许，但不产生通知事件。
	store.posts[200] = 7
	store.counts[200] = &counts{}

	state, err := svc.Like(context.Background(), 7, 200)
	if err != nil {
		t.Fatalf("点赞自己的帖子应成功: %v", err)
	}
	if !state.Liked || state.LikeCount != 1 {
		t.Errorf("state = %+v", state)
	}
	if len(store.events) != 0 {
		t.Errorf("事件数 = %d, want 0（作者是自己时不写事件）", len(store.events))
	}
}

func TestLikeDuplicateIsIdempotent(t *testing.T) {
	svc, store := newTestService(t)
	ctx := context.Background()

	if _, err := svc.Like(ctx, 7, 100); err != nil {
		t.Fatalf("首次点赞失败: %v", err)
	}
	state, err := svc.Like(ctx, 7, 100)
	if err != nil {
		t.Fatalf("重复点赞应返回成功: %v", err)
	}
	if !state.Liked || state.LikeCount != 1 {
		t.Errorf("重复点赞 state = %+v, want liked=true like_count=1", state)
	}
	if len(store.likes) != 1 {
		t.Errorf("关系数 = %d, want 1", len(store.likes))
	}
	if len(store.events) != 1 {
		t.Errorf("事件数 = %d, want 1（重复点赞不写事件）", len(store.events))
	}
}

func TestUnlikeIsIdempotent(t *testing.T) {
	svc, store := newTestService(t)
	ctx := context.Background()

	if _, err := svc.Like(ctx, 7, 100); err != nil {
		t.Fatalf("点赞失败: %v", err)
	}
	state, err := svc.Unlike(ctx, 7, 100)
	if err != nil {
		t.Fatalf("取消点赞失败: %v", err)
	}
	if state.Liked || state.LikeCount != 0 {
		t.Errorf("state = %+v, want liked=false like_count=0", state)
	}
	if len(store.likes) != 0 {
		t.Error("点赞关系应被物理删除")
	}
	if len(store.events) != 1 {
		t.Errorf("事件数 = %d, want 1（取消点赞不写事件）", len(store.events))
	}

	// 重复取消与从未点赞同样返回成功，计数不变。
	if state, err = svc.Unlike(ctx, 7, 100); err != nil || state.LikeCount != 0 {
		t.Fatalf("重复取消应成功且计数为 0: state=%+v err=%v", state, err)
	}
}

func TestLikeRejectsInvisiblePost(t *testing.T) {
	svc, store := newTestService(t)

	for _, postID := range []int64{404, 0} {
		if _, err := svc.Like(context.Background(), 7, postID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("帖子 %d 应返回 ErrNotFound，实际为 %v", postID, err)
		}
	}
	if store.likeCalls != 0 {
		t.Error("目标不可见时不应进入写事务")
	}
}

func TestCollectNeverWritesEvent(t *testing.T) {
	svc, store := newTestService(t)
	ctx := context.Background()

	state, err := svc.Collect(ctx, 7, 100)
	if err != nil {
		t.Fatalf("收藏失败: %v", err)
	}
	if !state.Collected || state.CollectCount != 1 {
		t.Errorf("state = %+v, want collected=true collect_count=1", state)
	}
	if _, ok := store.collects[[2]int64{7, 100}]; !ok {
		t.Fatal("收藏关系未写入")
	}
	if len(store.events) != 0 {
		t.Errorf("事件数 = %d, want 0（收藏没有对应事件类型）", len(store.events))
	}

	// 重复收藏幂等。
	state, err = svc.Collect(ctx, 7, 100)
	if err != nil || !state.Collected || state.CollectCount != 1 {
		t.Fatalf("重复收藏应成功且计数不变: state=%+v err=%v", state, err)
	}
	if len(store.collects) != 1 {
		t.Errorf("收藏关系数 = %d, want 1", len(store.collects))
	}

	// 取消收藏后计数归零，仍不写事件。
	state, err = svc.Uncollect(ctx, 7, 100)
	if err != nil || state.Collected || state.CollectCount != 0 {
		t.Fatalf("取消收藏失败: state=%+v err=%v", state, err)
	}
	if len(store.events) != 0 {
		t.Errorf("事件数 = %d, want 0", len(store.events))
	}
}

func TestCollectRejectsInvisiblePost(t *testing.T) {
	svc, store := newTestService(t)

	if _, err := svc.Collect(context.Background(), 7, 404); !errors.Is(err, ErrNotFound) {
		t.Fatalf("应返回 ErrNotFound，实际为 %v", err)
	}
	if store.collectCalls != 0 {
		t.Error("目标不可见时不应进入写事务")
	}
}

func TestStateRequiresVisiblePost(t *testing.T) {
	svc, _ := newTestService(t)
	ctx := context.Background()

	if _, err := svc.Like(ctx, 7, 100); err != nil {
		t.Fatalf("点赞失败: %v", err)
	}
	if _, err := svc.Collect(ctx, 7, 100); err != nil {
		t.Fatalf("收藏失败: %v", err)
	}

	state, err := svc.State(ctx, 7, 100)
	if err != nil {
		t.Fatalf("查询互动状态失败: %v", err)
	}
	if !state.Liked || !state.Collected {
		t.Errorf("state = %+v, want liked=true collected=true", state)
	}

	if _, err := svc.State(ctx, 7, 404); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不可见帖子应返回 ErrNotFound，实际为 %v", err)
	}
}

func TestCreateCommentWritesRowCountAndEvent(t *testing.T) {
	svc, store := newTestService(t)
	content := "  第一条评论  "

	result, err := svc.CreateComment(authCtx(7), 100, CreateCommentInput{Content: &content})
	if err != nil {
		t.Fatalf("发表评论失败: %v", err)
	}
	if result.CommentCount != 1 {
		t.Errorf("comment_count = %d, want 1", result.CommentCount)
	}
	if result.Comment.Comment.Content != "第一条评论" {
		t.Errorf("content = %q，应去除首尾空白", result.Comment.Comment.Content)
	}
	if result.Comment.Author.ID != 7 || result.Comment.Author.Username != "actor" {
		t.Errorf("author = %+v", result.Comment.Author)
	}
	// created_at 等于评论 ID 的毫秒时间。
	if got := result.Comment.Comment.CreatedAt.UnixMilli(); got != snowflake.ID(result.Comment.Comment.ID).Time() {
		t.Errorf("created_at = %d, want 评论 ID 的毫秒时间", got)
	}

	if len(store.events) != 1 {
		t.Fatalf("事件数 = %d, want 1", len(store.events))
	}
	event := store.events[0]
	if event.Type != outbox.TypeCommentCreated {
		t.Errorf("事件类型 = %q, want comment_created", event.Type)
	}
	payload, ok := event.Payload.(outbox.CommentCreated)
	if !ok {
		t.Fatalf("payload 类型 = %T, want outbox.CommentCreated", event.Payload)
	}
	want := outbox.NewCommentCreated(100, result.Comment.Comment.ID, 7, 8)
	if payload != want {
		t.Errorf("payload = %+v, want %+v", payload, want)
	}
	if event.ID == result.Comment.Comment.ID {
		t.Error("事件 ID 不得复用评论 ID")
	}
}

func TestCreateCommentSelfWritesNoEvent(t *testing.T) {
	svc, store := newTestService(t)
	store.posts[200] = 7
	store.counts[200] = &counts{}
	content := "自评"

	if _, err := svc.CreateComment(authCtx(7), 200, CreateCommentInput{Content: &content}); err != nil {
		t.Fatalf("评论自己的帖子应成功: %v", err)
	}
	if len(store.events) != 0 {
		t.Errorf("事件数 = %d, want 0", len(store.events))
	}
}

func TestCreateCommentIsNotIdempotent(t *testing.T) {
	svc, store := newTestService(t)
	content := "重复提交"

	for i := 0; i < 2; i++ {
		if _, err := svc.CreateComment(authCtx(7), 100, CreateCommentInput{Content: &content}); err != nil {
			t.Fatalf("第 %d 次评论失败: %v", i+1, err)
		}
	}
	if len(store.comments) != 2 {
		t.Errorf("评论数 = %d, want 2（评论不幂等）", len(store.comments))
	}
	if len(store.events) != 2 {
		t.Errorf("事件数 = %d, want 2", len(store.events))
	}
}

func TestCreateCommentRejectsInvalidInput(t *testing.T) {
	svc, store := newTestService(t)

	blank := "   "
	tooLong := strings.Repeat("好", 1001)
	nul := "a\x00b"
	cases := map[string]*string{
		"缺少字段":  nil,
		"全空白":   &blank,
		"超长":    &tooLong,
		"含 NUL": &nul,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			var validation *ValidationError
			_, err := svc.CreateComment(authCtx(7), 100, CreateCommentInput{Content: content})
			if !errors.As(err, &validation) {
				t.Fatalf("应返回 ValidationError，实际为 %v", err)
			}
		})
	}
	if store.commentCalls != 0 {
		t.Error("参数错误时不应写入评论")
	}
}

func TestCreateCommentRejectsInvisiblePost(t *testing.T) {
	svc, store := newTestService(t)
	content := "hi"

	if _, err := svc.CreateComment(authCtx(7), 404, CreateCommentInput{Content: &content}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("应返回 ErrNotFound，实际为 %v", err)
	}
	if store.commentCalls != 0 {
		t.Error("目标不可见时不应写入评论")
	}
}

func TestListCommentsPagination(t *testing.T) {
	svc, store := newTestService(t)
	ctx := context.Background()

	// 三条评论按 ID 正序。
	for i := 0; i < 3; i++ {
		content := "评论"
		if _, err := svc.CreateComment(authCtx(7), 100, CreateCommentInput{Content: &content}); err != nil {
			t.Fatalf("发表评论失败: %v", err)
		}
	}

	page, err := svc.ListComments(ctx, 100, ListInput{Limit: "2"})
	if err != nil {
		t.Fatalf("查询评论失败: %v", err)
	}
	if len(page.Items) != 2 || page.NextCursor == nil {
		t.Fatalf("第一页 = %+v, next = %v", page.Items, page.NextCursor)
	}
	if page.Items[0].Comment.ID >= page.Items[1].Comment.ID {
		t.Error("评论应按 ID 正序")
	}
	if *page.NextCursor != page.Items[1].Comment.ID {
		t.Errorf("next_cursor = %d, want 本页最后一条评论 ID", *page.NextCursor)
	}

	second, err := svc.ListComments(ctx, 100, ListInput{Cursor: formatID(*page.NextCursor), Limit: "2"})
	if err != nil {
		t.Fatalf("查询第二页失败: %v", err)
	}
	if len(second.Items) != 1 || second.NextCursor != nil {
		t.Fatalf("第二页 = %+v, next = %v", second.Items, second.NextCursor)
	}
	if second.Items[0].Comment.ID <= *page.NextCursor {
		t.Error("第二页不应重复第一页的评论")
	}

	// 空列表与不可见帖子。
	page, err = svc.ListComments(ctx, 100, ListInput{Cursor: formatID(second.Items[0].Comment.ID)})
	if err != nil {
		t.Fatalf("查询末页失败: %v", err)
	}
	if len(page.Items) != 0 || page.NextCursor != nil {
		t.Errorf("末页 = %+v", page)
	}
	if _, err := svc.ListComments(ctx, 404, ListInput{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不可见帖子应返回 ErrNotFound，实际为 %v", err)
	}
	_ = store
}

func TestLikedPostsUsesRelationCursor(t *testing.T) {
	svc, store := newTestService(t)
	ctx := context.Background()

	store.addPost(200, 8)
	store.addPost(300, 8)
	for _, postID := range []int64{100, 200, 300} {
		if _, err := svc.Like(ctx, 7, postID); err != nil {
			t.Fatalf("点赞 %d 失败: %v", postID, err)
		}
	}

	page, err := svc.LikedPosts(ctx, 7, ListInput{Limit: "2"})
	if err != nil {
		t.Fatalf("查询我赞过失败: %v", err)
	}
	if len(page.Items) != 2 || page.NextCursor == nil {
		t.Fatalf("第一页 = %+v, next = %v", page.Items, page.NextCursor)
	}
	// 按关系 ID 倒序：最后点赞的帖子排在最前。
	if page.Items[0].Post.ID != 300 {
		t.Errorf("第一条 = %d, want 300（最后点赞）", page.Items[0].Post.ID)
	}

	second, err := svc.LikedPosts(ctx, 7, ListInput{Cursor: formatID(*page.NextCursor), Limit: "2"})
	if err != nil {
		t.Fatalf("查询第二页失败: %v", err)
	}
	if len(second.Items) != 1 || second.Items[0].Post.ID != 100 {
		t.Fatalf("第二页 = %+v, want 只剩最早点赞的帖子", second.Items)
	}

	// 我收藏与空列表。
	page, err = svc.CollectedPosts(ctx, 7, ListInput{})
	if err != nil {
		t.Fatalf("查询我收藏失败: %v", err)
	}
	if len(page.Items) != 0 || page.NextCursor != nil {
		t.Errorf("空列表 = %+v", page)
	}
}

func TestServiceMapsStoreFailures(t *testing.T) {
	ctx := context.Background()
	content := "hi"
	boom := errors.New("connection refused")

	cases := []struct {
		name   string
		mutate func(*fakeStore)
		call   func(*Service) error
	}{
		{"点赞写入失败", func(f *fakeStore) { f.likeErr = boom },
			func(s *Service) error { _, err := s.Like(ctx, 7, 100); return err }},
		{"取消点赞失败", func(f *fakeStore) { f.unlikeErr = boom },
			func(s *Service) error { _, err := s.Unlike(ctx, 7, 100); return err }},
		{"收藏写入失败", func(f *fakeStore) { f.collectErr = boom },
			func(s *Service) error { _, err := s.Collect(ctx, 7, 100); return err }},
		{"评论写入失败", func(f *fakeStore) { f.commentErr = boom },
			func(s *Service) error {
				_, err := s.CreateComment(authCtx(7), 100, CreateCommentInput{Content: &content})
				return err
			}},
		{"目标查询失败", func(f *fakeStore) { f.targetErr = boom },
			func(s *Service) error { _, err := s.Like(ctx, 7, 100); return err }},
		{"评论列表失败", func(f *fakeStore) { f.listErr = boom },
			func(s *Service) error { _, err := s.ListComments(ctx, 100, ListInput{}); return err }},
		{"互动状态失败", func(f *fakeStore) { f.stateErr = boom },
			func(s *Service) error { _, err := s.State(ctx, 7, 100); return err }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newTestService(t, tc.mutate)
			if err := tc.call(svc); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("应返回 ErrUnavailable，实际为 %v", err)
			}
		})
	}
}

func TestCreateReplyWritesRootParentAndEvent(t *testing.T) {
	svc, store := newTestService(t)
	store.posts[200] = 8
	store.counts[200] = &counts{}
	rootContent := "楼层"
	root, err := svc.CreateComment(authCtx(8), 100, CreateCommentInput{Content: &rootContent})
	if err != nil {
		t.Fatalf("创建一级评论失败: %v", err)
	}
	store.events = nil

	parentID := formatID(root.Comment.Comment.ID)
	content := "回复楼层"
	reply, err := svc.CreateComment(authCtx(7), 100, CreateCommentInput{Content: &content, ParentID: &parentID})
	if err != nil {
		t.Fatalf("创建回复失败: %v", err)
	}
	if reply.Comment.Comment.RootID != root.Comment.Comment.ID || reply.Comment.Comment.ParentID != root.Comment.Comment.ID {
		t.Errorf("reply root/parent = %d/%d", reply.Comment.Comment.RootID, reply.Comment.Comment.ParentID)
	}
	if reply.Comment.Comment.ReplyToUserID != 8 || reply.Comment.ReplyTo == nil || reply.Comment.ReplyTo.ID != 8 {
		t.Errorf("reply_to_user 未设置: %+v", reply.Comment.ReplyTo)
	}
	if reply.CommentCount != 2 || reply.Root == nil || reply.Root.ID != root.Comment.Comment.ID || reply.Root.ReplyCount != 1 {
		t.Errorf("reply result = %+v", reply)
	}
	if len(store.events) != 1 || store.events[0].Type != outbox.TypeCommentReplyCreated {
		t.Fatalf("events = %+v", store.events)
	}
	if store.events[0].ID == reply.Comment.Comment.ID {
		t.Error("事件 ID 不得复用回复 ID")
	}
	payload, ok := store.events[0].Payload.(outbox.CommentReplyCreated)
	if !ok {
		t.Fatalf("payload 类型 = %T", store.events[0].Payload)
	}
	want := outbox.NewCommentReplyCreated(100, reply.Comment.Comment.ID, root.Comment.Comment.ID, root.Comment.Comment.ID, 7, 8)
	if payload != want {
		t.Errorf("payload = %+v, want %+v", payload, want)
	}
}

func TestCreateReplySelfWritesNoEvent(t *testing.T) {
	svc, store := newTestService(t)
	content := "自己的评论"
	root, err := svc.CreateComment(authCtx(7), 100, CreateCommentInput{Content: &content})
	if err != nil {
		t.Fatal(err)
	}
	store.events = nil
	parentID := formatID(root.Comment.Comment.ID)
	replyContent := "自己回复自己"
	if _, err := svc.CreateComment(authCtx(7), 100, CreateCommentInput{Content: &replyContent, ParentID: &parentID}); err != nil {
		t.Fatalf("自回复应允许: %v", err)
	}
	if len(store.events) != 0 {
		t.Errorf("自回复不应写事件: %+v", store.events)
	}
}

func TestServiceCreateCommentRejectsInvalidParentID(t *testing.T) {
	svc, store := newTestService(t)
	content := "hi"
	for _, raw := range []string{"", "0", "01", "-1", "+1", " 1", "1 ", "abc", "1.0"} {
		raw := raw
		_, err := svc.CreateComment(authCtx(7), 100, CreateCommentInput{Content: &content, ParentID: &raw})
		var validation *ValidationError
		if !errors.As(err, &validation) {
			t.Errorf("parent_id=%q 应返回 ValidationError，实际 %v", raw, err)
		}
	}
	if store.commentCalls != 0 {
		t.Error("非法 parent_id 不应进入写事务")
	}
}

func TestCreateCommentRequiresIdentityAndMapsAccountErrors(t *testing.T) {
	svc, store := newTestService(t)
	content := "hi"
	if _, err := svc.CreateComment(context.Background(), 100, CreateCommentInput{Content: &content}); !errors.Is(err, ErrAccountUnauthorized) {
		t.Fatalf("缺少身份应返回 ErrAccountUnauthorized，实际 %v", err)
	}
	store.commentErr = ErrAccountUnauthorized
	if _, err := svc.CreateComment(authCtx(7), 100, CreateCommentInput{Content: &content}); !errors.Is(err, ErrAccountUnauthorized) {
		t.Fatalf("应保留 ErrAccountUnauthorized，实际 %v", err)
	}
	store.commentErr = ErrAccountForbidden
	if _, err := svc.CreateComment(authCtx(7), 100, CreateCommentInput{Content: &content}); !errors.Is(err, ErrAccountForbidden) {
		t.Fatalf("应保留 ErrAccountForbidden，实际 %v", err)
	}
}

func TestLikeCommentIdempotentAndSelfNoEvent(t *testing.T) {
	svc, store := newTestService(t)
	content := "评论"
	root, err := svc.CreateComment(authCtx(8), 100, CreateCommentInput{Content: &content})
	if err != nil {
		t.Fatal(err)
	}
	store.events = nil
	commentID := root.Comment.Comment.ID

	state, err := svc.LikeComment(authCtx(7), commentID)
	if err != nil || !state.Liked || state.LikeCount != 1 {
		t.Fatalf("LikeComment = %+v err=%v", state, err)
	}
	if len(store.events) != 1 || store.events[0].Type != outbox.TypeCommentLikeCreated {
		t.Fatalf("events = %+v", store.events)
	}
	payload, ok := store.events[0].Payload.(outbox.CommentLikeCreated)
	if !ok || payload.CommentID != formatID(commentID) || payload.RootID != "0" {
		t.Errorf("payload = %+v", store.events[0].Payload)
	}
	// 重复点赞幂等。
	state, err = svc.LikeComment(authCtx(7), commentID)
	if err != nil || !state.Liked || state.LikeCount != 1 {
		t.Fatalf("重复 LikeComment = %+v err=%v", state, err)
	}
	if len(store.events) != 1 {
		t.Errorf("重复点赞不应写事件")
	}
	// 取消点赞幂等。
	state, err = svc.UnlikeComment(authCtx(7), commentID)
	if err != nil || state.Liked || state.LikeCount != 0 {
		t.Fatalf("UnlikeComment = %+v err=%v", state, err)
	}
	// 点赞自己的评论不写事件。
	store.events = nil
	state, err = svc.LikeComment(authCtx(8), commentID)
	if err != nil || !state.Liked || state.LikeCount != 1 {
		t.Fatalf("自赞 = %+v err=%v", state, err)
	}
	if len(store.events) != 0 {
		t.Error("自赞不应写事件")
	}
}

func TestCommentLikeMapsErrors(t *testing.T) {
	svc, store := newTestService(t)
	content := "评论"
	root, err := svc.CreateComment(authCtx(8), 100, CreateCommentInput{Content: &content})
	if err != nil {
		t.Fatal(err)
	}
	store.events = nil
	commentID := root.Comment.Comment.ID

	store.commentTargetErr = ErrCommentNotFound
	if _, err := svc.LikeComment(authCtx(7), commentID); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("应返回 ErrCommentNotFound，实际 %v", err)
	}
	store.commentTargetErr = nil
	store.likeCommentErr = ErrAccountForbidden
	if _, err := svc.LikeComment(authCtx(7), commentID); !errors.Is(err, ErrAccountForbidden) {
		t.Fatalf("应保留 ErrAccountForbidden，实际 %v", err)
	}
	store.likeCommentErr = nil
	store.unlikeCommentErr = ErrAccountUnauthorized
	if _, err := svc.UnlikeComment(authCtx(7), commentID); !errors.Is(err, ErrAccountUnauthorized) {
		t.Fatalf("应保留 ErrAccountUnauthorized，实际 %v", err)
	}
	store.unlikeCommentErr = ErrCommentNotFound
	if _, err := svc.UnlikeComment(authCtx(7), commentID); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("应返回 ErrCommentNotFound，实际 %v", err)
	}
}

func TestListRepliesAndErrors(t *testing.T) {
	svc, store := newTestService(t)
	content := "楼层"
	root, err := svc.CreateComment(authCtx(8), 100, CreateCommentInput{Content: &content})
	if err != nil {
		t.Fatal(err)
	}
	parentID := formatID(root.Comment.Comment.ID)
	replyContent := "回复"
	if _, err := svc.CreateComment(authCtx(7), 100, CreateCommentInput{Content: &replyContent, ParentID: &parentID}); err != nil {
		t.Fatal(err)
	}
	page, err := svc.ListReplies(context.Background(), 100, root.Comment.Comment.ID, ListInput{})
	if err != nil || len(page.Items) != 1 || page.NextCursor != nil {
		t.Fatalf("ListReplies = %+v err=%v", page, err)
	}
	if _, err := svc.ListReplies(context.Background(), 100, 404, ListInput{}); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("楼层不存在应返回 ErrCommentNotFound，实际 %v", err)
	}
	if _, err := svc.ListReplies(context.Background(), 404, root.Comment.Comment.ID, ListInput{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("帖子不存在应返回 ErrNotFound，实际 %v", err)
	}
	store.listRepliesErr = errors.New("boom")
	if _, err := svc.ListReplies(context.Background(), 100, root.Comment.Comment.ID, ListInput{}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("应映射为 ErrUnavailable，实际 %v", err)
	}
}

func TestServicePropagatesCommitUncertain(t *testing.T) {
	ctx := context.Background()
	content := "hi"

	cases := []struct {
		name   string
		mutate func(*fakeStore)
		call   func(*Service) error
	}{
		{"点赞", func(f *fakeStore) { f.likeErr = ErrCommitUncertain },
			func(s *Service) error { _, err := s.Like(ctx, 7, 100); return err }},
		{"取消点赞", func(f *fakeStore) { f.unlikeErr = ErrCommitUncertain },
			func(s *Service) error { _, err := s.Unlike(ctx, 7, 100); return err }},
		{"评论", func(f *fakeStore) { f.commentErr = ErrCommitUncertain },
			func(s *Service) error {
				_, err := s.CreateComment(authCtx(7), 100, CreateCommentInput{Content: &content})
				return err
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newTestService(t, tc.mutate)
			if err := tc.call(svc); !errors.Is(err, ErrCommitUncertain) {
				t.Fatalf("应保留 ErrCommitUncertain，实际为 %v", err)
			}
		})
	}
}
