package notification

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.uber.org/zap"

	"gopulse/internal/config"
	"gopulse/internal/outbox"
)

// fakeInserter 记录写入的通知，可注入阻塞与错误。
type fakeInserter struct {
	mu sync.Mutex

	err  error
	hook func(ctx context.Context) error
	got  []Notification
}

func (s *fakeInserter) Insert(ctx context.Context, n *Notification) error {
	s.mu.Lock()
	hook, err := s.hook, s.err
	s.mu.Unlock()

	if hook != nil {
		if hookErr := hook(ctx); hookErr != nil {
			return hookErr
		}
	}
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, *n)
	return nil
}

func (s *fakeInserter) inserted() []Notification {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Notification(nil), s.got...)
}

func newTestConsumer(store Inserter) *Consumer {
	return NewConsumer(ConsumerOptions{
		Store:  store,
		Logger: zap.NewNop(),
		Config: config.NotificationConsumerConfig{
			Prefetch:        10,
			AMQPTimeout:     time.Second,
			DBTimeout:       50 * time.Millisecond,
			RetryBackoff:    10 * time.Millisecond,
			MaxRetryBackoff: 100 * time.Millisecond,
		},
	})
}

// followDelivery 构造一条合法的 follow_created 消息。
func followDelivery(t *testing.T, id, actorID, receiverID int64) amqp.Delivery {
	t.Helper()

	payload, err := json.Marshal(outbox.NewFollowCreated(actorID, receiverID))
	if err != nil {
		t.Fatalf("序列化 payload 失败: %v", err)
	}
	env, err := outbox.NewEnvelope(id, outbox.TypeFollowCreated, 1797147882000, payload)
	if err != nil {
		t.Fatalf("构造信封失败: %v", err)
	}
	body, err := env.Marshal()
	if err != nil {
		t.Fatalf("序列化信封失败: %v", err)
	}
	return amqp.Delivery{MessageId: env.ID, Body: body}
}

func TestHandleFollowCreatedMapsNotification(t *testing.T) {
	store := &fakeInserter{}
	c := newTestConsumer(store)

	if got := c.handle(context.Background(), followDelivery(t, 9001, 11, 22)); got != outcomeAck {
		t.Fatalf("处理结论 = %v, want ack", got)
	}

	inserted := store.inserted()
	if len(inserted) != 1 {
		t.Fatalf("写入条数 = %d, want 1", len(inserted))
	}
	n := inserted[0]
	if n.ID != 9001 || n.ActorID != 11 || n.ReceiverID != 22 {
		t.Errorf("通知字段不符: %+v", n)
	}
	if n.Type != TypeFollow || n.PostID != 0 || n.CommentID != 0 || n.IsRead {
		t.Errorf("通知默认值不符: %+v", n)
	}
	// created_at 取事件时间，与通知 ID 无关。
	if n.CreatedAt.UnixMilli() != 1797147882000 || n.CreatedAt.Location() != time.UTC {
		t.Errorf("created_at = %v", n.CreatedAt)
	}
}

func TestHandleSkipsSelfNotification(t *testing.T) {
	store := &fakeInserter{}
	c := newTestConsumer(store)

	if got := c.handle(context.Background(), followDelivery(t, 9002, 33, 33)); got != outcomeAck {
		t.Fatalf("处理结论 = %v, want ack", got)
	}
	if len(store.inserted()) != 0 {
		t.Error("关注自己不应写入通知")
	}
}

