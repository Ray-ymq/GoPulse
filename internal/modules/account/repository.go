package account

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	driver "github.com/go-sql-driver/mysql"

	"gopulse/internal/modules/user"
)

const erDupEntry = 1062

const accountColumns = "id, username, password_hash, auth_version, nickname, avatar_url, bio, email, email_verified_at, status, created_at, updated_at, deleted_at"

// Repository 读写账号扩展相关的 MySQL 表。
type Repository struct {
	db *sql.DB
}

// NewRepository 创建扩展账号仓储。
func NewRepository(db *sql.DB) *Repository { return &Repository{db: db} }

func scanAccount(row interface{ Scan(...any) error }) (*Account, error) {
	var (
		a        Account
		email    sql.NullString
		verified sql.NullTime
		deleted  sql.NullTime
		status   uint8
	)
	err := row.Scan(
		&a.ID, &a.Username, &a.PasswordHash, &a.AuthVersion, &a.Nickname,
		&a.AvatarURL, &a.Bio, &email, &verified, &status, &a.CreatedAt, &a.UpdatedAt, &deleted,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, user.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("读取账号: %w", err)
	}
	if email.Valid {
		value := email.String
		a.Email = &value
	}
	if verified.Valid {
		value := verified.Time
		a.EmailVerifiedAt = &value
	}
	if deleted.Valid {
		value := deleted.Time
		a.DeletedAt = &value
	}
	a.Status = user.Status(status)
	return &a, nil
}

func (r *Repository) FindByID(ctx context.Context, id int64) (*Account, error) {
	row := r.db.QueryRowContext(ctx, "SELECT "+accountColumns+" FROM users WHERE id = ?", id)
	a, err := scanAccount(row)
	if errors.Is(err, user.ErrNotFound) {
		return nil, ErrNotFound
	}
	return a, err
}

func (r *Repository) FindByUsername(ctx context.Context, username string) (*Account, error) {
	row := r.db.QueryRowContext(ctx, "SELECT "+accountColumns+" FROM users WHERE username = ?", username)
	a, err := scanAccount(row)
	if errors.Is(err, user.ErrNotFound) {
		return nil, ErrNotFound
	}
	return a, err
}

// FindByVerifiedEmail 按已验证邮箱查找账号（不限制状态，由调用方判断）。
func (r *Repository) FindByVerifiedEmail(ctx context.Context, email string) (*Account, error) {
	row := r.db.QueryRowContext(ctx,
		"SELECT "+accountColumns+" FROM users WHERE email = ? AND email_verified_at IS NOT NULL", email)
	a, err := scanAccount(row)
	if errors.Is(err, user.ErrNotFound) {
		return nil, ErrNotFound
	}
	return a, err
}

// EmailExists 判断邮箱是否已被任意账号使用。
func (r *Repository) EmailExists(ctx context.Context, email string) (bool, error) {
	var found int
	err := r.db.QueryRowContext(ctx, "SELECT 1 FROM users WHERE email = ?", email).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("查询邮箱占用: %w", err)
	}
	return true, nil
}

// UpdateEmailIfVersion 更新已验证邮箱并递增版本号。版本不匹配返回 ErrConflict。
func (r *Repository) UpdateEmailIfVersion(ctx context.Context, userID int64, email string, expectedVersion uint64, now time.Time) error {
	result, err := r.db.ExecContext(ctx, `
		UPDATE users
		SET email = ?, email_verified_at = ?, auth_version = auth_version + 1, updated_at = ?
		WHERE id = ? AND status = 0 AND auth_version = ?`,
		email, now, now, userID, expectedVersion,
	)
	if err != nil {
		var mysqlErr *driver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == erDupEntry {
			return ErrEmailTaken
		}
		return fmt.Errorf("更新邮箱: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取邮箱更新行数: %w", err)
	}
	if affected == 0 {
		return ErrConflict
	}
	return nil
}

// UpdatePasswordIfVersion 更新密码哈希并递增版本号。版本不匹配返回 ErrConflict。
func (r *Repository) UpdatePasswordIfVersion(ctx context.Context, userID int64, passwordHash string, expectedVersion uint64, now time.Time) error {
	result, err := r.db.ExecContext(ctx, `
		UPDATE users
		SET password_hash = ?, auth_version = auth_version + 1, updated_at = ?
		WHERE id = ? AND status = 0 AND auth_version = ?`,
		passwordHash, now, userID, expectedVersion,
	)
	if err != nil {
		return fmt.Errorf("更新密码: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取密码更新行数: %w", err)
	}
	if affected == 0 {
		return ErrConflict
	}
	return nil
}

