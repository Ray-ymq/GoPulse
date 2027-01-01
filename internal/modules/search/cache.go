package search

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

const (
	readSnapshotScript = `
if redis.call('EXISTS', KEYS[2]) == 0 then
  return {0}
end
local entries = redis.call('ZREVRANGE', KEYS[1], 0, -1, 'WITHSCORES')
table.insert(entries, 1, 1)
return entries
`

	acquireMissLockScript = `
if redis.call('EXISTS', KEYS[1]) == 1 then
  return 2
end
if not redis.call('SET', KEYS[2], ARGV[1], 'NX', 'PX', ARGV[2]) then
  return 0
end
return 1
`

	releaseLockScript = `
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`

	publishSnapshotScript = `
if redis.call('GET', KEYS[3]) ~= ARGV[1] then
  return 0
end
local expectedCount = tonumber(ARGV[3])
if expectedCount < 0 or redis.call('ZCARD', KEYS[4]) ~= expectedCount then
  return 0
end
local ttl = tonumber(ARGV[2])
if expectedCount > 0 then
  redis.call('RENAME', KEYS[4], KEYS[1])
  redis.call('PEXPIRE', KEYS[1], ttl)
else
  redis.call('DEL', KEYS[1])
end
redis.call('SET', KEYS[2], '1', 'PX', ttl)
redis.call('DEL', KEYS[3])
return 1
`
)

// maxSafeInteger 是 float64 可精确表示的最大整数 2^53-1。
const maxSafeInteger int64 = 9007199254740991

// MissLockState 是读取未命中时获取构建锁的结果。
type MissLockState int

const (
	// MissLockBusy 表示其他构建者持有锁。
	MissLockBusy MissLockState = iota
	// MissLockAcquired 表示当前请求取得锁。
	MissLockAcquired
	// MissLockReady 表示复查时快照已就绪。
	MissLockReady
)

// Cache 封装热搜词的 Redis Key 与原子脚本，以及搜索词去重 Key。
type Cache struct {
	client  redis.Cmdable
	rankTTL time.Duration
	lockTTL time.Duration
	log     *zap.Logger
}

// NewCache 创建热搜词缓存。rankTTL 为榜单与就绪标记 TTL，lockTTL 为构建锁 TTL。
func NewCache(client redis.Cmdable, rankTTL, lockTTL time.Duration) *Cache {
	if rankTTL <= 0 {
		rankTTL = 30 * time.Minute
	}
	if lockTTL <= 0 {
		lockTTL = 10 * time.Second
	}
	return &Cache{client: client, rankTTL: rankTTL, lockTTL: lockTTL, log: zap.NewNop()}
}

// SetLogger 设置缓存日志器；nil 时保持空日志器。
func (c *Cache) SetLogger(log *zap.Logger) {
	if log != nil {
		c.log = log
	}
}

// RankKey 返回热搜词正式榜单 Key。
func RankKey() string { return "hot:search:rank" }

// ReadyKey 返回热搜词榜单就绪标记 Key。
func ReadyKey() string { return "hot:search:rank:ready" }

// LockKey 返回热搜词构建锁 Key。
func LockKey() string { return "hot:search:rank:lock" }

// TempKey 返回某次构建独占的临时榜单 Key。
func TempKey(token string) string { return "hot:search:rank:tmp:" + token }

// DedupeKey 返回主体与关键词摘要对应的去重 Key。
func DedupeKey(scope, keyword string) string {
	return "search:term:dedupe:" + scope + ":" + KeywordHash(keyword)
}

// ReadSnapshot 原子读取就绪标记与热搜词候选。
// ready 为 false 表示未命中；ready 为 true 且 terms 为空表示有效空榜单。
func (c *Cache) ReadSnapshot(ctx context.Context) (bool, []HotTerm, error) {
	raw, err := c.client.Eval(ctx, readSnapshotScript, []string{RankKey(), ReadyKey()}).Result()
	if err != nil {
		return false, nil, fmt.Errorf("读取热搜词快照: %w", err)
	}
	values, ok := raw.([]interface{})
	if !ok || len(values) == 0 {
		return false, nil, fmt.Errorf("读取热搜词快照: 响应格式异常")
	}
	state, ok := toInt64(values[0])
	if !ok {
		return false, nil, fmt.Errorf("读取热搜词快照: 状态格式异常")
	}
	if state == 0 {
		return false, nil, nil
	}

	entries := values[1:]
	terms := make([]HotTerm, 0, len(entries)/2)
	for i := 0; i+1 < len(entries); i += 2 {
		keyword, ok := entries[i].(string)
		if !ok {
			c.log.Warn("热搜词 member 类型异常，跳过", zap.Any("member", entries[i]))
			continue
		}
		scoreText, ok := entries[i+1].(string)
		if !ok {
			c.log.Warn("热搜词 score 类型异常，跳过", zap.String("keyword", keyword))
			continue
		}
		score, err := strconv.ParseFloat(scoreText, 64)
		if err != nil || math.IsNaN(score) || math.IsInf(score, 0) ||
			score != math.Trunc(score) || score < 1 || score > float64(maxSafeInteger) {
			c.log.Warn("热搜词 score 非法，跳过",
				zap.String("keyword", keyword), zap.String("score", scoreText))
			continue
		}
		if keyword == "" || utf8.RuneCountInString(keyword) > keywordMaxRunes {
			c.log.Warn("热搜词 member 非法，跳过", zap.String("keyword", keyword))
			continue
		}
		terms = append(terms, HotTerm{Keyword: keyword, SearchCount: int64(score)})
	}
	return true, terms, nil
}

