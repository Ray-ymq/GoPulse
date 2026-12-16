package feed

import (
	"context"
	"errors"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.uber.org/zap"

	"gopulse/internal/config"
	"gopulse/internal/infra/rabbitmq"
	"gopulse/internal/outbox"
)

// FollowerStore 是扇出消费者读取粉丝关系的数据库能力。
type FollowerStore interface {
	Followers(ctx context.Context, followeeID, afterID int64, limit int) ([]FollowEdge, error)
}

// FanoutCache 是扇出消费者更新收件箱的 Redis 能力。
type FanoutCache interface {
	Fanout(ctx context.Context, followerIDs []int64, postID, publishedAtMS int64) error
}

// Prober 报告依赖探测连接是否可用，避免 RabbitMQ 断开时无谓重连。
type Prober interface {
	Ready() bool
}

// ConsumerOptions 是构造 Feed 扇出消费者所需的依赖。
type ConsumerOptions struct {
	Store   FollowerStore
	Cache   FanoutCache
	Factory *rabbitmq.SessionFactory
	Prober  Prober
	Logger  *zap.Logger
	Config  config.FeedConsumerConfig
}

// Consumer 消费 post_created 事件并扇出到粉丝收件箱。
type Consumer struct {
	store    FollowerStore
	cache    FanoutCache
	factory  *rabbitmq.SessionFactory
	prober   Prober
	log      *zap.Logger
	cfg      config.FeedConsumerConfig
	topology topology
}

// NewConsumer 创建 Feed 扇出消费者。
func NewConsumer(opts ConsumerOptions) *Consumer {
	log := opts.Logger
	if log == nil {
		log = zap.NewNop()
	}
	return &Consumer{
		store:    opts.Store,
		cache:    opts.Cache,
		factory:  opts.Factory,
		prober:   opts.Prober,
		log:      log,
		cfg:      opts.Config,
		topology: defaultTopology(),
	}
}

// Run 持续订阅 Feed 队列直到 ctx 取消。
func (c *Consumer) Run(ctx context.Context) {
	backoff := c.cfg.RetryBackoff
	for {
		if ctx.Err() != nil {
			return
		}
		if !c.prober.Ready() {
			c.log.Warn("RabbitMQ 不可用，等待恢复后重新订阅 Feed 队列")
			if !waitReady(ctx, c.prober, c.cfg.RetryBackoff) {
				return
			}
			c.log.Info("RabbitMQ 已恢复，重新订阅 Feed 队列")
			backoff = c.cfg.RetryBackoff
		}

		established, err := c.subscribe(ctx)
		if ctx.Err() != nil {
			return
		}
		if established {
			backoff = c.cfg.RetryBackoff
		}
		c.log.Error("Feed 订阅结束，准备重新订阅",
			zap.Bool("established", established),
			zap.Duration("backoff", backoff),
			zap.Error(err),
		)
		if !sleep(ctx, backoff) {
			return
		}
		backoff = nextBackoff(backoff, c.cfg)
	}
}

func waitReady(ctx context.Context, prober Prober, interval time.Duration) bool {
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if prober.Ready() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}

