// Package relay 实现事务发件箱的投递器。
//
// 单轮流程：按 id 升序取出待发送事件 → 构造信封 → 在一个 confirm 模式的 AMQP 会话中
// 流水线发布 → 只把收到正向确认且未被退回的事件批量标记为已发送。
// 投递语义是 at-least-once：崩溃、超时与重复发布都由消费端的幂等写入吸收。
package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
	"gopulse/internal/outbox"
)

// Event 是一条待发送的 outbox 记录。
type Event struct {
	ID        int64
	Type      outbox.Type
	Payload   json.RawMessage
	CreatedAt time.Time
}

// Store 是 Relay 依赖的 outbox 存储能力。
type Store interface {
	// Pending 按 ID 升序返回最多 limit 条待发送事件。
	Pending(ctx context.Context, limit int) ([]Event, error)
	// MarkSent 把给定事件从待发送改为已发送，已发送的事件保持不变。
	MarkSent(ctx context.Context, ids []int64, sentAt time.Time) error
}

// Publisher 是 Relay 依赖的投递能力，Ready 读取依赖探测连接的状态。
type Publisher interface {
	// Ready 报告是否具备投递前提；false 时本轮不查询 outbox。
	Ready() bool
	// Publish 发布一批信封，返回满足标记条件的事件 ID 与批次错误。
	Publish(ctx context.Context, envelopes []outbox.Envelope) ([]int64, error)
}

// Options 是构造 Relay 所需的依赖。
type Options struct {
	Store     Store
	Publisher Publisher
	Logger    *zap.Logger
	Config    config.RelayConfig
}

// Relay 轮询 outbox 并投递事件。每个实例都会运行 relay，多实例下的重复投递由消费端幂等兜底。
type Relay struct {
	store Store
	pub   Publisher
	log   *zap.Logger
	cfg   config.RelayConfig
}

// New 创建投递器。
func New(opts Options) *Relay {
	return &Relay{store: opts.Store, pub: opts.Publisher, log: opts.Logger, cfg: opts.Config}
}

// Run 持续投递直到 ctx 取消。
//
// 取满一批且全部标记成功时立即进入下一轮排空积压；部分失败按指数退避；
// 其余情况（未取满、无事件、RabbitMQ 不可用）休眠 relay.poll_interval。
func (r *Relay) Run(ctx context.Context) {
	var backoff time.Duration
	for {
		if ctx.Err() != nil {
			return
		}
		if !r.pub.Ready() {
			// RabbitMQ 断开时既不查询也不标记，事件留在 outbox 等待恢复。
			r.log.Warn("RabbitMQ 不可用，跳过本轮投递")
			backoff = 0
			if !sleep(ctx, r.cfg.PollInterval) {
				return
			}
			continue
		}

		fetched, err := r.runOnce(ctx)
		switch {
		case err != nil:
			backoff = nextBackoff(backoff, r.cfg)
			r.log.Error("投递 outbox 事件失败",
				zap.Int("fetched", fetched),
				zap.Duration("backoff", backoff),
				zap.Error(err),
			)
			if !sleep(ctx, backoff) {
				return
			}
		case fetched == r.cfg.BatchSize:
			// 本批取满且全部标记成功：立即进入下一轮，排空积压。
			backoff = 0
		default:
			backoff = 0
			if !sleep(ctx, r.cfg.PollInterval) {
				return
			}
		}
	}
}

// runOnce 执行一轮投递，返回本批取出的事件数。
//
// 查询、发布与标记各自使用独立期限：标记不共用可能已经到期的查询或发布 context。
func (r *Relay) runOnce(ctx context.Context) (int, error) {
	queryCtx, cancelQuery := context.WithTimeout(ctx, r.cfg.DBTimeout)
	events, err := r.store.Pending(queryCtx, r.cfg.BatchSize)
	cancelQuery()
	if err != nil {
		// 查询超时或失败时本轮不发布。
		return 0, fmt.Errorf("查询待发送事件: %w", err)
	}
	if len(events) == 0 {
		return 0, nil
	}

	envelopes := make([]outbox.Envelope, 0, len(events))
	for _, ev := range events {
		env, err := outbox.NewEnvelope(ev.ID, ev.Type, ev.CreatedAt.UnixMilli(), ev.Payload)
		if err != nil {
			// 事件无法构造信封时阻塞队头，只记录错误并持续退避，需要人工介入。
			return len(events), fmt.Errorf("构造事件 %d 的信封: %w", ev.ID, err)
		}
		envelopes = append(envelopes, env)
	}

	publishCtx, cancelPublish := context.WithTimeout(ctx, r.cfg.PublishTimeout)
	ids, pubErr := r.pub.Publish(publishCtx, envelopes)
	cancelPublish()

	var markErr error
	if len(ids) > 0 {
		// 同一批使用同一个 sent_at。
		markCtx, cancelMark := context.WithTimeout(ctx, r.cfg.DBTimeout)
		markErr = r.store.MarkSent(markCtx, ids, time.Now().UTC().Truncate(time.Millisecond))
		cancelMark()
		if markErr != nil {
			markErr = fmt.Errorf("标记已发送: %w", markErr)
		}
	}

	if pubErr != nil || markErr != nil {
		return len(events), errors.Join(pubErr, markErr)
	}
	return len(events), nil
}

// nextBackoff 返回下一次退避时长：从 poll_interval 起步指数增长，max_backoff 封顶。
func nextBackoff(current time.Duration, cfg config.RelayConfig) time.Duration {
	if current <= 0 {
		return cfg.PollInterval
	}
	next := current * 2
	if next > cfg.MaxBackoff || next <= 0 {
		return cfg.MaxBackoff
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
