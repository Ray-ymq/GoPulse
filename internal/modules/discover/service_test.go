package discover

import (
	"context"
	"errors"
	"testing"
	"time"

	"gopulse/internal/config"
	"gopulse/internal/modules/post"
)

type stubStore struct {
	visible  func(ctx context.Context, ids []int64) ([]post.Item, error)
	fallback func(ctx context.Context, reference time.Time, window time.Duration, maxPerAuthor int, cursor *Cursor, limit int) ([]ScoredItem, error)

	visibleCalls, fallbackCalls int
	visibleIDBatches            [][]int64
	lastRef                     time.Time
	lastWindow                  time.Duration
	lastMaxPerAuthor            int
	lastCursor                  *Cursor
	lastLimit                   int
}

func (s *stubStore) VisiblePosts(ctx context.Context, ids []int64) ([]post.Item, error) {
	s.visibleCalls++
	s.visibleIDBatches = append(s.visibleIDBatches, append([]int64(nil), ids...))
	if s.visible != nil {
		return s.visible(ctx, ids)
	}
	return nil, nil
}

func (s *stubStore) FallbackPage(
	ctx context.Context, reference time.Time, window time.Duration, maxPerAuthor int,
	cursor *Cursor, limit int,
) ([]ScoredItem, error) {
	s.fallbackCalls++
	s.lastRef, s.lastWindow, s.lastMaxPerAuthor = reference, window, maxPerAuthor
	s.lastCursor, s.lastLimit = cursor, limit
	if s.fallback != nil {
		return s.fallback(ctx, reference, window, maxPerAuthor, cursor, limit)
	}
	return nil, nil
}

type stubReadCache struct {
	reads        int
	ready        bool
	candidates   []Candidate
	readErr      error
	acquire      func() (MissLockState, string, error)
	releaseErr   error
	releases     []string
	acquireCalls int
}

func (c *stubReadCache) ReadSnapshot(context.Context) (bool, []Candidate, error) {
	c.reads++
	return c.ready, c.candidates, c.readErr
}

func (c *stubReadCache) AcquireMissLock(context.Context) (MissLockState, string, error) {
	c.acquireCalls++
	if c.acquire != nil {
		return c.acquire()
	}
	return MissLockBusy, "", nil
}

func (c *stubReadCache) ReleaseLock(_ context.Context, token string) error {
	c.releases = append(c.releases, token)
	return c.releaseErr
}

type stubBuilder struct {
	build      func(ctx context.Context, token string) ([]Candidate, bool, error)
	buildCalls int
	lastToken  string
}

func (b *stubBuilder) Build(ctx context.Context, token string) ([]Candidate, bool, error) {
	b.buildCalls++
	b.lastToken = token
	if b.build != nil {
		return b.build(ctx, token)
	}
	return nil, true, nil
}

var testNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func testConfig() config.DiscoverPageConfig {
	return config.DiscoverPageConfig{DefaultLimit: 20, MaxLimit: 50}
}

func testService(store ReadStore, cache ReadCache, builder SnapshotBuilder) *Service {
	return NewService(Options{
		Repo:               store,
		Cache:              cache,
		Builder:            builder,
		Page:               testConfig(),
		ReadTimeout:        2 * time.Second,
		MaterializeTimeout: time.Second,
		Window:             72 * time.Hour,
		MaxPerAuthor:       2,
		Now:                func() time.Time { return testNow },
	})
}

func makeDiscoverItem(id int64) post.Item {
	ts := time.Unix(1700000000, 0).UTC()
	return post.Item{
		Post: post.Post{
			ID: id, AuthorID: 100, Content: "discover test", Status: post.StatusNormal,
			CreatedAt: ts, UpdatedAt: ts,
		},
		Author: post.Author{ID: 100, Username: "alice", Nickname: "Alice"},
	}
}

