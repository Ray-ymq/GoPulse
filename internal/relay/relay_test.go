package relay

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
	"gopulse/internal/outbox"
)

// fakeStore 是可注入阻塞与错误的 outbox 存储桩。
type fakeStore struct {
	mu sync.Mutex

	events     []Event
	pendingErr error
	// pendingHook 在返回事件前执行，可用于模拟阻塞的数据库调用。
	pendingHook func(ctx context.Context) error

	limit        int
	pendingCalls []time.Time
	marked       []int64
	sentAt       time.Time
	markCtxErr   error
	markErr      error
	markCalls    int
}

func (s *fakeStore) Pending(ctx context.Context, limit int) ([]Event, error) {
	s.mu.Lock()
	s.limit = limit
	s.pendingCalls = append(s.pendingCalls, time.Now())
	hook, events, err := s.pendingHook, s.events, s.pendingErr
	s.mu.Unlock()

	if hook != nil {
		if hookErr := hook(ctx); hookErr != nil {
			return nil, hookErr
		}
	}
	if err != nil {
		return nil, err
	}
	return events, nil
}

func (s *fakeStore) MarkSent(ctx context.Context, ids []int64, sentAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.markCalls++
	s.marked = append(s.marked, ids...)
	s.sentAt = sentAt
	s.markCtxErr = ctx.Err()
	return s.markErr
}

func (s *fakeStore) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pendingCalls)
}

func (s *fakeStore) markedIDs() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int64(nil), s.marked...)
}

// fakePublisher 返回预设的可标记事件与错误。
type fakePublisher struct {
	mu sync.Mutex

	ready    bool
	markable []int64
	err      error
	hook     func(ctx context.Context) error
	calls    int
	got      []outbox.Envelope
}

func (p *fakePublisher) Ready() bool { return p.ready }

func (p *fakePublisher) Publish(ctx context.Context, envelopes []outbox.Envelope) ([]int64, error) {
	p.mu.Lock()
	p.calls++
	p.got = append(p.got, envelopes...)
	hook, markable, err := p.hook, p.markable, p.err
	p.mu.Unlock()

	if hook != nil {
		if hookErr := hook(ctx); hookErr != nil {
			return nil, hookErr
		}
	}
	return markable, err
}

func (p *fakePublisher) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func testEvents(n int) []Event {
	events := make([]Event, 0, n)
	for i := 0; i < n; i++ {
		events = append(events, Event{
			ID:        int64(100 + i),
			Type:      outbox.TypeFollowCreated,
			Payload:   json.RawMessage(`{"actor_id":"1","receiver_id":"2"}`),
			CreatedAt: time.UnixMilli(1797147882000).UTC(),
		})
	}
	return events
}

func testConfig() config.RelayConfig {
	return config.RelayConfig{
		PollInterval:   20 * time.Millisecond,
		MaxBackoff:     100 * time.Millisecond,
		BatchSize:      10,
		PublishTimeout: time.Second,
		DBTimeout:      time.Second,
	}
}

func newTestRelay(store Store, pub Publisher, cfg config.RelayConfig) *Relay {
	return New(Options{Store: store, Publisher: pub, Logger: zap.NewNop(), Config: cfg})
}

func TestRunOnceMarksOnlyPublishedEvents(t *testing.T) {
	store := &fakeStore{events: testEvents(3)}
	pub := &fakePublisher{ready: true, markable: []int64{100, 102}}
	r := newTestRelay(store, pub, testConfig())

	fetched, err := r.runOnce(context.Background())
	if err != nil {
		t.Fatalf("投递失败: %v", err)
	}
	if fetched != 3 {
		t.Errorf("本批事件数 = %d, want 3", fetched)
	}
	if got := store.markedIDs(); len(got) != 2 || got[0] != 100 || got[1] != 102 {
		t.Errorf("标记事件 = %v, want [100 102]", got)
	}
	if store.sentAt.IsZero() || store.sentAt.Location() != time.UTC {
		t.Errorf("sent_at = %v，应为 UTC 时间", store.sentAt)
	}
	if pub.callCount() != 1 {
		t.Errorf("发布次数 = %d, want 1", pub.callCount())
	}
	if len(pub.got) != 3 {
		t.Fatalf("发布信封数 = %d, want 3", len(pub.got))
	}
	// 信封按 ID 升序，created_at_ms 取事件时间。
	if pub.got[0].ID != "100" || pub.got[2].ID != "102" {
		t.Errorf("信封顺序不符: %s..%s", pub.got[0].ID, pub.got[2].ID)
	}
	if pub.got[0].CreatedAtMS != 1797147882000 {
		t.Errorf("created_at_ms = %d", pub.got[0].CreatedAtMS)
	}
}

