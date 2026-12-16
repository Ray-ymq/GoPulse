package health

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeProber struct {
	name  string
	err   error
	delay time.Duration
}

func (f fakeProber) Name() string { return f.name }

func (f fakeProber) Probe(ctx context.Context) error {
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return f.err
}

func TestCheckAllOK(t *testing.T) {
	checker := NewChecker(time.Second, fakeProber{name: "mysql"}, fakeProber{name: "redis"})
	report := checker.Check(context.Background())

	if report.Status != StatusOK {
		t.Fatalf("整体状态 = %s, want ok", report.Status)
	}
	if len(report.Checks) != 2 {
		t.Fatalf("探测项数量 = %d, want 2", len(report.Checks))
	}
	for name, check := range report.Checks {
		if check.Status != StatusOK {
			t.Errorf("%s 状态 = %s, want ok", name, check.Status)
		}
		if check.LatencyMS < 0 {
			t.Errorf("%s 耗时为负: %d", name, check.LatencyMS)
		}
	}
}

func TestCheckReportsFailure(t *testing.T) {
	checker := NewChecker(time.Second,
		fakeProber{name: "mysql"},
		fakeProber{name: "redis", err: errors.New("connection refused")},
	)
	report := checker.Check(context.Background())

	if report.Status != StatusFail {
		t.Fatalf("整体状态 = %s, want fail", report.Status)
	}
	if got := report.Checks["redis"].Error; got != "connection refused" {
		t.Errorf("redis 错误信息 = %q", got)
	}
	if report.Checks["mysql"].Status != StatusOK {
		t.Error("mysql 应保持 ok")
	}
}

func TestCheckTimeout(t *testing.T) {
	checker := NewChecker(20*time.Millisecond, fakeProber{name: "slow", delay: time.Second})
	report := checker.Check(context.Background())

	if report.Status != StatusFail {
		t.Fatalf("整体状态 = %s, want fail", report.Status)
	}
	if report.Checks["slow"].Error == "" {
		t.Error("超时应记录错误信息")
	}
}
