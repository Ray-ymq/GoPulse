// Package hot 实现热榜：定时从 MySQL 物化 Top100 到 Redis，读取未命中时回源重建或降级。
package hot

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

const (
	// topN 是热榜快照最多保留的帖子数量。
	topN = 100
	// window 是热榜候选帖子的时间窗口。
	window = 24 * time.Hour
	// memberWidth 是 ZSet member 补零后的宽度，与 Feed 保持一致。
	memberWidth = 20
	// batchSize 是一次批量补全查询允许的最大候选数量。
	batchSize = 100
)

// ScoreConfig 是热度计算公式的参数。
type ScoreConfig struct {
	LikeWeight     float64
	CommentWeight  float64
	CollectWeight  float64
	SmoothingHours float64
	Exponent       float64
}

// Candidate 是热榜中的一条候选，Score 为物化时的热度。
type Candidate struct {
	PostID int64
	Score  float64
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
