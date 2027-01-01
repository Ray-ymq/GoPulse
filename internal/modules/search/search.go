// Package search 实现用户/帖子搜索与热搜词统计、物化和读取。
package search

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// maxQueryRunes 是规范化后搜索关键词的最大码点数。
	maxQueryRunes = 50
	// hotTopN 是热搜词快照最多保留的关键词数量。
	hotTopN = 100
	// hotDeleteBatch 是过期小时桶单批清理的最大行数。
	hotDeleteBatch = 1000
	// keywordMaxRunes 是 search_term_buckets.keyword 的字符上限。
	keywordMaxRunes = 100
)

// ErrUnavailable 表示 Redis、MySQL 或读取总期限导致的依赖不可用。
var ErrUnavailable = errors.New("依赖服务不可用")

// ValidationError 表示请求参数不符合规则，由 handler 映射为 400。
type ValidationError struct {
	Message string
}

// Error 实现 error 接口。
func (e *ValidationError) Error() string { return e.Message }

func invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}

// NormalizeQuery 去除首尾空白、折叠内部连续空白并校验长度与控制字符。
func NormalizeQuery(raw string) (string, error) {
	fields := strings.Fields(raw)
	normalized := strings.Join(fields, " ")
	if normalized == "" {
		return "", invalid("q 不能为空")
	}
	for _, r := range normalized {
		if r == 0 || unicode.IsControl(r) {
			return "", invalid("q 不能包含控制字符")
		}
	}
	if n := utf8.RuneCountInString(normalized); n < 1 || n > maxQueryRunes {
		return "", invalid("q 长度必须为 1-%d 个字符", maxQueryRunes)
	}
	return normalized, nil
}

// NormalizeKeyword 返回用于记录与展示的小写搜索词。
func NormalizeKeyword(normalizedQuery string) string {
	return strings.ToLower(normalizedQuery)
}

// EscapeLike 依次转义 LIKE 模式中的反斜杠、百分号与下划线。
func EscapeLike(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `%`, `\%`)
	value = strings.ReplaceAll(value, `_`, `\_`)
	return value
}

// LikePattern 返回包含字面子串的 LIKE 模式。
func LikePattern(normalizedQuery string) string {
	return "%" + EscapeLike(normalizedQuery) + "%"
}

// KeywordHash 返回关键词小写形式的 SHA-256 十六进制摘要。
func KeywordHash(keyword string) string {
	sum := sha256.Sum256([]byte(keyword))
	return hex.EncodeToString(sum[:])
}

// FormatID 把雪花 ID 转成十进制字符串。
func FormatID(id int64) string {
	return strconv.FormatInt(id, 10)
}
