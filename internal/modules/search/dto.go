package search

import (
	"errors"
	"strconv"

	"gopulse/internal/config"
	"gopulse/internal/modules/post"
)

// SearchInput 是搜索接口的原始查询参数，空字符串表示未提供。
type SearchInput struct {
	Query  string
	Cursor string
	Limit  string
}

// SearchSubject 标识热搜词计数的去重主体。
type SearchSubject struct {
	// UserID 大于 0 表示已登录请求，按用户去重。
	UserID int64
	// ClientIP 是匿名或凭据无效请求的来源 IP，已按限流相同方式规范化。
	ClientIP string
}

// HotTermsInput 是热搜词接口的原始查询参数。
type HotTermsInput struct {
	Limit string
}

// SearchQuery 是校验后的搜索参数。
type SearchQuery struct {
	// Normalized 是规范化后的搜索词，保留原始大小写用于匹配。
	Normalized string
	// Keyword 是用于热搜词统计的小写关键词。
	Keyword string
	// Pattern 是 LIKE 匹配模式。
	Pattern string
	// Cursor 为 0 表示第一页；非 0 时作为 id < cursor 的边界。
	Cursor int64
	// Limit 是本次实际返回的条数。
	Limit int
}

// FirstPage 报告当前请求是否为第一页。
func (q SearchQuery) FirstPage() bool { return q.Cursor == 0 }

// SearchPage 是一页帖子搜索结果。
type SearchPage struct {
	Items      []post.Item
	NextCursor *int64
}

// UserItem 是用户搜索结果中的一条用户资料。
type UserItem struct {
	ID        int64
	Username  string
	Nickname  string
	AvatarURL string
	Bio       string
}

// UserPage 是一页用户搜索结果。
type UserPage struct {
	Items      []UserItem
	NextCursor *int64
}

// HotTerm 是一条热搜词及其窗口内搜索次数。
type HotTerm struct {
	Keyword     string
	SearchCount int64
}

// HotTermList 是热搜词列表。
type HotTermList struct {
	Items []HotTerm
}

// parseSearchInput 校验 q、cursor 与 limit。
func parseSearchInput(in SearchInput, cfg config.SearchPageConfig) (SearchQuery, error) {
	normalized, err := NormalizeQuery(in.Query)
	if err != nil {
		return SearchQuery{}, err
	}
	limit := cfg.DefaultLimit
	if in.Limit != "" {
		parsed, err := parsePositiveDecimal(in.Limit)
		if err != nil || parsed > int64(cfg.MaxLimit) {
			return SearchQuery{}, invalid("limit 必须是 1-%d 的整数", cfg.MaxLimit)
		}
		limit = int(parsed)
	}
	var cursor int64
	if in.Cursor != "" {
		parsed, err := parsePositiveDecimal(in.Cursor)
		if err != nil {
			return SearchQuery{}, invalid("cursor 必须是正整数")
		}
		cursor = parsed
	}
	return SearchQuery{
		Normalized: normalized,
		Keyword:    NormalizeKeyword(normalized),
		Pattern:    LikePattern(normalized),
		Cursor:     cursor,
		Limit:      limit,
	}, nil
}

func parseHotLimit(in HotTermsInput, cfg config.SearchHotPageConfig) (int, error) {
	limit := cfg.DefaultLimit
	if in.Limit != "" {
		parsed, err := parsePositiveDecimal(in.Limit)
		if err != nil || parsed > int64(cfg.MaxLimit) {
			return 0, invalid("limit 必须是 1-%d 的整数", cfg.MaxLimit)
		}
		limit = int(parsed)
	}
	return limit, nil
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

type postPageResponse struct {
	Items      []post.ItemResponse `json:"items"`
	NextCursor *string             `json:"next_cursor"`
}

func newPostPageResponse(page *SearchPage) postPageResponse {
	items := make([]post.ItemResponse, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, post.NewItemResponse(item))
	}
	var next *string
	if page.NextCursor != nil {
		cursor := FormatID(*page.NextCursor)
		next = &cursor
	}
	return postPageResponse{Items: items, NextCursor: next}
}

type searchUserResponse struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatar_url"`
	Bio       string `json:"bio"`
}

type userPageResponse struct {
	Items      []searchUserResponse `json:"items"`
	NextCursor *string              `json:"next_cursor"`
}

func newUserPageResponse(page *UserPage) userPageResponse {
	items := make([]searchUserResponse, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, searchUserResponse{
			ID:        FormatID(item.ID),
			Username:  item.Username,
			Nickname:  item.Nickname,
			AvatarURL: item.AvatarURL,
			Bio:       item.Bio,
		})
	}
	var next *string
	if page.NextCursor != nil {
		cursor := FormatID(*page.NextCursor)
		next = &cursor
	}
	return userPageResponse{Items: items, NextCursor: next}
}

type hotTermResponse struct {
	Keyword     string `json:"keyword"`
	SearchCount int64  `json:"search_count"`
}

type hotTermListResponse struct {
	Items []hotTermResponse `json:"items"`
}

func newHotTermListResponse(list *HotTermList) hotTermListResponse {
	items := make([]hotTermResponse, 0, len(list.Items))
	for _, term := range list.Items {
		items = append(items, hotTermResponse{Keyword: term.Keyword, SearchCount: term.SearchCount})
	}
	return hotTermListResponse{Items: items}
}
