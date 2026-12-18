package post

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gopulse/internal/config"
)

// contentMaxRunes 是正文的码点上限，与 posts.content 的 VARCHAR(2000) 字符语义一致。
const contentMaxRunes = 2000

// CreateInput 是发帖的原始输入，正文由 service 校验。
// Content 为 nil 表示字段缺失或为 null，两者落到同一条错误。
type CreateInput struct {
	Content *string
	// ImageIDs 是待关联图片的十进制 ID 列表，按上传后的展示顺序排列。
	ImageIDs []string
}

// UpdateInput 是编辑帖子的原始输入，用 nil/Set 区分未提供字段。
type UpdateInput struct {
	Content     *string
	ImageIDs    []string
	ImageIDsSet bool
}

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

// Page 是一页帖子。
type Page struct {
	Items []Item
	// NextCursor 为 nil 表示已到末页。
	NextCursor *int64
}

// createRequest 是发帖请求体。使用指针区分 null/缺失与空字符串。
type createRequest struct {
	Content  json.RawMessage `json:"content"`
	ImageIDs json.RawMessage `json:"image_ids"`
}

// decodeCreatePost 解析发帖请求体，拒绝未知字段、类型错误与尾随内容。
func decodeCreatePost(body []byte) (CreateInput, error) {
	var req createRequest
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return CreateInput{}, describeDecodeError(err)
	}
	// 只允许一个 JSON 对象：尾随内容（包括空白之外的任何字节）都视为非法。
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return CreateInput{}, invalid("请求体只能包含一个 JSON 对象")
	}
	content, _, err := decodeOptionalString(req.Content, "content")
	if err != nil {
		return CreateInput{}, err
	}
	imageIDs, _, err := decodeOptionalStringArray(req.ImageIDs, "image_ids")
	if err != nil {
		return CreateInput{}, err
	}
	return CreateInput{Content: content, ImageIDs: imageIDs}, nil
}

type updateRequest struct {
	Content  json.RawMessage `json:"content"`
	ImageIDs json.RawMessage `json:"image_ids"`
}

// decodeUpdatePost 解析编辑请求体，拒绝未知字段、null 类型与尾随内容。
func decodeUpdatePost(body []byte) (UpdateInput, error) {
	var req updateRequest
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return UpdateInput{}, describeDecodeError(err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return UpdateInput{}, invalid("请求体只能包含一个 JSON 对象")
	}
	content, contentSet, err := decodeOptionalString(req.Content, "content")
	if err != nil {
		return UpdateInput{}, err
	}
	imageIDs, imageIDsSet, err := decodeOptionalStringArray(req.ImageIDs, "image_ids")
	if err != nil {
		return UpdateInput{}, err
	}
	if content == nil && !contentSet && !imageIDsSet {
		return UpdateInput{}, invalid("至少提供 content 或 image_ids")
	}
	return UpdateInput{Content: content, ImageIDs: imageIDs, ImageIDsSet: imageIDsSet}, nil
}

// decodeOptionalString 区分字段缺失与 null；null 按类型错误处理。
func decodeOptionalString(raw json.RawMessage, field string) (*string, bool, error) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, true, invalid("字段 %s 类型错误", field)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, true, invalid("字段 %s 类型错误", field)
	}
	return &value, true, nil
}

// decodeOptionalStringArray 区分缺失与 null；只接受字符串数组。
func decodeOptionalStringArray(raw json.RawMessage, field string) ([]string, bool, error) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, true, invalid("字段 %s 类型错误", field)
	}
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, true, invalid("字段 %s 必须是字符串数组", field)
	}
	if values == nil {
		values = []string{}
	}
	return values, true, nil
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

// validateContent 去除首尾 Unicode 空白并校验正文，返回入库与响应的值。
// 正文按纯文本保存：不做 HTML 转义、不解析 Markdown、不合并内部空白与换行。
func validateContent(raw string) (string, error) {
	content, err := normalizeContent(raw)
	if err != nil {
		return "", err
	}
	if content == "" {
		return "", invalid("正文不能为空")
	}
	return content, nil
}

