package hot

import (
	"context"
	"errors"
	"testing"
	"time"

	"gopulse/internal/config"
	"gopulse/internal/modules/post"
)

type stubReadCache struct {
	reads        int
	snapshot     []Candidate
	ready        bool
	readErr      error
	acquire      func() (MissLockState, string, error)
	releaseErr   error
	releases     []string
	acquireCalls int
}

func (c *stubReadCache) ReadSnapshot(context.Context) (bool, []Candidate, error) {
	c.reads++
	return c.ready, c.snapshot, c.readErr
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

type stubReadStore struct {
	visible       func(ctx context.Context, ids []int64) ([]post.Item, error)
	fallback      func(ctx context.Context, reference time.Time, limit int) ([]post.Item, error)
	visibleCalls  int
	fallbackCalls int
	lastIDs       []int64
	lastLimit     int
	lastRef       time.Time
}

func (s *stubReadStore) VisiblePosts(ctx context.Context, ids []int64) ([]post.Item, error) {
	s.visibleCalls++
	s.lastIDs = ids
	if s.visible != nil {
		return s.visible(ctx, ids)
	}
	return nil, nil
}

func (s *stubReadStore) FallbackTop(ctx context.Context, reference time.Time, limit int) ([]post.Item, error) {
	s.fallbackCalls++
	s.lastRef = reference
	s.lastLimit = limit
	if s.fallback != nil {
		return s.fallback(ctx, reference, limit)
	}
	return nil, nil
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

func testHotConfig() config.HotPageConfig {
	return config.HotPageConfig{DefaultLimit: 20, MaxLimit: 50}
}

func testHotService(cache ReadCache, store ReadStore, builder SnapshotBuilder) *Service {
	return NewService(Options{
		Repo:               store,
		Cache:              cache,
		Builder:            builder,
		Page:               testHotConfig(),
		ReadTimeout:        2 * time.Second,
		MaterializeTimeout: time.Second,
		Now:                func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
	})
}

func makeHotItem(id int64) post.Item {
	ts := time.Unix(1700000000, 0).UTC()
	return post.Item{
		Post: post.Post{
			ID: id, AuthorID: 100, Content: "hot test",
			Status: post.StatusNormal, CreatedAt: ts, UpdatedAt: ts,
		},
		Author: post.Author{ID: 100, Username: "alice", Nickname: "Alice"},
	}
}

func TestListRejectsInvalidLimitBeforeDependencies(t *testing.T) {
	cache := &stubReadCache{}
	store := &stubReadStore{}
	builder := &stubBuilder{}
	svc := testHotService(cache, store, builder)
	for _, limit := range []string{"0", "51", "abc", "01", "+1", " 1", "1.0"} {
		_, err := svc.List(context.Background(), ListInput{Limit: limit})
		var validation *ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("limit=%q err=%v, want ValidationError", limit, err)
		}
	}
	if cache.reads != 0 || cache.acquireCalls != 0 || store.visibleCalls != 0 ||
		store.fallbackCalls != 0 || builder.buildCalls != 0 {
		t.Fatal("参数非法时不应访问缓存、存储或构建器")
	}
}

func TestListCacheHitHydratesInRankOrder(t *testing.T) {
	cache := &stubReadCache{
		ready: true,
		snapshot: []Candidate{
			{PostID: 3, Score: 3}, {PostID: 2, Score: 2}, {PostID: 1, Score: 1},
		},
	}
	store := &stubReadStore{
		visible: func(_ context.Context, ids []int64) ([]post.Item, error) {
			// 帖子 2 被过滤，剩下 3 与 1 应按榜单顺序返回。
			if len(ids) != 3 {
				t.Fatalf("补全 ids = %v", ids)
			}
			return []post.Item{makeHotItem(1), makeHotItem(3)}, nil
		},
	}
	builder := &stubBuilder{}
	svc := testHotService(cache, store, builder)
	page, err := svc.List(context.Background(), ListInput{Limit: "2"})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(page.Items) != 2 || page.Items[0].Post.ID != 3 || page.Items[1].Post.ID != 1 {
		t.Fatalf("items = %+v, want [3 1]", page.Items)
	}
	if cache.reads != 1 || cache.acquireCalls != 0 || store.fallbackCalls != 0 || builder.buildCalls != 0 {
		t.Fatalf("命中路径调用异常: reads=%d acquire=%d fallback=%d build=%d",
			cache.reads, cache.acquireCalls, store.fallbackCalls, builder.buildCalls)
	}
}

func TestListCacheHitEmptySnapshot(t *testing.T) {
	cache := &stubReadCache{ready: true}
	store := &stubReadStore{}
	builder := &stubBuilder{}
	page, err := testHotService(cache, store, builder).List(context.Background(), ListInput{})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("空榜单 items = %#v", page.Items)
	}
	if store.visibleCalls != 0 || store.fallbackCalls != 0 || builder.buildCalls != 0 {
		t.Fatal("空榜单不应访问存储或构建")
	}
}

