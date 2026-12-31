package notification

import (
	"context"
	"fmt"

	amqp "github.com/rabbitmq/amqp091-go"

	"gopulse/internal/infra/rabbitmq"
	"gopulse/internal/outbox"
)

const (
	// QueueName 是通知消费队列，绑定通知类事件。
	QueueName = "gopulse.notifications"
	// DLQName 是永久失败消息的死信队列。
	DLQName = "gopulse.notifications.dlq"
	// ConsumerTag 是固定的消费标签；多实例时各连接独立，互不影响。
	ConsumerTag = "gopulse-notifications"

	// deadLetterExchange 为空时使用默认 exchange，routing key 直接是队列名。
	deadLetterExchange = ""
)

// notifyTypes 是通知队列绑定的全部事件类型，与消费者 handle 的分支一一对应。
var notifyTypes = []outbox.Type{
	outbox.TypeFollowCreated,
	outbox.TypeLikeCreated,
	outbox.TypeCommentCreated,
	outbox.TypeCommentReplyCreated,
	outbox.TypeCommentLikeCreated,
}

// topology 保存一组通知资源名称，使消费者可以使用独立的测试资源。
type topology struct {
	exchange string
	queue    string
	dlq      string
}

func defaultTopology() topology {
	return topology{exchange: outbox.ExchangeName, queue: QueueName, dlq: DLQName}
}

// Declare 声明通知链路的 exchange、死信队列、主队列与通知类事件绑定，可重复执行。
//
// 主队列配置死信参数：被 Reject 的消息进入 DLQ 等待人工处理。
// 队列不设 TTL、长度上限与最大重投次数；参数变更需要删除旧队列后重建。
// 已有队列可增量绑定新事件类型，不需要删除重建。
func Declare(ch *amqp.Channel) error {
	return defaultTopology().declare(ch)
}

func (t topology) declare(ch *amqp.Channel) error {
	if err := ch.ExchangeDeclare(t.exchange, "topic", true, false, false, false, nil); err != nil {
		return fmt.Errorf("声明 exchange %s: %w", t.exchange, err)
	}
	if _, err := ch.QueueDeclare(t.dlq, true, false, false, false, nil); err != nil {
		return fmt.Errorf("声明死信队列 %s: %w", t.dlq, err)
	}
	if _, err := ch.QueueDeclare(t.queue, true, false, false, false, amqp.Table{
		"x-dead-letter-exchange":    deadLetterExchange,
		"x-dead-letter-routing-key": t.dlq,
	}); err != nil {
		return fmt.Errorf("声明通知队列 %s: %w", t.queue, err)
	}
	// 每条绑定都对应一个会产生通知的事件类型；重复声明是幂等的。
	for _, typ := range notifyTypes {
		if err := ch.QueueBind(t.queue, string(typ), t.exchange, false, nil); err != nil {
			return fmt.Errorf("绑定 %s 到 %s: %w", typ, t.queue, err)
		}
	}
	return nil
}

// DeclareTopology 使用独立会话同步声明拓扑，声明完成后关闭会话。
//
// ctx 同时限制连接、声明与关闭；启动阶段由调用方用
// notification.consumer.amqp_timeout 派生，声明失败时启动失败。
func DeclareTopology(ctx context.Context, factory *rabbitmq.SessionFactory) error {
	session, err := factory.Open(ctx)
	if err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	defer func() { _ = session.CloseDeadline(deadline) }()

	return session.Do(ctx, func(context.Context) error {
		ch, err := session.Connection().Channel()
		if err != nil {
			return fmt.Errorf("打开 channel: %w", err)
		}
		defer func() { _ = ch.Close() }()
		return Declare(ch)
	})
}
