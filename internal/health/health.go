// Package health 聚合各依赖的存活探测结果。
package health

import (
	"context"
	"sync"
	"time"
)

// Status 是探测结果状态。
type Status string

const (
	// StatusOK 表示依赖可用。
	StatusOK Status = "ok"
	// StatusFail 表示依赖不可用。
	StatusFail Status = "fail"
)

// Check 是单个依赖的探测结果。
type Check struct {
	Status    Status `json:"status"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

// Report 是一次完整探测的结果。
type Report struct {
	Status Status           `json:"status"`
	Checks map[string]Check `json:"checks"`
}

// Prober 是可被探测的依赖。
type Prober interface {
	Name() string
	Probe(ctx context.Context) error
}

// Checker 并发探测所有依赖，并以统一超时兜底。
type Checker struct {
	timeout time.Duration
	probers []Prober
}

// NewChecker 创建依赖探测器。
func NewChecker(timeout time.Duration, probers ...Prober) *Checker {
	return &Checker{timeout: timeout, probers: probers}
}

// Check 并发执行全部探测。任一依赖失败则整体状态为 fail。
func (c *Checker) Check(ctx context.Context) Report {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	checks := make(map[string]Check, len(c.probers))
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, prober := range c.probers {
		wg.Add(1)
		go func(p Prober) {
			defer wg.Done()

			start := time.Now()
			result := Check{Status: StatusOK}
			done := make(chan error, 1)
			go func() { done <- p.Probe(ctx) }()

			select {
			case err := <-done:
				if err != nil {
					result.Status = StatusFail
					result.Error = err.Error()
				}
			case <-ctx.Done():
				result.Status = StatusFail
				result.Error = ctx.Err().Error()
			}
			result.LatencyMS = time.Since(start).Milliseconds()

			mu.Lock()
			checks[p.Name()] = result
			mu.Unlock()
		}(prober)
	}

	wg.Wait()

	report := Report{Status: StatusOK, Checks: checks}
	for _, check := range checks {
		if check.Status != StatusOK {
			report.Status = StatusFail
			break
		}
	}
	return report
}