func TestListMissAcquiresLockBuildsAndHydrates(t *testing.T) {
	cache := &stubReadCache{
		ready: false,
		acquire: func() (MissLockState, string, error) {
			return MissLockAcquired, "token-1", nil
		},
	}
	// 第一次读取未命中；构建成功后直接使用本次快照，不再读取 Redis。
	store := &stubReadStore{
		visible: func(_ context.Context, ids []int64) ([]post.Item, error) {
			if len(ids) != 2 || ids[0] != 2 || ids[1] != 1 {
				t.Fatalf("补全 ids = %v", ids)
			}
			return []post.Item{makeHotItem(1), makeHotItem(2)}, nil
		},
	}
	var buildToken string
	builder := &stubBuilder{
		build: func(_ context.Context, token string) ([]Candidate, bool, error) {
			buildToken = token
			return []Candidate{{PostID: 2, Score: 2}, {PostID: 1, Score: 1}}, true, nil
		},
	}
	page, err := testHotService(cache, store, builder).List(context.Background(), ListInput{})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(page.Items) != 2 || page.Items[0].Post.ID != 2 || page.Items[1].Post.ID != 1 {
		t.Fatalf("items = %+v", page.Items)
	}
	if buildToken != "token-1" || cache.reads != 1 || len(cache.releases) != 0 ||
		store.fallbackCalls != 0 || builder.buildCalls != 1 {
		t.Fatalf("回源调用异常: token=%q reads=%d releases=%v fallback=%d build=%d",
			buildToken, cache.reads, cache.releases, store.fallbackCalls, builder.buildCalls)
	}
}

func TestListMissEmptyBuildReturnsEmpty(t *testing.T) {
	cache := &stubReadCache{
		ready: false,
		acquire: func() (MissLockState, string, error) {
			return MissLockAcquired, "token", nil
		},
	}
	store := &stubReadStore{}
	builder := &stubBuilder{}
	page, err := testHotService(cache, store, builder).List(context.Background(), ListInput{})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if page.Items == nil || len(page.Items) != 0 || store.visibleCalls != 0 || store.fallbackCalls != 0 {
		t.Fatalf("空构建结果处理异常: items=%#v visible=%d fallback=%d",
			page.Items, store.visibleCalls, store.fallbackCalls)
	}
}

