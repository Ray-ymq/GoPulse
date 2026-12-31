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

func TestNotifyTypesBindNewEvents(t *testing.T) {
	want := map[outbox.Type]bool{
		outbox.TypeFollowCreated: true, outbox.TypeLikeCreated: true,
		outbox.TypeCommentCreated: true, outbox.TypeCommentReplyCreated: true,
		outbox.TypeCommentLikeCreated: true,
	}
	if len(notifyTypes) != len(want) {
		t.Fatalf("notifyTypes = %v", notifyTypes)
	}
	for _, typ := range notifyTypes {
		if !want[typ] {
			t.Errorf("未预期的绑定类型 %q", typ)
		}
	}
}

func replyDelivery(t *testing.T, id, postID, commentID, rootID, parentID, actorID, receiverID int64) amqp.Delivery {
	t.Helper()
	payload, err := json.Marshal(outbox.NewCommentReplyCreated(postID, commentID, rootID, parentID, actorID, receiverID))
	if err != nil {
		t.Fatal(err)
	}
	env, err := outbox.NewEnvelope(id, outbox.TypeCommentReplyCreated, 1797147882000, payload)
	if err != nil {
		t.Fatal(err)
	}
	body, err := env.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return amqp.Delivery{MessageId: env.ID, Body: body}
}

func commentLikeDelivery(t *testing.T, id, postID, commentID, rootID, actorID, receiverID int64) amqp.Delivery {
	t.Helper()
	payload, err := json.Marshal(outbox.NewCommentLikeCreated(postID, commentID, rootID, actorID, receiverID))
	if err != nil {
		t.Fatal(err)
	}
	env, err := outbox.NewEnvelope(id, outbox.TypeCommentLikeCreated, 1797147882000, payload)
	if err != nil {
		t.Fatal(err)
	}
	body, err := env.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return amqp.Delivery{MessageId: env.ID, Body: body}
}

func TestHandleCommentReplyAndLikeCreated(t *testing.T) {
	store := &fakeInserter{}
	c := newTestConsumer(store)

	if got := c.handle(context.Background(), replyDelivery(t, 9201, 500, 600, 700, 650, 11, 22)); got != outcomeAck {
		t.Fatalf("reply handle = %v, want ack", got)
	}
	if got := c.handle(context.Background(), commentLikeDelivery(t, 9202, 500, 650, 700, 33, 44)); got != outcomeAck {
		t.Fatalf("like handle = %v, want ack", got)
	}
	// 一级评论点赞 root_id=0 时通知 root_id 为 0。
	if got := c.handle(context.Background(), commentLikeDelivery(t, 9203, 500, 700, 0, 55, 66)); got != outcomeAck {
		t.Fatalf("root like handle = %v, want ack", got)
	}
	inserted := store.inserted()
	if len(inserted) != 3 {
		t.Fatalf("写入条数 = %d, want 3", len(inserted))
	}
	reply := inserted[0]
	if reply.Type != TypeReply || reply.PostID != 500 || reply.CommentID != 600 || reply.RootID != 700 ||
		reply.ActorID != 11 || reply.ReceiverID != 22 {
		t.Errorf("reply notification = %+v", reply)
	}
	like := inserted[1]
	if like.Type != TypeCommentLike || like.PostID != 500 || like.CommentID != 650 || like.RootID != 700 {
		t.Errorf("comment like notification = %+v", like)
	}
	rootLike := inserted[2]
	if rootLike.Type != TypeCommentLike || rootLike.RootID != 0 {
		t.Errorf("root comment like notification = %+v", rootLike)
	}
}

func TestHandleSkipsSelfReplyAndCommentLike(t *testing.T) {
	for _, tc := range []struct {
		name     string
		delivery amqp.Delivery
	}{
		{"回复自己", replyDelivery(t, 9211, 500, 600, 700, 650, 33, 33)},
		{"点赞自己的评论", commentLikeDelivery(t, 9212, 500, 650, 700, 33, 33)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeInserter{}
			c := newTestConsumer(store)
			if got := c.handle(context.Background(), tc.delivery); got != outcomeAck {
				t.Fatalf("handle = %v, want ack", got)
			}
			if len(store.inserted()) != 0 {
				t.Error("自触发不应写入通知")
			}
		})
	}
}

