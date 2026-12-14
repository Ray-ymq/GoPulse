package feed

import (
	"context"
	"errors"
	"testing"
	"time"

	"gopulse/internal/config"
	"gopulse/internal/modules/post"
)

type stubCache struct {
	isReady   func(ctx context.Context, userID int64) (bool, error)
	acquire   func(ctx context.Context, userID int64) (string, bool, error)
	release   func(ctx context.Context, userID int64, token string) error
	publish   func(ctx context.Context, userID int64, token string, candidates []Candidate) (bool, error)
	scan      func(ctx context.Context, userID int64, upper *Cursor, count int) ([]Candidate, error)
	releases  []string
	publishes int
}

func (c *stubCache) IsReady(ctx context.Context, userID int64) (bool, error) {
	if c.isReady != nil {
		return c.isReady(ctx, userID)
	}
	return false, nil
}

func (c *stubCache) AcquireLock(ctx context.Context, userID int64) (string, bool, error) {
	if c.acquire != nil {
		return c.acquire(ctx, userID)
	}
	return "", false, nil
}

func (c *stubCache) ReleaseLock(ctx context.Context, userID int64, token string) error {
	c.releases = append(c.releases, token)
	if c.release != nil {
		return c.release(ctx, userID, token)
	}
	return nil
}

func (c *stubCache) PublishRebuild(ctx context.Context, userID int64, token string, candidates []Candidate) (bool, error) {
	c.publishes++
	if c.publish != nil {
		return c.publish(ctx, userID, token, candidates)
	}
	return true, nil
}

func (c *stubCache) ScanAfter(ctx context.Context, userID int64, upper *Cursor, count int) ([]Candidate, error) {
	if c.scan != nil {
		return c.scan(ctx, userID, upper, count)
	}
	return nil, nil
}

type stubStore struct {
	rebuild                                   func(ctx context.Context, followerID int64, limit int) ([]Candidate, error)
	visible                                   func(ctx context.Context, followerID int64, ids []int64) ([]post.Item, error)
	fallback                                  func(ctx context.Context, followerID int64, cursor *Cursor, limit int) ([]post.Item, error)
	rebuildCalls, visibleCalls, fallbackCalls int
}

func (s *stubStore) RebuildCandidates(ctx context.Context, followerID int64, limit int) ([]Candidate, error) {
	s.rebuildCalls++
	if s.rebuild != nil {
		return s.rebuild(ctx, followerID, limit)
	}
	return nil, nil
}

func (s *stubStore) VisiblePosts(ctx context.Context, followerID int64, ids []int64) ([]post.Item, error) {
	s.visibleCalls++
	if s.visible != nil {
		return s.visible(ctx, followerID, ids)
	}
	return nil, nil
}

func (s *stubStore) FallbackPage(ctx context.Context, followerID int64, cursor *Cursor, limit int) ([]post.Item, error) {
	s.fallbackCalls++
	if s.fallback != nil {
		return s.fallback(ctx, followerID, cursor, limit)
	}
	return nil, nil
}

func testPageConfig() config.FeedPageConfig {
	return config.FeedPageConfig{DefaultLimit: 20, MaxLimit: 50}
}

func testService(cache ReadCache, store Store) *Service {
	return NewService(Options{
		Repo:           store,
		Cache:          cache,
		Page:           testPageConfig(),
		ReadTimeout:    2 * time.Second,
		RebuildTimeout: time.Second,
	})
}

func makeItem(id int64, createdAtMS int64) post.Item {
	ts := time.UnixMilli(createdAtMS).UTC()
	return post.Item{
		Post: post.Post{
			ID: id, AuthorID: 100, Content: "feed test",
			Status: post.StatusNormal, CreatedAt: ts, UpdatedAt: ts,
		},
		Author: post.Author{ID: 100, Username: "alice", Nickname: "Alice"},
	}
}

func TestListRejectsInvalidParamsBeforeDependencies(t *testing.T) {
	cache := &stubCache{}
	store := &stubStore{}
	svc := testService(cache, store)

	cases := []struct {
		name string
		in   ListInput
	}{
		{"limit 为零", ListInput{Limit: "0"}},
		{"limit 超上限", ListInput{Limit: "51"}},
		{"cursor 单数字", ListInput{Cursor: "123"}},
		{"cursor 三段", ListInput{Cursor: "1:2:3"}},
		{"cursor 前导零", ListInput{Cursor: "01:2"}},
		{"cursor 帖子 ID 为零", ListInput{Cursor: "1:0"}},
		{"cursor 符号", ListInput{Cursor: "+1:2"}},
		{"cursor 时间越界", ListInput{Cursor: "253402300800000:2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.List(context.Background(), 7, tc.in)
			var validation *ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("err = %v, want ValidationError", err)
			}
		})
	}
	if len(cache.releases) != 0 || cache.publishes != 0 || store.rebuildCalls != 0 ||
		store.visibleCalls != 0 || store.fallbackCalls != 0 {
		t.Fatal("参数非法时不应访问缓存或存储")
	}
}

