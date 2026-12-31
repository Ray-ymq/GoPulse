package relation

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gopulse/internal/config"
)

// ListInput 是拉黑、屏蔽与好友列表的原始分页参数。
type ListInput struct {
	Cursor string
	Limit  string
}

// PageQuery 是校验后的分页参数。
type PageQuery struct {
	Cursor int64
	Limit  int
}

// FriendListInput 是好友列表的原始查询参数。
type FriendListInput struct {
	Cursor    string
	Limit     string
	GroupID   string
	Ungrouped string
}

// FriendPageQuery 是校验后的好友列表查询参数。
type FriendPageQuery struct {
	Cursor    int64
	Limit     int
	GroupID   int64
	Ungrouped bool
}

// RequestListInput 是好友申请列表的原始查询参数。
type RequestListInput struct {
	Cursor    string
	Limit     string
	Direction string
}

// RequestPageQuery 是校验后的好友申请列表查询参数。
type RequestPageQuery struct {
	Cursor    int64
	Limit     int
	Direction string
}

// parsePage 解析 cursor 与 limit。空字符串按未提供处理。
func parsePage(cursorRaw, limitRaw string, cfg config.RelationPageConfig) (PageQuery, error) {
	limit := cfg.DefaultLimit
	if limitRaw != "" {
		parsed, err := parsePositiveDecimal(limitRaw)
		if err != nil || parsed > int64(cfg.MaxLimit) {
			return PageQuery{}, invalid("limit 必须是 1-%d 的整数", cfg.MaxLimit)
		}
		limit = int(parsed)
	}
	var cursor int64
	if cursorRaw != "" {
		parsed, err := parsePositiveDecimal(cursorRaw)
		if err != nil {
			return PageQuery{}, invalid("cursor 必须是正整数")
		}
		cursor = parsed
	}
	return PageQuery{Cursor: cursor, Limit: limit}, nil
}

// parseFriendPage 解析好友列表的分页与分组筛选参数。
func parseFriendPage(in FriendListInput, cfg config.RelationPageConfig) (FriendPageQuery, error) {
	page, err := parsePage(in.Cursor, in.Limit, cfg)
	if err != nil {
		return FriendPageQuery{}, err
	}
	query := FriendPageQuery{Cursor: page.Cursor, Limit: page.Limit}
	switch strings.ToLower(strings.TrimSpace(in.Ungrouped)) {
	case "", "false":
	case "true":
		query.Ungrouped = true
	default:
		return FriendPageQuery{}, invalid("ungrouped 只能是 true 或 false")
	}
	if strings.TrimSpace(in.GroupID) != "" {
		if query.Ungrouped {
			return FriendPageQuery{}, invalid("group_id 与 ungrouped 不能同时使用")
		}
		groupID, err := parsePositiveDecimal(strings.TrimSpace(in.GroupID))
		if err != nil {
			return FriendPageQuery{}, invalid("group_id 必须是正整数")
		}
		query.GroupID = groupID
	}
	return query, nil
}

// parseRequestPage 解析好友申请列表的方向与分页参数。
func parseRequestPage(in RequestListInput, cfg config.RelationPageConfig) (RequestPageQuery, error) {
	page, err := parsePage(in.Cursor, in.Limit, cfg)
	if err != nil {
		return RequestPageQuery{}, err
	}
	direction := strings.TrimSpace(in.Direction)
	if direction == "" {
		direction = "incoming"
	}
	if direction != "incoming" && direction != "outgoing" {
		return RequestPageQuery{}, invalid("direction 只能是 incoming 或 outgoing")
	}
	return RequestPageQuery{Cursor: page.Cursor, Limit: page.Limit, Direction: direction}, nil
}

// parsePathID 解析路径中的正整数 ID。
func parsePathID(raw, field string) (int64, error) {
	id, err := parsePositiveDecimal(raw)
	if err != nil {
		return 0, invalid("%s 必须是正整数", field)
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

// validateGroupName 校验并规范化分组名称：去除首尾空白，1-16 个码点，不允许控制字符。
func validateGroupName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", invalid("分组名称不能为空")
	}
	if n := utf8.RuneCountInString(name); n < 1 || n > MaxGroupNameRunes {
		return "", invalid("分组名称长度需为 1-%d 个字符", MaxGroupNameRunes)
	}
	for _, r := range name {
		if r == 0 || unicode.IsControl(r) {
			return "", invalid("分组名称不能包含控制字符")
		}
	}
	return name, nil
}

