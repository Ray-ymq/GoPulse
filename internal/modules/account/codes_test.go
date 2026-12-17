package account

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestCodeManager(t *testing.T) (*CodeManager, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	manager, err := NewCodeManager(client, []byte(strings.Repeat("k", 32)), 10*time.Minute, time.Minute, 5)
	if err != nil {
		t.Fatalf("创建验证码组件失败: %v", err)
	}
	return manager, server
}

func TestCodeIssueVerifyAndSingleUse(t *testing.T) {
	manager, server := newTestCodeManager(t)
	ctx := context.Background()
	if err := manager.Issue(ctx, SceneLogin, "user@example.com", 42, 3, "123456"); err != nil {
		t.Fatalf("写入验证码失败: %v", err)
	}
	if _, err := manager.Verify(ctx, ScenePasswordReset, "user@example.com", "123456"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("跨场景应无效，实际为 %v", err)
	}
	subject, err := manager.Verify(ctx, SceneLogin, "user@example.com", "123456")
	if err != nil {
		t.Fatalf("校验失败: %v", err)
	}
	if subject.UserID != 42 || subject.AuthVersion != 3 {
		t.Errorf("subject = %+v", subject)
	}
	if _, err := manager.Verify(ctx, SceneLogin, "user@example.com", "123456"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("重复使用应无效，实际为 %v", err)
	}
	if server.Exists("email:code:login:" + manager.EmailDigest("user@example.com")) {
		t.Fatal("验证码成功后应删除 Key")
	}
}

func TestCodeAttemptsAreBounded(t *testing.T) {
	manager, _ := newTestCodeManager(t)
	ctx := context.Background()
	if err := manager.Issue(ctx, SceneLogin, "a@example.com", 1, 0, "111111"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := manager.Verify(ctx, SceneLogin, "a@example.com", "000000"); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("错误验证码应返回 ErrInvalidCode: %v", err)
		}
	}
	if _, err := manager.Verify(ctx, SceneLogin, "a@example.com", "111111"); !errors.Is(err, ErrInvalidCode) {
		t.Fatal("达到上限后正确验证码也应失效")
	}
}

func TestCodeCooldown(t *testing.T) {
	manager, server := newTestCodeManager(t)
	ctx := context.Background()
	ok, _, err := manager.AcquireCooldown(ctx, SceneLogin, "a@example.com")
	if err != nil || !ok {
		t.Fatalf("首次冷却获取失败: ok=%v err=%v", ok, err)
	}
	ok, retry, err := manager.AcquireCooldown(ctx, SceneLogin, "a@example.com")
	if err != nil || ok || retry <= 0 {
		t.Fatalf("重复冷却应被拒绝: ok=%v retry=%v err=%v", ok, retry, err)
	}
	server.FastForward(time.Minute + time.Second)
	ok, _, err = manager.AcquireCooldown(ctx, SceneLogin, "a@example.com")
	if err != nil || !ok {
		t.Fatalf("冷却到期后应可再次获取: ok=%v err=%v", ok, err)
	}
}