// DeleteAccountIfVersion 在事务内匿名化账号并删除第三方身份。
func (r *Repository) DeleteAccountIfVersion(ctx context.Context, userID int64, expectedVersion uint64, now time.Time) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启注销事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.ExecContext(ctx, `
		UPDATE users
		SET status = 2,
		    deleted_at = ?,
		    username = CONCAT('deleted:', id),
		    nickname = '已注销用户',
		    avatar_url = '',
		    bio = '',
		    email = NULL,
		    email_verified_at = NULL,
		    password_hash = '',
		    auth_version = auth_version + 1,
		    updated_at = ?
		WHERE id = ? AND status = 0 AND auth_version = ?`,
		now, now, userID, expectedVersion,
	)
	if err != nil {
		return fmt.Errorf("注销账号: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取注销行数: %w", err)
	}
	if affected == 0 {
		return ErrConflict
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM user_oauth_identities WHERE user_id = ?", userID); err != nil {
		return fmt.Errorf("删除第三方身份: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交注销事务: %w", err)
	}
	return nil
}

// FindIdentity 按提供方用户标识查找绑定的账号。
func (r *Repository) FindIdentity(ctx context.Context, provider, providerUserID string) (int64, error) {
	var userID int64
	err := r.db.QueryRowContext(ctx,
		"SELECT user_id FROM user_oauth_identities WHERE provider = ? AND provider_user_id = ?",
		provider, providerUserID,
	).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("查询第三方身份: %w", err)
	}
	return userID, nil
}

// ListIdentities 返回账号绑定的第三方身份。
func (r *Repository) ListIdentities(ctx context.Context, userID int64) ([]Identity, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT provider, created_at, last_login_at
		FROM user_oauth_identities WHERE user_id = ? ORDER BY provider`, userID)
	if err != nil {
		return nil, fmt.Errorf("查询第三方身份列表: %w", err)
	}
	defer func() { _ = rows.Close() }()
	list := make([]Identity, 0)
	for rows.Next() {
		var (
			item      Identity
			lastLogin sql.NullTime
		)
		if err := rows.Scan(&item.Provider, &item.LinkedAt, &lastLogin); err != nil {
			return nil, fmt.Errorf("读取第三方身份: %w", err)
		}
		if lastLogin.Valid {
			value := lastLogin.Time
			item.LastLogin = &value
		}
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历第三方身份: %w", err)
	}
	return list, nil
}

// CreateOAuthAccount 在事务内创建 OAuth 账号及身份绑定。
func (r *Repository) CreateOAuthAccount(ctx context.Context, a *Account, provider, providerUserID string, identityID int64, now time.Time) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启 OAuth 建号事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var email any
	var verified any
	if a.Email != nil {
		email = *a.Email
		if a.EmailVerifiedAt != nil {
			verified = *a.EmailVerifiedAt
		}
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO users (id, username, password_hash, auth_version, nickname, avatar_url, bio,
			email, email_verified_at, status, created_at, updated_at)
		VALUES (?, ?, '', 0, ?, '', '', ?, ?, 0, ?, ?)`,
		a.ID, a.Username, a.Nickname, email, verified, a.CreatedAt, a.UpdatedAt,
	)
	if err != nil {
		var mysqlErr *driver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == erDupEntry {
			if strings.Contains(mysqlErr.Message, "uk_email") {
				return ErrEmailTaken
			}
			return ErrConflict
		}
		return fmt.Errorf("写入 OAuth 账号: %w", err)
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO user_oauth_identities (id, user_id, provider, provider_user_id, created_at, last_login_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		identityID, a.ID, provider, providerUserID, now, now,
	)
	if err != nil {
		var mysqlErr *driver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == erDupEntry {
			return ErrIdentityConflict
		}
		return fmt.Errorf("写入第三方身份: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交 OAuth 建号事务: %w", err)
	}
	return nil
}