func TestListMissAcquireReadyRechecksSnapshot(t *testing.T) {
	cache := &stubReadCache{ready: false}
	cache.acquire = func() (MissLockState, string, error) {
		// 第二次读取快照时其他构建者已发布。
		cache.ready = true
		cache.snapshot = []Candidate{{PostID: 5, Score: 1}}
		return MissLockReady, "", nil
	}
	store := &stubReadStore{
		visible: func(_ context.Context, _ []int64) ([]post.Item, error) {
			return []post.Item{makeHotItem(5)}, nil
		},
	}
	builder := &stubBuilder{}
	page, err := testHotService(cache, store, builder).List(context.Background(), ListInput{})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Post.ID != 5 {
		t.Fatalf("items = %+v", page.Items)
	}
	if cache.reads != 2 || builder.buildCalls != 0 || len(cache.releases) != 0 || store.fallbackCalls != 0 {
		t.Fatalf("复查路径调用异常: reads=%d build=%d releases=%v fallback=%d",
			cache.reads, builder.buildCalls, cache.releases, store.fallbackCalls)
	}
}

func TestListMissReadyRecheckSnapshotMissFallsBack(t *testing.T) {
	cache := &stubReadCache{
		ready: false,
		acquire: func() (MissLockState, string, error) {
			return MissLockReady, "", nil
		},
	}
	store := &stubReadStore{
		fallback: func(_ context.Context, _ time.Time, limit int) ([]post.Item, error) {
			if limit != 20 {
				t.Fatalf("fallback limit = %d, want 20", limit)
			}
			return []post.Item{makeHotItem(9)}, nil
		},
	}
	builder := &stubBuilder{}
	page, err := testHotService(cache, store, builder).List(context.Background(), ListInput{})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Post.ID != 9 || cache.reads != 2 || store.fallbackCalls != 1 {
		t.Fatalf("降级结果异常: items=%+v reads=%d fallback=%d", page.Items, cache.reads, store.fallbackCalls)
	}
}

func TestListMissLockBusyFallsBackWithoutWritingCache(t *testing.T) {
	cache := &stubReadCache{
		ready: false,
		acquire: func() (MissLockState, string, error) {
			return MissLockBusy, "", nil
		},
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store := &stubReadStore{
		fallback: func(_ context.Context, reference time.Time, limit int) ([]post.Item, error) {
			if !reference.Equal(now) || limit != 3 {
				t.Fatalf("fallback ref=%s limit=%d", reference, limit)
			}
			return []post.Item{makeHotItem(7)}, nil
		},
	}
	builder := &stubBuilder{}
	page, err := testHotService(cache, store, builder).List(context.Background(), ListInput{Limit: "3"})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Post.ID != 7 || builder.buildCalls != 0 || store.visibleCalls != 0 {
		t.Fatalf("锁占用降级异常: items=%+v build=%d visible=%d",
			page.Items, builder.buildCalls, store.visibleCalls)
	}
}

func TestListBuildFailureReleasesLockAndFallsBack(t *testing.T) {
	cases := []struct {
		name      string
		buildErr  error
		published bool
	}{
		{"构建报错", errors.New("mysql down"), false},
		{"发布时锁失效", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cache := &stubReadCache{
				ready: false,
				acquire: func() (MissLockState, string, error) {
					return MissLockAcquired, "token-x", nil
				},
			}
			store := &stubReadStore{
				fallback: func(_ context.Context, _ time.Time, _ int) ([]post.Item, error) {
					return []post.Item{makeHotItem(4)}, nil
				},
			}
			builder := &stubBuilder{
				build: func(context.Context, string) ([]Candidate, bool, error) {
					return nil, tc.published, tc.buildErr
				},
			}
			page, err := testHotService(cache, store, builder).List(context.Background(), ListInput{})
			if err != nil {
				t.Fatalf("读取失败: %v", err)
			}
			if len(page.Items) != 1 || page.Items[0].Post.ID != 4 {
				t.Fatalf("降级结果异常: %+v", page.Items)
			}
			if len(cache.releases) != 1 || cache.releases[0] != "token-x" {
				t.Fatalf("应释放自己的锁: %v", cache.releases)
			}
			if store.fallbackCalls != 1 {
				t.Fatalf("应走一次直接回源: %d", store.fallbackCalls)
			}
		})
	}
}