// decodeGroupName 解析 {"name": "..."}，拒绝未知字段、null、类型错误与尾随内容。
func decodeGroupName(body []byte) (string, error) {
	var req struct {
		Name json.RawMessage `json:"name"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return "", describeDecodeError(err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return "", invalid("请求体只能包含一个 JSON 对象")
	}
	if len(req.Name) == 0 {
		return "", invalid("缺少 name 字段")
	}
	trimmed := bytes.TrimSpace(req.Name)
	if bytes.Equal(trimmed, []byte("null")) {
		return "", invalid("字段 name 不能为 null")
	}
	var name string
	if err := json.Unmarshal(trimmed, &name); err != nil {
		return "", invalid("字段 name 必须是字符串")
	}
	return name, nil
}

func describeDecodeError(err error) error {
	if errors.Is(err, io.EOF) {
		return invalid("请求体不能为空")
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		if typeErr.Field == "" {
			return invalid("请求体字段类型错误")
		}
		return invalid("字段 %s 类型错误", typeErr.Field)
	}
	if strings.HasPrefix(err.Error(), "json: unknown field ") {
		return invalid("请求体包含未定义的字段")
	}
	return invalid("请求体不是合法的 JSON 对象")
}

// userBriefResponse 是用户展示信息。
type userBriefResponse struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatar_url"`
}

func newUserBriefResponse(u UserBrief) userBriefResponse {
	return userBriefResponse{
		ID:        formatID(u.ID),
		Username:  u.Username,
		Nickname:  u.Nickname,
		AvatarURL: u.AvatarURL,
	}
}

type groupRefResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func newGroupRefResponse(g *GroupRef) *groupRefResponse {
	if g == nil {
		return nil
	}
	return &groupRefResponse{ID: formatID(g.ID), Name: g.Name}
}

type groupResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	MemberCount int64  `json:"member_count"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

func newGroupResponse(g Group) groupResponse {
	return groupResponse{
		ID:          formatID(g.ID),
		Name:        g.Name,
		MemberCount: g.MemberCount,
		CreatedAt:   formatTime(g.CreatedAt),
		UpdatedAt:   formatTime(g.UpdatedAt),
	}
}

type summaryResponse struct {
	User            userBriefResponse `json:"user"`
	Following       bool              `json:"following"`
	FollowedBy      bool              `json:"followed_by"`
	Mutual          bool              `json:"mutual"`
	Muted           bool              `json:"muted"`
	FriendStatus    string            `json:"friend_status"`
	FriendRequestID *string           `json:"friend_request_id"`
	Group           *groupRefResponse `json:"group"`
}

func newSummaryResponse(s Summary) summaryResponse {
	resp := summaryResponse{
		User:         newUserBriefResponse(s.User),
		Following:    s.Following,
		FollowedBy:   s.FollowedBy,
		Mutual:       s.Mutual,
		Muted:        s.Muted,
		FriendStatus: s.FriendStatus,
		Group:        newGroupRefResponse(s.Group),
	}
	if s.FriendRequestID != nil {
		id := formatID(*s.FriendRequestID)
		resp.FriendRequestID = &id
	}
	return resp
}

type entryResponse struct {
	User      userBriefResponse `json:"user"`
	CreatedAt string            `json:"created_at"`
}

type entryPageResponse struct {
	Items      []entryResponse `json:"items"`
	NextCursor *string         `json:"next_cursor"`
}

func newEntryPageResponse(items []RelationEntry, next *int64) entryPageResponse {
	resp := entryPageResponse{Items: make([]entryResponse, 0, len(items))}
	for _, item := range items {
		resp.Items = append(resp.Items, entryResponse{
			User:      newUserBriefResponse(item.User),
			CreatedAt: formatTime(item.CreatedAt),
		})
	}
	if next != nil {
		cursor := formatID(*next)
		resp.NextCursor = &cursor
	}
	return resp
}

type friendItemResponse struct {
	User  userBriefResponse `json:"user"`
	Group *groupRefResponse `json:"group"`
}

type friendPageResponse struct {
	Items      []friendItemResponse `json:"items"`
	NextCursor *string              `json:"next_cursor"`
}

func newFriendPageResponse(items []FriendItem, next *int64) friendPageResponse {
	resp := friendPageResponse{Items: make([]friendItemResponse, 0, len(items))}
	for _, item := range items {
		resp.Items = append(resp.Items, friendItemResponse{
			User:  newUserBriefResponse(item.User),
			Group: newGroupRefResponse(item.Group),
		})
	}
	if next != nil {
		cursor := formatID(*next)
		resp.NextCursor = &cursor
	}
	return resp
}

type groupListResponse struct {
	Items          []groupResponse `json:"items"`
	UngroupedCount int64           `json:"ungrouped_count"`
}

type requestItemResponse struct {
	ID        string            `json:"id"`
	User      userBriefResponse `json:"user"`
	Direction string            `json:"direction"`
	Status    string            `json:"status"`
	CreatedAt string            `json:"created_at"`
}

type requestPageResponse struct {
	Items      []requestItemResponse `json:"items"`
	NextCursor *string               `json:"next_cursor"`
}

func requestStatusName(status uint8) string {
	switch status {
	case RequestPending:
		return "pending"
	case RequestAccepted:
		return "accepted"
	case RequestRejected:
		return "rejected"
	case RequestCancelled:
		return "cancelled"
	default:
		return "unknown"
	}
}

func newRequestItemResponse(item FriendRequestItem) requestItemResponse {
	return requestItemResponse{
		ID:        formatID(item.Request.ID),
		User:      newUserBriefResponse(item.Other),
		Direction: item.Direction,
		Status:    requestStatusName(item.Request.Status),
		CreatedAt: formatTime(item.Request.CreatedAt),
	}
}

func newRequestPageResponse(items []FriendRequestItem, next *int64) requestPageResponse {
	resp := requestPageResponse{Items: make([]requestItemResponse, 0, len(items))}
	for _, item := range items {
		resp.Items = append(resp.Items, newRequestItemResponse(item))
	}
	if next != nil {
		cursor := formatID(*next)
		resp.NextCursor = &cursor
	}
	return resp
}

func formatID(id int64) string {
	return strconv.FormatInt(id, 10)
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
