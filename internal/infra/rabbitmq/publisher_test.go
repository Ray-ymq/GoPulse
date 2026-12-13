package rabbitmq

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"gopulse/internal/config"
	"gopulse/internal/outbox"
)

// readyStub 是固定返回给定值的探测桩。
type readyStub bool

func (r readyStub) Ready() bool { return bool(r) }

// openTestFactory 连接本地 RabbitMQ；不可用时跳过，保证无依赖环境下 `go test ./...` 仍可通过。
func openTestFactory(t *testing.T, name string) *SessionFactory {
	t.Helper()

	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	cfg.RabbitMQ.DialTimeout = 2 * time.Second
	factory := NewSessionFactory(cfg.RabbitMQ, name)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	session, err := factory.Open(ctx)
	if err != nil {
		t.Skipf("RabbitMQ 不可用，跳过发布器测试: %v", err)
	}
	_ = session.CloseDeadline(time.Now().Add(time.Second))
	return factory
}

// testExchange 返回每个测试独立的 exchange 名称，避免相互干扰。
func testExchange(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("gopulse.test.%d", time.Now().UnixNano())
}

// withSession 建立会话并在测试结束时关闭。
func withSession(t *testing.T, factory *SessionFactory) *Session {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := factory.Open(ctx)
	if err != nil {
		t.Fatalf("建立会话失败: %v", err)
	}
	t.Cleanup(func() { _ = session.CloseDeadline(time.Now().Add(time.Second)) })
	return session
}

// declareTopology 声明测试用 exchange、队列与绑定，并在测试结束时删除。
func declareTopology(t *testing.T, session *Session, exchange, queue, key string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := session.Do(ctx, func(context.Context) error {
		ch, err := session.Connection().Channel()
		if err != nil {
			return err
		}
		defer func() { _ = ch.Close() }()
		if err := ch.ExchangeDeclare(exchange, "topic", false, false, false, false, nil); err != nil {
			return err
		}
		if queue == "" {
			return nil
		}
		if _, err := ch.QueueDeclare(queue, false, true, true, false, nil); err != nil {
			return err
		}
		return ch.QueueBind(queue, key, exchange, false, nil)
	})
	if err != nil {
		t.Fatalf("声明测试拓扑失败: %v", err)
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = session.Do(ctx, func(context.Context) error {
			ch, err := session.Connection().Channel()
			if err != nil {
				return err
			}
			defer func() { _ = ch.Close() }()
			if queue != "" {
				_, _ = ch.QueueDelete(queue, false, false, false)
			}
			return ch.ExchangeDelete(exchange, false, false)
		})
	})
}

func followEnvelope(t *testing.T, id int64) outbox.Envelope {
	t.Helper()

	payload := json.RawMessage(`{"actor_id":"1","receiver_id":"2"}`)
	env, err := outbox.NewEnvelope(id, outbox.TypeFollowCreated, 1797147882000, payload)
	if err != nil {
		t.Fatalf("构造信封失败: %v", err)
	}
	return env
}

