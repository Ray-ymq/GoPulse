package feed

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

const (
	fanoutScript = `
local key = KEYS[1]
local score = ARGV[1]
local member = ARGV[2]
local max = tonumber(ARGV[3])
local ttl = tonumber(ARGV[4])

redis.call('ZADD', key, score, member)
local size = redis.call('ZCARD', key)
if size > max then
  redis.call('ZREMRANGEBYRANK', key, 0, size - max - 1)
end
redis.call('PEXPIRE', key, ttl)
return 1
`

	acquireLockScript = `
if redis.call('EXISTS', KEYS[2]) ~= 0 then
  return 0
end
if not redis.call('SET', KEYS[3], ARGV[1], 'NX', 'PX', ARGV[2]) then
  return 0
end
redis.call('DEL', KEYS[1])
return 1
`

	rebuildPublishScript = `
local feedKey = KEYS[1]
local readyKey = KEYS[2]
local lockKey = KEYS[3]
local token = ARGV[1]

if redis.call('GET', lockKey) ~= token then
  return 0
end

local max = tonumber(ARGV[2])
local feedTTL = tonumber(ARGV[3])
local readyTTL = tonumber(ARGV[4])

for i = 5, #ARGV, 2 do
  redis.call('ZADD', feedKey, ARGV[i], ARGV[i + 1])
end

local size = redis.call('ZCARD', feedKey)
if size > max then
  redis.call('ZREMRANGEBYRANK', feedKey, 0, size - max - 1)
end

if redis.call('ZCARD', feedKey) == 0 then
  redis.call('DEL', feedKey)
else
  redis.call('PEXPIRE', feedKey, feedTTL)
end
redis.call('SET', readyKey, '1', 'PX', readyTTL)
redis.call('DEL', lockKey)
return 1
`

	releaseLockScript = `
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`

	invalidateScript = `
local removed = 0
for i = 1, #KEYS do
  removed = removed + redis.call('DEL', KEYS[i])
end
return removed
`
)

// CacheUserError 为扇出失败补充对应用户 ID，便于日志定位与缓存损坏处理。
type CacheUserError struct {
	UserID int64
	Err    error
}

func (e *CacheUserError) Error() string {
	return fmt.Sprintf("更新用户 %d 的 Feed 收件箱: %v", e.UserID, e.Err)
}

// Unwrap 返回底层错误。
func (e *CacheUserError) Unwrap() error { return e.Err }

// Cache 封装 Feed 的 Redis 数据结构与原子脚本。
type Cache struct {
	client  redis.Cmdable
	lockTTL time.Duration
	log     *zap.Logger
}

// NewCache 创建 Feed 缓存。lockTTL 为重建锁的过期时间。
func NewCache(client redis.Cmdable, lockTTL time.Duration) *Cache {
	if lockTTL <= 0 {
		lockTTL = 10 * time.Second
	}
	return &Cache{client: client, lockTTL: lockTTL, log: zap.NewNop()}
}

// SetLogger 设置缓存日志器；nil 时保持空日志器。
func (c *Cache) SetLogger(log *zap.Logger) {
	if log != nil {
		c.log = log
	}
}

// FeedKey 返回用户候选收件箱 Key。
func FeedKey(userID int64) string {
	return fmt.Sprintf("feed:%d", userID)
}

// ReadyKey 返回用户收件箱就绪标记 Key。
func ReadyKey(userID int64) string {
	return fmt.Sprintf("feed:ready:%d", userID)
}

// LockKey 返回用户收件箱重建锁 Key。
func LockKey(userID int64) string {
	return fmt.Sprintf("feed:lock:%d", userID)
}

// IsReady 报告收件箱是否已完成一次重建或已确认空。
func (c *Cache) IsReady(ctx context.Context, userID int64) (bool, error) {
	exists, err := c.client.Exists(ctx, ReadyKey(userID)).Result()
	if err != nil {
		return false, fmt.Errorf("读取 Feed 就绪标记: %w", err)
	}
	return exists > 0, nil
}

// AcquireLock 仅在收件箱未就绪时获取重建锁，并原子删除重建前的候选。
// 成功时返回本次独有 token；后续扇出会保留到重建发布。
func (c *Cache) AcquireLock(ctx context.Context, userID int64) (string, bool, error) {
	token, err := newLockToken()
	if err != nil {
		return "", false, err
	}
	result, err := c.client.Eval(ctx, acquireLockScript,
		[]string{FeedKey(userID), ReadyKey(userID), LockKey(userID)},
		token, c.lockTTL.Milliseconds(),
	).Int64()
	if err != nil {
		return "", false, fmt.Errorf("获取 Feed 重建锁: %w", err)
	}
	return token, result == 1, nil
}

// ReleaseLock 只在锁仍属于本次重建时删除。
func (c *Cache) ReleaseLock(ctx context.Context, userID int64, token string) error {
	if token == "" {
		return nil
	}
	if err := c.client.Eval(ctx, releaseLockScript, []string{LockKey(userID)}, token).Err(); err != nil {
		return fmt.Errorf("释放 Feed 重建锁: %w", err)
	}
	return nil
}

