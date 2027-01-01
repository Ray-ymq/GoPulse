package notification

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

// Inserter 是消费者依赖的通知写入能力。
type Inserter interface {
	// Insert 幂等写入一条通知：主键已存在时不修改任何列。
	Insert(ctx context.Context, n *Notification) error
}

// Prober 报告依赖探测连接是否可用，用于在 RabbitMQ 断开时避免无谓重连。
type Prober interface {
	Ready() bool
}

// ConsumerOptions 是构造消费者所需的依赖。
type ConsumerOptions struct {
	Store   Inserter
	Factory *rabbitmq.SessionFactory
	Prober  Prober
	Logger  *zap.Logger
	Config  config.NotificationConsumerConfig
}

// Consumer 消费 follow_created 事件并幂等写入通知。
//
// 每次订阅使用独立会话（禁用库自动恢复）：订阅失效后旧 delivery 一律丢弃，
// 由 broker 重投未确认消息，新会话重新声明拓扑并订阅。
type Consumer struct {
	store    Inserter
	factory  *rabbitmq.SessionFactory
	prober   Prober
	log      *zap.Logger
	cfg      config.NotificationConsumerConfig
	topology topology
}

// NewConsumer 创建通知消费者。
func NewConsumer(opts ConsumerOptions) *Consumer {
	return &Consumer{
		store:    opts.Store,
		factory:  opts.Factory,
		prober:   opts.Prober,
		log:      opts.Logger,
		cfg:      opts.Config,
		topology: defaultTopology(),
	}
}

