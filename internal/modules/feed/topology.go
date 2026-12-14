package feed

import (
	"context"
	"fmt"

	amqp "github.com/rabbitmq/amqp091-go"

	"gopulse/internal/infra/rabbitmq"
	"gopulse/internal/outbox"
)

const (
	// QueueName 是 Feed 扇出消费队列，只绑定 post_created。
	QueueName = "gopulse.feed"
	// DLQName 是永久失败消息的死信队列。
	DLQName = "gopulse.feed.dlq"
	// ConsumerTag 是固定的消费标签；多实例时各连接独立，互不影响。
	ConsumerTag = "gopulse-feed"

	// deadLetterExchange 为空时使用默认 exchange，routing key 直接是队列名。
	deadLetterExchange = ""
)

var feedTypes = []outbox.Type{outbox.TypePostCreated}

// topology 保存一组 Feed 资源名称，使测试可以使用独立资源。
type topology struct {
	exchange string
	queue    string
	dlq      string
}

func defaultTopology() topology {
	return topology{exchange: outbox.ExchangeName, queue: QueueName, dlq: DLQName}
}

// Declare 声明 Feed 链路的 exchange、死信队列、主队列与 post_created 绑定，可重复执行。
func Declare(ch *amqp.Channel) error {
	return defaultTopology().declare(ch)
}

func (t topology) declare(ch *amqp.Channel) error {
	if err := ch.ExchangeDeclare(t.exchange, "topic", true, false, false, false, nil); err != nil {
		return fmt.Errorf("声明 exchange %s: %w", t.exchange, err)
	}
	if _, err := ch.QueueDeclare(t.dlq, true, false, false, false, nil); err != nil {
		return fmt.Errorf("声明 Feed 死信队列 %s: %w", t.dlq, err)
	}
	if _, err := ch.QueueDeclare(t.queue, true, false, false, false, amqp.Table{
		"x-dead-letter-exchange":    deadLetterExchange,
		"x-dead-letter-routing-key": t.dlq,
	}); err != nil {
		return fmt.Errorf("声明 Feed 队列 %s: %w", t.queue, err)
	}
	for _, typ := range feedTypes {
		if err := ch.QueueBind(t.queue, string(typ), t.exchange, false, nil); err != nil {
			return fmt.Errorf("绑定 %s 到 %s: %w", typ, t.queue, err)
		}
	}
	return nil
}

// DeclareTopology 使用独立会话同步声明 Feed 拓扑，声明完成后关闭会话。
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