func TestHandleRejectsInvalidNewPayloads(t *testing.T) {
	cases := []amqp.Delivery{
		{MessageId: "1", Body: []byte(`{"id":"1","type":"comment_reply_created","created_at_ms":1,"payload":{"post_id":"5","comment_id":"6","root_id":"7","parent_id":"8","actor_id":"1"}}`)},
		{MessageId: "1", Body: []byte(`{"id":"1","type":"comment_reply_created","created_at_ms":1,"payload":{"post_id":"5","comment_id":"6","root_id":"0","parent_id":"8","actor_id":"1","receiver_id":"2"}}`)},
		{MessageId: "1", Body: []byte(`{"id":"1","type":"comment_like_created","created_at_ms":1,"payload":{"post_id":"5","comment_id":"6","root_id":"07","actor_id":"1","receiver_id":"2"}}`)},
		{MessageId: "1", Body: []byte(`{"id":"1","type":"comment_like_created","created_at_ms":1,"payload":{"post_id":"5","comment_id":"6","root_id":"0","actor_id":"1","receiver_id":"2","extra":1}}`)},
	}
	for i, delivery := range cases {
		store := &fakeInserter{}
		c := newTestConsumer(store)
		if got := c.handle(context.Background(), delivery); got != outcomeReject {
			t.Errorf("case %d handle = %v, want reject", i, got)
		}
		if len(store.inserted()) != 0 {
			t.Errorf("case %d 不应写入通知", i)
		}
	}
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
		{"未知事件类型", amqp.Delivery{MessageId: "1", Body: []byte(`{"id":"1","type":"post_created","created_at_ms":1,"payload":{}}`)}},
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

// likeDelivery 构造一条合法的 like_created 消息。
func likeDelivery(t *testing.T, id, postID, actorID, receiverID int64) amqp.Delivery {
	t.Helper()

	payload, err := json.Marshal(outbox.NewLikeCreated(postID, actorID, receiverID))
	if err != nil {
		t.Fatalf("序列化 payload 失败: %v", err)
	}
	env, err := outbox.NewEnvelope(id, outbox.TypeLikeCreated, 1797147882000, payload)
	if err != nil {
		t.Fatalf("构造信封失败: %v", err)
	}
	body, err := env.Marshal()
	if err != nil {
		t.Fatalf("序列化信封失败: %v", err)
	}
	return amqp.Delivery{MessageId: env.ID, Body: body}
}

// commentDelivery 构造一条合法的 comment_created 消息。
func commentDelivery(t *testing.T, id, postID, commentID, actorID, receiverID int64) amqp.Delivery {
	t.Helper()

	payload, err := json.Marshal(outbox.NewCommentCreated(postID, commentID, actorID, receiverID))
	if err != nil {
		t.Fatalf("序列化 payload 失败: %v", err)
	}
	env, err := outbox.NewEnvelope(id, outbox.TypeCommentCreated, 1797147882000, payload)
	if err != nil {
		t.Fatalf("构造信封失败: %v", err)
	}
	body, err := env.Marshal()
	if err != nil {
		t.Fatalf("序列化信封失败: %v", err)
	}
	return amqp.Delivery{MessageId: env.ID, Body: body}
}

func TestHandleLikeCreatedMapsNotification(t *testing.T) {
	store := &fakeInserter{}
	c := newTestConsumer(store)

	if got := c.handle(context.Background(), likeDelivery(t, 9101, 500, 11, 22)); got != outcomeAck {
		t.Fatalf("处理结论 = %v, want ack", got)
	}

	inserted := store.inserted()
	if len(inserted) != 1 {
		t.Fatalf("写入条数 = %d, want 1", len(inserted))
	}
	n := inserted[0]
	if n.ID != 9101 || n.ActorID != 11 || n.ReceiverID != 22 {
		t.Errorf("通知字段不符: %+v", n)
	}
	if n.Type != TypeLike || n.PostID != 500 || n.CommentID != 0 || n.IsRead {
		t.Errorf("点赞通知应写 post_id 且 comment_id 为 0: %+v", n)
	}
	if n.CreatedAt.UnixMilli() != 1797147882000 || n.CreatedAt.Location() != time.UTC {
		t.Errorf("created_at = %v", n.CreatedAt)
	}
}

func TestHandleCommentCreatedMapsNotification(t *testing.T) {
	store := &fakeInserter{}
	c := newTestConsumer(store)

	if got := c.handle(context.Background(), commentDelivery(t, 9102, 500, 600, 11, 22)); got != outcomeAck {
		t.Fatalf("处理结论 = %v, want ack", got)
	}

	inserted := store.inserted()
	if len(inserted) != 1 {
		t.Fatalf("写入条数 = %d, want 1", len(inserted))
	}
	n := inserted[0]
	if n.ID != 9102 || n.ActorID != 11 || n.ReceiverID != 22 {
		t.Errorf("通知字段不符: %+v", n)
	}
	if n.Type != TypeComment || n.PostID != 500 || n.CommentID != 600 || n.IsRead {
		t.Errorf("评论通知应写 post_id 与 comment_id: %+v", n)
	}
}

func TestHandleSkipsSelfInteraction(t *testing.T) {
	cases := []struct {
		name     string
		delivery amqp.Delivery
	}{
		{"点赞自己的帖子", likeDelivery(t, 9103, 500, 33, 33)},
		{"评论自己的帖子", commentDelivery(t, 9104, 500, 600, 33, 33)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeInserter{}
			c := newTestConsumer(store)
			if got := c.handle(context.Background(), tc.delivery); got != outcomeAck {
				t.Fatalf("处理结论 = %v, want ack", got)
			}
			if len(store.inserted()) != 0 {
				t.Error("与自己互动不应写入通知")
			}
		})
	}
}