// Run 持续订阅通知队列直到 ctx 取消。
func (c *Consumer) Run(ctx context.Context) {
	backoff := c.cfg.RetryBackoff
	for {
		if ctx.Err() != nil {
			return
		}
		// 等待依赖探测恢复：只读取本地状态，短轮询保证恢复后立即重新订阅，
		// 不把上一次连接失败累积的长退避带入等待。
		if !c.prober.Ready() {
			c.log.Warn("RabbitMQ 不可用，等待恢复后重新订阅通知队列")
			if !waitReady(ctx, c.prober, c.cfg.RetryBackoff) {
				return
			}
			c.log.Info("RabbitMQ 已恢复，重新订阅通知队列")
			backoff = c.cfg.RetryBackoff
		}

		established, err := c.subscribe(ctx)
		if ctx.Err() != nil {
			return
		}
		if established {
			// 成功建立过订阅：退避重置，下一次失败重新从起点开始。
			backoff = c.cfg.RetryBackoff
		}
		c.log.Error("通知订阅结束，准备重新订阅",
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

// waitReady 轮询依赖探测状态，直到可用或 ctx 取消。
// 探测只读取本地连接状态，轮询成本很低；退避只用于连接建立失败之间。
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
	// 建立阶段：连接、声明、预取与订阅调用共用一个期限。
	establishCtx, cancelEstablish := context.WithTimeout(ctx, c.cfg.AMQPTimeout)
	defer cancelEstablish()

	session, err := c.factory.Open(establishCtx)
	if err != nil {
		return false, fmt.Errorf("建立消费会话: %w", err)
	}
	// 订阅结束即废弃会话：旧 socket 不再复用，未确认消息由 broker 重投。
	defer session.Abort()

	var deliveries <-chan amqp.Delivery
	var channel *amqp.Channel
	err = session.Do(establishCtx, func(context.Context) error {
		ch, err := session.Connection().Channel()
		if err != nil {
			return fmt.Errorf("打开消费 channel: %w", err)
		}
		channel = ch
		if err := c.topology.declare(ch); err != nil {
			return err
		}
		if err := ch.Qos(c.cfg.Prefetch, 0, false); err != nil {
			return fmt.Errorf("设置预取 %d: %w", c.cfg.Prefetch, err)
		}
		// autoAck = false：处理完成后再确认，失败按策略 nack 或 reject。
		deliveries, err = ch.Consume(c.topology.queue, ConsumerTag, false, false, false, false, nil)
		if err != nil {
			return fmt.Errorf("订阅 %s: %w", c.topology.queue, err)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	// 订阅已建立：解除建立阶段的期限，取消子 context 不会再中止会话。
	cancelEstablish()

	subCtx, cancelSub := context.WithCancel(ctx)
	defer cancelSub()

	// 终止信号由单独的协程监听：任一信号出现即取消订阅 ctx，
	// 使正在进行的数据库调用返回，并中止所属 socket。
	reason := make(chan error, 1)
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		var why error
		select {
		case <-ctx.Done():
			why = ctx.Err()
		case e := <-session.Connection().NotifyClose(make(chan *amqp.Error, 1)):
			why = fmt.Errorf("消费连接已关闭: %v", e)
		case e := <-channel.NotifyClose(make(chan *amqp.Error, 1)):
			why = fmt.Errorf("消费 channel 已关闭: %v", e)
		case tag := <-channel.NotifyCancel(make(chan string, 1)):
			why = fmt.Errorf("消费被 broker 取消: %s", tag)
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
				return true, errors.New("投递通道已关闭")
			}
			// 订阅已终止：剩余旧 delivery 直接丢弃，不执行任何确认。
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
				// 永久错误：进入 DLQ，不影响后续消息，也不计入暂时失败退避。
				if err := c.reject(subCtx, session, delivery); err != nil {
					return true, err
				}
			case outcomeRetry:
				// 退避发生在 nack 之前，避免立即重投形成空转。
				if !sleep(subCtx, backoff) {
					// 退避期间订阅终止：不再发送 nack，未确认消息由 broker 重投。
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

// outcome 是单条消息的处理结论。
type outcome int

const (
	// outcomeAck 表示处理成功（含无需通知），应确认。
	outcomeAck outcome = iota
	// outcomeReject 表示永久错误，应拒绝且不重投。
	outcomeReject
	// outcomeRetry 表示暂时错误，退避后重新入队。
	outcomeRetry
	// outcomeStop 表示订阅已终止，应中止会话且不确认。
	outcomeStop
)

// handle 解码信封并按事件类型写入通知。
func (c *Consumer) handle(ctx context.Context, delivery amqp.Delivery) outcome {
	env, err := outbox.DecodeEnvelope(delivery.Body)
	if err != nil {
		c.log.Error("通知消息信封非法，转入死信队列",
			zap.String("message_id", delivery.MessageId),
			zap.Error(err),
		)
		return outcomeReject
	}

	switch env.Type {
	case outbox.TypeFollowCreated:
		return c.handleFollowCreated(ctx, delivery, env)
	case outbox.TypeLikeCreated:
		return c.handleLikeCreated(ctx, delivery, env)
	case outbox.TypeCommentCreated:
		return c.handleCommentCreated(ctx, delivery, env)
	case outbox.TypeCommentReplyCreated:
		return c.handleCommentReplyCreated(ctx, delivery, env)
	case outbox.TypeCommentLikeCreated:
		return c.handleCommentLikeCreated(ctx, delivery, env)
	default:
		c.log.Error("未知事件类型，转入死信队列",
			zap.String("message_id", delivery.MessageId),
			zap.String("type", string(env.Type)),
		)
		return outcomeReject
	}
}

// handleFollowCreated 把 follow_created 映射为一条关注通知。
func (c *Consumer) handleFollowCreated(ctx context.Context, delivery amqp.Delivery, env outbox.Envelope) outcome {
	payload, err := outbox.DecodeFollowCreated(env.Payload)
	if err != nil {
		c.log.Error("follow_created payload 非法，转入死信队列",
			zap.String("message_id", delivery.MessageId),
			zap.Error(err),
		)
		return outcomeReject
	}
	actorID, ok := c.parsePayloadID(delivery, env.Type, "actor_id", payload.ActorID)
	if !ok {
		return outcomeReject
	}
	receiverID, ok := c.parsePayloadID(delivery, env.Type, "receiver_id", payload.ReceiverID)
	if !ok {
		return outcomeReject
	}
	// 关注自己不需要通知；正常链路不会产生该事件，这里只做兜底。
	if actorID == receiverID {
		return outcomeAck
	}

	id, ok := c.eventID(delivery, env)
	if !ok {
		return outcomeReject
	}
	return c.insert(ctx, delivery, &Notification{
		ID:         id,
		ReceiverID: receiverID,
		ActorID:    actorID,
		Type:       TypeFollow,
		CreatedAt:  env.CreatedAt(),
	})
}

// handleLikeCreated 把 like_created 映射为一条点赞通知，关联帖子。
func (c *Consumer) handleLikeCreated(ctx context.Context, delivery amqp.Delivery, env outbox.Envelope) outcome {
	payload, err := outbox.DecodeLikeCreated(env.Payload)
	if err != nil {
		c.log.Error("like_created payload 非法，转入死信队列",
			zap.String("message_id", delivery.MessageId),
			zap.Error(err),
		)
		return outcomeReject
	}
	postID, ok := c.parsePayloadID(delivery, env.Type, "post_id", payload.PostID)
	if !ok {
		return outcomeReject
	}
	actorID, ok := c.parsePayloadID(delivery, env.Type, "actor_id", payload.ActorID)
	if !ok {
		return outcomeReject
	}
	receiverID, ok := c.parsePayloadID(delivery, env.Type, "receiver_id", payload.ReceiverID)
	if !ok {
		return outcomeReject
	}
	// 点赞自己的帖子不需要通知；正常链路不会产生该事件，这里只做兜底。
	if actorID == receiverID {
		return outcomeAck
	}

	id, ok := c.eventID(delivery, env)
	if !ok {
		return outcomeReject
	}
	return c.insert(ctx, delivery, &Notification{
		ID:         id,
		ReceiverID: receiverID,
		ActorID:    actorID,
		Type:       TypeLike,
		PostID:     postID,
		CreatedAt:  env.CreatedAt(),
	})
}

// handleCommentCreated 把 comment_created 映射为一条评论通知，关联帖子与评论。
func (c *Consumer) handleCommentCreated(ctx context.Context, delivery amqp.Delivery, env outbox.Envelope) outcome {
	payload, err := outbox.DecodeCommentCreated(env.Payload)
	if err != nil {
		c.log.Error("comment_created payload 非法，转入死信队列",
			zap.String("message_id", delivery.MessageId),
			zap.Error(err),
		)
		return outcomeReject
	}
	postID, ok := c.parsePayloadID(delivery, env.Type, "post_id", payload.PostID)
	if !ok {
		return outcomeReject
	}
	commentID, ok := c.parsePayloadID(delivery, env.Type, "comment_id", payload.CommentID)
	if !ok {
		return outcomeReject
	}
	actorID, ok := c.parsePayloadID(delivery, env.Type, "actor_id", payload.ActorID)
	if !ok {
		return outcomeReject
	}
	receiverID, ok := c.parsePayloadID(delivery, env.Type, "receiver_id", payload.ReceiverID)
	if !ok {
		return outcomeReject
	}
	// 评论自己的帖子不需要通知；正常链路不会产生该事件，这里只做兜底。
	if actorID == receiverID {
		return outcomeAck
	}

	id, ok := c.eventID(delivery, env)
	if !ok {
		return outcomeReject
	}
	return c.insert(ctx, delivery, &Notification{
		ID:         id,
		ReceiverID: receiverID,
		ActorID:    actorID,
		Type:       TypeComment,
		PostID:     postID,
		CommentID:  commentID,
		CreatedAt:  env.CreatedAt(),
	})
}

// handleCommentReplyCreated 把 comment_reply_created 映射为一条回复通知。
func (c *Consumer) handleCommentReplyCreated(ctx context.Context, delivery amqp.Delivery, env outbox.Envelope) outcome {
	payload, err := outbox.DecodeCommentReplyCreated(env.Payload)
	if err != nil {
		c.log.Error("comment_reply_created payload 非法，转入死信队列",
			zap.String("message_id", delivery.MessageId),
			zap.Error(err),
		)
		return outcomeReject
	}
	postID, ok := c.parsePayloadID(delivery, env.Type, "post_id", payload.PostID)
	if !ok {
		return outcomeReject
	}
	commentID, ok := c.parsePayloadID(delivery, env.Type, "comment_id", payload.CommentID)
	if !ok {
		return outcomeReject
	}
	rootID, ok := c.parsePayloadID(delivery, env.Type, "root_id", payload.RootID)
	if !ok {
		return outcomeReject
	}
	if _, ok := c.parsePayloadID(delivery, env.Type, "parent_id", payload.ParentID); !ok {
		return outcomeReject
	}
	actorID, ok := c.parsePayloadID(delivery, env.Type, "actor_id", payload.ActorID)
	if !ok {
		return outcomeReject
	}
	receiverID, ok := c.parsePayloadID(delivery, env.Type, "receiver_id", payload.ReceiverID)
	if !ok {
		return outcomeReject
	}
	// 回复自己不需要通知；正常链路不会产生该事件，这里只做兜底。
	if actorID == receiverID {
		return outcomeAck
	}

	id, ok := c.eventID(delivery, env)
	if !ok {
		return outcomeReject
	}
	return c.insert(ctx, delivery, &Notification{
		ID:         id,
		ReceiverID: receiverID,
		ActorID:    actorID,
		Type:       TypeReply,
		PostID:     postID,
		CommentID:  commentID,
		RootID:     rootID,
		CreatedAt:  env.CreatedAt(),
	})
}

// handleCommentLikeCreated 把 comment_like_created 映射为一条评论点赞通知。
func (c *Consumer) handleCommentLikeCreated(ctx context.Context, delivery amqp.Delivery, env outbox.Envelope) outcome {
	payload, err := outbox.DecodeCommentLikeCreated(env.Payload)
	if err != nil {
		c.log.Error("comment_like_created payload 非法，转入死信队列",
			zap.String("message_id", delivery.MessageId),
			zap.Error(err),
		)
		return outcomeReject
	}
	postID, ok := c.parsePayloadID(delivery, env.Type, "post_id", payload.PostID)
	if !ok {
		return outcomeReject
	}
	commentID, ok := c.parsePayloadID(delivery, env.Type, "comment_id", payload.CommentID)
	if !ok {
		return outcomeReject
	}
	var rootID int64
	if payload.RootID != "0" {
		rootID, ok = c.parsePayloadID(delivery, env.Type, "root_id", payload.RootID)
		if !ok {
			return outcomeReject
		}
	}
	actorID, ok := c.parsePayloadID(delivery, env.Type, "actor_id", payload.ActorID)
	if !ok {
		return outcomeReject
	}
	receiverID, ok := c.parsePayloadID(delivery, env.Type, "receiver_id", payload.ReceiverID)
	if !ok {
		return outcomeReject
	}
	// 点赞自己的评论不需要通知；正常链路不会产生该事件，这里只做兜底。
	if actorID == receiverID {
		return outcomeAck
	}

	id, ok := c.eventID(delivery, env)
	if !ok {
		return outcomeReject
	}
	return c.insert(ctx, delivery, &Notification{
		ID:         id,
		ReceiverID: receiverID,
		ActorID:    actorID,
		Type:       TypeCommentLike,
		PostID:     postID,
		CommentID:  commentID,
		RootID:     rootID,
		CreatedAt:  env.CreatedAt(),
	})
}

// parsePayloadID 解析 payload 中的业务 ID，非法时记录日志并返回 false。
func (c *Consumer) parsePayloadID(delivery amqp.Delivery, typ outbox.Type, field, raw string) (int64, bool) {
	id, err := outbox.ParseID(raw)
	if err != nil {
		c.log.Error("事件 payload ID 非法，转入死信队列",
			zap.String("message_id", delivery.MessageId),
			zap.String("type", string(typ)),
			zap.String("field", field),
			zap.Error(err),
		)
		return 0, false
	}
	return id, true
}

// eventID 取事件 ID 作为通知主键，非法时记录日志并返回 false。
func (c *Consumer) eventID(delivery amqp.Delivery, env outbox.Envelope) (int64, bool) {
	id, err := env.EventID()
	if err != nil {
		c.log.Error("通知事件 ID 非法，转入死信队列",
			zap.String("message_id", delivery.MessageId), zap.Error(err))
		return 0, false
	}
	return id, true
}

// insert 在独立的数据库期限内幂等写入一条通知，返回本次消息的处理结论。
func (c *Consumer) insert(ctx context.Context, delivery amqp.Delivery, n *Notification) outcome {
	// 每条通知写入使用独立的数据库期限；超时只结束本次调用，不影响订阅。
	dbCtx, cancel := context.WithTimeout(ctx, c.cfg.DBTimeout)
	err := c.store.Insert(dbCtx, n)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			// 订阅已终止：不再确认，交由 broker 重投。
			return outcomeStop
		}
		c.log.Error("写入通知失败，稍后重试",
			zap.String("message_id", delivery.MessageId),
			zap.Int64("notification_id", n.ID),
			zap.Error(err),
		)
		return outcomeRetry
	}
	return outcomeAck
}

// ack 确认消息。确认失败意味着会话不可信，调用方应结束本次订阅。
func (c *Consumer) ack(ctx context.Context, session *rabbitmq.Session, delivery amqp.Delivery) error {
	return c.confirm(ctx, session, "ack", func() error { return delivery.Ack(false) })
}

// nack 把消息重新入队。
func (c *Consumer) nack(ctx context.Context, session *rabbitmq.Session, delivery amqp.Delivery) error {
	return c.confirm(ctx, session, "nack", func() error { return delivery.Nack(false, true) })
}

// reject 拒绝消息且不重投，由队列的死信配置转入 DLQ。
func (c *Consumer) reject(ctx context.Context, session *rabbitmq.Session, delivery amqp.Delivery) error {
	return c.confirm(ctx, session, "reject", func() error { return delivery.Reject(false) })
}

// confirm 在 notification.consumer.amqp_timeout 内执行一次确认调用。
// 确认只使用 delivery 所属会话；超时或出错时中止该会话。
func (c *Consumer) confirm(ctx context.Context, session *rabbitmq.Session, op string, fn func() error) error {
	ackCtx, cancel := context.WithTimeout(ctx, c.cfg.AMQPTimeout)
	defer cancel()

	if err := session.Do(ackCtx, func(context.Context) error { return fn() }); err != nil {
		// 数据库可能已写入但确认失败：下一次重投会触发幂等插入。
		c.log.Error("确认通知消息失败", zap.String("operation", op), zap.Error(err))
		return err
	}
	return nil
}

// subscriptionReason 返回订阅结束的原因。
func subscriptionReason(subCtx context.Context, reason <-chan error) error {
	select {
	case err := <-reason:
		return err
	default:
	}
	return subCtx.Err()
}

// nextBackoff 返回下一次退避时长：从 retry_backoff 起步指数增长，max_retry_backoff 封顶。
func nextBackoff(current time.Duration, cfg config.NotificationConsumerConfig) time.Duration {
	if current <= 0 {
		return cfg.RetryBackoff
	}
	next := current * 2
	if next > cfg.MaxRetryBackoff || next <= 0 {
		return cfg.MaxRetryBackoff
	}
	return next
}

// sleep 等待给定时长，ctx 取消时立即返回 false。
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
