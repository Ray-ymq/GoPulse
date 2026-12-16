package auth

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// SessionStore 使用 Redis 保存登录态白名单。
// Key 为 session:{userId}:{jti}，值为 1，TTL 绑定 Token 的绝对过期时间且不续期。
type SessionStore struct {
	client redis.Cmdable
}

// NewSessionStore 创建 session 存储。
func NewSessionStore(client redis.Cmdable) *SessionStore {
	return &SessionStore{client: client}
}

// SessionKey 返回登录态 Key。花括号只是文档中的占位符，实际 Key 不保留。
func SessionKey(userID int64, jti string) string {
	return fmt.Sprintf("session:%d:%s", userID, jti)
}

// Create 写入 session，并在同一条 SET 命令中设置绝对过期时间。
func (s *SessionStore) Create(ctx context.Context, userID int64, jti string, expiresAt time.Time) error {
	err := s.client.SetArgs(ctx, SessionKey(userID, jti), "1", redis.SetArgs{ExpireAt: expiresAt}).Err()
	if err != nil {
		return fmt.Errorf("写入 session: %w", err)
	}
	return nil
}

// Exists 判断 session 是否存在。读取不会延长 TTL。
func (s *SessionStore) Exists(ctx context.Context, userID int64, jti string) (bool, error) {
	count, err := s.client.Exists(ctx, SessionKey(userID, jti)).Result()
	if err != nil {
		return false, fmt.Errorf("读取 session: %w", err)
	}
	return count > 0, nil
}

// Delete 撤销单个 session。Key 已不存在时视为成功。
func (s *SessionStore) Delete(ctx context.Context, userID int64, jti string) error {
	if err := s.client.Del(ctx, SessionKey(userID, jti)).Err(); err != nil {
		return fmt.Errorf("删除 session: %w", err)
	}
	return nil
}
