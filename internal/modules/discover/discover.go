// Package discover 实现发现页推荐 Feed：全局候选快照、个性化过滤与双键游标分页。
package discover

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gopulse/internal/modules/post"
)

const (
	// topN 是推荐快照最多保留的候选数量。
	topN = 500
	// memberWidth 是 ZSet member 补零后的宽度，与 Feed/热榜保持一致。
	memberWidth = 20
	// hydrateBatchSize 是一次批量补全查询允许的最大候选数量。
	hydrateBatchSize = 100
	// maxSafeInteger 是 float64 可精确表示的最大整数 2^53-1。
	maxSafeInteger int64 = 9007199254740991
)

// ScoreConfig 是推荐分计算参数，沿用热榜的互动权重、平滑项与指数。
type ScoreConfig struct {
	LikeWeight     float64
	CommentWeight  float64
	CollectWeight  float64
	SmoothingHours float64
	Exponent       float64
}

// Candidate 是推荐快照中的一条候选，Score 为缩放后的整数推荐分。
type Candidate struct {
	PostID int64
	Score  int64
}

// ScoredItem 是带整数推荐分的帖子补全结果。
type ScoredItem struct {
	Item  post.Item
	Score int64
}

// Cursor 是推荐 Feed 的排他上界，由整数推荐分与帖子 ID 两个键组成。
type Cursor struct {
	Score  int64
	PostID int64
}

// String 返回客户端原样回传的 cursor 字符串。
func (c Cursor) String() string {
	return strconv.FormatInt(c.Score, 10) + ":" + strconv.FormatInt(c.PostID, 10)
}

// ParseCursor 解析双键 cursor：<score>:<post_id>。
// score 只允许 0 或非零开头的无前导零非负十进制整数；post_id 必须为正十进制整数。
func ParseCursor(raw string) (Cursor, error) {
	parts := strings.Split(raw, ":")
	if len(parts) != 2 {
		return Cursor{}, invalid("cursor 必须是 score:post_id 格式")
	}
	score, err := parseNonNegativeDecimal(parts[0])
	if err != nil || score > maxSafeInteger {
		return Cursor{}, invalid("cursor 的 score 非法")
	}
	postID, err := parsePositiveDecimal(parts[1])
	if err != nil {
		return Cursor{}, invalid("cursor 的 post_id 非法")
	}
	return Cursor{Score: score, PostID: postID}, nil
}

// FormatMember 把帖子 ID 格式化为 20 位补零字符串。
func FormatMember(postID int64) string {
	if postID < 0 {
		postID = 0
	}
	return fmt.Sprintf("%0*d", memberWidth, postID)
}

// ParseMember 解析 20 位补零帖子 ID；非 20 位、非数字、零或溢出一律拒绝。
func ParseMember(member string) (int64, bool) {
	if len(member) != memberWidth {
		return 0, false
	}
	for i := 0; i < len(member); i++ {
		if member[i] < '0' || member[i] > '9' {
			return 0, false
		}
	}
	id, err := strconv.ParseInt(member, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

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
