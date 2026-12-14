package hot

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"
)

type fakeBuildStore struct {
	candidates []Candidate
	err        error
	references []time.Time
}

func (s *fakeBuildStore) Snapshot(_ context.Context, reference time.Time) ([]Candidate, error) {
	s.references = append(s.references, reference)
	return s.candidates, s.err
}

type fakeBuildCache struct {
	written    int
	deleted    []string
	publishes  []string
	counts     []int
	publishOK  bool
	writeErr   error
	publishErr error
}

func (c *fakeBuildCache) WriteTemp(_ context.Context, token string, candidates []Candidate) error {
	c.written += len(candidates)
	return c.writeErr
}

func (c *fakeBuildCache) DeleteTemp(_ context.Context, token string) error {
	c.deleted = append(c.deleted, token)
	return nil
}

func (c *fakeBuildCache) Publish(_ context.Context, token string, expectedCount int) (bool, error) {
	c.publishes = append(c.publishes, token)
	c.counts = append(c.counts, expectedCount)
	if c.publishErr != nil {
		return false, c.publishErr
	}
	return c.publishOK, nil
}

func testBuilder(store *fakeBuildStore, cache *fakeBuildCache, now time.Time) *Builder {
	return NewBuilder(BuilderOptions{
		Store: store,
		Cache: cache,
		Now:   func() time.Time { return now },
	})
}

func TestBuilderWritesTempAndPublishes(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	candidates := []Candidate{{PostID: 2, Score: 1.5}, {PostID: 1, Score: 0}}
	store := &fakeBuildStore{candidates: candidates}
	cache := &fakeBuildCache{publishOK: true}
	got, published, err := testBuilder(store, cache, now).Build(context.Background(), "token")
	if err != nil || !published {
		t.Fatalf("Build ok=%v err=%v", published, err)
	}
	if len(got) != 2 || got[0] != candidates[0] {
		t.Fatalf("candidates = %+v", got)
	}
	if cache.written != 2 || len(cache.deleted) != 0 || len(cache.publishes) != 1 || cache.publishes[0] != "token" {
		t.Fatalf("缓存调用异常: written=%d deleted=%v publishes=%v", cache.written, cache.deleted, cache.publishes)
	}
	if len(cache.counts) != 1 || cache.counts[0] != len(candidates) {
		t.Fatalf("发布预期条目数 = %v, want [%d]", cache.counts, len(candidates))
	}
	if len(store.references) != 1 || !store.references[0].Equal(now) {
		t.Fatalf("reference = %+v, want %s", store.references, now)
	}
}

func TestBuilderEmptySnapshotSkipsTemp(t *testing.T) {
	store := &fakeBuildStore{}
	cache := &fakeBuildCache{publishOK: true}
	got, published, err := testBuilder(store, cache, time.Now()).Build(context.Background(), "token")
	if err != nil || !published || len(got) != 0 {
		t.Fatalf("Build ok=%v err=%v got=%+v", published, err, got)
	}
	if cache.written != 0 || len(cache.deleted) != 0 || len(cache.publishes) != 1 {
		t.Fatalf("空快照缓存调用异常: written=%d deleted=%v publishes=%v", cache.written, cache.deleted, cache.publishes)
	}
	if len(cache.counts) != 1 || cache.counts[0] != 0 {
		t.Fatalf("空快照预期条目数 = %v, want [0]", cache.counts)
	}
}

func TestBuilderCleansTempOnFailureOrLostLock(t *testing.T) {
	candidates := []Candidate{{PostID: 1, Score: 1}}
	t.Run("发布返回 false", func(t *testing.T) {
		store := &fakeBuildStore{candidates: candidates}
		cache := &fakeBuildCache{publishOK: false}
		got, published, err := testBuilder(store, cache, time.Now()).Build(context.Background(), "token")
		if err != nil || published || len(got) != 1 {
			t.Fatalf("Build published=%v err=%v got=%+v", published, err, got)
		}
		if len(cache.deleted) != 1 || cache.deleted[0] != "token" {
			t.Fatalf("应清理临时 Key: %v", cache.deleted)
		}
	})
	t.Run("写入临时 Key 失败", func(t *testing.T) {
		store := &fakeBuildStore{candidates: candidates}
		cache := &fakeBuildCache{writeErr: errors.New("redis down")}
		if _, published, err := testBuilder(store, cache, time.Now()).Build(context.Background(), "token"); err == nil || published {
			t.Fatalf("应返回写入错误: published=%v err=%v", published, err)
		}
		if len(cache.deleted) != 1 {
			t.Fatalf("写入失败后应尝试清理临时 Key: %v", cache.deleted)
		}
		if len(cache.publishes) != 0 {
			t.Fatalf("写入失败不应发布: %v", cache.publishes)
		}
	})
	t.Run("发布报错", func(t *testing.T) {
		store := &fakeBuildStore{candidates: candidates}
		cache := &fakeBuildCache{publishErr: errors.New("redis down")}
		if _, published, err := testBuilder(store, cache, time.Now()).Build(context.Background(), "token"); err == nil || published {
			t.Fatalf("应返回发布错误: published=%v err=%v", published, err)
		}
		if len(cache.deleted) != 1 {
			t.Fatalf("发布失败后应尝试清理临时 Key: %v", cache.deleted)
		}
	})
}

func TestBuilderRejectsInvalidSnapshot(t *testing.T) {
	cases := []struct {
		name string
		get  []Candidate
	}{
		{"超过 TopN", make([]Candidate, topN+1)},
		{"非法 ID", []Candidate{{PostID: 0, Score: 1}}},
		{"负数 score", []Candidate{{PostID: 1, Score: -1}}},
		{"NaN score", []Candidate{{PostID: 1, Score: math.NaN()}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeBuildStore{candidates: tc.get}
			cache := &fakeBuildCache{publishOK: true}
			if _, published, err := testBuilder(store, cache, time.Now()).Build(context.Background(), "token"); err == nil || published {
				t.Fatalf("应拒绝非法快照: published=%v err=%v", published, err)
			}
			if cache.written != 0 || len(cache.publishes) != 0 {
				t.Fatalf("非法快照不应写缓存: written=%d publishes=%v", cache.written, cache.publishes)
			}
		})
	}
}

func TestBuilderStoreErrorAndEmptyToken(t *testing.T) {
	store := &fakeBuildStore{err: errors.New("mysql down")}
	cache := &fakeBuildCache{publishOK: true}
	if _, published, err := testBuilder(store, cache, time.Now()).Build(context.Background(), "token"); err == nil || published {
		t.Fatalf("应返回查询错误: published=%v err=%v", published, err)
	}
	if cache.written != 0 || len(cache.publishes) != 0 {
		t.Fatal("查询失败不应写缓存")
	}
	if _, published, err := testBuilder(&fakeBuildStore{}, cache, time.Now()).Build(context.Background(), ""); err == nil || published {
		t.Fatalf("空 token 应失败: published=%v err=%v", published, err)
	}
}
