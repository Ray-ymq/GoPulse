// Package feed 实现关注页 Feed：post_created 扇出、Redis 收件箱懒重建与双键游标分页。
package feed

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

const (
	// maxCandidates 是每个收件箱最多保留的候选数量。
	maxCandidates = 500
	// candidateTTL 是候选收件箱的空闲过期时间，成功扇出或重建时续期。
	candidateTTL = 7 * 24 * time.Hour
	// readyTTL 是就绪标记的固定有效期，只在重建发布时设置，扇出与读取不续期。
	readyTTL = 7 * 24 * time.Hour
	// followerBatchSize 是扇出时每批查询的粉丝数量。
	followerBatchSize = 500
	// scanBatchSize 是每次从收件箱读取的候选数量。
	scanBatchSize = 100
	// hydrateBatchSize 是每次回查 MySQL 补全帖子的最大候选数量。
	hydrateBatchSize = 200

	// maxPublishedAtMS 是 MySQL DATETIME(3) 可保存的最大 UTC 毫秒时间戳。
	maxPublishedAtMS int64 = 253402300799999 // 9999-12-31 23:59:59.999 UTC

	memberWidth = 20
)

// Candidate 是收件箱中的一条候选，排序键为 (PublishedAtMS, PostID) 降序。
type Candidate struct {
	PostID        int64
	PublishedAtMS int64
}

// Cursor 是 Feed 的排他上界，由发布毫秒时间与帖子 ID 两个键组成。
type Cursor struct {
	PublishedAtMS int64
	PostID        int64
}

// String 返回客户端原样回传的 cursor 字符串。
func (c Cursor) String() string {
	return strconv.FormatInt(c.PublishedAtMS, 10) + ":" + strconv.FormatInt(c.PostID, 10)
}

// Member 返回收件箱 ZSet 使用的 20 位补零帖子 ID。
func (c Candidate) Member() string {
	return FormatMember(c.PostID)
}

// FormatMember 把帖子 ID 格式化为 20 位补零字符串。
func FormatMember(postID int64) string {
	if postID < 0 {
		postID = 0
	}
	return fmt.Sprintf("%0*d", memberWidth, postID)
}

// ParseMember 解析 20 位补零的帖子 ID；非 20 位、非数字、零或溢出一律拒绝。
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

// FollowEdge 是扇出时读取的一条关注关系。
type FollowEdge struct {
	ID         int64
	FollowerID int64
}

// 业务错误。对外只暴露统一文案，底层原因通过 response.Error 的 cause 记录。
var (
	// ErrUnavailable 表示 MySQL、Redis 或读取总期限导致的依赖不可用。
	ErrUnavailable = errors.New("依赖服务不可用")
)

// ValidationError 表示请求字段不符合规则，由 handler 映射为 400。
type ValidationError struct {
	Message string
}

// Error 实现 error 接口。
func (e *ValidationError) Error() string { return e.Message }

func invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}