func TestParseCursorRoundTripAndTieOrder(t *testing.T) {
	cursor := Cursor{PublishedAtMS: 1797147882000, PostID: 2131807509009141760}
	parsed, err := ParseCursor(cursor.String())
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if parsed != cursor {
		t.Fatalf("往返后 = %+v, want %+v", parsed, cursor)
	}
	if FormatMember(42) != "00000000000000000042" {
		t.Fatalf("FormatMember(42) = %q", FormatMember(42))
	}
	if id, ok := ParseMember("00000000000000000042"); !ok || id != 42 {
		t.Fatalf("ParseMember = %d, %v", id, ok)
	}
	for _, raw := range []string{"", "bad", " 1:2", "1 :2", "1:2 "} {
		if _, err := ParseCursor(raw); err == nil {
			t.Errorf("ParseCursor(%q) 应失败", raw)
		}
	}
}

func TestListReadyCacheFiltersAndUsesVisibleCursor(t *testing.T) {
	candidates := []Candidate{
		{PostID: 3, PublishedAtMS: 2000},
		{PostID: 2, PublishedAtMS: 2000},
		{PostID: 1, PublishedAtMS: 1500},
	}
	// 3 不在可见结果中，2 与 1 可见；limit=1 时游标必须来自 2 而非被过滤的 3。
	visible := map[int64]post.Item{
		2: makeItem(2, 2000),
		1: makeItem(1, 1500),
	}
	cache := &stubCache{
		isReady: func(context.Context, int64) (bool, error) { return true, nil },
		scan: func(_ context.Context, _ int64, upper *Cursor, count int) ([]Candidate, error) {
			if upper != nil {
				t.Fatalf("第一页不应传 cursor: %+v", upper)
			}
			if count != scanBatchSize {
				t.Fatalf("scan count = %d, want %d", count, scanBatchSize)
			}
			return candidates, nil
		},
	}
	store := &stubStore{
		visible: func(_ context.Context, _ int64, ids []int64) ([]post.Item, error) {
			items := make([]post.Item, 0, len(ids))
			for _, id := range ids {
				if item, ok := visible[id]; ok {
					items = append(items, item)
				}
			}
			return items, nil
		},
	}
	svc := testService(cache, store)

	page, err := svc.List(context.Background(), 7, ListInput{Limit: "1"})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Post.ID != 2 {
		t.Fatalf("items = %+v, want 帖子 2", page.Items)
	}
	if page.NextCursor == nil || page.NextCursor.PostID != 2 || page.NextCursor.PublishedAtMS != 2000 {
		t.Fatalf("next_cursor = %+v, want 2000:2", page.NextCursor)
	}

	// 下一页把该游标作为排他上界传入。
	var gotCursor *Cursor
	cache.scan = func(_ context.Context, _ int64, upper *Cursor, _ int) ([]Candidate, error) {
		if gotCursor == nil {
			gotCursor = upper
		}
		if upper != nil && upper.PostID == 1 {
			return nil, nil
		}
		return []Candidate{{PostID: 1, PublishedAtMS: 1500}}, nil
	}
	page, err = svc.List(context.Background(), 7, ListInput{Limit: "1", Cursor: "2000:2"})
	if err != nil {
		t.Fatalf("第二页失败: %v", err)
	}
	if gotCursor == nil || *gotCursor != (Cursor{PublishedAtMS: 2000, PostID: 2}) {
		t.Fatalf("第二页第一次 ScanAfter upper = %+v, want 2000:2", gotCursor)
	}
	if len(page.Items) != 1 || page.Items[0].Post.ID != 1 || page.NextCursor != nil {
		t.Fatalf("第二页 = %+v next=%+v, want 帖子 1 且无下一页", page.Items, page.NextCursor)
	}
}

