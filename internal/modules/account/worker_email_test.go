package account

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
)

func TestEmailWorkerRetryPreservesOriginalGrant(t *testing.T) {
	for _, scene := range []string{SceneLogin, ScenePasswordReset} {
		for _, action := range []string{"consumed", "attempts_exhausted", "password_changed", "redis_lost", "active"} {
			t.Run(scene+"/"+action, func(t *testing.T) {
				db := openAccountTestDB(t)
				repo := NewRepository(db)
				ctx := context.Background()
				id := insertAccountTestUser(t, db)
				a, err := repo.FindByID(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				codes, server := newTestCodeManager(t)
				cfg := config.EmailConfig{
					Secret: strings.Repeat("k", 32), CodeTTL: 10 * time.Minute,
					Worker: config.EmailWorkerConfig{RetryBackoff: time.Second, MaxRetryBackoff: time.Minute},
				}
				mailer := &fakeMailer{}
				worker, err := NewEmailWorker(repo, mailer, codes, cfg, zap.NewNop())
				if err != nil {
					t.Fatal(err)
				}
				now := time.Now().UTC().Truncate(time.Millisecond)
				worker.now = func() time.Time { return now }
				task := &EmailTask{ID: now.UnixNano(), Scene: scene, Email: *a.Email, AvailableAt: now, CreatedAt: now}
				if err := repo.EnqueueEmailTask(ctx, task); err != nil {
					t.Fatal(err)
				}
				if err := worker.handleTask(ctx, task); err != nil {
					t.Fatal(err)
				}
				code, err := decryptString(worker.codeKey, task.CodeCiphertext)
				if err != nil || mailer.sent != 1 {
					t.Fatalf("首次投递失败: %d %v", mailer.sent, err)
				}
				wrong := "000000"
				if code == wrong {
					wrong = "111111"
				}
				switch action {
				case "consumed":
					if _, err := codes.Verify(ctx, scene, task.Email, code); err != nil {
						t.Fatal(err)
					}
				case "attempts_exhausted":
					for range 5 {
						_, _ = codes.Verify(ctx, scene, task.Email, wrong)
					}
				case "password_changed":
					if _, err := codes.Verify(ctx, scene, task.Email, code); err != nil {
						t.Fatal(err)
					}
					if err := repo.UpdatePasswordIfVersion(ctx, id, "reset", 0, now); err != nil {
						t.Fatal(err)
					}
				case "redis_lost":
					server.FlushAll()
				case "active":
					_, _ = codes.Verify(ctx, scene, task.Email, wrong)
				}
				// 模拟邮件已发送，但任务完成状态未保存，worker 重新读取持久化任务。
				retry := &EmailTask{ID: task.ID, Scene: scene, Email: task.Email}
				if err := db.QueryRow(`SELECT code_ciphertext, code_expires_at, user_id, auth_version
					FROM email_tasks WHERE id = ?`, task.ID).
					Scan(&retry.CodeCiphertext, &retry.CodeExpiresAt, &retry.UserID, &retry.AuthVersion); err != nil {
					t.Fatal(err)
				}
				if retry.UserID == nil || *retry.UserID != id || retry.AuthVersion == nil || *retry.AuthVersion != 0 {
					t.Fatalf("任务未保留首次账号版本: %+v", retry)
				}
				now = now.Add(time.Minute)
				server.FastForward(time.Minute)
				if err := worker.handleTask(ctx, retry); err != nil {
					t.Fatal(err)
				}
				if action == "active" {
					if mailer.sent != 2 {
						t.Fatalf("有效验证码应允许重新投递: %d", mailer.sent)
					}
					key := emailCodeKey(scene, codes.EmailDigest(task.Email))
					if server.HGet(key, "attempts") != "1" || server.TTL(key) != 9*time.Minute {
						t.Fatal("重试改变了失败次数或有效期")
					}
					subject, err := codes.Verify(ctx, scene, task.Email, code)
					if err != nil || subject.AuthVersion != 0 {
						t.Fatalf("重试改变了账号版本: %+v %v", subject, err)
					}
				} else {
					if mailer.sent != 1 {
						t.Fatalf("失效任务不应继续发送: %d", mailer.sent)
					}
					if _, err := codes.Verify(ctx, scene, task.Email, code); !errors.Is(err, ErrInvalidCode) {
						t.Fatalf("重试恢复了旧验证码: %v", err)
					}
				}
			})
		}
	}
}

func TestSaveEmailTaskCodePreservesFirstSnapshot(t *testing.T) {
	db := openAccountTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	id := insertAccountTestUser(t, db)
	now := time.Now().UTC().Truncate(time.Millisecond)
	expires := now.Add(10 * time.Minute)
	task := &EmailTask{ID: now.UnixNano(), Scene: SceneLogin, Email: "snapshot@example.com",
		UserID: &id, AuthVersion: ptrUint64(3), AvailableAt: now, CreatedAt: now}
	if err := repo.EnqueueEmailTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	task.CodeCiphertext, task.CodeExpiresAt = []byte("first"), &expires
	if err := repo.SaveEmailTaskCode(ctx, task); err != nil {
		t.Fatal(err)
	}
	later := expires.Add(time.Hour)
	task.CodeCiphertext, task.CodeExpiresAt, task.AuthVersion = []byte("replacement"), &later, ptrUint64(4)
	if err := repo.SaveEmailTaskCode(ctx, task); err != nil {
		t.Fatal(err)
	}
	if string(task.CodeCiphertext) != "first" || !task.CodeExpiresAt.Equal(expires) || *task.AuthVersion != 3 {
		t.Fatalf("首次快照被覆盖: %+v", task)
	}
}