// PublishRebuild 校验锁 token 后，合并快照与获取锁后的扇出候选，裁剪并设置 TTL 与就绪标记，最后删除锁。
// 返回 false 表示锁已失效、本次重建不得发布。
func (c *Cache) PublishRebuild(ctx context.Context, userID int64, token string, candidates []Candidate) (bool, error) {
	args := make([]any, 0, 4+2*len(candidates))
	args = append(args,
		token,
		maxCandidates,
		candidateTTL.Milliseconds(),
		readyTTL.Milliseconds(),
	)
	for _, candidate := range candidates {
		args = append(args, candidate.PublishedAtMS, candidate.Member())
	}

	result, err := c.client.Eval(ctx, rebuildPublishScript,
		[]string{FeedKey(userID), ReadyKey(userID), LockKey(userID)}, args...,
	).Int64()
	if err != nil {
		return false, fmt.Errorf("发布 Feed 重建结果: %w", err)
	}
	return result == 1, nil
}

// Invalidate 原子删除候选、就绪标记与锁；删除锁可作废并发中的旧重建。
func (c *Cache) Invalidate(ctx context.Context, userID int64) error {
	keys := []string{FeedKey(userID), ReadyKey(userID), LockKey(userID)}
	if err := c.client.Eval(ctx, invalidateScript, keys).Err(); err != nil {
		return fmt.Errorf("删除用户 %d 的 Feed 缓存: %w", userID, err)
	}
	return nil
}

// Fanout 把一条新帖候选写入一批粉丝的收件箱。
// 它只续期候选收件箱，不创建、修改或续期就绪标记。
func (c *Cache) Fanout(ctx context.Context, followerIDs []int64, postID, publishedAtMS int64) error {
	if len(followerIDs) == 0 {
		return nil
	}
	member := FormatMember(postID)
	cmds, err := c.client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for _, followerID := range followerIDs {
			pipe.Eval(ctx, fanoutScript, []string{FeedKey(followerID)},
				publishedAtMS, member, maxCandidates, candidateTTL.Milliseconds())
		}
		return nil
	})
	if len(cmds) == len(followerIDs) {
		for i, cmd := range cmds {
			if cmdErr := cmd.Err(); cmdErr != nil {
				return c.fanoutFailure(ctx, followerIDs[i], cmdErr)
			}
		}
	}
	if err != nil {
		return fmt.Errorf("扇出 Feed 收件箱: %w", err)
	}
	return nil
}

// fanoutFailure 把单个用户的写失败归一化；缓存 Key 类型损坏时删除该用户缓存后重试。
func (c *Cache) fanoutFailure(ctx context.Context, userID int64, err error) error {
	if strings.Contains(strings.ToUpper(err.Error()), "WRONGTYPE") {
		if invErr := c.Invalidate(ctx, userID); invErr != nil {
			return &CacheUserError{UserID: userID, Err: fmt.Errorf("%w; 清理损坏缓存失败: %v", err, invErr)}
		}
	}
	return &CacheUserError{UserID: userID, Err: err}
}

// ScanAfter 返回排他上界 (upper_score, upper_member) 之后的下一批候选，按双键降序排列。
// upper 为 nil 表示从收件箱最大项开始；单次最多返回 count 条。
//
// 收件箱最多 500 条，读取时一次取回当前 ZSet 并在应用层按双键边界截断，
// 避免把 score 与 member 拼成 Redis 不支持的联合范围；非法成员会被跳过。
func (c *Cache) ScanAfter(ctx context.Context, userID int64, upper *Cursor, count int) ([]Candidate, error) {
	if count <= 0 {
		return nil, nil
	}
	entries, err := c.client.ZRevRangeWithScores(ctx, FeedKey(userID), 0, -1).Result()
	if err != nil {
		return nil, fmt.Errorf("读取 Feed 候选: %w", err)
	}

	candidates := make([]Candidate, 0, count)
	for _, entry := range entries {
		member, ok := entry.Member.(string)
		if !ok {
			c.log.Warn("Feed 候选 member 类型异常，跳过",
				zap.Int64("user_id", userID), zap.Any("member", entry.Member))
			continue
		}
		candidate, ok := c.parseCandidate(userID, member, entry.Score)
		if !ok {
			continue
		}
		if upper != nil && !lessThanCursor(candidate, *upper) {
			continue
		}
		candidates = append(candidates, candidate)
		if len(candidates) == count {
			break
		}
	}
	return candidates, nil
}

// lessThanCursor 判断候选是否严格位于 cursor 的排序之后。
func lessThanCursor(candidate Candidate, upper Cursor) bool {
	if candidate.PublishedAtMS != upper.PublishedAtMS {
		return candidate.PublishedAtMS < upper.PublishedAtMS
	}
	return candidate.PostID < upper.PostID
}

func (c *Cache) parseCandidate(userID int64, member string, score float64) (Candidate, bool) {
	postID, ok := ParseMember(member)
	if !ok {
		c.log.Warn("Feed 候选 member 非法，跳过",
			zap.Int64("user_id", userID), zap.String("member", member))
		return Candidate{}, false
	}
	if math.IsNaN(score) || math.IsInf(score, 0) || score != math.Trunc(score) ||
		score < 1 || score > float64(maxPublishedAtMS) {
		c.log.Warn("Feed 候选 score 非法，跳过",
			zap.Int64("user_id", userID), zap.String("member", member), zap.Float64("score", score))
		return Candidate{}, false
	}
	return Candidate{PostID: postID, PublishedAtMS: int64(score)}, true
}

func newLockToken() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("生成 Feed 重建锁 token: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}