// AcquireMissLock 在读取未命中时获取构建锁；就绪标记已存在时返回 MissLockReady。
func (c *Cache) AcquireMissLock(ctx context.Context) (MissLockState, string, error) {
	token, err := newLockToken()
	if err != nil {
		return MissLockBusy, "", err
	}
	raw, err := c.client.Eval(ctx, acquireMissLockScript,
		[]string{ReadyKey(), LockKey()}, token, c.lockTTL.Milliseconds(),
	).Result()
	if err != nil {
		return MissLockBusy, "", fmt.Errorf("获取热搜词构建锁: %w", err)
	}
	code, ok := toInt64(raw)
	if !ok {
		return MissLockBusy, "", fmt.Errorf("获取热搜词构建锁: 响应格式异常")
	}
	switch code {
	case 1:
		return MissLockAcquired, token, nil
	case 2:
		return MissLockReady, token, nil
	default:
		return MissLockBusy, token, nil
	}
}

// AcquireRefreshLock 为定时刷新获取构建锁；不检查就绪标记。
func (c *Cache) AcquireRefreshLock(ctx context.Context) (string, bool, error) {
	token, err := newLockToken()
	if err != nil {
		return "", false, err
	}
	acquired, err := c.client.SetNX(ctx, LockKey(), token, c.lockTTL).Result()
	if err != nil {
		return "", false, fmt.Errorf("获取热搜词刷新锁: %w", err)
	}
	if !acquired {
		return "", false, nil
	}
	return token, true, nil
}

// ReleaseLock 仅当锁仍属于本次构建时删除。
func (c *Cache) ReleaseLock(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	if err := c.client.Eval(ctx, releaseLockScript, []string{LockKey()}, token).Err(); err != nil {
		return fmt.Errorf("释放热搜词构建锁: %w", err)
	}
	return nil
}

// WriteTemp 把一次构建的快照写入独占临时 Key，并设置 TTL。
func (c *Cache) WriteTemp(ctx context.Context, token string, terms []HotTerm) error {
	if token == "" {
		return fmt.Errorf("写入热搜词临时榜单: token 为空")
	}
	if len(terms) == 0 {
		return nil
	}
	key := TempKey(token)
	members := make([]redis.Z, 0, len(terms))
	for _, term := range terms {
		members = append(members, redis.Z{
			Score:  float64(term.SearchCount),
			Member: term.Keyword,
		})
	}
	cmds, err := c.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.Del(ctx, key)
		pipe.ZAdd(ctx, key, members...)
		pipe.PExpire(ctx, key, c.rankTTL)
		return nil
	})
	if err != nil {
		return fmt.Errorf("写入热搜词临时榜单: %w", err)
	}
	for _, cmd := range cmds {
		if cmdErr := cmd.Err(); cmdErr != nil {
			return fmt.Errorf("写入热搜词临时榜单: %w", cmdErr)
		}
	}
	return nil
}

// DeleteTemp 尽力删除本构建的临时 Key。
func (c *Cache) DeleteTemp(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	if err := c.client.Del(ctx, TempKey(token)).Err(); err != nil {
		return fmt.Errorf("清理热搜词临时榜单: %w", err)
	}
	return nil
}

// Publish 校验锁 token 和临时榜单条目数后，原子替换正式榜单、设置就绪标记并删除锁。
func (c *Cache) Publish(ctx context.Context, token string, expectedCount int) (bool, error) {
	raw, err := c.client.Eval(ctx, publishSnapshotScript,
		[]string{RankKey(), ReadyKey(), LockKey(), TempKey(token)},
		token, c.rankTTL.Milliseconds(), expectedCount,
	).Result()
	if err != nil {
		return false, fmt.Errorf("发布热搜词快照: %w", err)
	}
	code, ok := toInt64(raw)
	if !ok {
		return false, fmt.Errorf("发布热搜词快照: 响应格式异常")
	}
	return code == 1, nil
}

// AcquireDedupe 通过 SET NX PX 原子抢占同一主体+关键词的去重窗口。
func (c *Cache) AcquireDedupe(ctx context.Context, scope, keyword string, ttl time.Duration) (bool, error) {
	if ttl <= 0 {
		return false, fmt.Errorf("去重窗口必须大于 0")
	}
	acquired, err := c.client.SetNX(ctx, DedupeKey(scope, keyword), "1", ttl).Result()
	if err != nil {
		return false, fmt.Errorf("抢占搜索词去重 Key: %w", err)
	}
	return acquired, nil
}

func toInt64(value interface{}) (int64, bool) {
	switch v := value.(type) {
	case int64:
		return v, true
	case string:
		n, err := strconv.ParseInt(v, 10, 64)
		return n, err == nil
	case []byte:
		n, err := strconv.ParseInt(string(v), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func newLockToken() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("生成热搜词构建锁 token: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}
