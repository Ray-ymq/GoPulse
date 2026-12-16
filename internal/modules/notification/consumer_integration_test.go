package notification

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.uber.org/zap"

	"gopulse/internal/config"
	"gopulse/internal/infra/rabbitmq"
	"gopulse/internal/outbox"
)

// alwaysReady 是恒为可用的探测桩。
type alwaysReady struct{}

func (alwaysReady) Ready() bool { return true }

// openTestFactory 连接本地 RabbitMQ；不可用时跳过。
func openTestFactory(t *testing.T) *rabbitmq.SessionFactory {
	t.Helper()

	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	cfg.RabbitMQ.DialTimeout = 2 * time.Second
	factory := rabbitmq.NewSessionFactory(cfg.RabbitMQ, "gopulse-test-notification")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	session, err := factory.Open(ctx)
	if err != nil {
		t.Skipf("RabbitMQ 不可用，跳过消费者集成测试: %v", err)
	}
	_ = session.CloseDeadline(time.Now().Add(time.Second))
	return factory
}

// withChannel 建立会话并在回调内打开 channel。
func withChannel(t *testing.T, factory *rabbitmq.SessionFactory, fn func(ch *amqp.Channel)) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := factory.Open(ctx)
	if err != nil {
		t.Fatalf("建立会话失败: %v", err)
	}
	defer func() { _ = session.CloseDeadline(time.Now().Add(time.Second)) }()

	if err := session.Do(ctx, func(context.Context) error {
		ch, err := session.Connection().Channel()
		if err != nil {
			return err
		}
		defer func() { _ = ch.Close() }()
		fn(ch)
		return nil
	}); err != nil {
		t.Fatalf("执行 AMQP 操作失败: %v", err)
	}
}

// prepareTopology 为每个测试创建独立拓扑，并在测试结束时删除这些资源。
func prepareTopology(t *testing.T, factory *rabbitmq.SessionFactory) topology {
	t.Helper()

	prefix := "gopulse.test.notifications." + rand.Text()
	top := topology{
		exchange: prefix + ".events",
		queue:    prefix,
		dlq:      prefix + ".dlq",
	}

	withChannel(t, factory, func(ch *amqp.Channel) {
		if err := top.declare(ch); err != nil {
			t.Fatalf("声明测试通知拓扑失败: %v", err)
		}
	})
	t.Cleanup(func() {
		withChannel(t, factory, func(ch *amqp.Channel) {
			if _, err := ch.QueueDelete(top.queue, false, false, false); err != nil {
				t.Errorf("删除测试通知队列失败: %v", err)
			}
			if _, err := ch.QueueDelete(top.dlq, false, false, false); err != nil {
				t.Errorf("删除测试死信队列失败: %v", err)
			}
			if err := ch.ExchangeDelete(top.exchange, false, false); err != nil {
				t.Errorf("删除测试 exchange 失败: %v", err)
			}
		})
	})
	return top
}

// runConsumer 启动消费者并在测试结束时停止。
func runConsumer(t *testing.T, store Inserter, factory *rabbitmq.SessionFactory, top topology) {
	t.Helper()

	consumer := NewConsumer(ConsumerOptions{
		Store:   store,
		Factory: factory,
		Prober:  alwaysReady{},
		Logger:  zap.NewNop(),
		Config: config.NotificationConsumerConfig{
			Prefetch:        10,
			AMQPTimeout:     2 * time.Second,
			DBTimeout:       time.Second,
			RetryBackoff:    20 * time.Millisecond,
			MaxRetryBackoff: 100 * time.Millisecond,
		},
	})
	consumer.topology = top

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		consumer.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("消费者未在取消后退出")
		}
	})
}

func TestConsumerProcessesFollowCreated(t *testing.T) {
	db := openTestDB(t)
	factory := openTestFactory(t)
	top := prepareTopology(t, factory)

	receiverID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	notificationID := testNode(t).Generate().Int64()
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM notifications WHERE id = ?", notificationID)
	})

	runConsumer(t, NewRepository(db), factory, top)

	payload, err := json.Marshal(outbox.NewFollowCreated(actorID, receiverID))
	if err != nil {
		t.Fatalf("序列化 payload 失败: %v", err)
	}
	env, err := outbox.NewEnvelope(notificationID, outbox.TypeFollowCreated, 1797147882000, payload)
	if err != nil {
		t.Fatalf("构造信封失败: %v", err)
	}
	publisher := rabbitmq.NewPublisher(factory, top.exchange, alwaysReady{})
	publishCtx, cancelPublish := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelPublish()
	if _, err := publisher.Publish(publishCtx, []outbox.Envelope{env}); err != nil {
		t.Fatalf("发布事件失败: %v", err)
	}

	// 在期限内轮询，等待通知入库。
	var n Notification
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := db.QueryRow(`
			SELECT id, receiver_id, actor_id, type, post_id, comment_id, is_read, created_at
			FROM notifications WHERE id = ?`, notificationID,
		).Scan(&n.ID, &n.ReceiverID, &n.ActorID, &n.Type, &n.PostID, &n.CommentID, &n.IsRead, &n.CreatedAt)
		if err == nil {
			break
		}
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("查询通知失败: %v", err)
		}
		if time.Now().After(deadline) {
			t.Fatal("5 秒内未生成通知")
		}
		time.Sleep(20 * time.Millisecond)
	}

	if n.ReceiverID != receiverID || n.ActorID != actorID {
		t.Errorf("接收者/触发者不符: %+v", n)
	}
	if n.Type != TypeFollow || n.PostID != 0 || n.CommentID != 0 || n.IsRead {
		t.Errorf("通知字段不符: %+v", n)
	}
	if n.CreatedAt.UTC().UnixMilli() != 1797147882000 {
		t.Errorf("created_at = %v, want 事件时间", n.CreatedAt)
	}
}