func TestTaskCodeRetryPreservesAttemptsVersionAndExpiry(t *testing.T) {
	m, server := newTestCodeManager(t)
	ctx := context.Background()
	const email = "retry@example.com"
	if err := m.PrepareTask(ctx, 1, "snapshot", 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	active, err := m.IssueForTask(ctx, 1, SceneLogin, email, 42, 3, "123456", "snapshot", 10*time.Minute)
	if err != nil || !active {
		t.Fatalf("首次签发失败: %v %v", active, err)
	}
	if _, err := m.Verify(ctx, SceneLogin, email, "000000"); !errors.Is(err, ErrInvalidCode) {
		t.Fatal(err)
	}
	server.FastForward(time.Minute)
	active, err = m.IssueForTask(ctx, 1, SceneLogin, email, 42, 99, "123456", "snapshot", 10*time.Minute)
	if err != nil || !active {
		t.Fatalf("重试失败: %v %v", active, err)
	}
	key := emailCodeKey(SceneLogin, m.EmailDigest(email))
	if attempts := server.HGet(key, "attempts"); attempts != "1" {
		t.Fatalf("重试重置了失败次数: %s", attempts)
	}
	if ttl := server.TTL(key); ttl != 9*time.Minute {
		t.Fatalf("重试延长了有效期: %v", ttl)
	}
	subject, err := m.Verify(ctx, SceneLogin, email, "123456")
	if err != nil || subject.AuthVersion != 3 {
		t.Fatalf("首次版本未保留: %+v %v", subject, err)
	}
}

func TestTaskCodeRetryCannotReactivateCode(t *testing.T) {
	for _, action := range []string{"consumed", "attempts_exhausted", "replaced", "redis_lost"} {
		t.Run(action, func(t *testing.T) {
			m, server := newTestCodeManager(t)
			ctx := context.Background()
			const email = "retry@example.com"
			if err := m.PrepareTask(ctx, 1, "snapshot", 10*time.Minute); err != nil {
				t.Fatal(err)
			}
			if active, err := m.IssueForTask(ctx, 1, ScenePasswordReset, email, 42, 3, "123456", "snapshot", 10*time.Minute); err != nil || !active {
				t.Fatalf("首次签发失败: %v %v", active, err)
			}
			switch action {
			case "consumed":
				if _, err := m.Verify(ctx, ScenePasswordReset, email, "123456"); err != nil {
					t.Fatal(err)
				}
			case "attempts_exhausted":
				for range 5 {
					_, _ = m.Verify(ctx, ScenePasswordReset, email, "000000")
				}
			case "replaced":
				if err := m.PrepareTask(ctx, 2, "new-snapshot", 10*time.Minute); err != nil {
					t.Fatal(err)
				}
				if active, err := m.IssueForTask(ctx, 2, ScenePasswordReset, email, 42, 3, "654321", "new-snapshot", 10*time.Minute); err != nil || !active {
					t.Fatalf("新任务签发失败: %v %v", active, err)
				}
			case "redis_lost":
				server.FlushAll()
			}
			if active, err := m.IssueForTask(ctx, 1, ScenePasswordReset, email, 42, 4, "123456", "snapshot", 10*time.Minute); err != nil || active {
				t.Fatalf("旧任务不得重新签发: %v %v", active, err)
			}
			if _, err := m.Verify(ctx, ScenePasswordReset, email, "123456"); !errors.Is(err, ErrInvalidCode) {
				t.Fatalf("旧验证码应无效: %v", err)
			}
			if action == "replaced" {
				if _, err := m.Verify(ctx, ScenePasswordReset, email, "654321"); err != nil {
					t.Fatalf("重试不得覆盖新验证码: %v", err)
				}
			}
		})
	}
}

func TestTaskCodeRequiresPreparedMarker(t *testing.T) {
	m, _ := newTestCodeManager(t)
	active, err := m.IssueForTask(context.Background(), 1, SceneLogin, "a@example.com", 1, 0, "123456", "snapshot", time.Minute)
	if err != nil || active {
		t.Fatalf("缺少签发标记时不得恢复验证码: %v %v", active, err)
	}
}

func TestTaskCodeRejectsPreparedMarkerForDifferentSnapshot(t *testing.T) {
	m, _ := newTestCodeManager(t)
	ctx := context.Background()
	if err := m.PrepareTask(ctx, 1, "stale-worker-snapshot", time.Minute); err != nil {
		t.Fatal(err)
	}
	active, err := m.IssueForTask(ctx, 1, SceneLogin, "a@example.com", 1, 0, "123456", "persisted-snapshot", time.Minute)
	if err != nil || active {
		t.Fatalf("其他快照的标记不得激活已保存验证码: %v %v", active, err)
	}
}
