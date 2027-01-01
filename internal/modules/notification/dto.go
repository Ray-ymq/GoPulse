package notification

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"gopulse/internal/config"
)

// ListInput 是列表查询的原始分页参数，空字符串表示未提供。
type ListInput struct {
	Cursor string
	Limit  string
}

// PageQuery 是校验后的分页参数。
type PageQuery struct {
	// Cursor 为 0 表示第一页；非 0 时作为 id < cursor 的边界。
	Cursor int64
	// Limit 是本次实际返回的条数，已按配置归一化。
	Limit int
}

// Page 是一页通知。
type Page struct {
	Items []Item
	// NextCursor 为 nil 表示已到末页。
	NextCursor *int64
}

// parsePage 解析并校验分页参数。cursor 与 limit 为空字符串时按未提供处理。
func parsePage(in ListInput, cfg config.NotificationPageConfig) (PageQuery, error) {
	limit := cfg.DefaultLimit
	if in.Limit != "" {
		parsed, err := parsePositiveDecimal(in.Limit)
		if err != nil || parsed > int64(cfg.MaxLimit) {
			return PageQuery{}, invalid("limit 必须是 1-%d 的整数", cfg.MaxLimit)
		}
		limit = int(parsed)
	}

	var cursor int64
	if in.Cursor != "" {
		parsed, err := parsePositiveDecimal(in.Cursor)
		if err != nil {
			return PageQuery{}, invalid("cursor 必须是正整数")
		}
		cursor = parsed
	}
	return PageQuery{Cursor: cursor, Limit: limit}, nil
}

// parseNotificationID 解析路径中的通知 ID：只接受正十进制整数，
// 不接受符号、空白与前导零。
func parseNotificationID(raw string) (int64, error) {
	id, err := parsePositiveDecimal(raw)
	if err != nil {
		return 0, invalid("notificationId 必须是正整数")
	}
	return id, nil
}

// errNotPositive 表示不是不带符号与前导零的正十进制整数。
var errNotPositive = errors.New("不是正整数")

// parsePositiveDecimal 只接受正十进制整数，超出 int64 范围同样报错。
func parsePositiveDecimal(s string) (int64, error) {
	if s == "" || s[0] < '1' || s[0] > '9' {
		return 0, errNotPositive
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errNotPositive
		}
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", errNotPositive, err)
	}
	return id, nil
}

// actorResponse 是响应中的触发者信息，字段与帖子作者一致。
type actorResponse struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatar_url"`
}

// notificationResponse 是通知响应结构。post_id、comment_id 与 root_id 仅在非 0 时返回。
type notificationResponse struct {
	ID        string        `json:"id"`
	Type      Type          `json:"type"`
	Actor     actorResponse `json:"actor"`
	PostID    string        `json:"post_id,omitempty"`
	CommentID string        `json:"comment_id,omitempty"`
	RootID    string        `json:"root_id,omitempty"`
	IsRead    bool          `json:"is_read"`
	CreatedAt string        `json:"created_at"`
}

// pageResponse 是列表响应结构。items 为空时序列化为 []，next_cursor 末页为 null。
type pageResponse struct {
	Items      []notificationResponse `json:"items"`
	NextCursor *string                `json:"next_cursor"`
}

// unreadCountResponse 是未读数响应。
type unreadCountResponse struct {
	UnreadCount int64 `json:"unread_count"`
}

// readAllResponse 是全部已读响应。
type readAllResponse struct {
	UpdatedCount int64 `json:"updated_count"`
}

func newNotificationResponse(item Item) notificationResponse {
	resp := notificationResponse{
		ID:   formatID(item.Notification.ID),
		Type: item.Notification.Type,
		Actor: actorResponse{
			ID:        formatID(item.Actor.ID),
			Username:  item.Actor.Username,
			Nickname:  item.Actor.Nickname,
			AvatarURL: item.Actor.AvatarURL,
		},
		IsRead:    item.Notification.IsRead,
		CreatedAt: formatTime(item.Notification.CreatedAt),
	}
	// 0 是无关联的占位值，不对外输出。
	if item.Notification.PostID != 0 {
		resp.PostID = formatID(item.Notification.PostID)
	}
	if item.Notification.CommentID != 0 {
		resp.CommentID = formatID(item.Notification.CommentID)
	}
	if item.Notification.RootID != 0 {
		resp.RootID = formatID(item.Notification.RootID)
	}
	return resp
}

func newPageResponse(page Page) pageResponse {
	items := make([]notificationResponse, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, newNotificationResponse(item))
	}

	var next *string
	if page.NextCursor != nil {
		cursor := formatID(*page.NextCursor)
		next = &cursor
	}
	return pageResponse{Items: items, NextCursor: next}
}

// formatID 把雪花 ID 转成十进制字符串。
func formatID(id int64) string {
	return strconv.FormatInt(id, 10)
}

// formatTime 与其他接口一致：UTC 的 RFC 3339，不输出毫秒。
func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