func TestParseCursor(t *testing.T) {
	valid := []struct {
		raw  string
		want Cursor
	}{
		{"0:1", Cursor{Score: 0, PostID: 1}},
		{"123:456", Cursor{Score: 123, PostID: 456}},
		{"9007199254740991:2131807509009141760", Cursor{Score: maxSafeInteger, PostID: 2131807509009141760}},
	}
	for _, tc := range valid {
		got, err := ParseCursor(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("ParseCursor(%q) = %+v, %v, want %+v", tc.raw, got, err, tc.want)
		}
		if got.String() != tc.raw {
			t.Errorf("Cursor.String() = %q, want %q", got.String(), tc.raw)
		}
	}
	for _, raw := range []string{
		"", "1", ":1", "1:", "00:1", "01:1", "-1:1", "+1:1", " 1:1", "1:1 ",
		"1:0", "1:01", "1:-2", "1:2:3", "9007199254740992:1", "1:abc",
	} {
		if _, err := ParseCursor(raw); err == nil {
			t.Errorf("ParseCursor(%q) 应失败", raw)
		} else {
			var validation *ValidationError
			if !errors.As(err, &validation) {
				t.Errorf("ParseCursor(%q) err = %v, want ValidationError", raw, err)
			}
		}
	}
}

func TestListValidationBeforeDependencies(t *testing.T) {
	store := &stubStore{}
	cache := &stubReadCache{}
	builder := &stubBuilder{}
	svc := testService(store, cache, builder)
	for _, in := range []ListInput{
		{Limit: "0"}, {Limit: "51"}, {Limit: "abc"}, {Limit: "01"},
		{Cursor: "bad"}, {Cursor: "1:0"}, {Cursor: "01:1"},
	} {
		_, err := svc.List(context.Background(), in)
		var validation *ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("in=%+v err=%v, want ValidationError", in, err)
		}
	}
	if cache.reads != 0 || store.visibleCalls != 0 || store.fallbackCalls != 0 || builder.buildCalls != 0 {
		t.Fatal("参数非法时不应访问依赖")
	}
}

func TestListSnapshotHitSkipsFilteredCandidatesAndCursor(t *testing.T) {
	cache := &stubReadCache{
		ready: true,
		candidates: []Candidate{
			{PostID: 5, Score: 9}, {PostID: 4, Score: 9}, {PostID: 3, Score: 7},
		},
	}
	store := &stubStore{
		visible: func(_ context.Context, ids []int64) ([]post.Item, error) {
			if len(ids) != 3 {
				t.Fatalf("ids = %v", ids)
			}
			// 候选 4 被过滤。
			return []post.Item{makeDiscoverItem(3), makeDiscoverItem(5)}, nil
		},
	}
	page, err := testService(store, cache, &stubBuilder{}).List(context.Background(), ListInput{Limit: "1"})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Post.ID != 5 {
		t.Fatalf("items = %+v", page.Items)
	}
	if page.NextCursor == nil || *page.NextCursor != (Cursor{Score: 9, PostID: 5}) {
		t.Fatalf("next_cursor = %+v, want 9:5", page.NextCursor)
	}
	if store.fallbackCalls != 0 || cache.acquireCalls != 0 {
		t.Fatal("命中路径不应回源或抢锁")
	}
}

func TestListCursorSkipsAtOrBeforeBoundary(t *testing.T) {
	cache := &stubReadCache{
		ready: true,
		candidates: []Candidate{
			{PostID: 6, Score: 10},
			{PostID: 5, Score: 9},
			{PostID: 4, Score: 9},
			{PostID: 3, Score: 7},
		},
	}
	var gotIDs []int64
	store := &stubStore{
		visible: func(_ context.Context, ids []int64) ([]post.Item, error) {
			gotIDs = append(gotIDs, ids...)
			items := make([]post.Item, 0, len(ids))
			for _, id := range ids {
				items = append(items, makeDiscoverItem(id))
			}
			return items, nil
		},
	}
	page, err := testService(store, cache, &stubBuilder{}).
		List(context.Background(), ListInput{Cursor: "9:5"})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(gotIDs) != 2 || gotIDs[0] != 4 || gotIDs[1] != 3 {
		t.Fatalf("游标后候选 = %v, want [4 3]", gotIDs)
	}
	if len(page.Items) != 2 || page.NextCursor != nil {
		t.Fatalf("page = %+v", page)
	}
}