func lockActiveAccount(ctx context.Context, tx *sql.Tx, userID int64, expectedVersion uint64) (*Account, error) {
	a, err := scanAccount(tx.QueryRowContext(ctx, "SELECT "+accountColumns+" FROM users WHERE id = ? FOR UPDATE", userID))
	if errors.Is(err, user.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if a.Status == user.StatusDeleted || a.AuthVersion != expectedVersion {
		return nil, ErrConflict
	}
	if a.Status != user.StatusActive {
		return nil, ErrAccountDisabled
	}
	return a, nil
}

// BindIdentity 锁定账号并校验状态和版本后，绑定第三方身份。
func (r *Repository) BindIdentity(ctx context.Context, userID int64, expectedVersion uint64, provider, providerUserID string, identityID int64, now time.Time) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启绑定事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := lockActiveAccount(ctx, tx, userID, expectedVersion); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO user_oauth_identities (id, user_id, provider, provider_user_id, created_at, last_login_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		identityID, userID, provider, providerUserID, now, now,
	)
	if err != nil {
		var mysqlErr *driver.MySQLError
		if !errors.As(err, &mysqlErr) || mysqlErr.Number != erDupEntry {
			return fmt.Errorf("绑定第三方身份: %w", err)
		}
		var boundUser int64
		lookupErr := tx.QueryRowContext(ctx, `
			SELECT user_id FROM user_oauth_identities
			WHERE provider = ? AND provider_user_id = ? FOR UPDATE`, provider, providerUserID).Scan(&boundUser)
		if errors.Is(lookupErr, sql.ErrNoRows) || (lookupErr == nil && boundUser != userID) {
			return ErrIdentityConflict
		}
		if lookupErr != nil {
			return fmt.Errorf("查询已绑定身份: %w", lookupErr)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交绑定事务: %w", err)
	}
	return nil
}

// UnbindIdentity 锁定账号，在同一事务内检查登录方式并删除第三方身份。
func (r *Repository) UnbindIdentity(ctx context.Context, userID int64, expectedVersion uint64, provider string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启解绑事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	a, err := lockActiveAccount(ctx, tx, userID, expectedVersion)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, "SELECT provider FROM user_oauth_identities WHERE user_id = ? FOR UPDATE", userID)
	if err != nil {
		return fmt.Errorf("查询剩余登录方式: %w", err)
	}
	count, found := 0, false
	for rows.Next() {
		var linked string
		if err := rows.Scan(&linked); err != nil {
			_ = rows.Close()
			return fmt.Errorf("读取登录方式: %w", err)
		}
		count++
		found = found || linked == provider
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return fmt.Errorf("遍历登录方式: %w", rowsErr)
	}
	if !found {
		return ErrNotFound
	}
	if count <= 1 && a.PasswordHash == "" && (a.Email == nil || a.EmailVerifiedAt == nil) {
		return ErrLastMethod
	}
	result, err := tx.ExecContext(ctx,
		"DELETE FROM user_oauth_identities WHERE user_id = ? AND provider = ?", userID, provider)
	if err != nil {
		return fmt.Errorf("解绑第三方身份: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取解绑行数: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交解绑事务: %w", err)
	}
	return nil
}

// TouchIdentityLogin 更新第三方身份最近登录时间。
func (r *Repository) TouchIdentityLogin(ctx context.Context, provider, providerUserID string, now time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE user_oauth_identities SET last_login_at = ?
		WHERE provider = ? AND provider_user_id = ?`, now, provider, providerUserID)
	if err != nil {
		return fmt.Errorf("更新第三方登录时间: %w", err)
	}
	return nil
}

// EmailTask 是一条邮箱任务。
type EmailTask struct {
	ID             int64
	Scene          string
	Email          string
	UserID         *int64
	AuthVersion    *uint64
	CodeCiphertext []byte
	CodeExpiresAt  *time.Time
	Status         uint8
	Attempts       int
	AvailableAt    time.Time
	LockedUntil    *time.Time
	CreatedAt      time.Time
	SentAt         *time.Time
}

// EnqueueEmailTask 写入一条待发送邮件任务。
func (r *Repository) EnqueueEmailTask(ctx context.Context, task *EmailTask) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO email_tasks (id, scene, email, user_id, auth_version, status, attempts, available_at, created_at)
		VALUES (?, ?, ?, ?, ?, 0, 0, ?, ?)`,
		task.ID, task.Scene, task.Email, task.UserID, task.AuthVersion, task.AvailableAt, task.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("写入邮件任务: %w", err)
	}
	return nil
}