func TestUnreadyWithLockMustRebuild(t *testing.T) {
	readyCalls := 0
	cache := &stubCache{
		isReady: func(context.Context, int64) (bool, error) {
			readyCalls++
			return false, nil
		},
		acquire: func(context.Context, int64) (string, bool, error) { return "token", true, nil },
		publish: func(_ context.Context, _ int64, token string, candidates []Candidate) (bool, error) {
			if token != "token" {
				t.Fatalf("token = %q", token)
			}
			if len(candidates) != 1 || candidates[0].PostID != 2 {
				t.Fatalf("重建候选 = %+v", candidates)
			}
			return true, nil
		},
		scan: func(_ context.Context, _ int64, upper *Cursor, _ int) ([]Candidate, error) {
			if upper != nil {
				return nil, nil
			}
			return []Candidate{{PostID: 2, PublishedAtMS: 2000}}, nil
		},
	}
	store := &stubStore{
		rebuild: func(_ context.Context, _ int64, limit int) ([]Candidate, error) {
			if limit != maxCandidates {
				t.Fatalf("重建 limit = %d, want %d", limit, maxCandidates)
			}
			return []Candidate{{PostID: 2, PublishedAtMS: 2000}}, nil
		},
		visible: func(_ context.Context, _ int64, ids []int64) ([]post.Item, error) {
			return []post.Item{makeItem(ids[0], 2000)}, nil
		},
	}
	svc := testService(cache, store)

	page, err := svc.List(context.Background(), 7, ListInput{})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if store.rebuildCalls != 1 || cache.publishes != 1 || store.fallbackCalls != 0 {
		t.Fatalf("rebuild=%d publish=%d fallback=%d, want 1/1/0",
			store.rebuildCalls, cache.publishes, store.fallbackCalls)
	}
	if readyCalls != 2 {
		t.Fatalf("就绪检查次数 = %d, want 2（加锁前与加锁后）", readyCalls)
	}
	if len(page.Items) != 1 || page.Items[0].Post.ID != 2 {
		t.Fatalf("items = %+v", page.Items)
	}
	if len(cache.releases) != 0 {
		t.Fatalf("发布成功时脚本已删除锁，不应再显式释放: %v", cache.releases)
	}
}

func TestUnreadyLockDoubleCheckReadyUsesCache(t *testing.T) {
	readyCalls := 0
	cache := &stubCache{
		isReady: func(context.Context, int64) (bool, error) {
			readyCalls++
			return readyCalls == 2, nil
		},
		acquire: func(context.Context, int64) (string, bool, error) { return "token", true, nil },
		scan: func(_ context.Context, _ int64, upper *Cursor, _ int) ([]Candidate, error) {
			if upper != nil {
				return nil, nil
			}
			return []Candidate{{PostID: 1, PublishedAtMS: 1000}}, nil
		},
	}
	store := &stubStore{
		visible: func(_ context.Context, _ int64, ids []int64) ([]post.Item, error) {
			return []post.Item{makeItem(ids[0], 1000)}, nil
		},
	}
	svc := testService(cache, store)

	page, err := svc.List(context.Background(), 7, ListInput{})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if store.rebuildCalls != 0 || cache.publishes != 0 {
		t.Fatalf("复查已就绪不应重建: rebuild=%d publish=%d", store.rebuildCalls, cache.publishes)
	}
	if len(cache.releases) != 1 {
		t.Fatalf("应释放自己获取的锁，实际释放 %d 次", len(cache.releases))
	}
	if len(page.Items) != 1 {
		t.Fatalf("items = %+v", page.Items)
	}
}

func TestUnreadyLockBusyFallsBackToDatabase(t *testing.T) {
	cache := &stubCache{
		isReady: func(context.Context, int64) (bool, error) { return false, nil },
		acquire: func(context.Context, int64) (string, bool, error) { return "", false, nil },
	}
	fallbackItem := makeItem(5, 5000)
	store := &stubStore{
		fallback: func(_ context.Context, _ int64, cursor *Cursor, limit int) ([]post.Item, error) {
			if cursor != nil {
				t.Fatalf("第一页 cursor = %+v, want nil", cursor)
			}
			if limit != 2 {
				t.Fatalf("fallback limit = %d, want 2 (limit+1)", limit)
			}
			return []post.Item{fallbackItem, makeItem(4, 4000)}, nil
		},
	}
	svc := testService(cache, store)

	page, err := svc.List(context.Background(), 7, ListInput{Limit: "1"})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if store.fallbackCalls != 1 || cache.publishes != 0 {
		t.Fatalf("fallback=%d publish=%d", store.fallbackCalls, cache.publishes)
	}
	if len(page.Items) != 1 {
		t.Fatalf("分页 items 数 = %d, want 1", len(page.Items))
	}
	if page.NextCursor == nil || page.NextCursor.PostID != fallbackItem.Post.ID ||
		page.NextCursor.PublishedAtMS != 5000 {
		t.Fatalf("next_cursor = %+v", page.NextCursor)
	}
}