func TestRunOncePassesBatchSize(t *testing.T) {
	store := &fakeStore{events: testEvents(1)}
	pub := &fakePublisher{ready: true, markable: []int64{100}}
	cfg := testConfig()
	cfg.BatchSize = 7
	r := newTestRelay(store, pub, cfg)

	if _, err := r.runOnce(context.Background()); err != nil {
		t.Fatalf("投递失败: %v", err)
	}
	if store.limit != 7 {
		t.Errorf("查询 limit = %d, want 7", store.limit)
	}
}

func TestRunOnceReturnsPublisherError(t *testing.T) {
	store := &fakeStore{events: testEvents(2)}
	pub := &fakePublisher{
		ready:    true,
		markable: []int64{100},
		err:      errors.New("事件 101 无路由"),
	}
	r := newTestRelay(store, pub, testConfig())

	fetched, err := r.runOnce(context.Background())
	if err == nil {
		t.Fatal("部分失败时应返回错误以便退避")
	}
	if fetched != 2 {
		t.Errorf("本批事件数 = %d, want 2", fetched)
	}
	// 部分成功的事件仍然标记。
	if got := store.markedIDs(); len(got) != 1 || got[0] != 100 {
		t.Errorf("标记事件 = %v, want [100]", got)
	}
}

func TestRunOnceEmptyOutboxSkipsPublish(t *testing.T) {
	store := &fakeStore{}
	pub := &fakePublisher{ready: true}
	r := newTestRelay(store, pub, testConfig())

	fetched, err := r.runOnce(context.Background())
	if err != nil || fetched != 0 {
		t.Fatalf("空 outbox 应正常返回: fetched=%d err=%v", fetched, err)
	}
	if pub.callCount() != 0 {
		t.Error("没有待发送事件时不应发布")
	}
	if store.markCalls != 0 {
		t.Error("没有可标记事件时不应执行标记")
	}
}

func TestRunOnceQueryTimeout(t *testing.T) {
	store := &fakeStore{
		events: testEvents(1),
		pendingHook: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}
	pub := &fakePublisher{ready: true, markable: []int64{100}}
	cfg := testConfig()
	cfg.DBTimeout = 50 * time.Millisecond
	r := newTestRelay(store, pub, cfg)

	start := time.Now()
	_, err := r.runOnce(context.Background())
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("查询超时应返回 DeadlineExceeded，实际为 %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("查询耗时 %s，未受 db_timeout 限制", elapsed)
	}
	if pub.callCount() != 0 {
		t.Error("查询超时后本轮不应发布")
	}
}

func TestRunOncePublishTimeout(t *testing.T) {
	store := &fakeStore{events: testEvents(1)}
	pub := &fakePublisher{
		ready: true,
		hook: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}
	cfg := testConfig()
	cfg.PublishTimeout = 50 * time.Millisecond
	r := newTestRelay(store, pub, cfg)

	start := time.Now()
	_, err := r.runOnce(context.Background())
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("发布超时应返回 DeadlineExceeded，实际为 %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("发布耗时 %s，未受 publish_timeout 限制", elapsed)
	}
	if store.markCalls != 0 {
		t.Error("没有可标记事件时不应执行标记")
	}
}

