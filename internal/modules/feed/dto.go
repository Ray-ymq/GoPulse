package feed

import (
	"errors"
	"strconv"
	"strings"

	"gopulse/internal/config"
	"gopulse/internal/modules/post"
)

// ListInput 是列表查询的原始分页参数，空字符串表示未提供。
type ListInput struct {
	Cursor string
	Limit  string
}

// PageQuery 是校验后的分页参数。
type PageQuery struct {
	// Cursor 为 nil 表示第一页；否则是 (published_at_ms, post_id) 排他上界。
	Cursor *Cursor
	// Limit 是本次实际返回的条数，已按配置归一化。
	Limit int
}

// Page 是一页 Feed 帖子。
type Page struct {
	Items []post.Item
	// NextCursor 为 nil 表示候选窗口已耗尽。
	NextCursor *Cursor
}

// parsePage 解析并校验分页参数。cursor 与 limit 为空字符串时按未提供处理。
func parsePage(in ListInput, cfg config.FeedPageConfig) (PageQuery, error) {
	limit := cfg.DefaultLimit
	if in.Limit != "" {
		parsed, err := parsePositiveDecimal(in.Limit)
		if err != nil || parsed > int64(cfg.MaxLimit) {
			return PageQuery{}, invalid("limit 必须是 1-%d 的整数", cfg.MaxLimit)
		}
		limit = int(parsed)
	}

	var cursor *Cursor
	if in.Cursor != "" {
		parsed, err := ParseCursor(in.Cursor)
		if err != nil {
			return PageQuery{}, err
		}
		cursor = &parsed
	}
	return PageQuery{Cursor: cursor, Limit: limit}, nil
}

// ParseCursor 解析双键 cursor：<published_at_ms>:<post_id>。
// 两段都必须是正十进制整数，不接受符号、空白、前导零与多余段。
func ParseCursor(raw string) (Cursor, error) {
	parts := strings.Split(raw, ":")
	if len(parts) != 2 {
		return Cursor{}, invalid("cursor 必须是 published_at_ms:post_id 格式")
	}
	publishedAtMS, err := parsePositiveDecimal(parts[0])
	if err != nil || publishedAtMS > maxPublishedAtMS {
		return Cursor{}, invalid("cursor 的 published_at_ms 非法")
	}
	postID, err := parsePositiveDecimal(parts[1])
	if err != nil {
		return Cursor{}, invalid("cursor 的 post_id 非法")
	}
	return Cursor{PublishedAtMS: publishedAtMS, PostID: postID}, nil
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
		return 0, errNotPositive
	}
	return id, nil
}

// pageResponse 是 Feed 列表响应。items 为空时序列化为 []，next_cursor 末页为 null。
type pageResponse struct {
	Items      []post.ItemResponse `json:"items"`
	NextCursor *string             `json:"next_cursor"`
}

func newPageResponse(page Page) pageResponse {
	items := make([]post.ItemResponse, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, post.NewItemResponse(item))
	}

	var next *string
	if page.NextCursor != nil {
		cursor := page.NextCursor.String()
		next = &cursor
	}
	return pageResponse{Items: items, NextCursor: next}
}
