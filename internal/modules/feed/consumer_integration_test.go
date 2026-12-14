package feed

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"gopulse/internal/config"
	"gopulse/internal/infra/rabbitmq"
	"gopulse/internal/outbox"
)

type readyStub bool

func (r readyStub) Ready() bool { return bool(r) }

func openFeedTestFactory(t *testing.T) *rabbitmq.SessionFactory {
	t.Helper()
	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	cfg.RabbitMQ.DialTimeout = 2 * time.Second
	factory := rabbitmq.NewSessionFactory(cfg.RabbitMQ, "gopulse-test-feed")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	session, err := factory.Open(ctx)
	if err != nil {
		t.Skipf("RabbitMQ 不可用，跳过 Feed 消费者集成测试: %v", err)
	}
	_ = session.CloseDeadline(time.Now().Add(time.Second))
	return factory
}

func withFeedChannel(t *testing.T, factory *rabbitmq.SessionFactory, fn func(ch *amqp.Channel)) {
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

func prepareFeedTopology(t *testing.T, factory *rabbitmq.SessionFactory) topology {
	t.Helper()
	prefix := "gopulse.test.feed." + rand.Text()
	top := topology{exchange: prefix + ".events", queue: prefix, dlq: prefix + ".dlq"}

	withFeedChannel(t, factory, func(ch *amqp.Channel) {
		if err := top.declare(ch); err != nil {
			t.Fatalf("声明测试 Feed 拓扑失败: %v", err)
		}
	})
	t.Cleanup(func() {
		withFeedChannel(t, factory, func(ch *amqp.Channel) {
			if _, err := ch.QueueDelete(top.queue, false, false, false); err != nil {
				t.Errorf("删除测试 Feed 队列失败: %v", err)
			}
			if _, err := ch.QueueDelete(top.dlq, false, false, false); err != nil {
				t.Errorf("删除测试 Feed 死信队列失败: %v", err)
			}
			if err := ch.ExchangeDelete(top.exchange, false, false); err != nil {
				t.Errorf("删除测试 Feed exchange 失败: %v", err)
			}
		})
	})
	return top
}

type syncFollowerStore struct {
	followers []int64
}

func (s *syncFollowerStore) Followers(_ context.Context, _ int64, _ int64, _ int) ([]FollowEdge, error) {
	edges := make([]FollowEdge, len(s.followers))
	for i, id := range s.followers {
		edges[i] = FollowEdge{ID: int64(i + 1), FollowerID: id}
	}
	return edges, nil
}

type syncFanoutCache struct {
	mu    sync.Mutex
	calls chan fanoutCall
}

func (c *syncFanoutCache) Fanout(ctx context.Context, followerIDs []int64, postID, publishedAtMS int64) error {
	call := fanoutCall{
		followers:     append([]int64(nil), followerIDs...),
		postID:        postID,
		publishedAtMS: publishedAtMS,
	}
	select {
	case c.calls <- call:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

func TestConsumerProcessesPostCreatedFromQueue(t *testing.T) {
	factory := openFeedTestFactory(t)
	top := prepareFeedTopology(t, factory)
	cache := &syncFanoutCache{calls: make(chan fanoutCall, 1)}
	consumer := NewConsumer(ConsumerOptions{
		Store:   &syncFollowerStore{followers: []int64{71, 72}},
		Cache:   cache,
		Factory: factory,
		Prober:  readyStub(true),
		Config: config.FeedConsumerConfig{
			Prefetch:        10,
			AMQPTimeout:     2 * time.Second,
			DBTimeout:       time.Second,
			RedisTimeout:    time.Second,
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
			t.Error("Feed 消费者未在取消后退出")
		}
	})

	payload, err := json.Marshal(outbox.NewPostCreated(12345, 88, 1797147882000))
	if err != nil {
		t.Fatalf("序列化 payload 失败: %v", err)
	}
	env, err := outbox.NewEnvelope(54321, outbox.TypePostCreated, 1797147882000, payload)
	if err != nil {
		t.Fatalf("构造信封失败: %v", err)
	}
	publisher := rabbitmq.NewPublisher(factory, top.exchange, readyStub(true))
	publishCtx, cancelPublish := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelPublish()
	if _, err := publisher.Publish(publishCtx, []outbox.Envelope{env}); err != nil {
		t.Fatalf("发布 post_created 失败: %v", err)
	}

	select {
	case call := <-cache.calls:
		if call.postID != 12345 || call.publishedAtMS != 1797147882000 {
			t.Fatalf("扇出参数 = %+v", call)
		}
		if len(call.followers) != 2 || call.followers[0] != 71 || call.followers[1] != 72 {
			t.Fatalf("扇出粉丝 = %v, want [71 72]", call.followers)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("5 秒内未收到 post_created 扇出")
	}
}
