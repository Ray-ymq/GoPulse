package feed

import (
	"context"
	"errors"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"gopulse/internal/config"
)

type fakeFollowerStore struct {
	pages       [][]FollowEdge
	afterIDs    []int64
	limits      []int
	err         error
	followeeIDs []int64
}

func (s *fakeFollowerStore) Followers(_ context.Context, followeeID, afterID int64, limit int) ([]FollowEdge, error) {
	s.followeeIDs = append(s.followeeIDs, followeeID)
	s.afterIDs = append(s.afterIDs, afterID)
	s.limits = append(s.limits, limit)
	if s.err != nil {
		return nil, s.err
	}
	if len(s.pages) == 0 {
		return nil, nil
	}
	page := s.pages[0]
	s.pages = s.pages[1:]
	return page, nil
}

type fakeFanoutCache struct {
	calls []fanoutCall
	err   error
}

type fanoutCall struct {
	followers     []int64
	postID        int64
	publishedAtMS int64
}

func (c *fakeFanoutCache) Fanout(_ context.Context, followerIDs []int64, postID, publishedAtMS int64) error {
	ids := append([]int64(nil), followerIDs...)
	c.calls = append(c.calls, fanoutCall{followers: ids, postID: postID, publishedAtMS: publishedAtMS})
	return c.err
}

func testConsumerConfig() config.FeedConsumerConfig {
	return config.FeedConsumerConfig{
		Prefetch:        10,
		AMQPTimeout:     5 * time.Second,
		DBTimeout:       time.Second,
		RedisTimeout:    time.Second,
		RetryBackoff:    time.Second,
		MaxRetryBackoff: 30 * time.Second,
	}
}

func testConsumer(store FollowerStore, cache FanoutCache) *Consumer {
	return NewConsumer(ConsumerOptions{
		Store: store, Cache: cache, Config: testConsumerConfig(),
	})
}

func postCreatedDelivery(body string) amqp.Delivery {
	return amqp.Delivery{MessageId: "event-1", Body: []byte(body)}
}

const validPostCreatedBody = `{
	"id":"2131807509009141761",
	"type":"post_created",
	"created_at_ms":1797147882000,
	"payload":{
		"post_id":"2131807509009141760",
		"actor_id":"2131807509009141000",
		"published_at_ms":1797147882000
	}
}`

func TestConsumerFansOutAllFollowerPages(t *testing.T) {
	firstPage := make([]FollowEdge, followerBatchSize)
	for i := range firstPage {
		firstPage[i] = FollowEdge{ID: int64(i + 1), FollowerID: int64(1000 + i)}
	}
	lastID := firstPage[len(firstPage)-1].ID
	store := &fakeFollowerStore{pages: [][]FollowEdge{
		firstPage,
		{{ID: lastID + 1, FollowerID: 9001}},
	}}
	cache := &fakeFanoutCache{}
	consumer := testConsumer(store, cache)

	out := consumer.handle(context.Background(), postCreatedDelivery(validPostCreatedBody))
	if out != outcomeAck {
		t.Fatalf("outcome = %v, want ack", out)
	}
	if len(store.afterIDs) != 2 || store.afterIDs[0] != 0 || store.afterIDs[1] != lastID {
		t.Fatalf("粉丝分页 afterID = %v, want [0,%d]", store.afterIDs, lastID)
	}
	for _, limit := range store.limits {
		if limit != followerBatchSize {
			t.Fatalf("粉丝查询 limit = %d, want %d", limit, followerBatchSize)
		}
	}
	if len(store.followeeIDs) != 2 || store.followeeIDs[0] != 2131807509009141000 {
		t.Fatalf("followeeID = %v", store.followeeIDs)
	}
	if len(cache.calls) != 2 {
		t.Fatalf("扇出批次数 = %d, want 2", len(cache.calls))
	}
	if cache.calls[0].postID != 2131807509009141760 || cache.calls[0].publishedAtMS != 1797147882000 {
		t.Fatalf("扇出参数 = %+v", cache.calls[0])
	}
	if len(cache.calls[0].followers) != followerBatchSize || cache.calls[1].followers[0] != 9001 {
		t.Fatalf("扇出粉丝 = 第一批 %d 人，第二批 %v", len(cache.calls[0].followers), cache.calls[1].followers)
	}
}