func TestPublishFailureFallsBackToDatabase(t *testing.T) {
	cache := &stubCache{
		isReady: func(context.Context, int64) (bool, error) { return false, nil },
		acquire: func(context.Context, int64) (string, bool, error) { return "token", true, nil },
		publish: func(context.Context, int64, string, []Candidate) (bool, error) {
			return false, nil
		},
	}
	store := &stubStore{
		rebuild: func(context.Context, int64, int) ([]Candidate, error) { return nil, nil },
		fallback: func(context.Context, int64, *Cursor, int) ([]post.Item, error) {
			return []post.Item{makeItem(8, 8000)}, nil
		},
	}
	svc := testService(cache, store)

	page, err := svc.List(context.Background(), 7, ListInput{})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if store.fallbackCalls != 1 || len(page.Items) != 1 || page.NextCursor != nil {
		t.Fatalf("fallback=%d items=%+v next=%+v", store.fallbackCalls, page.Items, page.NextCursor)
	}
}

func TestRebuildSnapshotFailureReturnsUnavailableAndReleasesLock(t *testing.T) {
	cache := &stubCache{
		isReady: func(context.Context, int64) (bool, error) { return false, nil },
		acquire: func(context.Context, int64) (string, bool, error) { return "token", true, nil },
	}
	store := &stubStore{
		rebuild: func(context.Context, int64, int) ([]Candidate, error) {
			return nil, errors.New("mysql down")
		},
	}
	svc := testService(cache, store)

	_, err := svc.List(context.Background(), 7, ListInput{})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if len(cache.releases) != 1 || cache.releases[0] != "token" {
		t.Fatalf("快照失败后应尽力释放自己的锁: %v", cache.releases)
	}
	if store.fallbackCalls != 0 {
		t.Fatal("快照查询失败不应改走降级")
	}
}

func TestReadDeadlineCancelsHydration(t *testing.T) {
	cache := &stubCache{
		isReady: func(context.Context, int64) (bool, error) { return true, nil },
		scan: func(context.Context, int64, *Cursor, int) ([]Candidate, error) {
			return []Candidate{{PostID: 1, PublishedAtMS: 1000}}, nil
		},
	}
	store := &stubStore{
		visible: func(ctx context.Context, _ int64, _ []int64) ([]post.Item, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	svc := NewService(Options{
		Repo: store, Cache: cache, Page: testPageConfig(),
		ReadTimeout: 30 * time.Millisecond, RebuildTimeout: 10 * time.Millisecond,
	})

	start := time.Now()
	_, err := svc.List(context.Background(), 7, ListInput{})
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want ErrUnavailable + deadline", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("读取期限未及时取消补全: %s", elapsed)
	}
}

func TestReadDeadlineCancelsFallback(t *testing.T) {
	cache := &stubCache{
		isReady: func(context.Context, int64) (bool, error) { return false, nil },
		acquire: func(context.Context, int64) (string, bool, error) { return "", false, nil },
	}
	store := &stubStore{
		fallback: func(ctx context.Context, _ int64, _ *Cursor, _ int) ([]post.Item, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	svc := NewService(Options{
		Repo: store, Cache: cache, Page: testPageConfig(),
		ReadTimeout: 30 * time.Millisecond, RebuildTimeout: 10 * time.Millisecond,
	})

	start := time.Now()
	_, err := svc.List(context.Background(), 7, ListInput{})
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want ErrUnavailable + deadline", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("读取期限未及时取消降级查询: %s", elapsed)
	}
}

func TestReadDeadlineNotResetAcrossScanBatches(t *testing.T) {
	cache := &stubCache{
		isReady: func(context.Context, int64) (bool, error) { return true, nil },
		scan: func(ctx context.Context, _ int64, upper *Cursor, _ int) ([]Candidate, error) {
			// 第一批返回被过滤候选，迫使 service 继续扫描；第二批必须仍受原读取期限约束。
			if upper == nil {
				return []Candidate{{PostID: 99, PublishedAtMS: 9000}}, nil
			}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	store := &stubStore{
		visible: func(context.Context, int64, []int64) ([]post.Item, error) {
			return nil, nil // 全部被过滤，继续扫描
		},
	}
	svc := NewService(Options{
		Repo: store, Cache: cache, Page: testPageConfig(),
		ReadTimeout: 40 * time.Millisecond, RebuildTimeout: 10 * time.Millisecond,
	})

	start := time.Now()
	_, err := svc.List(context.Background(), 7, ListInput{})
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want ErrUnavailable + deadline", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("多批扫描重置了读取期限: %s", elapsed)
	}
}
