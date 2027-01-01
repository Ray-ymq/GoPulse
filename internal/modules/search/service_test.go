package search

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gopulse/internal/config"
	"gopulse/internal/modules/post"
)

type stubStore struct {
	searchPosts func(ctx context.Context, pattern string, cursor int64, limit int) ([]post.Item, error)
	searchUsers func(ctx context.Context, pattern string, cursor int64, limit int) ([]UserItem, error)
	recordTerm  func(ctx context.Context, keyword string, now time.Time) error
	hotTerms    func(ctx context.Context, from, to time.Time, limit int) ([]HotTerm, error)

	postCalls, userCalls, recordCalls, hotCalls int
	lastPattern                                 string
	lastCursor                                  int64
	lastLimit                                   int
	lastKeyword                                 string
	lastFrom, lastTo                            time.Time
}

func (s *stubStore) SearchPosts(ctx context.Context, pattern string, cursor int64, limit int) ([]post.Item, error) {
	s.postCalls++
	s.lastPattern, s.lastCursor, s.lastLimit = pattern, cursor, limit
	if s.searchPosts != nil {
		return s.searchPosts(ctx, pattern, cursor, limit)
	}
	return nil, nil
}

func (s *stubStore) SearchUsers(ctx context.Context, pattern string, cursor int64, limit int) ([]UserItem, error) {
	s.userCalls++
	s.lastPattern, s.lastCursor, s.lastLimit = pattern, cursor, limit
	if s.searchUsers != nil {
		return s.searchUsers(ctx, pattern, cursor, limit)
	}
	return nil, nil
}

func (s *stubStore) RecordTerm(ctx context.Context, keyword string, now time.Time) error {
	s.recordCalls++
	s.lastKeyword = keyword
	if s.recordTerm != nil {
		return s.recordTerm(ctx, keyword, now)
	}
	return nil
}

func (s *stubStore) HotTerms(ctx context.Context, from, to time.Time, limit int) ([]HotTerm, error) {
	s.hotCalls++
	s.lastFrom, s.lastTo, s.lastLimit = from, to, limit
	if s.hotTerms != nil {
		return s.hotTerms(ctx, from, to, limit)
	}
	return nil, nil
}

type stubDeduper struct {
	acquired bool
	err      error
	calls    int
	lastScope,
	lastKeyword string
	lastTTL time.Duration
}

func (d *stubDeduper) AcquireDedupe(_ context.Context, scope, keyword string, ttl time.Duration) (bool, error) {
	d.calls++
	d.lastScope, d.lastKeyword, d.lastTTL = scope, keyword, ttl
	return d.acquired, d.err
}

type stubHotCache struct {
	reads      int
	ready      bool
	terms      []HotTerm
	readErr    error
	acquire    func() (MissLockState, string, error)
	releaseErr error
	releases   []string
}

func (c *stubHotCache) ReadSnapshot(context.Context) (bool, []HotTerm, error) {
	c.reads++
	return c.ready, c.terms, c.readErr
}

func (c *stubHotCache) AcquireMissLock(context.Context) (MissLockState, string, error) {
	if c.acquire != nil {
		return c.acquire()
	}
	return MissLockBusy, "", nil
}

func (c *stubHotCache) ReleaseLock(_ context.Context, token string) error {
	c.releases = append(c.releases, token)
	return c.releaseErr
}

type stubHotBuilder struct {
	build      func(ctx context.Context, token string) ([]HotTerm, bool, error)
	buildCalls int
	lastToken  string
}

func (b *stubHotBuilder) Build(ctx context.Context, token string) ([]HotTerm, bool, error) {
	b.buildCalls++
	b.lastToken = token
	if b.build != nil {
		return b.build(ctx, token)
	}
	return nil, true, nil
}

var testNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func testService(store ReadStore, deduper TermDeduper, cache HotReadCache, builder SnapshotBuilder) *Service {
	return NewService(Options{
		Repo:               store,
		Cache:              deduper,
		HotCache:           cache,
		Builder:            builder,
		Page:               config.SearchPageConfig{DefaultLimit: 20, MaxLimit: 50},
		HotPage:            config.SearchHotPageConfig{DefaultLimit: 10, MaxLimit: 20},
		ReadTimeout:        2 * time.Second,
		HotReadTimeout:     2 * time.Second,
		MaterializeTimeout: time.Second,
		HotWindow:          24 * time.Hour,
		TermDedupeTTL:      10 * time.Minute,
		Now:                func() time.Time { return testNow },
	})
}

