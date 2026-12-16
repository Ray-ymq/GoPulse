// Package rabbitmq 负责 RabbitMQ 连接的初始化、自动重连与存活探测。
package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.uber.org/zap"

	"gopulse/internal/config"
)

const (
	// heartbeatInterval 是客户端心跳间隔。
	heartbeatInterval = 10 * time.Second

	// recoveryRetryInterval 是断线后每次重连的退避间隔。
	recoveryRetryInterval = 5 * time.Second

	// recoveryBudget 是断线后持续重连的时长，取值远大于一次故障恢复所需时间。
	// amqp091 只有在 MaxRetryCount 大于 0 时才启用恢复，且重试耗尽后连接会永久关闭、
	// 不再尝试重连，所以重试次数必须由预算换算，不能直接用小数值，否则长时间中断后
	// /readyz 仍会一直返回 503，只能靠重启进程恢复。
	recoveryBudget = 7 * 24 * time.Hour

	// recoveryMaxRetries 是恢复流程的重试次数上限。
	recoveryMaxRetries = int(recoveryBudget / recoveryRetryInterval)
)

// Connection 包装 amqp 连接，并跟踪自动重连期间的可用状态。
//
// amqp091 的恢复流程要求调用方在状态回到 StateOpen 之前避免连接级操作（如 Channel()），
// 否则业务帧可能与握手帧交错，导致 broker 以协议错误断开，恢复反而失败。
type Connection struct {
	conn    *amqp.Connection
	dial    *dialer
	log     *zap.Logger
	open    atomic.Bool
	closing atomic.Bool
}

// Open 建立 RabbitMQ 连接并启用自动重连。
//
// 连接因网络故障或 broker 重启断开后，amqp091 会按 recoveryRetryInterval 退避重连，
// 成功后连接对象保持不变，调用方无需重新获取。握手阶段受 cfg.DialTimeout 限制，
// 并可被 ctx 取消，避免对端只接受 TCP 连接却不完成握手时启动流程被无限阻塞。
func Open(ctx context.Context, log *zap.Logger, cfg config.RabbitMQConfig) (*Connection, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("连接 RabbitMQ: %w", err)
	}

	dial := newDialer(cfg.DialTimeout)
	aborted := make(chan struct{})
	stopAbort := context.AfterFunc(ctx, func() {
		dial.abort()
		close(aborted)
	})

	conn, err := amqp.DialConfig(cfg.URL, amqp.Config{
		Heartbeat: heartbeatInterval,
		Locale:    "en_US",
		Properties: amqp.Table{
			"connection_name": "gopulse-server",
		},
		Dial: dial.Dial,
		Recovery: &amqp.Recovery{
			ReconnectionConfig: &amqp.ReconnectionConfig{
				MaxRetryCount: recoveryMaxRetries,
				RetryInterval: recoveryRetryInterval,
			},
		},
	})
	// 解除初始化 context 的绑定；若取消回调已开始，等待它完成后再处理结果。
	if !stopAbort() {
		<-aborted
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		dial.abort()
		if conn != nil {
			_ = conn.CloseDeadline(time.Now())
		}
		return nil, fmt.Errorf("连接 RabbitMQ: %w", ctxErr)
	}
	if err != nil {
		dial.abort()
		return nil, fmt.Errorf("连接 RabbitMQ: %w", err)
	}

	watched := &Connection{conn: conn, dial: dial, log: log}
	watched.open.Store(true)
	watched.watch()
	return watched, nil
}

// watch 订阅连接状态变化，维护可用状态并记录重连日志。
func (c *Connection) watch() {
	changes := make(chan *amqp.StateChanged, 4)
	c.conn.NotifyStateChange(changes)
	go func() {
		for change := range changes {
			c.open.Store(change.To == amqp.StateOpen)
			switch change.To {
			case amqp.StateOpen:
				c.log.Info("RabbitMQ 连接已恢复", zap.String("from", change.From.String()))
			case amqp.StateReconnecting:
				c.log.Warn("RabbitMQ 连接断开，开始自动重连")
			case amqp.StateClosed:
				// 主动关闭时不再记录错误，避免优雅退出出现误导性的 ERROR 日志。
				if !c.closing.Load() {
					c.log.Error("RabbitMQ 连接已关闭", zap.Error(change.Err))
				}
			}
		}
	}()
}

