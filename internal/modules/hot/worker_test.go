package hot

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
	acquired   chan string
}

func (c *fakeRefreshCache) AcquireRefreshLock(context.Context) (string, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.acquireErr != nil {
		return "", false, c.acquireErr
	}
	if !c.acquireOK {
		return "", false, nil
	}
	if c.acquired != nil {
		select {
		case c.acquired <- "token":
		default:
		}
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
	build func(ctx context.Context, token string) ([]Candidate, bool, error)
	done  chan struct{}
}

func (m *fakeMaterializer) Build(ctx context.Context, token string) ([]Candidate, bool, error) {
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
	return []Candidate{{PostID: 1, Score: 1}}, true, nil
}

func (m *fakeMaterializer) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func TestWorkerImmediateAttemptAndCancel(t *testing.T) {
	cache := &fakeRefreshCache{acquireOK: true}
	done := make(chan struct{}, 4)
	builder := &fakeMaterializer{done: done}
	worker := NewWorker(WorkerOptions{
		Builder: builder, Cache: cache, Interval: time.Hour, Timeout: time.Second,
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
	if builder.callCount() != 1 {
		t.Fatalf("构建次数 = %d, want 1", builder.callCount())
	}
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
	worker := NewWorker(WorkerOptions{
		Builder: builder, Cache: cache, Interval: 15 * time.Millisecond, Timeout: time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	worker.Run(ctx)
	if builder.callCount() != 0 {
		t.Fatalf("未取得锁不应构建: %d", builder.callCount())
	}
	if len(cache.releases) != 0 {
		t.Fatal("未取得锁不应释放锁")
	}
}

func TestWorkerReleasesLockOnBuildFailure(t *testing.T) {
	cache := &fakeRefreshCache{acquireOK: true}
	done := make(chan struct{}, 4)
	builder := &fakeMaterializer{
		done: done,
		build: func(context.Context, string) ([]Candidate, bool, error) {
			select {
			case done <- struct{}{}:
			default:
			}
			return nil, false, errors.New("mysql down")
		},
	}
	worker := NewWorker(WorkerOptions{
		Builder: builder, Cache: cache, Interval: time.Hour, Timeout: time.Second,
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
		t.Fatal("等待构建超时")
	}
	// 等待 attempt 完成释放锁。
	deadline := time.Now().Add(time.Second)
	for {
		cache.mu.Lock()
		n := len(cache.releases)
		cache.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("构建失败后应释放锁: releases=%v", cache.releases)
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-returned
	if cache.releases[0] != "token" {
		t.Fatalf("释放 token = %q", cache.releases[0])
	}
}

func TestWorkerCancelsBlockedBuild(t *testing.T) {
	cache := &fakeRefreshCache{acquireOK: true}
	started := make(chan struct{})
	buildDone := make(chan error, 1)
	builder := &fakeMaterializer{
		build: func(ctx context.Context, _ string) ([]Candidate, bool, error) {
			close(started)
			<-ctx.Done()
			buildDone <- ctx.Err()
			return nil, false, ctx.Err()
		},
	}
	worker := NewWorker(WorkerOptions{
		Builder: builder, Cache: cache, Interval: time.Hour, Timeout: time.Hour,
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
		t.Fatal("等待构建开始超时")
	}
	cancel()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("取消后 worker 应及时返回")
	}
	select {
	case err := <-buildDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("构建 ctx err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("构建应收到取消")
	}
}
