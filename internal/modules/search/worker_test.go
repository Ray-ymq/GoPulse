package search

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeRefreshCache struct {
	mu         sync.Mutex
	acquireOK  bool
	acquireErr error
	releases   []string
}

func (c *fakeRefreshCache) AcquireRefreshLock(context.Context) (string, bool, error) {
	if c.acquireErr != nil {
		return "", false, c.acquireErr
	}
	if !c.acquireOK {
		return "", false, nil
	}
	return "token", true, nil
}

func (c *fakeRefreshCache) ReleaseLock(_ context.Context, token string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.releases = append(c.releases, token)
	return nil
}

type fakeMaterializer struct {
	mu    sync.Mutex
	calls int
	build func(ctx context.Context, token string) ([]HotTerm, bool, error)
	done  chan struct{}
}

func (m *fakeMaterializer) Build(ctx context.Context, token string) ([]HotTerm, bool, error) {
	m.mu.Lock()
	m.calls++
	m.mu.Unlock()
	if m.build != nil {
		return m.build(ctx, token)
	}
	if m.done != nil {
		select {
		case m.done <- struct{}{}:
		default:
		}
	}
	return []HotTerm{{Keyword: "go", SearchCount: 1}}, true, nil
}

func (m *fakeMaterializer) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

type fakeCleaner struct {
	mu       sync.Mutex
	batches  []int
	cutoffs  []time.Time
	calls    int
	deleteFn func(ctx context.Context, cutoff time.Time, batch int) (int, error)
}

func (c *fakeCleaner) DeleteExpiredBuckets(ctx context.Context, cutoff time.Time, batch int) (int, error) {
	c.mu.Lock()
	c.calls++
	c.cutoffs = append(c.cutoffs, cutoff)
	call := c.calls
	c.mu.Unlock()
	if c.deleteFn != nil {
		return c.deleteFn(ctx, cutoff, batch)
	}
	if call == 1 {
		return batch, nil
	}
	return 3, nil
}

func TestWorkerImmediateAttemptCleanupAndCancel(t *testing.T) {
	cache := &fakeRefreshCache{acquireOK: true}
	done := make(chan struct{}, 4)
	builder := &fakeMaterializer{done: done}
	cleaner := &fakeCleaner{}
	now := time.Date(2026, 1, 2, 3, 30, 0, 0, time.UTC)
	worker := NewWorker(WorkerOptions{
		Builder: builder, Cache: cache, Cleaner: cleaner,
		Interval: time.Hour, Timeout: time.Second, Retention: 168 * time.Hour,
		Now: func() time.Time { return now },
	})
	ctx, cancel := context.WithCancel(context.Background())
	returned := make(chan struct{})
	go func() {
		worker.Run(ctx)
		close(returned)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("启动后应立即尝试一次物化")
	}
	deadline := time.Now().Add(time.Second)
	for {
		cleaner.mu.Lock()
		calls := cleaner.calls
		cleaner.mu.Unlock()
		if calls >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("应按批循环清理直到不足一批: calls=%d", calls)
		}
		time.Sleep(time.Millisecond)
	}
	cleaner.mu.Lock()
	wantCutoff := now.Truncate(time.Hour).Add(-168 * time.Hour)
	if !cleaner.cutoffs[0].Equal(wantCutoff) {
		t.Errorf("cleanup cutoff = %s, want %s", cleaner.cutoffs[0], wantCutoff)
	}
	cleaner.mu.Unlock()
	cancel()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("取消后 worker 应及时返回")
	}
}

func TestWorkerRepeatsOnInterval(t *testing.T) {
	cache := &fakeRefreshCache{acquireOK: true}
	done := make(chan struct{}, 8)
	builder := &fakeMaterializer{done: done}
	worker := NewWorker(WorkerOptions{
		Builder: builder, Cache: cache, Interval: 20 * time.Millisecond, Timeout: time.Second,
	})
	ctx, cancel := context.WithCancel(context.Background())
	returned := make(chan struct{})
	go func() {
		worker.Run(ctx)
		close(returned)
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatalf("等待第 %d 次物化超时", i+1)
		}
	}
	cancel()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("取消后 worker 应及时返回")
	}
}

func TestWorkerSkipsWhenLockBusy(t *testing.T) {
	cache := &fakeRefreshCache{acquireOK: false}
	builder := &fakeMaterializer{}
	cleaner := &fakeCleaner{}
	worker := NewWorker(WorkerOptions{
		Builder: builder, Cache: cache, Cleaner: cleaner,
		Interval: 15 * time.Millisecond, Timeout: time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	worker.Run(ctx)
	if builder.callCount() != 0 || cleaner.calls != 0 {
		t.Fatalf("未取得锁不应构建或清理: build=%d clean=%d", builder.callCount(), cleaner.calls)
	}
}

func TestWorkerReleasesLockOnBuildFailureAndCleanupFailureLogged(t *testing.T) {
	cache := &fakeRefreshCache{acquireOK: true}
	started := make(chan struct{}, 4)
	builder := &fakeMaterializer{
		done: started,
		build: func(context.Context, string) ([]HotTerm, bool, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			return nil, false, errors.New("mysql down")
		},
	}
	cleaner := &fakeCleaner{
		deleteFn: func(context.Context, time.Time, int) (int, error) {
			return 0, errors.New("cleanup failed")
		},
	}
	worker := NewWorker(WorkerOptions{
		Builder: builder, Cache: cache, Cleaner: cleaner,
		Interval: time.Hour, Timeout: time.Second,
	})
	ctx, cancel := context.WithCancel(context.Background())
	returned := make(chan struct{})
	go func() {
		worker.Run(ctx)
		close(returned)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("等待构建超时")
	}
	deadline := time.Now().Add(time.Second)
	for {
		cache.mu.Lock()
		n := len(cache.releases)
		cache.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("构建失败后应释放锁: %v", cache.releases)
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-returned
	if cache.releases[0] != "token" {
		t.Fatalf("释放 token = %q", cache.releases[0])
	}
}