// Ready 报告连接当前是否可用（已连接且不在重连过程中）。
func (c *Connection) Ready() bool { return !c.closing.Load() && c.open.Load() }

// CloseDeadline 关闭连接，deadline 同时限制重连等待和关闭握手。
// deadline 为零时不设置关闭期限。
func (c *Connection) CloseDeadline(deadline time.Time) error {
	c.closing.Store(true)
	c.open.Store(false)
	// 先禁止新的拨号并取消正在进行的 TCP 拨号。
	c.dial.cancel()
	// 库先等待重连锁，再设置关闭握手的 deadline。直接在截止时关闭底层
	// socket，才能中止持锁的 TLS/AMQP 握手；不能只依赖库的 CloseDeadline。
	if !deadline.IsZero() {
		if time.Until(deadline) <= 0 {
			c.dial.abort()
		} else {
			timer := time.AfterFunc(time.Until(deadline), c.dial.abort)
			defer timer.Stop()
		}
	}
	defer c.dial.abort()
	err := c.conn.CloseDeadline(deadline)
	if errors.Is(err, amqp.ErrClosed) {
		return nil
	}
	return err
}

// dialer 为每次（重）连建立 TCP 连接，并为后续 TLS/AMQP 握手设置 deadline。
type dialer struct {
	timeout time.Duration
	ctx     context.Context
	cancel  context.CancelFunc

	mu      sync.Mutex
	pending net.Conn
}

func newDialer(timeout time.Duration) *dialer {
	// 重连的生命周期独立于初始化 context，由 CloseDeadline 结束。
	ctx, cancel := context.WithCancel(context.Background())
	return &dialer{timeout: timeout, ctx: ctx, cancel: cancel}
}

// Dial 实现 amqp.Config.Dial，拨号可被初始化取消或关闭操作中止。
func (d *dialer) Dial(network, addr string) (net.Conn, error) {
	netDialer := net.Dialer{Timeout: d.timeout}
	conn, err := netDialer.DialContext(d.ctx, network, addr)
	if err != nil {
		return nil, err
	}
	// AMQP 握手完成后库会在 openComplete 中清除 deadline。
	if err := conn.SetDeadline(time.Now().Add(d.timeout)); err != nil {
		_ = conn.Close()
		return nil, err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	// 取消可能发生在拨号成功与注册 socket 之间，必须拒绝迟到的连接。
	if err := d.ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	d.pending = conn
	return conn, nil
}

// abort 取消拨号并关闭当前 socket，覆盖 TCP、TLS 和 AMQP 握手阶段。
func (d *dialer) abort() {
	d.mu.Lock()
	d.cancel()
	conn := d.pending
	d.mu.Unlock()

	if conn != nil {
		_ = conn.Close()
	}
}

// Prober 将连接适配为健康探测项。
type Prober struct {
	conn *Connection
}

// NewProber 创建 RabbitMQ 健康探测项。
func NewProber(conn *Connection) *Prober {
	return &Prober{conn: conn}
}

// Name 返回探测项名称。
func (p *Prober) Name() string { return "rabbitmq" }

// Probe 通过打开并关闭一个临时 channel 验证连接可用。
//
// 重连期间直接判定失败：此时发起 channel 级操作会与握手帧交错，破坏恢复流程，
// 且调用会阻塞到重连结束，白白占用探测协程。
func (p *Prober) Probe(_ context.Context) error {
	if !p.conn.Ready() {
		return errors.New("连接不可用")
	}
	ch, err := p.conn.conn.Channel()
	if err != nil {
		return fmt.Errorf("打开 channel: %w", err)
	}
	return ch.Close()
}
