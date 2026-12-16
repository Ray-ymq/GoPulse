package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"gopulse/internal/config"
)

// ErrSessionClosed 表示会话已被中止，不能再用于任何 AMQP 操作。
var ErrSessionClosed = errors.New("AMQP 会话已失效")

// SessionFactory 建立 worker 使用的独立会话。
//
// 每个会话独占一个 socket、AMQP 连接与 channel，并禁用库的自动恢复：
// 连接失效后由 worker 的重试循环创建新会话，旧会话与旧 delivery 一律作废。
// 依赖探测使用的 Connection 仍然自动重连，两者互不影响。
type SessionFactory struct {
	url         string
	dialTimeout time.Duration
	name        string
}

// NewSessionFactory 创建会话工厂。name 写入 AMQP connection_name，便于在管理台区分用途。
func NewSessionFactory(cfg config.RabbitMQConfig, name string) *SessionFactory {
	return &SessionFactory{url: cfg.URL, dialTimeout: cfg.DialTimeout, name: name}
}

// Session 是一次性 AMQP 会话，持有底层 socket 的所有权。
//
// 会话失效后不得继续使用，旧 socket 也不会被替换成新连接；
// 需要重连时调用方应通过工厂创建新会话。
type Session struct {
	conn   *amqp.Connection
	dial   *dialer
	closed atomic.Bool
}

// Open 在 ctx 期限内完成拨号与 AMQP 握手，返回禁用自动恢复的会话。
//
// 拨号与握手期间 ctx 到期会直接关闭底层 socket，避免对端只接受 TCP 连接
// 却不完成握手时 worker 被无限阻塞。
func (f *SessionFactory) Open(ctx context.Context) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("连接 RabbitMQ: %w", err)
	}

	dial := newDialer(f.dialTimeout)
	session := &Session{dial: dial}
	aborted := make(chan struct{})
	stopAbort := context.AfterFunc(ctx, func() {
		session.Abort()
		close(aborted)
	})

	conn, err := amqp.DialConfig(f.url, amqp.Config{
		Heartbeat: heartbeatInterval,
		Locale:    "en_US",
		Properties: amqp.Table{
			"connection_name": f.name,
		},
		Dial: dial.Dial,
		// Recovery 保持 nil：worker 会话禁用库自动恢复，避免新会话复用旧 delivery tag。
	})
	// 解除建立阶段的回调；若回调已开始，等待它结束后再处理结果。
	if !stopAbort() {
		<-aborted
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		session.Abort()
		if conn != nil {
			_ = conn.CloseDeadline(time.Now())
		}
		return nil, fmt.Errorf("连接 RabbitMQ: %w", ctxErr)
	}
	if err != nil {
		session.Abort()
		return nil, fmt.Errorf("连接 RabbitMQ: %w", err)
	}

	session.conn = conn
	return session, nil
}

// Connection 返回会话持有的 AMQP 连接。会话失效后调用方不应再使用该连接。
func (s *Session) Connection() *amqp.Connection { return s.conn }

// Closed 报告会话是否已被中止。
func (s *Session) Closed() bool { return s.closed.Load() }

// Abort 幂等地中止会话：取消拨号并直接关闭底层 socket，使阻塞中的 AMQP 调用返回。
// 关闭 socket 是唯一能中断库内部读写的方式，只等待 context 到期无法释放阻塞调用。
func (s *Session) Abort() {
	if !s.closed.CompareAndSwap(false, true) {
		return
	}
	s.dial.abort()
}

// Do 在 ctx 的期限内执行一次 AMQP 操作。
//
// 库的 PublishWithContext 只会在调用开始前检查 context，Channel、Confirm、
// 声明、订阅、确认与关闭等调用都不接受 context；因此这里用 context.AfterFunc
// 在 ctx 取消或到期时中止会话，关闭 socket 让阻塞调用立即返回。
// 操作正常结束时会先解除回调再返回，不会误伤仍然有效的会话。
func (s *Session) Do(ctx context.Context, fn func(context.Context) error) error {
	if s.closed.Load() {
		return ErrSessionClosed
	}
	if err := ctx.Err(); err != nil {
		// 期限已到：会话不再可用，直接释放 socket。
		s.Abort()
		return err
	}

	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		s.Abort()
		close(done)
	})

	err := fn(ctx)

	// 先解除回调，避免操作正常结束后的清理触发中止；回调已开始时等待其完成。
	if !stop() {
		<-done
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		if err != nil {
			return fmt.Errorf("%w: %v", ctxErr, err)
		}
		return ctxErr
	}
	return err
}

// CloseDeadline 在 deadline 前完成 AMQP 关闭握手。
//
// deadline 为零时使用固定的关闭预算；没有剩余预算或握手无响应时直接中止 socket，
// 保证退出流程不会被普通关闭握手拖过截止时间。
func (s *Session) CloseDeadline(deadline time.Time) error {
	if s.closed.Load() || s.conn == nil {
		return nil
	}
	if deadline.IsZero() {
		deadline = time.Now().Add(s.dial.timeout)
	}
	// 没有剩余预算时直接中止，不再尝试关闭握手。
	if time.Until(deadline) <= 0 {
		s.Abort()
		return nil
	}

	timer := time.AfterFunc(time.Until(deadline), s.Abort)
	err := s.conn.CloseDeadline(deadline)
	// Stop 返回 false 说明已到截止时间并中止了 socket，此时的关闭错误是预期的。
	fired := !timer.Stop()
	s.Abort()

	if err != nil && !fired && !errors.Is(err, amqp.ErrClosed) {
		return err
	}
	return nil
}