func TestHandleRejectsPermanentErrors(t *testing.T) {
	valid := followDelivery(t, 9003, 1, 2)

	cases := []struct {
		name     string
		delivery amqp.Delivery
	}{
		{"空消息体", amqp.Delivery{MessageId: "1"}},
		{"非 JSON", amqp.Delivery{MessageId: "1", Body: []byte("not-json")}},
		{"信封缺少 id", amqp.Delivery{MessageId: "1", Body: []byte(`{"type":"follow_created","created_at_ms":1,"payload":{}}`)}},
		{"事件时间超出数据库范围", amqp.Delivery{MessageId: "1", Body: []byte(`{"id":"1","type":"follow_created","created_at_ms":253402300800000,"payload":{"actor_id":"1","receiver_id":"2"}}`)}},
		{"未知事件类型", amqp.Delivery{MessageId: "1", Body: []byte(`{"id":"1","type":"like_created","created_at_ms":1,"payload":{}}`)}},
		{"payload 字段缺失", amqp.Delivery{MessageId: "1", Body: []byte(`{"id":"1","type":"follow_created","created_at_ms":1,"payload":{"actor_id":"1"}}`)}},
		{"payload ID 非法", amqp.Delivery{MessageId: "1", Body: []byte(`{"id":"1","type":"follow_created","created_at_ms":1,"payload":{"actor_id":"0","receiver_id":"2"}}`)}},
		{"payload 不是对象", amqp.Delivery{MessageId: "1", Body: []byte(`{"id":"1","type":"follow_created","created_at_ms":1,"payload":[]}`)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeInserter{}
			c := newTestConsumer(store)
			if got := c.handle(context.Background(), tc.delivery); got != outcomeReject {
				t.Fatalf("处理结论 = %v, want reject", got)
			}
			if len(store.inserted()) != 0 {
				t.Error("永久错误不应写入通知")
			}
		})
	}

	// 合法消息仍可正常处理，永久错误不影响后续消息。
	store := &fakeInserter{}
	c := newTestConsumer(store)
	if got := c.handle(context.Background(), valid); got != outcomeAck {
		t.Fatalf("合法消息处理结论 = %v, want ack", got)
	}
}

func TestHandleRetriesOnStoreError(t *testing.T) {
	store := &fakeInserter{err: errors.New("MySQL 不可用")}
	c := newTestConsumer(store)

	if got := c.handle(context.Background(), followDelivery(t, 9004, 1, 2)); got != outcomeRetry {
		t.Fatalf("处理结论 = %v, want retry", got)
	}
}

func TestHandleStopsWhenSubscriptionCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	store := &fakeInserter{hook: func(ctx context.Context) error {
		cancel()
		<-ctx.Done()
		return ctx.Err()
	}}
	c := newTestConsumer(store)

	if got := c.handle(ctx, followDelivery(t, 9005, 1, 2)); got != outcomeStop {
		t.Fatalf("订阅取消时处理结论 = %v, want stop", got)
	}
}

func TestHandleWriteRespectsDBTimeout(t *testing.T) {
	store := &fakeInserter{hook: func(ctx context.Context) error {
		// 模拟已建立的 MySQL 连接不返回结果。
		<-ctx.Done()
		return ctx.Err()
	}}
	c := newTestConsumer(store)
	c.cfg.DBTimeout = 40 * time.Millisecond

	start := time.Now()
	got := c.handle(context.Background(), followDelivery(t, 9006, 1, 2))
	elapsed := time.Since(start)

	// 只有本次数据库调用超时，订阅仍然有效，按暂时错误退避重试。
	if got != outcomeRetry {
		t.Fatalf("处理结论 = %v, want retry", got)
	}
	if elapsed > time.Second {
		t.Fatalf("写入耗时 %s，未受 db_timeout 限制", elapsed)
	}
}

func TestNextBackoffForConsumer(t *testing.T) {
	cfg := config.NotificationConsumerConfig{
		RetryBackoff:    time.Second,
		MaxRetryBackoff: 5 * time.Second,
	}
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

// flipProber 是可切换状态的探测桩。
type flipProber struct {
	mu    sync.Mutex
	ready bool
}

func (p *flipProber) Ready() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ready
}

func (p *flipProber) set(ready bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ready = ready
}

func TestWaitReadyReturnsWhenRecovered(t *testing.T) {
	prober := &flipProber{}
	go func() {
		time.Sleep(30 * time.Millisecond)
		prober.set(true)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	start := time.Now()
	if !waitReady(ctx, prober, 10*time.Millisecond) {
		t.Fatal("依赖恢复后应返回 true")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("等待耗时 %s，未及时感知恢复", elapsed)
	}
}

func TestWaitReadyStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if waitReady(ctx, &flipProber{}, 10*time.Millisecond) {
		t.Fatal("ctx 取消后应返回 false")
	}
}