// subscribe 建立一次订阅并同步处理消息，返回是否成功建立过订阅与结束原因。
func (c *Consumer) subscribe(ctx context.Context) (bool, error) {
	establishCtx, cancelEstablish := context.WithTimeout(ctx, c.cfg.AMQPTimeout)
	defer cancelEstablish()

	session, err := c.factory.Open(establishCtx)
	if err != nil {
		return false, fmt.Errorf("建立 Feed 消费会话: %w", err)
	}
	defer session.Abort()

	var deliveries <-chan amqp.Delivery
	var channel *amqp.Channel
	err = session.Do(establishCtx, func(context.Context) error {
		ch, err := session.Connection().Channel()
		if err != nil {
			return fmt.Errorf("打开 Feed 消费 channel: %w", err)
		}
		channel = ch
		if err := c.topology.declare(ch); err != nil {
			return err
		}
		if err := ch.Qos(c.cfg.Prefetch, 0, false); err != nil {
			return fmt.Errorf("设置 Feed 预取 %d: %w", c.cfg.Prefetch, err)
		}
		deliveries, err = ch.Consume(c.topology.queue, ConsumerTag, false, false, false, false, nil)
		if err != nil {
			return fmt.Errorf("订阅 %s: %w", c.topology.queue, err)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	cancelEstablish()

	subCtx, cancelSub := context.WithCancel(ctx)
	defer cancelSub()

	reason := make(chan error, 1)
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		var why error
		select {
		case <-ctx.Done():
			why = ctx.Err()
		case e := <-session.Connection().NotifyClose(make(chan *amqp.Error, 1)):
			why = fmt.Errorf("Feed 消费连接已关闭: %v", e)
		case e := <-channel.NotifyClose(make(chan *amqp.Error, 1)):
			why = fmt.Errorf("Feed 消费 channel 已关闭: %v", e)
		case tag := <-channel.NotifyCancel(make(chan string, 1)):
			why = fmt.Errorf("Feed 消费被 broker 取消: %s", tag)
		case <-stopWatch:
			return
		}
		reason <- why
		cancelSub()
	}()

	backoff := c.cfg.RetryBackoff
	for {
		select {
		case <-subCtx.Done():
			return true, subscriptionReason(subCtx, reason)
		case delivery, ok := <-deliveries:
			if !ok {
				return true, errors.New("Feed 投递通道已关闭")
			}
			if subCtx.Err() != nil {
				return true, subscriptionReason(subCtx, reason)
			}

			switch c.handle(subCtx, delivery) {
			case outcomeAck:
				backoff = c.cfg.RetryBackoff
				if err := c.ack(subCtx, session, delivery); err != nil {
					return true, err
				}
			case outcomeReject:
				if err := c.reject(subCtx, session, delivery); err != nil {
					return true, err
				}
			case outcomeRetry:
				if !sleep(subCtx, backoff) {
					return true, subscriptionReason(subCtx, reason)
				}
				backoff = nextBackoff(backoff, c.cfg)
				if err := c.nack(subCtx, session, delivery); err != nil {
					return true, err
				}
			case outcomeStop:
				return true, subscriptionReason(subCtx, reason)
			}
		}
	}
}

type outcome int

const (
	outcomeAck outcome = iota
	outcomeReject
	outcomeRetry
	outcomeStop
)

func (c *Consumer) handle(ctx context.Context, delivery amqp.Delivery) outcome {
	env, err := outbox.DecodeEnvelope(delivery.Body)
	if err != nil {
		c.log.Error("Feed 消息信封非法，转入死信队列",
			zap.String("message_id", delivery.MessageId),
			zap.Error(err),
		)
		return outcomeReject
	}
	if env.Type != outbox.TypePostCreated {
		c.log.Error("Feed 队列收到未知事件类型，转入死信队列",
			zap.String("message_id", delivery.MessageId),
			zap.String("type", string(env.Type)),
		)
		return outcomeReject
	}
	payload, err := outbox.DecodePostCreated(env.Payload)
	if err != nil {
		c.log.Error("post_created payload 非法，转入死信队列",
			zap.String("message_id", delivery.MessageId),
			zap.Error(err),
		)
		return outcomeReject
	}
	postID, ok := c.parsePayloadID(delivery, "post_id", payload.PostID)
	if !ok {
		return outcomeReject
	}
	actorID, ok := c.parsePayloadID(delivery, "actor_id", payload.ActorID)
	if !ok {
		return outcomeReject
	}
	return c.fanout(ctx, delivery, actorID, postID, payload.PublishedAtMS)
}

func (c *Consumer) parsePayloadID(delivery amqp.Delivery, field, raw string) (int64, bool) {
	id, err := outbox.ParseID(raw)
	if err != nil {
		c.log.Error("post_created payload ID 非法，转入死信队列",
			zap.String("message_id", delivery.MessageId),
			zap.String("field", field),
			zap.Error(err),
		)
		return 0, false
	}
	return id, true
}

// fanout 按关系 ID 分批读取粉丝并写入收件箱；全部批次完成后才允许确认。
func (c *Consumer) fanout(ctx context.Context, delivery amqp.Delivery, actorID, postID, publishedAtMS int64) outcome {
	afterID := int64(0)
	for {
		if ctx.Err() != nil {
			return outcomeStop
		}

		dbCtx, cancelDB := context.WithTimeout(ctx, c.cfg.DBTimeout)
		edges, err := c.store.Followers(dbCtx, actorID, afterID, followerBatchSize)
		cancelDB()
		if err != nil {
			if ctx.Err() != nil {
				return outcomeStop
			}
			c.log.Error("查询 Feed 粉丝失败，稍后重试",
				zap.String("message_id", delivery.MessageId),
				zap.Int64("actor_id", actorID),
				zap.Int64("post_id", postID),
				zap.Error(err),
			)
			return outcomeRetry
		}
		if len(edges) == 0 {
			return outcomeAck
		}

		followers := make([]int64, len(edges))
		for i, edge := range edges {
			followers[i] = edge.FollowerID
		}
		redisCtx, cancelRedis := context.WithTimeout(ctx, c.cfg.RedisTimeout)
		err = c.cache.Fanout(redisCtx, followers, postID, publishedAtMS)
		cancelRedis()
		if err != nil {
			if ctx.Err() != nil {
				return outcomeStop
			}
			c.log.Error("扇出 Feed 收件箱失败，稍后重试",
				zap.String("message_id", delivery.MessageId),
				zap.Int64("actor_id", actorID),
				zap.Int64("post_id", postID),
				zap.Int("followers", len(followers)),
				zap.Error(err),
			)
			return outcomeRetry
		}
		if len(edges) < followerBatchSize {
			return outcomeAck
		}
		afterID = edges[len(edges)-1].ID
	}
}

func (c *Consumer) ack(ctx context.Context, session *rabbitmq.Session, delivery amqp.Delivery) error {
	return c.confirm(ctx, session, "ack", func() error { return delivery.Ack(false) })
}

func (c *Consumer) nack(ctx context.Context, session *rabbitmq.Session, delivery amqp.Delivery) error {
	return c.confirm(ctx, session, "nack", func() error { return delivery.Nack(false, true) })
}

func (c *Consumer) reject(ctx context.Context, session *rabbitmq.Session, delivery amqp.Delivery) error {
	return c.confirm(ctx, session, "reject", func() error { return delivery.Reject(false) })
}

func (c *Consumer) confirm(ctx context.Context, session *rabbitmq.Session, op string, fn func() error) error {
	ackCtx, cancel := context.WithTimeout(ctx, c.cfg.AMQPTimeout)
	defer cancel()

	if err := session.Do(ackCtx, func(context.Context) error { return fn() }); err != nil {
		c.log.Error("确认 Feed 消息失败", zap.String("operation", op), zap.Error(err))
		return err
	}
	return nil
}

func subscriptionReason(subCtx context.Context, reason <-chan error) error {
	select {
	case err := <-reason:
		return err
	default:
	}
	return subCtx.Err()
}

func nextBackoff(current time.Duration, cfg config.FeedConsumerConfig) time.Duration {
	if current <= 0 {
		return cfg.RetryBackoff
	}
	next := current * 2
	if next > cfg.MaxRetryBackoff || next <= 0 {
		return cfg.MaxRetryBackoff
	}
	return next
}

func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