func makeSearchItem(id int64) post.Item {
	ts := time.Unix(1700000000, 0).UTC()
	return post.Item{
		Post: post.Post{
			ID: id, AuthorID: 100, Content: "go test", Status: post.StatusNormal,
			CreatedAt: ts, UpdatedAt: ts,
		},
		Author: post.Author{ID: 100, Username: "alice", Nickname: "Alice"},
	}
}

func TestNormalizeQuery(t *testing.T) {
	cases := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{"  go   pulse\t", "go pulse", false},
		{"\n golang \r\n", "golang", false},
		{"GoPulse", "GoPulse", false},
		{strings.Repeat("a", 50), strings.Repeat("a", 50), false},
		{strings.Repeat("a", 51), "", true},
		{"   ", "", true},
		{"", "", true},
		{"go\x00pulse", "", true},
		{"go\x07pulse", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeQuery(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Errorf("NormalizeQuery(%q) 应失败", tc.raw)
			}
			var validation *ValidationError
			if !errors.As(err, &validation) {
				t.Errorf("NormalizeQuery(%q) err = %v, want ValidationError", tc.raw, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("NormalizeQuery(%q) = %q, %v, want %q", tc.raw, got, err, tc.want)
		}
	}
}

func TestEscapeLikeAndPattern(t *testing.T) {
	if got := EscapeLike(`a\b%c_d`); got != `a\\b\%c\_d` {
		t.Fatalf("EscapeLike = %q", got)
	}
	if got := LikePattern("GoPulse"); got != "%GoPulse%" {
		t.Fatalf("LikePattern = %q", got)
	}
	if got := KeywordHash("gopulse"); len(got) != 64 {
		t.Fatalf("KeywordHash 长度 = %d", len(got))
	}
}

func TestSearchInputValidation(t *testing.T) {
	store := &stubStore{}
	svc := testService(store, &stubDeduper{}, &stubHotCache{}, &stubHotBuilder{})
	bad := []SearchInput{
		{Query: ""},
		{Query: "   "},
		{Query: strings.Repeat("a", 51)},
		{Query: "ok", Cursor: "0"},
		{Query: "ok", Cursor: "01"},
		{Query: "ok", Cursor: "-1"},
		{Query: "ok", Cursor: "abc"},
		{Query: "ok", Limit: "0"},
		{Query: "ok", Limit: "51"},
		{Query: "ok", Limit: "01"},
		{Query: "ok", Limit: "abc"},
	}
	for _, in := range bad {
		if _, err := svc.SearchPosts(context.Background(), in, SearchSubject{ClientIP: "1.1.1.1"}); err == nil {
			t.Errorf("SearchPosts(%+v) 应返回参数错误", in)
		}
		var validation *ValidationError
		if _, err := svc.SearchUsers(context.Background(), in, SearchSubject{ClientIP: "1.1.1.1"}); !errors.As(err, &validation) {
			t.Errorf("SearchUsers(%+v) err = %v, want ValidationError", in, err)
		}
	}
	if store.postCalls != 0 || store.userCalls != 0 || store.recordCalls != 0 {
		t.Fatal("参数非法时不应访问存储或记录搜索词")
	}
}

func TestSearchPostsPaginationAndRecord(t *testing.T) {
	store := &stubStore{
		searchPosts: func(_ context.Context, pattern string, cursor int64, limit int) ([]post.Item, error) {
			if pattern != "%Go Pulse%" {
				t.Fatalf("pattern = %q", pattern)
			}
			if cursor != 0 || limit != 3 {
				t.Fatalf("cursor=%d limit=%d, want 0/3", cursor, limit)
			}
			return []post.Item{makeSearchItem(5), makeSearchItem(4), makeSearchItem(3)}, nil
		},
	}
	deduper := &stubDeduper{acquired: true}
	svc := testService(store, deduper, &stubHotCache{}, &stubHotBuilder{})
	page, err := svc.SearchPosts(context.Background(),
		SearchInput{Query: "  Go   Pulse ", Limit: "2"},
		SearchSubject{UserID: 42})
	if err != nil {
		t.Fatalf("搜索失败: %v", err)
	}
	if len(page.Items) != 2 || page.Items[0].Post.ID != 5 || page.Items[1].Post.ID != 4 {
		t.Fatalf("items = %+v", page.Items)
	}
	if page.NextCursor == nil || *page.NextCursor != 4 {
		t.Fatalf("next_cursor = %v, want 4", page.NextCursor)
	}
	if deduper.calls != 1 || deduper.lastScope != "user:42" || deduper.lastKeyword != "go pulse" ||
		deduper.lastTTL != 10*time.Minute {
		t.Fatalf("去重调用异常: %+v", deduper)
	}
	if store.recordCalls != 1 || store.lastKeyword != "go pulse" {
		t.Fatalf("记录搜索词异常: calls=%d keyword=%q", store.recordCalls, store.lastKeyword)
	}
}

func TestSearchUsersPaginationAndNoNext(t *testing.T) {
	store := &stubStore{
		searchUsers: func(_ context.Context, _ string, _ int64, limit int) ([]UserItem, error) {
			if limit != 21 {
				t.Fatalf("limit = %d, want 21", limit)
			}
			return []UserItem{{ID: 9, Username: "alice"}}, nil
		},
	}
	deduper := &stubDeduper{acquired: true}
	svc := testService(store, deduper, &stubHotCache{}, &stubHotBuilder{})
	page, err := svc.SearchUsers(context.Background(),
		SearchInput{Query: "alice"}, SearchSubject{ClientIP: "203.0.113.5"})
	if err != nil {
		t.Fatalf("搜索失败: %v", err)
	}
	if len(page.Items) != 1 || page.NextCursor != nil {
		t.Fatalf("page = %+v", page)
	}
	if deduper.lastScope != "ip:203.0.113.5" {
		t.Fatalf("匿名去重 scope = %q", deduper.lastScope)
	}
}

func TestSearchRecordsOnlyFirstPageAndAfterSuccess(t *testing.T) {
	store := &stubStore{
		searchPosts: func(context.Context, string, int64, int) ([]post.Item, error) {
			return nil, nil
		},
	}
	deduper := &stubDeduper{acquired: true}
	svc := testService(store, deduper, &stubHotCache{}, &stubHotBuilder{})
	// 第二页不记录。
	if _, err := svc.SearchPosts(context.Background(),
		SearchInput{Query: "go", Cursor: "100"}, SearchSubject{UserID: 1}); err != nil {
		t.Fatalf("搜索失败: %v", err)
	}
	if deduper.calls != 0 || store.recordCalls != 0 {
		t.Fatal("非第一页不应记录搜索词")
	}
	// 搜索失败不记录。
	store.searchPosts = func(context.Context, string, int64, int) ([]post.Item, error) {
		return nil, errors.New("mysql down")
	}
	_, err := svc.SearchPosts(context.Background(), SearchInput{Query: "go"}, SearchSubject{UserID: 1})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if deduper.calls != 0 || store.recordCalls != 0 {
		t.Fatal("搜索失败不应记录搜索词")
	}
	// 去重命中跳过计数。
	store.searchPosts = func(context.Context, string, int64, int) ([]post.Item, error) { return nil, nil }
	deduper.acquired = false
	if _, err := svc.SearchPosts(context.Background(), SearchInput{Query: "go"}, SearchSubject{UserID: 1}); err != nil {
		t.Fatalf("搜索失败: %v", err)
	}
	if deduper.calls != 1 || store.recordCalls != 0 {
		t.Fatalf("去重命中时不应写 MySQL: dedupe=%d record=%d", deduper.calls, store.recordCalls)
	}
}

func TestSearchRecordFailureDoesNotAffectResponse(t *testing.T) {
	store := &stubStore{
		searchPosts: func(context.Context, string, int64, int) ([]post.Item, error) {
			return []post.Item{makeSearchItem(1)}, nil
		},
		recordTerm: func(context.Context, string, time.Time) error {
			return errors.New("mysql down")
		},
	}
	deduper := &stubDeduper{acquired: true}
	page, err := testService(store, deduper, &stubHotCache{}, &stubHotBuilder{}).
		SearchPosts(context.Background(), SearchInput{Query: "go"}, SearchSubject{UserID: 1})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("记录失败不应影响搜索响应: page=%+v err=%v", page, err)
	}

	store2 := &stubStore{
		searchPosts: func(context.Context, string, int64, int) ([]post.Item, error) {
			return []post.Item{makeSearchItem(1)}, nil
		},
	}
	deduper2 := &stubDeduper{err: errors.New("redis down")}
	page, err = testService(store2, deduper2, &stubHotCache{}, &stubHotBuilder{}).
		SearchPosts(context.Background(), SearchInput{Query: "go"}, SearchSubject{UserID: 1})
	if err != nil || len(page.Items) != 1 || store2.recordCalls != 0 {
		t.Fatalf("去重失败不应影响搜索响应或写 MySQL: page=%+v err=%v record=%d", page, err, store2.recordCalls)
	}
}