func TestConsumerProcessesInteractionEvents(t *testing.T) {
	db := openTestDB(t)
	factory := openTestFactory(t)
	top := prepareTopology(t, factory)

	receiverID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	likeID := testNode(t).Generate().Int64()
	commentID := testNode(t).Generate().Int64()
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM notifications WHERE id IN (?, ?)", likeID, commentID)
	})

	runConsumer(t, NewRepository(db), factory, top)

	// 两类事件都通过 exchange 的 routing key 投递，验证新增的两条队列绑定生效。
	const postID int64 = 424242
	const commentRef int64 = 424243
	likePayload, err := json.Marshal(outbox.NewLikeCreated(postID, actorID, receiverID))
	if err != nil {
		t.Fatalf("序列化 like payload 失败: %v", err)
	}
	commentPayload, err := json.Marshal(outbox.NewCommentCreated(postID, commentRef, actorID, receiverID))
	if err != nil {
		t.Fatalf("序列化 comment payload 失败: %v", err)
	}
	likeEnv, err := outbox.NewEnvelope(likeID, outbox.TypeLikeCreated, 1797147882000, likePayload)
	if err != nil {
		t.Fatalf("构造点赞信封失败: %v", err)
	}
	commentEnv, err := outbox.NewEnvelope(commentID, outbox.TypeCommentCreated, 1797147882000, commentPayload)
	if err != nil {
		t.Fatalf("构造评论信封失败: %v", err)
	}

	publisher := rabbitmq.NewPublisher(factory, top.exchange, alwaysReady{})
	publishCtx, cancelPublish := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelPublish()
	if _, err := publisher.Publish(publishCtx, []outbox.Envelope{likeEnv, commentEnv}); err != nil {
		t.Fatalf("发布事件失败: %v", err)
	}

	// 在期限内轮询，等待两条通知入库。
	waitNotification := func(id int64) Notification {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			var n Notification
			err := db.QueryRow(`
				SELECT id, receiver_id, actor_id, type, post_id, comment_id, is_read, created_at
				FROM notifications WHERE id = ?`, id,
			).Scan(&n.ID, &n.ReceiverID, &n.ActorID, &n.Type, &n.PostID, &n.CommentID, &n.IsRead, &n.CreatedAt)
			if err == nil {
				return n
			}
			if !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("查询通知失败: %v", err)
			}
			if time.Now().After(deadline) {
				t.Fatalf("5 秒内未生成通知 %d", id)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	like := waitNotification(likeID)
	if like.Type != TypeLike || like.PostID != postID || like.CommentID != 0 {
		t.Errorf("点赞通知字段不符: %+v", like)
	}
	if like.ReceiverID != receiverID || like.ActorID != actorID || like.IsRead {
		t.Errorf("点赞通知接收者/触发者不符: %+v", like)
	}

	comment := waitNotification(commentID)
	if comment.Type != TypeComment || comment.PostID != postID || comment.CommentID != commentRef {
		t.Errorf("评论通知字段不符: %+v", comment)
	}
	if comment.ReceiverID != receiverID || comment.ActorID != actorID || comment.IsRead {
		t.Errorf("评论通知接收者/触发者不符: %+v", comment)
	}
}

func TestConsumerRejectsInvalidMessageToDLQ(t *testing.T) {
	factory := openTestFactory(t)
	cases := []struct {
		name string
		body string
	}{
		{"信封字段缺失", `{"id":"1","type":"follow_created"}`},
		{"事件时间超出数据库范围", `{"id":"1","type":"follow_created","created_at_ms":253402300800000,"payload":{"actor_id":"1","receiver_id":"2"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			top := prepareTopology(t, factory)
			store := &fakeInserter{}
			runConsumer(t, store, factory, top)

			// 直接向测试队列投递非法信封，绕过 exchange 与 relay。
			withChannel(t, factory, func(ch *amqp.Channel) {
				if err := ch.PublishWithContext(context.Background(), "", top.queue, false, false, amqp.Publishing{
					ContentType:  "application/json",
					DeliveryMode: amqp.Persistent,
					MessageId:    "broken",
					Body:         []byte(tc.body),
				}); err != nil {
					t.Fatalf("投递非法消息失败: %v", err)
				}
			})

			// 非法消息应进入本测试的死信队列。
			var body []byte
			deadline := time.Now().Add(5 * time.Second)
			for {
				withChannel(t, factory, func(ch *amqp.Channel) {
					msg, ok, err := ch.Get(top.dlq, true)
					if err != nil {
						t.Fatalf("读取死信队列失败: %v", err)
					}
					if ok {
						body = msg.Body
					}
				})
				if len(body) > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("5 秒内非法消息未进入死信队列")
				}
				time.Sleep(20 * time.Millisecond)
			}

			if string(body) != tc.body {
				t.Errorf("死信消息体 = %s，预期 %s", body, tc.body)
			}
			if len(store.inserted()) != 0 {
				t.Error("非法消息不应写入通知")
			}
		})
	}
}
