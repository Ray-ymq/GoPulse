package main

import (
	"errors"
	"strings"
	"sync"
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
