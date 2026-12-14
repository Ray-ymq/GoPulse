package hot

import (
	"errors"
	"strconv"

	"gopulse/internal/config"
	"gopulse/internal/modules/post"
)

// ListInput 是热榜查询的原始参数，空字符串表示未提供。
type ListInput struct {
	Limit string
}

// Page 是热榜返回的一页帖子。
type Page struct {
	Items []post.Item
}

// parseLimit 解析并校验 limit 参数。空字符串按未提供处理。
func parseLimit(in ListInput, cfg config.HotPageConfig) (int, error) {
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

// listResponse 是热榜列表响应。items 为空时序列化为 []。
type listResponse struct {
	Items []post.ItemResponse `json:"items"`
}

func newListResponse(items []post.Item) listResponse {
	out := make([]post.ItemResponse, 0, len(items))
	for _, item := range items {
		out = append(out, post.NewItemResponse(item))
	}
	return listResponse{Items: out}
}
