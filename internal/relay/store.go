package relay

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"gopulse/internal/outbox"
)

// MySQLStore 是 outbox_events 的 MySQL 实现。
type MySQLStore struct {
	db *sql.DB
}

// NewMySQLStore 创建 outbox 存储。
func NewMySQLStore(db *sql.DB) *MySQLStore {
	return &MySQLStore{db: db}
}

// Pending 按 ID 升序返回待发送事件，走 idx_status(status, id)。
func (s *MySQLStore) Pending(ctx context.Context, limit int) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, type, payload, created_at
		FROM outbox_events
		WHERE status = 0
		ORDER BY id
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("查询待发送事件: %w", err)
	}
	defer func() { _ = rows.Close() }()

	events := make([]Event, 0, limit)
	for rows.Next() {
		var ev Event
		var payload []byte
		var typ string
		if err := rows.Scan(&ev.ID, &typ, &payload, &ev.CreatedAt); err != nil {
			return nil, fmt.Errorf("读取待发送事件: %w", err)
		}
		ev.Type = outbox.Type(typ)
		ev.Payload = payload
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历待发送事件: %w", err)
	}
	return events, nil
}

// MarkSent 用一条语句把给定事件标记为已发送。
//
// 只更新仍为待发送的行：标记超时或响应丢失后，下一轮按数据库实际 status 继续处理。
// IN 占位符数量来自事件 ID 切片长度，不拼接用户输入。
func (s *MySQLStore) MarkSent(ctx context.Context, ids []int64, sentAt time.Time) error {
	if len(ids) == 0 {
		return nil
	}

	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids)+1)
	args = append(args, sentAt)
	for _, id := range ids {
		args = append(args, id)
	}

	if _, err := s.db.ExecContext(ctx,
		"UPDATE outbox_events SET status = 1, sent_at = ? WHERE status = 0 AND id IN ("+placeholders+")",
		args...,
	); err != nil {
		return fmt.Errorf("标记已发送: %w", err)
	}
	return nil
}
