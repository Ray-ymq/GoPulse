package rabbitmq

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
)

func TestCloseDeadlineInterruptsRecoveryHandshake(t *testing.T) {
	first := make(chan net.Conn, 1)
	second := make(chan struct{})
	secondClosed := make(chan struct{})
	cfg := testBroker(t, func(conn net.Conn, attempt int) error {
		if attempt == 0 {
			if err := brokerHandshake(conn); err != nil {
				return err
			}
			first <- conn
		} else {
			// 收到协议头后，客户端已完成 TCP 拨号并进入 AMQP 握手。
			var header [8]byte
			if _, err := io.ReadFull(conn, header[:]); err != nil {
				return err
			}
			close(second)
			defer close(secondClosed)
		}
		// 第二次不返回 connection.start，使 AMQP 握手持续等待。
		_, _ = io.Copy(io.Discard, conn)
		return nil
	})
	c, err := Open(context.Background(), zap.NewNop(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.CloseDeadline(time.Now()) })
	(<-first).Close()
	select {
	case <-second:
	case <-time.After(8 * time.Second):
		t.Fatal("重连未开始")
	}

	start := time.Now()
	_ = c.CloseDeadline(start.Add(50 * time.Millisecond))
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("关闭未中止重连握手，耗时 %s", elapsed)
	}
	if c.Ready() {
		t.Fatal("关闭后连接不应可用")
	}
	select {
	case <-secondClosed:
	case <-time.After(time.Second):
		t.Fatal("关闭后重连 socket 仍未释放")
	}
}

func TestRecoverySurvivesInitializationContextCancel(t *testing.T) {
	first := make(chan net.Conn, 1)
	cfg := testBroker(t, func(conn net.Conn, attempt int) error {
		if err := brokerHandshake(conn); err != nil {
			return err
		}
		if attempt == 0 {
			first <- conn
		}
		// 为临时 channel 探测和正常关闭返回确认帧。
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
				return fmt.Errorf("未预期的 AMQP 方法 %d/%d", class, method)
			}
			if err := writeBrokerMethod(conn, channel, class, method+1, args); err != nil {
				return err
			}
			if class == 10 {
				return nil
			}
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := Open(ctx, zap.NewNop(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.CloseDeadline(time.Now()) })
	cancel()
	(<-first).Close()

	limit := time.Now().Add(time.Second)
	for c.Ready() && time.Now().Before(limit) {
		time.Sleep(time.Millisecond)
	}
	if c.Ready() {
		t.Fatal("未检测到断线")
	}
	limit = time.Now().Add(8 * time.Second)
	for !c.Ready() && time.Now().Before(limit) {
		time.Sleep(10 * time.Millisecond)
	}
	if !c.Ready() {
		t.Fatal("初始化 context 取消后，连接未能恢复")
	}
	if err := NewProber(c).Probe(context.Background()); err != nil {
		t.Fatalf("恢复后的连接探测失败: %v", err)
	}
	if err := c.CloseDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("正常关闭失败: %v", err)
	}
}

func TestCloseDeadlineWithoutAcknowledgement(t *testing.T) {
	for _, expired := range []bool{false, true} {
		t.Run(fmt.Sprintf("expired=%t", expired), func(t *testing.T) {
			cfg := testBroker(t, func(conn net.Conn, _ int) error {
				if err := brokerHandshake(conn); err != nil {
					return err
				}
				_, _ = io.Copy(io.Discard, conn)
				return nil
			})
			c, err := Open(context.Background(), zap.NewNop(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.CloseDeadline(time.Now()) })
			start := time.Now()
			deadline := start.Add(50 * time.Millisecond)
			if expired {
				deadline = start.Add(-time.Second)
			}
			_ = c.CloseDeadline(deadline)
			if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
				t.Fatalf("未收到关闭确认时超出关闭预算，耗时 %s", elapsed)
			}
		})
	}
}

// testBroker 只实现测试所需的 AMQP 方法，不依赖外部 RabbitMQ 服务。
func testBroker(t *testing.T, serve func(net.Conn, int) error) config.RabbitMQConfig {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var conns []net.Conn
	var workers sync.WaitGroup
	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		for attempt := 0; ; attempt++ {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conns = append(conns, conn)
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
				if err := serve(conn, attempt); err != nil {
					t.Errorf("测试 broker 失败: %v", err)
				}
			}()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-accepted
		for _, conn := range conns {
			_ = conn.Close()
		}
		workers.Wait()
	})
	return config.RabbitMQConfig{
		URL: "amqp://guest:guest@" + ln.Addr().String() + "/", DialTimeout: 3 * time.Second,
	}
}

func brokerHandshake(conn net.Conn) error {
	var header [8]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		return err
	}
	// connection.start：AMQP 0.9、空属性表、PLAIN 认证和 en_US locale。
	start := []byte{0, 9, 0, 0, 0, 0, 0, 0, 0, 5, 'P', 'L', 'A', 'I', 'N', 0, 0, 0, 5, 'e', 'n', '_', 'U', 'S'}
	if err := writeBrokerMethod(conn, 0, 10, 10, start); err != nil {
		return err
	}
	if _, _, _, err := readBrokerMethod(conn); err != nil {
		return err
	}
	// connection.tune：channel_max=0、frame_max=131072、heartbeat=0。
	if err := writeBrokerMethod(conn, 0, 10, 30, []byte{0, 0, 0, 2, 0, 0, 0, 0}); err != nil {
		return err
	}
	for i := 0; i < 2; i++ {
		if _, _, _, err := readBrokerMethod(conn); err != nil {
			return err
		}
	}
	return writeBrokerMethod(conn, 0, 10, 41, []byte{0})
}

func writeBrokerMethod(conn net.Conn, channel, class, method uint16, args []byte) error {
	frame := make([]byte, 12+len(args))
	frame[0] = 1
	binary.BigEndian.PutUint16(frame[1:3], channel)
	binary.BigEndian.PutUint32(frame[3:7], uint32(4+len(args)))
	binary.BigEndian.PutUint16(frame[7:9], class)
	binary.BigEndian.PutUint16(frame[9:11], method)
	copy(frame[11:], args)
	frame[len(frame)-1] = 0xce
	_, err := conn.Write(frame)
	return err
}

func readBrokerMethod(conn net.Conn) (channel, class, method uint16, err error) {
	var header [7]byte
	if _, err = io.ReadFull(conn, header[:]); err != nil {
		return
	}
	size := binary.BigEndian.Uint32(header[3:7])
	if header[0] != 1 || size < 4 || size > 1<<20 {
		err = fmt.Errorf("未预期的 AMQP 帧: %v", header)
		return
	}
	payload := make([]byte, size+1)
	if _, err = io.ReadFull(conn, payload); err != nil {
		return
	}
	return binary.BigEndian.Uint16(header[1:3]), binary.BigEndian.Uint16(payload[:2]), binary.BigEndian.Uint16(payload[2:4]), nil
}
