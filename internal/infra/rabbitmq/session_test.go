package rabbitmq

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gopulse/internal/config"
)

// sessionBroker 是只实现测试所需 AMQP 方法的本地假 broker，可统计连接次数与回收 socket。
type sessionBroker struct {
	ln      net.Listener
	cfg     config.RabbitMQConfig
	accepts atomic.Int32

	mu    sync.Mutex
	conns []net.Conn
}

func newSessionBroker(t *testing.T, serve func(net.Conn, int) error) *sessionBroker {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	broker := &sessionBroker{
		ln: ln,
		cfg: config.RabbitMQConfig{
			URL: "amqp://guest:guest@" + ln.Addr().String() + "/", DialTimeout: 3 * time.Second,
		},
	}

	var workers sync.WaitGroup
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			attempt := int(broker.accepts.Add(1)) - 1
			broker.mu.Lock()
			broker.conns = append(broker.conns, conn)
			broker.mu.Unlock()

			workers.Add(1)
			go func() {
				defer workers.Done()
				defer func() { _ = conn.Close() }()
				_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
				if err := serve(conn, attempt); err != nil {
					t.Logf("假 broker 连接结束: %v", err)
				}
			}()
		}
	}()

	t.Cleanup(func() {
		_ = ln.Close()
		broker.mu.Lock()
		defer broker.mu.Unlock()
		for _, conn := range broker.conns {
			_ = conn.Close()
		}
		workers.Wait()
	})
	return broker
}

func (b *sessionBroker) accepted() int { return int(b.accepts.Load()) }

// readUntilClosed 等待 broker 侧读到连接关闭，用于确认 socket 已被释放。
func readUntilClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := io.Copy(io.Discard, conn)
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			t.Fatalf("socket 未被释放: %v", err)
		}
	}
}

func TestSessionOpenAbortsStalledHandshake(t *testing.T) {
	broker := newSessionBroker(t, func(conn net.Conn, _ int) error {
		// 接受 TCP 连接但从不响应 AMQP 握手。
		_, _ = io.Copy(io.Discard, conn)
		return nil
	})
	factory := NewSessionFactory(broker.cfg, "test-session")

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()

	start := time.Now()
	session, err := factory.Open(ctx)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("握手无法完成时应返回错误")
	}
	if session != nil {
		t.Fatal("失败时不应返回会话")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("错误应包装 context.DeadlineExceeded，实际为 %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("Open 耗时 %s，未在期限内中止握手", elapsed)
	}
}

func TestSessionDoAbortsBlockedChannelOpen(t *testing.T) {
	broker := newSessionBroker(t, func(conn net.Conn, _ int) error {
		if err := brokerHandshake(conn); err != nil {
			return err
		}
		// 读到 channel.open 后不返回 open-ok，使客户端阻塞。
		_, _, _, err := readBrokerMethod(conn)
		if err != nil {
			return err
		}
		readUntilClosed(t, conn)
		return nil
	})
	factory := NewSessionFactory(broker.cfg, "test-session")

	session, err := factory.Open(context.Background())
	if err != nil {
		t.Fatalf("建立会话失败: %v", err)
	}
	t.Cleanup(func() { _ = session.CloseDeadline(time.Now()) })

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()

	start := time.Now()
	err = session.Do(ctx, func(context.Context) error {
		_, err := session.Connection().Channel()
		return err
	})
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("错误应包装 context.DeadlineExceeded，实际为 %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("Do 耗时 %s，阻塞调用未及时返回", elapsed)
	}
	if !session.Closed() {
		t.Fatal("超时后会话应被中止")
	}
}

func TestSessionDoAbortsBlockedDeclaration(t *testing.T) {
	broker := newSessionBroker(t, func(conn net.Conn, _ int) error {
		if err := brokerHandshake(conn); err != nil {
			return err
		}
		for {
			channel, class, method, err := readBrokerMethod(conn)
			if err != nil {
				return nil
			}
			if class == 20 && method == 10 {
				// 只放行 channel.open，exchange.declare 不响应。
				if err := writeBrokerMethod(conn, channel, 20, 11, []byte{0, 0, 0, 0}); err != nil {
					return err
				}
				continue
			}
			readUntilClosed(t, conn)
			return nil
		}
	})
	factory := NewSessionFactory(broker.cfg, "test-session")

	session, err := factory.Open(context.Background())
	if err != nil {
		t.Fatalf("建立会话失败: %v", err)
	}
	t.Cleanup(func() { _ = session.CloseDeadline(time.Now()) })

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()

	start := time.Now()
	err = session.Do(ctx, func(context.Context) error {
		ch, err := session.Connection().Channel()
		if err != nil {
			return err
		}
		return ch.ExchangeDeclare("gopulse.events", "topic", true, false, false, false, nil)
	})
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("错误应包装 context.DeadlineExceeded，实际为 %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("Do 耗时 %s，声明阻塞未及时返回", elapsed)
	}
}