func TestListCandidateShortageAndEmptySnapshot(t *testing.T) {
	cache := &stubReadCache{
		ready: true,
		candidates: []Candidate{
			{PostID: 2, Score: 3}, {PostID: 1, Score: 2},
		},
	}
	store := &stubStore{
		visible: func(_ context.Context, ids []int64) ([]post.Item, error) {
			return []post.Item{makeDiscoverItem(2)}, nil
		},
	}
	page, err := testService(store, cache, &stubBuilder{}).List(context.Background(), ListInput{})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(page.Items) != 1 || page.NextCursor != nil {
		t.Fatalf("候选不足一页应返回实际条数且 next_cursor=null: %+v", page)
	}

	emptyCache := &stubReadCache{ready: true}
	emptyStore := &stubStore{}
	page, err = testService(emptyStore, emptyCache, &stubBuilder{}).List(context.Background(), ListInput{})
	if err != nil || page.Items == nil || len(page.Items) != 0 || page.NextCursor != nil {
		t.Fatalf("空快照处理异常: page=%+v err=%v", page, err)
	}
	if emptyStore.visibleCalls != 0 {
		t.Fatal("空快照不应访问 MySQL")
	}
}

func TestListBatchesVisiblePosts(t *testing.T) {
	candidates := make([]Candidate, 250)
	for i := range candidates {
		candidates[i] = Candidate{PostID: int64(1000 - i), Score: int64(500 - i)}
	}
	cache := &stubReadCache{ready: true, candidates: candidates}
	store := &stubStore{
		visible: func(_ context.Context, ids []int64) ([]post.Item, error) {
			items := make([]post.Item, 0, len(ids))
			for _, id := range ids {
				items = append(items, makeDiscoverItem(id))
			}
			return items, nil
		},
	}
	page, err := testService(store, cache, &stubBuilder{}).List(context.Background(), ListInput{Limit: "20"})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(page.Items) != 20 || page.NextCursor == nil {
		t.Fatalf("page len=%d next=%v", len(page.Items), page.NextCursor)
	}
	if store.visibleCalls != 1 || len(store.visibleIDBatches[0]) != hydrateBatchSize {
		t.Fatalf("首批补全数量异常: calls=%d ids=%d", store.visibleCalls, len(store.visibleIDBatches[0]))
	}
	// 第 20 条可见帖子为 candidates[19]。
	wantCursor := Cursor{Score: candidates[19].Score, PostID: candidates[19].PostID}
	if *page.NextCursor != wantCursor {
		t.Fatalf("next_cursor = %+v, want %+v", *page.NextCursor, wantCursor)
	}
}