func TestPublisherPublishesAndConfirms(t *testing.T) {
	factory := openTestFactory(t, "gopulse-test-publisher")
	exchange := testExchange(t)
	session := withSession(t, factory)
	declareTopology(t, session, exchange, "", "")
	// 用独立会话声明队列，避免与发布器共享 socket。
	queueSession := withSession(t, factory)
	queue := exchange + ".q"
	declareQueue(t, queueSession, exchange, queue, string(outbox.TypeFollowCreated))

	publisher := NewPublisher(factory, exchange, readyStub(true))

	const batch = 20
	envelopes := make([]outbox.Envelope, 0, batch)
	for i := 0; i < batch; i++ {
		envelopes = append(envelopes, followEnvelope(t, int64(1000+i)))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	markable, err := publisher.Publish(ctx, envelopes)
	if err != nil {
		t.Fatalf("发布失败: %v", err)
	}
	if len(markable) != batch {
		t.Fatalf("可标记事件数 = %d, want %d", len(markable), batch)
	}
	for i, id := range markable {
		if want := int64(1000 + i); id != want {
			t.Fatalf("第 %d 条可标记事件 ID = %d, want %d", i, id, want)
		}
	}

	// 发布后可消费，AMQP 属性与消息体符合契约。
	delivery := getOne(t, queueSession, queue)
	if delivery.MessageId != "1000" {
		t.Errorf("message_id = %q, want 1000", delivery.MessageId)
	}
	if delivery.Type != string(outbox.TypeFollowCreated) {
		t.Errorf("type = %q", delivery.Type)
	}
	if delivery.DeliveryMode != amqp.Persistent {
		t.Errorf("delivery_mode = %d, want %d", delivery.DeliveryMode, amqp.Persistent)
	}
	if delivery.ContentType != "application/json" {
		t.Errorf("content_type = %q", delivery.ContentType)
	}
	if delivery.Timestamp.UnixMilli() != 1797147882000 {
		t.Errorf("timestamp = %v，秒精度应仍可对应事件时间", delivery.Timestamp)
	}
	env, err := outbox.DecodeEnvelope(delivery.Body)
	if err != nil {
		t.Fatalf("消息体不是合法信封: %v", err)
	}
	if env.ID != "1000" || env.Type != outbox.TypeFollowCreated || env.CreatedAtMS != 1797147882000 {
		t.Errorf("信封内容不符: %+v", env)
	}
}

func TestPublisherReturnsUnroutableMandatoryEvent(t *testing.T) {
	factory := openTestFactory(t, "gopulse-test-publisher")
	exchange := testExchange(t)
	session := withSession(t, factory)
	// 只声明 exchange，不建立任何绑定。
	declareTopology(t, session, exchange, "", "")

	publisher := NewPublisher(factory, exchange, readyStub(true))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	markable, err := publisher.Publish(ctx, []outbox.Envelope{followEnvelope(t, 2001)})
	if err == nil {
		t.Fatal("无路由的 follow_created 应返回批次错误")
	}
	if len(markable) != 0 {
		t.Fatalf("被退回的事件不应可标记，实际为 %v", markable)
	}
}

func TestPublisherMarksUnboundPostCreated(t *testing.T) {
	factory := openTestFactory(t, "gopulse-test-publisher")
	exchange := testExchange(t)
	session := withSession(t, factory)
	declareTopology(t, session, exchange, "", "")

	publisher := NewPublisher(factory, exchange, readyStub(true))

	payload := json.RawMessage(`{"post_id":"1","actor_id":"2","published_at_ms":1797147882000}`)
	env, err := outbox.NewEnvelope(3001, outbox.TypePostCreated, 1797147882000, payload)
	if err != nil {
		t.Fatalf("构造信封失败: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// post_created 当前没有队列绑定：broker 在 exchange 处丢弃并确认，应正常标记。
	markable, err := publisher.Publish(ctx, []outbox.Envelope{env})
	if err != nil {
		t.Fatalf("无绑定的 post_created 不应报错: %v", err)
	}
	if len(markable) != 1 || markable[0] != 3001 {
		t.Fatalf("可标记事件 = %v, want [3001]", markable)
	}
}

func TestPublisherPartialReturnKeepsConfirmedEvents(t *testing.T) {
	factory := openTestFactory(t, "gopulse-test-publisher")
	exchange := testExchange(t)
	session := withSession(t, factory)
	declareTopology(t, session, exchange, "", "")
	queueSession := withSession(t, factory)
	queue := exchange + ".q"
	declareQueue(t, queueSession, exchange, queue, string(outbox.TypePostCreated))

	publisher := NewPublisher(factory, exchange, readyStub(true))

	// 同批中 post_created 有绑定、follow_created 无绑定：只有前者可标记。
	postEnv, err := outbox.NewEnvelope(4001, outbox.TypePostCreated, 1797147882000,
		json.RawMessage(`{"post_id":"1","actor_id":"2","published_at_ms":1797147882000}`))
	if err != nil {
		t.Fatalf("构造信封失败: %v", err)
	}
	follow := followEnvelope(t, 4002)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	markable, err := publisher.Publish(ctx, []outbox.Envelope{postEnv, follow})
	if err == nil {
		t.Fatal("部分事件被退回时应返回批次错误")
	}
	if len(markable) != 1 || markable[0] != 4001 {
		t.Fatalf("可标记事件 = %v, want [4001]", markable)
	}
}

// declareQueue 单独声明队列与绑定，便于测试在发布前后调整路由。
func declareQueue(t *testing.T, session *Session, exchange, queue, key string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := session.Do(ctx, func(context.Context) error {
		ch, err := session.Connection().Channel()
		if err != nil {
			return err
		}
		defer func() { _ = ch.Close() }()
		if _, err := ch.QueueDeclare(queue, false, true, true, false, nil); err != nil {
			return err
		}
		return ch.QueueBind(queue, key, exchange, false, nil)
	})
	if err != nil {
		t.Fatalf("声明测试队列失败: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = session.Do(ctx, func(context.Context) error {
			ch, err := session.Connection().Channel()
			if err != nil {
				return err
			}
			defer func() { _ = ch.Close() }()
			_, err = ch.QueueDelete(queue, false, false, false)
			return err
		})
	})
}

// getOne 从队列取出一条消息，最多等待 3 秒。
func getOne(t *testing.T, session *Session, queue string) amqp.Delivery {
	t.Helper()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var delivery amqp.Delivery
		found := false
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := session.Do(ctx, func(context.Context) error {
			ch, err := session.Connection().Channel()
			if err != nil {
				return err
			}
			defer func() { _ = ch.Close() }()
			msg, ok, err := ch.Get(queue, true)
			if err != nil {
				return err
			}
			delivery, found = msg, ok
			return nil
		})
		cancel()
		if err != nil {
			t.Fatalf("读取消息失败: %v", err)
		}
		if found {
			return delivery
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("队列中没有收到消息")
	return amqp.Delivery{}
}
