package rabbitmq

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
)

// stalledBroker 只接受 TCP 连接，从不完成 TLS/AMQP 握手。
// 返回监听地址与指向该地址的连接配置。
func stalledBroker(t *testing.T) (addr string, cfg config.RabbitMQConfig) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}

	var mu sync.Mutex
	var accepted []net.Conn
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			accepted = append(accepted, conn)
			mu.Unlock()
		}
	}()

	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range accepted {
			_ = conn.Close()
		}
	})

	addr = ln.Addr().String()
	return addr, config.RabbitMQConfig{
		URL: "amqp://gopulse:gopulse123456@" + addr + "/gopulse",
	}
}

func TestOpenLimitsHandshakeWait(t *testing.T) {
	_, cfg := stalledBroker(t)
	cfg.DialTimeout = 50 * time.Millisecond

	start := time.Now()
	_, err := Open(context.Background(), zap.NewNop(), cfg)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("握手无法完成时应返回错误")
	}
	// 修复前这里会一直阻塞到操作系统的 TCP 超时；修复后应贴近 DialTimeout。
	if elapsed > 10*cfg.DialTimeout {
		t.Fatalf("Open 耗时 %s，远超握手超时 %s", elapsed, cfg.DialTimeout)
	}
}

func TestOpenAbortsOnContextCancel(t *testing.T) {
	_, cfg := stalledBroker(t)
	cfg.DialTimeout = 10 * time.Second

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	_, err := Open(ctx, zap.NewNop(), cfg)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("初始化 context 取消时应返回错误")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("错误应包装 context.Canceled，实际为 %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("Open 耗时 %s，context 取消后未及时返回", elapsed)
	}
}

func TestProbeFailsWhileNotReady(t *testing.T) {
	prober := NewProber(&Connection{log: zap.NewNop()})

	if err := prober.Probe(context.Background()); err == nil {
		t.Fatal("连接不可用时探测应失败")
	}
}

func TestDialerSetsHandshakeDeadline(t *testing.T) {
	addr, _ := stalledBroker(t)
	d := newDialer(50 * time.Millisecond)
	t.Cleanup(d.abort)

	conn, err := d.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("拨号失败: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// deadline 到期后读写必须立即失败，否则握手仍可能无限等待。
	time.Sleep(80 * time.Millisecond)
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("deadline 到期后读取应失败")
	}
}

func TestDialerCannotReconnectAfterAbort(t *testing.T) {
	addr, _ := stalledBroker(t)
	d := newDialer(time.Second)
	d.abort()
	conn, err := d.Dial("tcp", addr)
	if conn != nil {
		_ = conn.Close()
		t.Fatal("取消后不应创建新连接")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("取消后拨号应失败，实际错误为 %v", err)
	}
}