// ClaimEmailTask 领取一条可执行任务并设置租约。
func (r *Repository) ClaimEmailTask(ctx context.Context, now time.Time, lease time.Duration) (*EmailTask, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("开启邮件任务事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var (
		task      EmailTask
		userID    sql.NullInt64
		authVer   sql.NullInt64
		expires   sql.NullTime
		locked    sql.NullTime
		sentAt    sql.NullTime
		codeBytes []byte
		status    uint8
		attempts  int
	)
	err = tx.QueryRowContext(ctx, `
		SELECT id, scene, email, user_id, auth_version, code_ciphertext, code_expires_at,
		       status, attempts, available_at, locked_until, created_at, sent_at
		FROM email_tasks
		WHERE (status = 0 AND available_at <= ?)
		   OR (status = 1 AND locked_until IS NOT NULL AND locked_until < ?)
		ORDER BY id
		LIMIT 1
		FOR UPDATE SKIP LOCKED`, now, now,
	).Scan(
		&task.ID, &task.Scene, &task.Email, &userID, &authVer, &codeBytes, &expires,
		&status, &attempts, &task.AvailableAt, &locked, &task.CreatedAt, &sentAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("领取邮件任务: %w", err)
	}
	if userID.Valid {
		v := userID.Int64
		task.UserID = &v
	}
	if authVer.Valid {
		v := uint64(authVer.Int64)
		task.AuthVersion = &v
	}
	if codeBytes != nil {
		task.CodeCiphertext = codeBytes
	}
	if expires.Valid {
		v := expires.Time
		task.CodeExpiresAt = &v
	}
	if locked.Valid {
		v := locked.Time
		task.LockedUntil = &v
	}
	if sentAt.Valid {
		v := sentAt.Time
		task.SentAt = &v
	}
	task.Status = status
	task.Attempts = attempts + 1
	lockUntil := now.Add(lease)
	if _, err := tx.ExecContext(ctx, `
		UPDATE email_tasks SET status = 1, locked_until = ?, attempts = attempts + 1
		WHERE id = ?`, lockUntil, task.ID); err != nil {
		return nil, fmt.Errorf("更新邮件任务租约: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("提交邮件任务领取: %w", err)
	}
	return &task, nil
}

// SaveEmailTaskCode 保存首次验证码、账号版本和过期时间，并读取已保存的值。
func (r *Repository) SaveEmailTaskCode(ctx context.Context, task *EmailTask) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE email_tasks SET code_ciphertext = ?, code_expires_at = ?, user_id = ?, auth_version = ?
		WHERE id = ? AND code_ciphertext IS NULL`,
		task.CodeCiphertext, task.CodeExpiresAt, task.UserID, task.AuthVersion, task.ID)
	if err != nil {
		return fmt.Errorf("保存邮件任务验证码: %w", err)
	}
	err = r.db.QueryRowContext(ctx, `
		SELECT code_ciphertext, code_expires_at, user_id, auth_version FROM email_tasks WHERE id = ?`, task.ID).
		Scan(&task.CodeCiphertext, &task.CodeExpiresAt, &task.UserID, &task.AuthVersion)
	if err != nil {
		return fmt.Errorf("读取首次邮件任务验证码: %w", err)
	}
	return nil
}

// RescheduleEmailTask 将任务重新放回待处理队列。
func (r *Repository) RescheduleEmailTask(ctx context.Context, id int64, availableAt time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE email_tasks SET status = 0, locked_until = NULL, available_at = ?
		WHERE id = ?`, availableAt, id)
	if err != nil {
		return fmt.Errorf("重新排队邮件任务: %w", err)
	}
	return nil
}

// FinishEmailTask 将任务置为最终状态（2 已发送、3 失败、4 跳过）。
func (r *Repository) FinishEmailTask(ctx context.Context, id int64, status uint8, now time.Time) error {
	var sentAt any
	if status == 2 {
		sentAt = now
	}
	_, err := r.db.ExecContext(ctx, `
		UPDATE email_tasks SET status = ?, locked_until = NULL, sent_at = COALESCE(?, sent_at)
		WHERE id = ?`, status, sentAt, id)
	if err != nil {
		return fmt.Errorf("结束邮件任务: %w", err)
	}
	return nil
}

// PurgeEmailTasks 删除超过保留期的已完成任务。
func (r *Repository) PurgeEmailTasks(ctx context.Context, before time.Time) error {
	_, err := r.db.ExecContext(ctx,
		"DELETE FROM email_tasks WHERE status IN (2, 3, 4) AND created_at < ?", before)
	if err != nil {
		return fmt.Errorf("清理邮件任务: %w", err)
	}
	return nil
}