func TestRunOnceMarkUsesIndependentDeadline(t *testing.T) {
	store := &fakeStore{events: testEvents(1)}
	cfg := testConfig()
	cfg.PublishTimeout = 100 * time.Millisecond
	cfg.DBTimeout = 200 * time.Millisecond
	pub := &fakePublisher{
		ready:    true,
		markable: []int64{100},
		hook: func(ctx context.Context) error {
			// 消耗掉大部分发布预算，标记仍应使用自己的期限。
			time.Sleep(80 * time.Millisecond)
			return nil
		},
	}
	r := newTestRelay(store, pub, cfg)

	if _, err := r.runOnce(context.Background()); err != nil {
		t.Fatalf("投递失败: %v", err)
	}
	if store.markCalls != 1 {
		t.Fatalf("标记次数 = %d, want 1", store.markCalls)
	}
	if store.markCtxErr != nil {
		t.Errorf("标记不应共用已到期的发布 context: %v", store.markCtxErr)
	}
}

func TestRunDrainsFullBatchWithoutSleep(t *testing.T) {
	store := &fakeStore{events: testEvents(3)}
	cfg := testConfig()
	cfg.BatchSize = 3
	// 排空积压时不休眠，轮询间隔设得很长即可暴露错误实现。
	cfg.PollInterval = time.Hour
	cfg.MaxBackoff = time.Hour
	pub := &fakePublisher{ready: true, markable: []int64{100, 101, 102}}
	r := newTestRelay(store, pub, cfg)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx)
	}()

	// 第二批取不到事件后会休眠；此时应已调用过两次 Pending。
	limit := time.Now().Add(2 * time.Second)
	for store.calls() < 2 && time.Now().Before(limit) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := store.calls(); got < 2 {
		t.Fatalf("取满一批后应立即进入下一轮，实际 Pending 调用 %d 次", got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("取消后 Run 未及时返回")
	}
}

func TestRunSkipsWhenPublisherNotReady(t *testing.T) {
	store := &fakeStore{events: testEvents(1)}
	pub := &fakePublisher{ready: false}
	r := newTestRelay(store, pub, testConfig())

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	r.Run(ctx)

	if store.calls() != 0 {
		t.Errorf("RabbitMQ 不可用时不应查询 outbox，实际调用 %d 次", store.calls())
	}
}

func TestRunBacksOffAfterFailure(t *testing.T) {
	store := &fakeStore{events: testEvents(1), pendingErr: errors.New("数据库不可用")}
	pub := &fakePublisher{ready: true}
	cfg := testConfig()
	cfg.PollInterval = 20 * time.Millisecond
	cfg.MaxBackoff = 100 * time.Millisecond
	r := newTestRelay(store, pub, cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	r.Run(ctx)

	store.mu.Lock()
	calls := append([]time.Time(nil), store.pendingCalls...)
	store.mu.Unlock()
	if len(calls) < 3 {
		t.Fatalf("120ms 内只重试 %d 次，退避过长或未重试", len(calls))
	}

	// 连续失败按 poll_interval 起步指数退避。
	wantGaps := []time.Duration{20 * time.Millisecond, 40 * time.Millisecond}
	for i, want := range wantGaps {
		if i+1 >= len(calls) {
			break
		}
		gap := calls[i+1].Sub(calls[i])
		if gap < want {
			t.Errorf("第 %d 次重试间隔 %s，小于退避 %s", i+1, gap, want)
		}
	}
}

func TestNextBackoff(t *testing.T) {
	cfg := config.RelayConfig{PollInterval: time.Second, MaxBackoff: 5 * time.Second}

	cases := []struct {
		current time.Duration
		want    time.Duration
	}{
		{0, time.Second},
		{time.Second, 2 * time.Second},
		{2 * time.Second, 4 * time.Second},
		{4 * time.Second, 5 * time.Second},
		{5 * time.Second, 5 * time.Second},
	}
	for _, tc := range cases {
		if got := nextBackoff(tc.current, cfg); got != tc.want {
			t.Errorf("nextBackoff(%s) = %s, want %s", tc.current, got, tc.want)
		}
	}
}