func TestSearchUnavailableOnStoreError(t *testing.T) {
	store := &stubStore{
		searchUsers: func(context.Context, string, int64, int) ([]UserItem, error) {
			return nil, context.DeadlineExceeded
		},
	}
	_, err := testService(store, &stubDeduper{}, &stubHotCache{}, &stubHotBuilder{}).
		SearchUsers(context.Background(), SearchInput{Query: "a"}, SearchSubject{ClientIP: "1.1.1.1"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestHotTermsValidationBeforeDeps(t *testing.T) {
	store := &stubStore{}
	cache := &stubHotCache{}
	svc := testService(store, &stubDeduper{}, cache, &stubHotBuilder{})
	for _, limit := range []string{"0", "21", "abc", "01", "+1"} {
		_, err := svc.HotTerms(context.Background(), HotTermsInput{Limit: limit})
		var validation *ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("limit=%q err=%v, want ValidationError", limit, err)
		}
	}
	if cache.reads != 0 || store.hotCalls != 0 {
		t.Fatal("参数非法时不应访问依赖")
	}
}

func TestHotTermsCacheHitSortsAndTruncates(t *testing.T) {
	cache := &stubHotCache{
		ready: true,
		terms: []HotTerm{
			{Keyword: "b", SearchCount: 2},
			{Keyword: "a", SearchCount: 2},
			{Keyword: "c", SearchCount: 5},
		},
	}
	store := &stubStore{}
	list, err := testService(store, &stubDeduper{}, cache, &stubHotBuilder{}).
		HotTerms(context.Background(), HotTermsInput{Limit: "2"})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	want := []HotTerm{{Keyword: "c", SearchCount: 5}, {Keyword: "a", SearchCount: 2}}
	if len(list.Items) != 2 || list.Items[0] != want[0] || list.Items[1] != want[1] {
		t.Fatalf("items = %+v, want %+v", list.Items, want)
	}
	if store.hotCalls != 0 {
		t.Fatal("命中快照不应查询 MySQL")
	}
}

func TestHotTermsEmptySnapshot(t *testing.T) {
	cache := &stubHotCache{ready: true}
	store := &stubStore{}
	list, err := testService(store, &stubDeduper{}, cache, &stubHotBuilder{}).
		HotTerms(context.Background(), HotTermsInput{})
	if err != nil || list.Items == nil || len(list.Items) != 0 {
		t.Fatalf("空快照处理异常: list=%+v err=%v", list, err)
	}
	if store.hotCalls != 0 {
		t.Fatal("空快照不应查询 MySQL")
	}
}

func TestHotTermsMissBuildsAndFallsBack(t *testing.T) {
	t.Run("抢锁构建成功", func(t *testing.T) {
		cache := &stubHotCache{
			ready: false,
			acquire: func() (MissLockState, string, error) {
				return MissLockAcquired, "token-1", nil
			},
		}
		builder := &stubHotBuilder{
			build: func(context.Context, string) ([]HotTerm, bool, error) {
				return []HotTerm{{Keyword: "go", SearchCount: 3}}, true, nil
			},
		}
		list, err := testService(&stubStore{}, &stubDeduper{}, cache, builder).
			HotTerms(context.Background(), HotTermsInput{})
		if err != nil || len(list.Items) != 1 || list.Items[0].Keyword != "go" {
			t.Fatalf("回源结果异常: list=%+v err=%v", list, err)
		}
		if builder.buildCalls != 1 || len(cache.releases) != 0 {
			t.Fatalf("build=%d releases=%v", builder.buildCalls, cache.releases)
		}
	})
	t.Run("锁占用降级", func(t *testing.T) {
		cache := &stubHotCache{
			ready: false,
			acquire: func() (MissLockState, string, error) {
				return MissLockBusy, "", nil
			},
		}
		store := &stubStore{
			hotTerms: func(_ context.Context, from, to time.Time, limit int) ([]HotTerm, error) {
				wantTo := testNow.Truncate(time.Hour)
				wantFrom := wantTo.Add(-23 * time.Hour)
				if !from.Equal(wantFrom) || !to.Equal(wantTo) || limit != 10 {
					t.Fatalf("窗口/limit 异常: from=%s to=%s limit=%d", from, to, limit)
				}
				return []HotTerm{{Keyword: "go", SearchCount: 1}}, nil
			},
		}
		list, err := testService(store, &stubDeduper{}, cache, &stubHotBuilder{}).
			HotTerms(context.Background(), HotTermsInput{})
		if err != nil || len(list.Items) != 1 {
			t.Fatalf("降级结果异常: list=%+v err=%v", list, err)
		}
		if store.hotCalls != 1 {
			t.Fatalf("降级查询次数 = %d", store.hotCalls)
		}
	})
	t.Run("构建失败释放锁并降级", func(t *testing.T) {
		cache := &stubHotCache{
			ready: false,
			acquire: func() (MissLockState, string, error) {
				return MissLockAcquired, "token-x", nil
			},
		}
		store := &stubStore{
			hotTerms: func(context.Context, time.Time, time.Time, int) ([]HotTerm, error) {
				return []HotTerm{{Keyword: "go", SearchCount: 1}}, nil
			},
		}
		builder := &stubHotBuilder{
			build: func(context.Context, string) ([]HotTerm, bool, error) {
				return nil, false, errors.New("mysql down")
			},
		}
		list, err := testService(store, &stubDeduper{}, cache, builder).
			HotTerms(context.Background(), HotTermsInput{})
		if err != nil || len(list.Items) != 1 {
			t.Fatalf("降级结果异常: list=%+v err=%v", list, err)
		}
		if len(cache.releases) != 1 || cache.releases[0] != "token-x" {
			t.Fatalf("应释放锁: %v", cache.releases)
		}
	})
	t.Run("就绪复查", func(t *testing.T) {
		cache := &stubHotCache{ready: false}
		cache.acquire = func() (MissLockState, string, error) {
			cache.ready = true
			cache.terms = []HotTerm{{Keyword: "go", SearchCount: 9}}
			return MissLockReady, "", nil
		}
		list, err := testService(&stubStore{}, &stubDeduper{}, cache, &stubHotBuilder{}).
			HotTerms(context.Background(), HotTermsInput{})
		if err != nil || len(list.Items) != 1 || list.Items[0].SearchCount != 9 {
			t.Fatalf("复查结果异常: list=%+v err=%v", list, err)
		}
		if cache.reads != 2 {
			t.Fatalf("reads = %d", cache.reads)
		}
	})
	t.Run("Redis 错误不回源", func(t *testing.T) {
		cache := &stubHotCache{readErr: errors.New("redis down")}
		store := &stubStore{}
		_, err := testService(store, &stubDeduper{}, cache, &stubHotBuilder{}).
			HotTerms(context.Background(), HotTermsInput{})
		if !errors.Is(err, ErrUnavailable) || store.hotCalls != 0 {
			t.Fatalf("err=%v hotCalls=%d", err, store.hotCalls)
		}
	})
	t.Run("读取超时", func(t *testing.T) {
		cache := &stubHotCache{
			ready: false,
			acquire: func() (MissLockState, string, error) {
				return MissLockAcquired, "token", nil
			},
		}
		store := &stubStore{
			hotTerms: func(ctx context.Context, _ time.Time, _ time.Time, _ int) ([]HotTerm, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
		}
		builder := &stubHotBuilder{
			build: func(ctx context.Context, _ string) ([]HotTerm, bool, error) {
				<-ctx.Done()
				return nil, false, ctx.Err()
			},
		}
		svc := NewService(Options{
			Repo: store, Cache: &stubDeduper{}, HotCache: cache, Builder: builder,
			Page:           config.SearchPageConfig{DefaultLimit: 20, MaxLimit: 50},
			HotPage:        config.SearchHotPageConfig{DefaultLimit: 10, MaxLimit: 20},
			HotReadTimeout: 30 * time.Millisecond, MaterializeTimeout: 10 * time.Millisecond,
		})
		_, err := svc.HotTerms(context.Background(), HotTermsInput{})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
	})
}
