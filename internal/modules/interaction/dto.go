package interaction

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
	"gopulse/internal/modules/post"
)

// commentMaxRunes 是评论正文的码点上限，与 comments.content 的 VARCHAR(1000) 字符语义一致。
const commentMaxRunes = 1000

// CreateCommentInput 是发表评论的原始输入，正文由 service 校验。
// Content 为 nil 表示字段缺失或为 null，两者落到同一条错误。
type CreateCommentInput struct {
	Content *string
}

// ListInput 是列表查询的原始分页参数，空字符串表示未提供。
type ListInput struct {
	Cursor string
	Limit  string
}

// PageQuery 是校验后的分页参数。
type PageQuery struct {
	// Cursor 为 0 表示第一页；非 0 时作为游标边界。
	Cursor int64
	// Limit 是本次实际返回的条数，已按配置归一化。
	Limit int
}

// createCommentRequest 是发表评论的请求体。使用指针区分 null/缺失与空字符串。
type createCommentRequest struct {
	Content *string `json:"content"`
}

// decodeCreateComment 解析发表评论的请求体，拒绝未知字段、类型错误与尾随内容。
func decodeCreateComment(body []byte) (CreateCommentInput, error) {
	var req createCommentRequest
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return CreateCommentInput{}, describeDecodeError(err)
	}
	// 只允许一个 JSON 对象：尾随内容（包括空白之外的任何字节）都视为非法。
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return CreateCommentInput{}, invalid("请求体只能包含一个 JSON 对象")
	}
	return CreateCommentInput{Content: req.Content}, nil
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

// validateCommentContent 去除首尾 Unicode 空白并校验评论正文，返回入库与响应的值。
// 正文按纯文本保存：不做 HTML 转义、不解析 Markdown、不合并内部空白与换行。
func validateCommentContent(raw string) (string, error) {
	content := strings.TrimSpace(raw)
	// NUL 不是空白，去除首尾空白后仍需单独拒绝。
	if strings.IndexByte(content, 0) >= 0 {
		return "", invalid("评论内容不能包含空字符")
	}
	// 长度按码点计算，与 VARCHAR(1000) 的字符语义一致；组合 emoji 可能占用多个码点。
	n := utf8.RuneCountInString(content)
	if n == 0 {
		return "", invalid("评论内容不能为空")
	}
	if n > commentMaxRunes {
		return "", invalid("评论内容最多 %d 个字符", commentMaxRunes)
	}
	return content, nil
}

// parsePage 解析并校验分页参数。cursor 与 limit 为空字符串时按未提供处理。
func parsePage(in ListInput, cfg config.InteractionPageConfig) (PageQuery, error) {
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

// likeStateResponse 是点赞与取消点赞的成功响应。
type likeStateResponse struct {
	Liked     bool  `json:"liked"`
	LikeCount int64 `json:"like_count"`
}

// collectStateResponse 是收藏与取消收藏的成功响应。
type collectStateResponse struct {
	Collected    bool  `json:"collected"`
	CollectCount int64 `json:"collect_count"`
}

// stateResponse 是互动状态响应，不返回计数。
type stateResponse struct {
	Liked     bool `json:"liked"`
	Collected bool `json:"collected"`
}

// commentAuthorResponse 是评论作者信息，字段与帖子作者保持一致。
type commentAuthorResponse struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatar_url"`
}

// commentResponse 是评论响应结构。基线只有一级评论，不含父评论与评论点赞数。
type commentResponse struct {
	ID        string                `json:"id"`
	PostID    string                `json:"post_id"`
	Content   string                `json:"content"`
	Author    commentAuthorResponse `json:"author"`
	CreatedAt string                `json:"created_at"`
}

// createCommentResponse 是发表评论的成功响应，comment_count 是写入后的帖子评论数。
type createCommentResponse struct {
	Comment      commentResponse `json:"comment"`
	CommentCount int64           `json:"comment_count"`
}

// commentPageResponse 是评论列表响应。items 为空时序列化为 []，next_cursor 末页为 null。
type commentPageResponse struct {
	Items      []commentResponse `json:"items"`
	NextCursor *string           `json:"next_cursor"`
}

// postPageResponse 是我赞过与我收藏的响应，元素复用帖子模块的响应结构。
type postPageResponse struct {
	Items      []post.ItemResponse `json:"items"`
	NextCursor *string             `json:"next_cursor"`
}

func newLikeStateResponse(state LikeState) likeStateResponse {
	return likeStateResponse{Liked: state.Liked, LikeCount: state.LikeCount}
}

func newCollectStateResponse(state CollectState) collectStateResponse {
	return collectStateResponse{Collected: state.Collected, CollectCount: state.CollectCount}
}

func newStateResponse(state State) stateResponse {
	return stateResponse{Liked: state.Liked, Collected: state.Collected}
}

func newCommentResponse(item CommentItem) commentResponse {
	return commentResponse{
		ID:      formatID(item.Comment.ID),
		PostID:  formatID(item.Comment.PostID),
		Content: item.Comment.Content,
		Author: commentAuthorResponse{
			ID:        formatID(item.Author.ID),
			Username:  item.Author.Username,
			Nickname:  item.Author.Nickname,
			AvatarURL: item.Author.AvatarURL,
		},
		CreatedAt: formatTime(item.Comment.CreatedAt),
	}
}

func newCreateCommentResponse(result CommentResult) createCommentResponse {
	return createCommentResponse{
		Comment:      newCommentResponse(result.Comment),
		CommentCount: result.CommentCount,
	}
}

func newCommentPageResponse(page CommentPage) commentPageResponse {
	items := make([]commentResponse, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, newCommentResponse(item))
	}

	var next *string
	if page.NextCursor != nil {
		cursor := formatID(*page.NextCursor)
		next = &cursor
	}
	return commentPageResponse{Items: items, NextCursor: next}
}

func newPostPageResponse(page PostPage) postPageResponse {
	items := make([]post.ItemResponse, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, post.NewItemResponse(item))
	}

	var next *string
	if page.NextCursor != nil {
		cursor := formatID(*page.NextCursor)
		next = &cursor
	}
	return postPageResponse{Items: items, NextCursor: next}
}

// formatID 把雪花 ID 转成十进制字符串。
func formatID(id int64) string {
	return strconv.FormatInt(id, 10)
}

// formatTime 与其他接口一致：UTC 的 RFC 3339，不输出毫秒。
func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