func TestListBuildFailureHonorsReadDeadline(t *testing.T) {
	cache := &stubReadCache{
		ready: false,
		acquire: func() (MissLockState, string, error) {
			return MissLockAcquired, "token", nil
		},
	}
	store := &stubReadStore{
		fallback: func(ctx context.Context, _ time.Time, _ int) ([]post.Item, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	builder := &stubBuilder{
		build: func(ctx context.Context, _ string) ([]Candidate, bool, error) {
			<-ctx.Done()
			return nil, false, ctx.Err()
		},
	}
	svc := NewService(Options{
		Repo:               store,
		Cache:              cache,
		Builder:            builder,
		Page:               testHotConfig(),
		ReadTimeout:        30 * time.Millisecond,
		MaterializeTimeout: 10 * time.Millisecond,
		Now:                time.Now,
	})
	start := time.Now()
	_, err := svc.List(context.Background(), ListInput{})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("读取应在期限内返回，耗时 %s", elapsed)
	}
	// 构建子期限耗尽后读取总期限可能也已耗尽；即使走到回源也必须被同一个读取 ctx 截止。
	if len(cache.releases) > 1 {
		t.Fatalf("锁释放次数异常: %v", cache.releases)
	}
}

func TestListHydrateErrorAndFallbackErrorUnavailable(t *testing.T) {
	t.Run("补全失败", func(t *testing.T) {
		cache := &stubReadCache{ready: true, snapshot: []Candidate{{PostID: 1, Score: 1}}}
		store := &stubReadStore{
			visible: func(context.Context, []int64) ([]post.Item, error) {
				return nil, errors.New("mysql down")
			},
		}
		_, err := testHotService(cache, store, &stubBuilder{}).List(context.Background(), ListInput{})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
	})
	t.Run("回源失败", func(t *testing.T) {
		cache := &stubReadCache{
			ready: false,
			acquire: func() (MissLockState, string, error) {
				return MissLockBusy, "", nil
			},
		}
		store := &stubReadStore{
			fallback: func(context.Context, time.Time, int) ([]post.Item, error) {
				return nil, errors.New("mysql down")
			},
		}
		_, err := testHotService(cache, store, &stubBuilder{}).List(context.Background(), ListInput{})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
	})
	t.Run("快照读取失败不回源", func(t *testing.T) {
		cache := &stubReadCache{readErr: errors.New("redis down")}
		store := &stubReadStore{}
		_, err := testHotService(cache, store, &stubBuilder{}).List(context.Background(), ListInput{})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
		if store.fallbackCalls != 0 {
			t.Fatal("Redis 错误不应直接回源 MySQL")
		}
	})
}

func TestListCapsSnapshotToTopN(t *testing.T) {
	snapshot := make([]Candidate, topN+5)
	for i := range snapshot {
		snapshot[i] = Candidate{PostID: int64(i + 1), Score: float64(i)}
	}
	cache := &stubReadCache{ready: true, snapshot: snapshot}
	store := &stubReadStore{
		visible: func(_ context.Context, ids []int64) ([]post.Item, error) {
			if len(ids) != topN {
				t.Fatalf("补全 ids 数 = %d, want %d", len(ids), topN)
			}
			return nil, nil
		},
	}
	if _, err := testHotService(cache, store, &stubBuilder{}).List(context.Background(), ListInput{}); err != nil {
		t.Fatalf("读取失败: %v", err)
	}
}

func TestParseMemberAndFormatMember(t *testing.T) {
	if got := FormatMember(42); got != "00000000000000000042" {
		t.Fatalf("FormatMember(42) = %q", got)
	}
	if id, ok := ParseMember("00000000000000000042"); !ok || id != 42 {
		t.Fatalf("ParseMember = %d %v", id, ok)
	}
	for _, raw := range []string{"", "42", "00000000000000000000", "0000000000000000000a"} {
		if _, ok := ParseMember(raw); ok {
			t.Errorf("ParseMember(%q) 应失败", raw)
		}
	}
}
