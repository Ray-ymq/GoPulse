package rabbitmq

import (
	"context"
	"errors"
	"fmt"

	amqp "github.com/rabbitmq/amqp091-go"

	"gopulse/internal/outbox"
)

// ReadyProber 报告依赖探测连接是否可用，由 relay 用于跳过不可投递的轮次。
type ReadyProber interface {
	Ready() bool
}

// Publisher 把 outbox 信封发布到 topic exchange，并关联退回与 publisher confirm。
//
// 每批使用独立的会话与 confirm 模式的 channel：批结束后关闭，失败后下一批重建，
// 旧 channel 与发布序号不复用。只有收到正向确认且未被退回的事件才允许标记已发送。
type Publisher struct {
	factory  *SessionFactory
	exchange string
	prober   ReadyProber
}

// NewPublisher 创建发布器。exchange 由 internal/outbox 定义，prober 是依赖探测连接。
func NewPublisher(factory *SessionFactory, exchange string, prober ReadyProber) *Publisher {
	return &Publisher{factory: factory, exchange: exchange, prober: prober}
}

// Ready 报告是否具备投递前提。true 只表示可以尝试投递，新会话仍可能连接或发布失败。
func (p *Publisher) Ready() bool {
	return p.prober != nil && p.prober.Ready()
}

// Publish 发布一批事件，返回满足标记条件的事件 ID 与批次错误。
//
// 批次错误分为两类：
//   - 返回非空 markable 并带错误：部分事件被退回、被拒绝或发布失败，成功的事件仍应标记；
//   - 返回空 markable 并带错误：会话中断、超时或退回无法关联，本批一律不标记。
//
// ctx 的期限覆盖拨号、握手、打开 channel、启用 confirm、发布、收集退回与确认到关闭的全过程。
func (p *Publisher) Publish(ctx context.Context, envelopes []outbox.Envelope) ([]int64, error) {
	if len(envelopes) == 0 {
		return nil, nil
	}
	deadline, _ := ctx.Deadline()

	session, err := p.factory.Open(ctx)
	if err != nil {
		return nil, err
	}
	// 关闭握手使用批次剩余预算；预算耗尽时直接中止 socket。
	defer func() { _ = session.CloseDeadline(deadline) }()

	var (
		markable []int64
		batchErr error
	)
	opErr := session.Do(ctx, func(opCtx context.Context) error {
		markable, batchErr = publishBatch(opCtx, session.Connection(), p.exchange, envelopes)
		// 批次内的部分失败通过 batchErr 返回，不算会话失败，避免把已确认的事件丢掉。
		return nil
	})
	if opErr != nil {
		return markable, fmt.Errorf("发布批次: %w", opErr)
	}
	return markable, batchErr
}

// publishBatch 在单个 confirm 模式的 channel 上流水线发布，再统一收集退回与确认。
func publishBatch(ctx context.Context, conn *amqp.Connection, exchange string, envelopes []outbox.Envelope) ([]int64, error) {
	ch, err := conn.Channel()
	if err != nil {
		return nil, fmt.Errorf("打开发布 channel: %w", err)
	}
	defer func() { _ = ch.Close() }()

	if err := ch.Confirm(false); err != nil {
		return nil, fmt.Errorf("启用 confirm 模式: %w", err)
	}

	// 缓冲区不小于本批消息数，避免库内部派发被阻塞。
	returns := ch.NotifyReturn(make(chan amqp.Return, len(envelopes)))
	closes := ch.NotifyClose(make(chan *amqp.Error, 1))

	type pending struct {
		id int64
		dc *amqp.DeferredConfirmation
	}
	published := make([]pending, 0, len(envelopes))
	order := make([]int64, 0, len(envelopes))
	inBatch := make(map[int64]struct{}, len(envelopes))
	var publishErrs []error

	for _, env := range envelopes {
		id, err := env.EventID()
		if err != nil {
			publishErrs = append(publishErrs, fmt.Errorf("事件 ID 非法: %w", err))
			continue
		}
		body, err := env.Marshal()
		if err != nil {
			publishErrs = append(publishErrs, err)
			continue
		}
		inBatch[id] = struct{}{}
		order = append(order, id)

		// routing key 等于事件类型；mandatory 由事件类型决定，无路由时要求 broker 退回。
		dc, err := ch.PublishWithDeferredConfirmWithContext(ctx, exchange, string(env.Type),
			env.Type.Mandatory(), false, amqp.Publishing{
				ContentType:  "application/json",
				DeliveryMode: amqp.Persistent,
				MessageId:    env.ID,
				Type:         string(env.Type),
				Timestamp:    env.CreatedAt(),
				Body:         body,
			})
		if err != nil {
			// 发布失败的事件不参与确认收集，也不标记；channel 通常已不可用。
			publishErrs = append(publishErrs, fmt.Errorf("发布事件 %d: %w", id, err))
			continue
		}
		published = append(published, pending{id: id, dc: dc})
	}

	returned := make(map[int64]struct{}, len(published))
	confirmed := make(map[int64]struct{}, len(published))
	var collectErr error

	// drain 排空已入队的退回通知。退回与确认可能同时就绪，select 不保证顺序，
	// 因此在处理每条正向确认前与汇总前都先排空退回，保证退回优先。
	drain := func() error {
		for {
			select {
			case ret, ok := <-returns:
				if !ok {
					returns = nil
					return errors.New("退回通知通道已关闭")
				}
				id, err := outbox.ParseID(ret.MessageId)
				if err != nil {
					return fmt.Errorf("退回消息的 message_id 非法: %w", err)
				}
				if _, ok := inBatch[id]; !ok {
					return fmt.Errorf("退回消息 %s 不属于本批事件", ret.MessageId)
				}
				returned[id] = struct{}{}
			default:
				return nil
			}
		}
	}

	for _, item := range published {
		if err := drain(); err != nil {
			// 退回无法关联视为批次异常，本批一律不标记。
			return nil, err
		}

		acked, err := item.dc.WaitContext(ctx)
		if err != nil {
			return nil, fmt.Errorf("等待事件 %d 的确认: %w", item.id, err)
		}
		select {
		case closeErr := <-closes:
			return nil, fmt.Errorf("发布 channel 已关闭: %v", closeErr)
		default:
		}
		if !acked {
			collectErr = errors.Join(collectErr, fmt.Errorf("事件 %d 未获得正向确认", item.id))
			continue
		}
		confirmed[item.id] = struct{}{}
	}

	// 汇总前再次排空，覆盖确认与退回交错到达的情况。
	if err := drain(); err != nil {
		return nil, err
	}

	markable := make([]int64, 0, len(confirmed))
	for _, id := range order {
		if _, wasReturned := returned[id]; wasReturned {
			collectErr = errors.Join(collectErr, fmt.Errorf("事件 %d 无路由，已被退回", id))
			continue
		}
		if _, ok := confirmed[id]; ok {
			markable = append(markable, id)
		}
	}

	errs := make([]error, 0, len(publishErrs)+1)
	errs = append(errs, publishErrs...)
	if collectErr != nil {
		errs = append(errs, collectErr)
	}
	return markable, errors.Join(errs...)
}