// normalizeContent 去除首尾空白并校验 NUL 与长度，允许返回空字符串。
func normalizeContent(raw string) (string, error) {
	content := strings.TrimSpace(raw)
	// NUL 不是空白，去除首尾空白后仍需单独拒绝。
	if strings.IndexByte(content, 0) >= 0 {
		return "", invalid("正文不能包含空字符")
	}
	// 长度按码点计算，组合 emoji 可能占用多个码点。
	n := utf8.RuneCountInString(content)
	if n > contentMaxRunes {
		return "", invalid("正文最多 %d 个字符", contentMaxRunes)
	}
	return content, nil
}

// parsePage 解析并校验分页参数。cursor 与 limit 为空字符串时按未提供处理。
func parsePage(in ListInput, cfg config.PostPageConfig) (PageQuery, error) {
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

// parsePathID 解析路径中的 ID：只接受正十进制整数，不接受符号、空白与前导零。
func parsePathID(raw, name string) (int64, error) {
	id, err := parsePositiveDecimal(raw)
	if err != nil {
		return 0, invalid("%s 必须是正整数", name)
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

// postAuthor 是响应中的作者信息。
type postAuthor struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatar_url"`
}

// ItemResponse 是帖子响应结构，不包含 status：只有可见帖子会被返回。
// 互动模块的“我赞过 / 我收藏”列表复用它，避免两处 JSON 结构漂移。
type ItemResponse struct {
	ID           string          `json:"id"`
	Content      string          `json:"content"`
	Author       postAuthor      `json:"author"`
	LikeCount    int64           `json:"like_count"`
	CommentCount int64           `json:"comment_count"`
	CollectCount int64           `json:"collect_count"`
	CreatedAt    string          `json:"created_at"`
	UpdatedAt    string          `json:"updated_at"`
	EditedAt     *string         `json:"edited_at"`
	Images       []ImageResponse `json:"images"`
}

// ImageResponse 是帖子响应中的图片展示信息。
type ImageResponse struct {
	ID     string `json:"id"`
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// pageResponse 是列表响应结构。items 为空时序列化为 []，next_cursor 末页为 null。
type pageResponse struct {
	Items      []ItemResponse `json:"items"`
	NextCursor *string        `json:"next_cursor"`
}

// NewItemResponse 由帖子与作者构造响应结构，供本包与互动模块共用。
func NewItemResponse(item Item) ItemResponse {
	images := make([]ImageResponse, 0, len(item.Post.Images))
	for _, image := range item.Post.Images {
		id := formatID(image.ID)
		images = append(images, ImageResponse{
			ID:     id,
			URL:    "/api/v1/images/" + id,
			Width:  image.Width,
			Height: image.Height,
		})
	}
	var editedAt *string
	if item.Post.EditedAt != nil {
		formatted := formatTime(*item.Post.EditedAt)
		editedAt = &formatted
	}
	return ItemResponse{
		ID:      formatID(item.Post.ID),
		Content: item.Post.Content,
		Author: postAuthor{
			ID:        formatID(item.Author.ID),
			Username:  item.Author.Username,
			Nickname:  item.Author.Nickname,
			AvatarURL: item.Author.AvatarURL,
		},
		LikeCount:    item.Post.LikeCount,
		CommentCount: item.Post.CommentCount,
		CollectCount: item.Post.CollectCount,
		CreatedAt:    formatTime(item.Post.CreatedAt),
		UpdatedAt:    formatTime(item.Post.UpdatedAt),
		EditedAt:     editedAt,
		Images:       images,
	}
}

func newPageResponse(page Page) pageResponse {
	items := make([]ItemResponse, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, NewItemResponse(item))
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

// formatTime 沿用用户资料的时间格式：UTC 的 RFC 3339，不输出毫秒。
func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