func TestListMissBuildsAndFallsBack(t *testing.T) {
	t.Run("抢锁构建成功", func(t *testing.T) {
		cache := &stubReadCache{
			ready: false,
			acquire: func() (MissLockState, string, error) {
				return MissLockAcquired, "token-1", nil
			},
		}
		builder := &stubBuilder{
			build: func(context.Context, string) ([]Candidate, bool, error) {
				return []Candidate{{PostID: 8, Score: 12}}, true, nil
			},
		}
		store := &stubStore{
			visible: func(context.Context, []int64) ([]post.Item, error) {
				return []post.Item{makeDiscoverItem(8)}, nil
			},
		}
		page, err := testService(store, cache, builder).List(context.Background(), ListInput{})
		if err != nil || len(page.Items) != 1 || page.Items[0].Post.ID != 8 {
			t.Fatalf("回源结果异常: page=%+v err=%v", page, err)
		}
		if builder.buildCalls != 1 || len(cache.releases) != 0 || store.fallbackCalls != 0 {
			t.Fatalf("回源调用异常: build=%d releases=%v fallback=%d",
				builder.buildCalls, cache.releases, store.fallbackCalls)
		}
	})
	t.Run("空构建结果", func(t *testing.T) {
		cache := &stubReadCache{
			ready: false,
			acquire: func() (MissLockState, string, error) {
				return MissLockAcquired, "token", nil
			},
		}
		store := &stubStore{}
		page, err := testService(store, cache, &stubBuilder{}).List(context.Background(), ListInput{})
		if err != nil || page.Items == nil || len(page.Items) != 0 || store.visibleCalls != 0 || store.fallbackCalls != 0 {
			t.Fatalf("空构建处理异常: page=%+v err=%v", page, err)
		}
	})
	t.Run("锁占用降级", func(t *testing.T) {
		cache := &stubReadCache{
			ready: false,
			acquire: func() (MissLockState, string, error) {
				return MissLockBusy, "", nil
			},
		}
		store := &stubStore{
			fallback: func(_ context.Context, reference time.Time, window time.Duration,
				maxPerAuthor int, cursor *Cursor, limit int,
			) ([]ScoredItem, error) {
				if !reference.Equal(testNow) || window != 72*time.Hour || maxPerAuthor != 2 ||
					cursor != nil || limit != 3 {
					t.Fatalf("降级参数异常: ref=%s window=%s max=%d cursor=%v limit=%d",
						reference, window, maxPerAuthor, cursor, limit)
				}
				return []ScoredItem{
					{Item: makeDiscoverItem(9), Score: 30},
					{Item: makeDiscoverItem(8), Score: 20},
					{Item: makeDiscoverItem(7), Score: 10},
				}, nil
			},
		}
		page, err := testService(store, cache, &stubBuilder{}).List(context.Background(), ListInput{Limit: "2"})
		if err != nil {
			t.Fatalf("降级读取失败: %v", err)
		}
		if len(page.Items) != 2 || page.Items[0].Post.ID != 9 || page.Items[1].Post.ID != 8 {
			t.Fatalf("降级结果异常: %+v", page.Items)
		}
		if page.NextCursor == nil || *page.NextCursor != (Cursor{Score: 20, PostID: 8}) {
			t.Fatalf("降级游标 = %+v, want 20:8", page.NextCursor)
		}
	})
	t.Run("构建失败释放锁并降级", func(t *testing.T) {
		cache := &stubReadCache{
			ready: false,
			acquire: func() (MissLockState, string, error) {
				return MissLockAcquired, "token-x", nil
			},
		}
		store := &stubStore{
			fallback: func(context.Context, time.Time, time.Duration, int, *Cursor, int) ([]ScoredItem, error) {
				return []ScoredItem{{Item: makeDiscoverItem(4), Score: 5}}, nil
			},
		}
		builder := &stubBuilder{
			build: func(context.Context, string) ([]Candidate, bool, error) {
				return nil, false, errors.New("mysql down")
			},
		}
		page, err := testService(store, cache, builder).List(context.Background(), ListInput{})
		if err != nil || len(page.Items) != 1 || page.Items[0].Post.ID != 4 {
			t.Fatalf("降级结果异常: page=%+v err=%v", page, err)
		}
		if len(cache.releases) != 1 || cache.releases[0] != "token-x" || store.fallbackCalls != 1 {
			t.Fatalf("释放/降级异常: releases=%v fallback=%d", cache.releases, store.fallbackCalls)
		}
	})
	t.Run("就绪复查", func(t *testing.T) {
		cache := &stubReadCache{ready: false}
		cache.acquire = func() (MissLockState, string, error) {
			cache.ready = true
			cache.candidates = []Candidate{{PostID: 6, Score: 2}}
			return MissLockReady, "", nil
		}
		store := &stubStore{
			visible: func(context.Context, []int64) ([]post.Item, error) {
				return []post.Item{makeDiscoverItem(6)}, nil
			},
		}
		page, err := testService(store, cache, &stubBuilder{}).List(context.Background(), ListInput{})
		if err != nil || len(page.Items) != 1 || page.Items[0].Post.ID != 6 {
			t.Fatalf("复查结果异常: page=%+v err=%v", page, err)
		}
		if cache.reads != 2 {
			t.Fatalf("reads = %d", cache.reads)
		}
	})
}

func TestListRedisErrorDoesNotFallbackAndReadTimeout(t *testing.T) {
	t.Run("Redis 错误不回源", func(t *testing.T) {
		cache := &stubReadCache{readErr: errors.New("redis down")}
		store := &stubStore{}
		_, err := testService(store, cache, &stubBuilder{}).List(context.Background(), ListInput{})
		if !errors.Is(err, ErrUnavailable) || store.fallbackCalls != 0 || store.visibleCalls != 0 {
			t.Fatalf("err=%v fallback=%d visible=%d", err, store.fallbackCalls, store.visibleCalls)
		}
	})
	t.Run("读取超时", func(t *testing.T) {
		cache := &stubReadCache{ready: true, candidates: []Candidate{{PostID: 1, Score: 1}}}
		store := &stubStore{
			visible: func(ctx context.Context, _ []int64) ([]post.Item, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
		}
		svc := NewService(Options{
			Repo: store, Cache: cache, Builder: &stubBuilder{},
			Page: testConfig(), ReadTimeout: 30 * time.Millisecond,
			MaterializeTimeout: 10 * time.Millisecond,
		})
		start := time.Now()
		_, err := svc.List(context.Background(), ListInput{})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
		if time.Since(start) > time.Second {
			t.Fatal("读取应在期限内返回")
		}
	})
}
