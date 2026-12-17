package account

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestQR(t *testing.T) *QRManager {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return NewQRManager(client, 2*time.Minute)
}

func TestQRStateMachine(t *testing.T) {
	manager := newTestQR(t)
	ctx := context.Background()
	created, err := manager.Create(ctx, "127.0.0.x", "ua")
	if err != nil {
		t.Fatal(err)
	}
	result, err := manager.Poll(ctx, created.ID, created.PollToken)
	if err != nil || result.Status != "pending" {
		t.Fatalf("pending 轮询 = %+v, %v", result, err)
	}
	if _, _, _, err := manager.Scan(ctx, created.ID, "wrong", 1, 0); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("错误扫描凭证应无效: %v", err)
	}
	if _, _, _, err := manager.Scan(ctx, created.ID, created.ScanToken, 1, 0); err != nil {
		t.Fatalf("扫码失败: %v", err)
	}
	if _, _, _, err := manager.Scan(ctx, created.ID, created.ScanToken, 2, 0); !errors.Is(err, ErrTicketConflict) {
		t.Fatalf("第二个扫码者应冲突: %v", err)
	}
	if err := manager.Confirm(ctx, created.ID, created.ScanToken, 2, 0, "confirm"); !errors.Is(err, ErrTicketConflict) {
		t.Fatalf("其他账号确认应冲突: %v", err)
	}
	if err := manager.Confirm(ctx, created.ID, created.ScanToken, 1, 0, "confirm"); err != nil {
		t.Fatalf("确认失败: %v", err)
	}
	result, err = manager.Poll(ctx, created.ID, created.PollToken)
	if err != nil || result.Status != "confirmed" || result.UserID != 1 {
		t.Fatalf("确认轮询 = %+v, %v", result, err)
	}
	if _, err := manager.Poll(ctx, created.ID, created.PollToken); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("票据消费后应无效: %v", err)
	}
}

func TestQRWrongPollTokenIsInvalid(t *testing.T) {
	manager := newTestQR(t)
	ctx := context.Background()
	created, err := manager.Create(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Poll(ctx, created.ID, "wrong"); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("错误轮询凭证应无效: %v", err)
	}
	if err := manager.Cancel(ctx, created.ID, created.PollToken); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Poll(ctx, created.ID, created.PollToken); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("取消后应无效: %v", err)
	}
}

func TestQRDeny(t *testing.T) {
	manager := newTestQR(t)
	ctx := context.Background()
	created, _ := manager.Create(ctx, "", "")
	if _, _, _, err := manager.Scan(ctx, created.ID, created.ScanToken, 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := manager.Confirm(ctx, created.ID, created.ScanToken, 1, 0, "deny"); err != nil {
		t.Fatal(err)
	}
	result, err := manager.Poll(ctx, created.ID, created.PollToken)
	if err != nil || result.Status != "denied" {
		t.Fatalf("拒绝结果 = %+v, %v", result, err)
	}
}