func TestHandleRejectsInvalidInteractionPayload(t *testing.T) {
	cases := []struct {
		name     string
		delivery amqp.Delivery
	}{
		{"点赞 payload 字段缺失", amqp.Delivery{MessageId: "1", Body: []byte(
			`{"id":"1","type":"like_created","created_at_ms":1,"payload":{"post_id":"5","actor_id":"1"}}`)}},
		{"点赞 post_id 非法", amqp.Delivery{MessageId: "1", Body: []byte(
			`{"id":"1","type":"like_created","created_at_ms":1,"payload":{"post_id":"0","actor_id":"1","receiver_id":"2"}}`)}},
		{"评论 payload 字段缺失", amqp.Delivery{MessageId: "1", Body: []byte(
			`{"id":"1","type":"comment_created","created_at_ms":1,"payload":{"post_id":"5","comment_id":"6","actor_id":"1"}}`)}},
		{"评论 comment_id 非法", amqp.Delivery{MessageId: "1", Body: []byte(
			`{"id":"1","type":"comment_created","created_at_ms":1,"payload":{"post_id":"5","comment_id":"06","actor_id":"1","receiver_id":"2"}}`)}},
		{"点赞 payload 含未定义字段", amqp.Delivery{MessageId: "1", Body: []byte(
			`{"id":"1","type":"like_created","created_at_ms":1,"payload":{"post_id":"5","actor_id":"1","receiver_id":"2","extra":1}}`)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeInserter{}
			c := newTestConsumer(store)
			if got := c.handle(context.Background(), tc.delivery); got != outcomeReject {
				t.Fatalf("处理结论 = %v, want reject", got)
			}
			if len(store.inserted()) != 0 {
				t.Error("非法 payload 不应写入通知")
			}
		})
	}
}

func TestHandleRetriesInteractionOnStoreError(t *testing.T) {
	store := &fakeInserter{err: errors.New("MySQL 不可用")}
	c := newTestConsumer(store)

	if got := c.handle(context.Background(), likeDelivery(t, 9105, 500, 11, 22)); got != outcomeRetry {
		t.Fatalf("处理结论 = %v, want retry", got)
	}
	if got := c.handle(context.Background(), commentDelivery(t, 9106, 500, 600, 11, 22)); got != outcomeRetry {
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
