package account

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.uber.org/zap"

	"gopulse/internal/config"
	"gopulse/internal/modules/user"
)

// EmailWorker 领取并处理邮件任务。
type EmailWorker struct {
	repo    *Repository
	mailer  Mailer
	codes   *CodeManager
	cfg     config.EmailConfig
	log     *zap.Logger
	now     func() time.Time
	codeKey []byte
}

// NewEmailWorker 创建邮件任务 worker。
func NewEmailWorker(repo *Repository, mailer Mailer, codes *CodeManager, cfg config.EmailConfig, log *zap.Logger) (*EmailWorker, error) {
	if repo == nil || mailer == nil || codes == nil || log == nil {
		return nil, fmt.Errorf("邮件 worker 依赖不完整")
	}
	key, err := deriveKey([]byte(cfg.Secret), "gopulse/email-code-aead/v1", 32)
	if err != nil {
		return nil, err
	}
	return &EmailWorker{repo: repo, mailer: mailer, codes: codes, cfg: cfg, log: log, now: time.Now, codeKey: key}, nil
}

func (w *EmailWorker) nowTime() time.Time { return w.now().UTC().Truncate(time.Millisecond) }

// Run 持续处理邮件任务直到 ctx 取消。
func (w *EmailWorker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.cfg.Worker.Interval)
	defer ticker.Stop()
	var lastPurge time.Time
	for {
		w.processBatch(ctx)
		now := w.now()
		if now.Sub(lastPurge) >= time.Hour {
			lastPurge = now
			if err := w.repo.PurgeEmailTasks(ctx, now.Add(-w.cfg.Worker.Retention)); err != nil {
				w.log.Warn("清理邮件任务失败", zap.Error(err))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *EmailWorker) processBatch(ctx context.Context) {
	for i := 0; i < w.cfg.Worker.BatchSize; i++ {
		if ctx.Err() != nil {
			return
		}
		processed, err := w.processOne(ctx)
		if err != nil {
			w.log.Warn("处理邮件任务失败", zap.Error(err))
		}
		if !processed || err != nil {
			return
		}
	}
}

func (w *EmailWorker) processOne(ctx context.Context) (bool, error) {
	now := w.nowTime()
	lease := 30 * time.Second
	if w.cfg.SMTP.Timeout > lease/2 {
		lease = w.cfg.SMTP.Timeout * 2
	}
	task, err := w.repo.ClaimEmailTask(ctx, now, lease)
	if err != nil {
		return false, err
	}
	if task == nil {
		return false, nil
	}
	if err := w.handleTask(ctx, task); err != nil {
		w.log.Warn("邮件任务处理异常",
			zap.Int64("task_id", task.ID),
			zap.String("scene", task.Scene),
			zap.Error(err),
		)
		if reschedErr := w.repo.RescheduleEmailTask(ctx, task.ID, w.nextAttempt(now, task.Attempts)); reschedErr != nil {
			w.log.Warn("邮件任务重新排队失败", zap.Int64("task_id", task.ID), zap.Error(reschedErr))
		}
	}
	return true, nil
}

func (w *EmailWorker) nextAttempt(now time.Time, attempts int) time.Time {
	backoff := w.cfg.Worker.RetryBackoff
	for i := 1; i < attempts && backoff < w.cfg.Worker.MaxRetryBackoff; i++ {
		backoff *= 2
	}
	if backoff > w.cfg.Worker.MaxRetryBackoff {
		backoff = w.cfg.Worker.MaxRetryBackoff
	}
	return now.Add(backoff)
}

func (w *EmailWorker) resolveTarget(ctx context.Context, task *EmailTask) (int64, uint64, bool, error) {
	switch task.Scene {
	case SceneLogin, ScenePasswordReset:
		a, err := w.repo.FindByVerifiedEmail(ctx, task.Email)
		if errors.Is(err, ErrNotFound) {
			return 0, 0, false, nil
		}
		if err != nil {
			return 0, 0, false, err
		}
		if a.Status != user.StatusActive {
			return 0, 0, false, nil
		}
		if len(task.CodeCiphertext) > 0 && (task.UserID == nil || task.AuthVersion == nil ||
			a.ID != *task.UserID || a.AuthVersion != *task.AuthVersion) {
			return 0, 0, false, nil
		}
		return a.ID, a.AuthVersion, true, nil
	case SceneEmailBind, SceneAccountDelete:
		if task.UserID == nil || task.AuthVersion == nil {
			return 0, 0, false, nil
		}
		a, err := w.repo.FindByID(ctx, *task.UserID)
		if errors.Is(err, ErrNotFound) {
			return 0, 0, false, nil
		}
		if err != nil {
			return 0, 0, false, err
		}
		if a.Status != user.StatusActive || a.AuthVersion != *task.AuthVersion {
			return 0, 0, false, nil
		}
		if task.Scene == SceneEmailBind {
			if a.Email != nil && *a.Email == task.Email {
				return 0, 0, false, nil
			}
		} else {
			if a.PasswordHash != "" || a.Email == nil || *a.Email != task.Email {
				return 0, 0, false, nil
			}
		}
		return a.ID, a.AuthVersion, true, nil
	default:
		return 0, 0, false, nil
	}
}

func (w *EmailWorker) handleTask(ctx context.Context, task *EmailTask) error {
	now := w.nowTime()
	targetID, targetVersion, eligible, err := w.resolveTarget(ctx, task)
	if err != nil {
		return err
	}
	if !eligible {
		return w.repo.FinishEmailTask(ctx, task.ID, 4, now)
	}
	if len(task.CodeCiphertext) == 0 {
		code, err := GenerateCode()
		if err != nil {
			return err
		}
		expires := now.Add(w.cfg.CodeTTL)
		ciphertext, err := encryptString(w.codeKey, code)
		if err != nil {
			return err
		}
		if err := w.codes.PrepareTask(ctx, task.ID, sha256Hex(string(ciphertext)), w.cfg.CodeTTL); err != nil {
			return err
		}
		task.CodeCiphertext = ciphertext
		task.CodeExpiresAt = &expires
		task.UserID = &targetID
		task.AuthVersion = &targetVersion
		if err := w.repo.SaveEmailTaskCode(ctx, task); err != nil {
			return err
		}
	}
	if task.CodeExpiresAt == nil || !now.Before(*task.CodeExpiresAt) || task.UserID == nil || task.AuthVersion == nil {
		return w.repo.FinishEmailTask(ctx, task.ID, 3, now)
	}
	code, err := decryptString(w.codeKey, task.CodeCiphertext)
	if err != nil {
		return w.repo.FinishEmailTask(ctx, task.ID, 3, now)
	}
	remaining := task.CodeExpiresAt.Sub(now)
	if remaining <= 0 {
		return w.repo.FinishEmailTask(ctx, task.ID, 3, now)
	}
	active, err := w.codes.IssueForTask(ctx, task.ID, task.Scene, task.Email, *task.UserID, *task.AuthVersion,
		code, sha256Hex(string(task.CodeCiphertext)), remaining)
	if err != nil {
		return err
	}
	if !active {
		return w.repo.FinishEmailTask(ctx, task.ID, 4, now)
	}
	subject, body := renderEmail(task.Scene, code, w.cfg.CodeTTL)
	if err := w.mailer.Send(ctx, task.Email, subject, body); err != nil {
		if !now.Before(*task.CodeExpiresAt) {
			_ = w.repo.FinishEmailTask(ctx, task.ID, 3, now)
			return nil
		}
		w.log.Warn("发送验证码邮件失败",
			zap.Int64("task_id", task.ID),
			zap.String("scene", task.Scene),
			zap.Int("attempts", task.Attempts),
		)
		return w.repo.RescheduleEmailTask(ctx, task.ID, w.nextAttempt(now, task.Attempts))
	}
	return w.repo.FinishEmailTask(ctx, task.ID, 2, now)
}

func renderEmail(scene, code string, ttl time.Duration) (string, string) {
	minutes := int(ttl / time.Minute)
	if minutes <= 0 {
		minutes = 1
	}
	var title string
	switch scene {
	case SceneLogin:
		title = "GoPulse 登录验证码"
	case ScenePasswordReset:
		title = "GoPulse 找回密码验证码"
	case SceneEmailBind:
		title = "GoPulse 邮箱验证码"
	case SceneAccountDelete:
		title = "GoPulse 注销账号验证码"
	default:
		title = "GoPulse 验证码"
	}
	body := fmt.Sprintf("你的 GoPulse 验证码是：%s\n\n验证码在 %d 分钟内有效，仅可使用一次。\n如果这不是你本人的操作，请忽略本邮件。\n", code, minutes)
	return title, body
}
