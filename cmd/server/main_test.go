package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"
)

func TestReleaserClosesInReverseOrderOnce(t *testing.T) {
	var mu sync.Mutex
	var order []string

	release := newReleaser(zap.NewNop(), time.Second)
	for _, name := range []string{"MySQL", "Redis", "RabbitMQ"} {
		release.add(name, func(time.Time) error {
			mu.Lock()
			defer mu.Unlock()
			order = append(order, name)
			return nil
		})
	}

	release.closeAll()
	release.closeAll() // 重复调用不应再次释放

	if got, want := strings.Join(order, ","), "RabbitMQ,Redis,MySQL"; got != want {
		t.Fatalf("释放顺序 = %s, want %s", got, want)
	}
}

func TestReleaserSharesDeadline(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	release := newReleaser(zap.NewNop(), time.Second)
	release.setDeadline(deadline)

	var got time.Time
	release.add("RabbitMQ", func(d time.Time) error {
		got = d
		return nil
	})
	release.closeAll()

	if !got.Equal(deadline) {
		t.Fatalf("清理截止时间 = %s, want %s", got, deadline)
	}
}

func TestReleaserContinuesAfterFailure(t *testing.T) {
	var mu sync.Mutex
	var closed []string

	release := newReleaser(zap.NewNop(), time.Second)
	release.add("MySQL", func(time.Time) error {
		mu.Lock()
		defer mu.Unlock()
		closed = append(closed, "MySQL")
		return nil
	})
	release.add("RabbitMQ", func(time.Time) error {
		mu.Lock()
		defer mu.Unlock()
		closed = append(closed, "RabbitMQ")
		return errors.New("close timeout")
	})

	release.closeAll()

	if got, want := strings.Join(closed, ","), "RabbitMQ,MySQL"; got != want {
		t.Fatalf("释放顺序 = %s, want %s", got, want)
	}
}

func TestWorkersStopCancelsAndWaits(t *testing.T) {
	var started atomic.Bool
	finished := make(chan string, 2)

	background := newWorkers(zap.NewNop(), time.Second)
	background.start(context.Background(),
		namedWorker{name: "relay", run: func(ctx context.Context) {
			started.Store(true)
			<-ctx.Done()
			finished <- "relay"
		}},
		namedWorker{name: "consumer", run: func(ctx context.Context) {
			<-ctx.Done()
			finished <- "consumer"
		}},
	)

	limit := time.Now().Add(time.Second)
	for !started.Load() && time.Now().Before(limit) {
		time.Sleep(time.Millisecond)
	}

	background.stop()
	background.stop() // 重复调用不应阻塞

	if len(finished) != 2 {
		t.Fatalf("停止后应等待全部任务返回，实际完成 %d 个", len(finished))
	}
}

func TestWorkersStopRespectsDeadline(t *testing.T) {
	blocked := make(chan struct{})
	background := newWorkers(zap.NewNop(), time.Minute)
	background.setDeadline(time.Now().Add(50 * time.Millisecond))
	background.start(context.Background(), namedWorker{
		name: "blocked",
		// 故意忽略 ctx，模拟阻塞在不可中断的调用中。
		run: func(context.Context) { <-blocked },
	})

	start := time.Now()
	background.stop()
	elapsed := time.Since(start)
	close(blocked)

	if elapsed > time.Second {
		t.Fatalf("停止耗时 %s，未受共享截止时间限制", elapsed)
	}
}

func TestWorkersStopWithoutStart(t *testing.T) {
	background := newWorkers(zap.NewNop(), time.Second)
	background.stop() // 未启动时不应 panic 或阻塞
}

func TestWorkersShareDeadline(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	background := newWorkers(zap.NewNop(), time.Second)
	background.setDeadline(deadline)
	background.start(context.Background(), namedWorker{name: "relay", run: func(ctx context.Context) {
		<-ctx.Done()
	}})

	start := time.Now()
	background.stop()
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("停止耗时 %s，未使用共享截止时间", elapsed)
	}

	background.mu.Lock()
	defer background.mu.Unlock()
	if !background.deadline.Equal(deadline) {
		t.Fatalf("截止时间 = %s, want %s", background.deadline, deadline)
	}
}