func TestConsumerAcksNoFollowers(t *testing.T) {
	store := &fakeFollowerStore{}
	cache := &fakeFanoutCache{}
	consumer := testConsumer(store, cache)
	if out := consumer.handle(context.Background(), postCreatedDelivery(validPostCreatedBody)); out != outcomeAck {
		t.Fatalf("outcome = %v, want ack", out)
	}
	if len(cache.calls) != 0 {
		t.Fatalf("无粉丝不应写缓存: %v", cache.calls)
	}
}

func TestConsumerRejectsInvalidMessages(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"非法信封", `not-json`},
		{"未知类型", `{"id":"1","type":"follow_created","created_at_ms":1,"payload":{"actor_id":"1","receiver_id":"2"}}`},
		{"空 payload", `{"id":"1","type":"post_created","created_at_ms":1,"payload":{}}`},
		{"非法 ID", `{"id":"1","type":"post_created","created_at_ms":1,"payload":{"post_id":"0","actor_id":"1","published_at_ms":1}}`},
		{"越界时间", `{"id":"1","type":"post_created","created_at_ms":1,"payload":{"post_id":"1","actor_id":"1","published_at_ms":253402300800000}}`},
		{"payload 尾随", `{"id":"1","type":"post_created","created_at_ms":1,"payload":{"post_id":"1","actor_id":"1","published_at_ms":1,"extra":1}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeFollowerStore{}
			cache := &fakeFanoutCache{}
			consumer := testConsumer(store, cache)
			if out := consumer.handle(context.Background(), postCreatedDelivery(tc.body)); out != outcomeReject {
				t.Fatalf("outcome = %v, want reject", out)
			}
			if len(store.followeeIDs) != 0 || len(cache.calls) != 0 {
				t.Fatal("非法消息不应访问数据库或缓存")
			}
		})
	}
}

func TestConsumerRetriesTemporaryFailures(t *testing.T) {
	validStore := &fakeFollowerStore{pages: [][]FollowEdge{{
		{ID: 1, FollowerID: 7},
	}}}
	cases := []struct {
		name  string
		store FollowerStore
		cache FanoutCache
	}{
		{
			name:  "数据库失败",
			store: &fakeFollowerStore{err: errors.New("mysql down")},
			cache: &fakeFanoutCache{},
		},
		{
			name:  "缓存失败",
			store: validStore,
			cache: &fakeFanoutCache{err: errors.New("redis down")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			consumer := testConsumer(tc.store, tc.cache)
			if out := consumer.handle(context.Background(), postCreatedDelivery(validPostCreatedBody)); out != outcomeRetry {
				t.Fatalf("outcome = %v, want retry", out)
			}
		})
	}
}

func TestConsumerStopsWhenSubscriptionCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	store := &fakeFollowerStore{pages: [][]FollowEdge{{{ID: 1, FollowerID: 7}}}}
	cache := &fakeFanoutCache{}
	consumer := testConsumer(store, cache)

	if out := consumer.handle(ctx, postCreatedDelivery(validPostCreatedBody)); out != outcomeStop {
		t.Fatalf("outcome = %v, want stop", out)
	}
	if len(store.followeeIDs) != 0 || len(cache.calls) != 0 {
		t.Fatal("订阅取消后不应继续访问依赖")
	}
}

func TestConsumerBackoffCapsAtMaximum(t *testing.T) {
	cfg := testConsumerConfig()
	if got := nextBackoff(0, cfg); got != cfg.RetryBackoff {
		t.Fatalf("初始退避 = %s, want %s", got, cfg.RetryBackoff)
	}
	if got := nextBackoff(20*time.Second, cfg); got != cfg.MaxRetryBackoff {
		t.Fatalf("封顶退避 = %s, want %s", got, cfg.MaxRetryBackoff)
	}
}