func TestSessionDoReleasesCallbackOnSuccess(t *testing.T) {
	broker := newSessionBroker(t, func(conn net.Conn, _ int) error {
		if err := brokerHandshake(conn); err != nil {
			return err
		}
		for {
			channel, class, method, err := readBrokerMethod(conn)
			if err != nil {
				return nil
			}
			var args []byte
			switch {
			case class == 20 && method == 10:
				args = []byte{0, 0, 0, 0}
			case class == 20 && method == 40:
			case class == 10 && method == 50:
			default:
				return nil
			}
			if err := writeBrokerMethod(conn, channel, class, method+1, args); err != nil {
				return err
			}
			if class == 10 {
				return nil
			}
		}
	})
	factory := NewSessionFactory(broker.cfg, "test-session")

	session, err := factory.Open(context.Background())
	if err != nil {
		t.Fatalf("建立会话失败: %v", err)
	}
	t.Cleanup(func() { _ = session.CloseDeadline(time.Now()) })

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := session.Do(ctx, func(context.Context) error {
		ch, err := session.Connection().Channel()
		if err != nil {
			return err
		}
		return ch.Close()
	}); err != nil {
		t.Fatalf("正常操作不应失败: %v", err)
	}

	// 操作结束后解除回调：取消建立阶段的 context 不得中止会话。
	cancel()
	time.Sleep(20 * time.Millisecond)
	if session.Closed() {
		t.Fatal("操作正常结束后取消 context 不应中止会话")
	}
}

func TestSessionWithoutRecoveryDoesNotReconnect(t *testing.T) {
	broker := newSessionBroker(t, func(conn net.Conn, _ int) error {
		if err := brokerHandshake(conn); err != nil {
			return err
		}
		// 握手后立即断开，模拟 broker 重启。
		return nil
	})
	factory := NewSessionFactory(broker.cfg, "test-session")

	session, err := factory.Open(context.Background())
	if err != nil {
		t.Fatalf("建立会话失败: %v", err)
	}
	t.Cleanup(func() { _ = session.CloseDeadline(time.Now()) })

	limit := time.Now().Add(2 * time.Second)
	for !session.Connection().IsClosed() && time.Now().Before(limit) {
		time.Sleep(5 * time.Millisecond)
	}
	if !session.Connection().IsClosed() {
		t.Fatal("连接断开后会话应失效")
	}

	// 禁用自动恢复：不应出现第二次连接。
	time.Sleep(200 * time.Millisecond)
	if got := broker.accepted(); got != 1 {
		t.Fatalf("连接次数 = %d, want 1；worker 会话不应自动重连", got)
	}
}

func TestSessionCloseDeadlineDoesNotBlock(t *testing.T) {
	for _, expired := range []bool{false, true} {
		t.Run(map[bool]string{false: "有限预算", true: "预算已用尽"}[expired], func(t *testing.T) {
			broker := newSessionBroker(t, func(conn net.Conn, _ int) error {
				if err := brokerHandshake(conn); err != nil {
					return err
				}
				// 不响应 connection.close，验证关闭不会被握手拖住。
				_, _ = io.Copy(io.Discard, conn)
				return nil
			})
			factory := NewSessionFactory(broker.cfg, "test-session")

			session, err := factory.Open(context.Background())
			if err != nil {
				t.Fatalf("建立会话失败: %v", err)
			}

			start := time.Now()
			deadline := start.Add(50 * time.Millisecond)
			if expired {
				deadline = start.Add(-time.Second)
			}
			if err := session.CloseDeadline(deadline); err != nil {
				t.Fatalf("关闭会话失败: %v", err)
			}
			if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
				t.Fatalf("关闭耗时 %s，超出预算", elapsed)
			}
			if !session.Closed() {
				t.Fatal("关闭后会话应失效")
			}
		})
	}
}

func TestSessionAbortIsIsolated(t *testing.T) {
	broker := newSessionBroker(t, func(conn net.Conn, _ int) error {
		if err := brokerHandshake(conn); err != nil {
			return err
		}
		for {
			channel, class, method, err := readBrokerMethod(conn)
			if err != nil {
				return nil
			}
			var args []byte
			switch {
			case class == 20 && method == 10:
				args = []byte{0, 0, 0, 0}
			case class == 20 && method == 40:
			case class == 10 && method == 50:
			default:
				return nil
			}
			if err := writeBrokerMethod(conn, channel, class, method+1, args); err != nil {
				return err
			}
			if class == 10 {
				return nil
			}
		}
	})
	factory := NewSessionFactory(broker.cfg, "test-session")

	first, err := factory.Open(context.Background())
	if err != nil {
		t.Fatalf("建立第一个会话失败: %v", err)
	}
	t.Cleanup(func() { _ = first.CloseDeadline(time.Now()) })

	second, err := factory.Open(context.Background())
	if err != nil {
		t.Fatalf("建立第二个会话失败: %v", err)
	}
	t.Cleanup(func() { _ = second.CloseDeadline(time.Now()) })

	first.Abort()
	if !first.Closed() {
		t.Fatal("被中止的会话应失效")
	}
	if second.Closed() {
		t.Fatal("中止一个会话不应影响另一个会话")
	}

	// 第二个会话仍然可用。
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := second.Do(ctx, func(context.Context) error {
		ch, err := second.Connection().Channel()
		if err != nil {
			return err
		}
		return ch.Close()
	}); err != nil {
		t.Fatalf("未被中止的会话应仍可打开 channel: %v", err)
	}
}

func TestSessionDoRejectsClosedSession(t *testing.T) {
	session := &Session{dial: newDialer(time.Second)}
	session.Abort()

	err := session.Do(context.Background(), func(context.Context) error { return nil })
	if !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("已失效会话应返回 ErrSessionClosed，实际为 %v", err)
	}
}
