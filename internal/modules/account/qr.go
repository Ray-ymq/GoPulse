package account

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// QRManager 使用 Redis 保存扫码登录票据及状态机。
type QRManager struct {
	client redis.Cmdable
	ttl    time.Duration
}

// NewQRManager 创建扫码票据管理器。
func NewQRManager(client redis.Cmdable, ttl time.Duration) *QRManager {
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	return &QRManager{client: client, ttl: ttl}
}

// QRCreate 是新票据的随机凭证。
type QRCreate struct {
	ID        string
	ScanToken string
	PollToken string
	TTL       time.Duration
}

func qrKey(id string) string { return "qr:login:" + id }

// Create 生成票据与互不相同的扫描、轮询凭证，只保存凭证摘要。
func (m *QRManager) Create(ctx context.Context, ip, ua string) (*QRCreate, error) {
	id, err := randomToken(16)
	if err != nil {
		return nil, err
	}
	scanToken, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	pollToken, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	key := qrKey(id)
	_, err = m.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.HSet(ctx, key,
			"status", "pending",
			"scan_hash", sha256Hex(scanToken),
			"poll_hash", sha256Hex(pollToken),
			"ip", ip,
			"ua", ua,
		)
		pipe.PExpire(ctx, key, m.ttl)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("创建扫码票据: %w", err)
	}
	return &QRCreate{ID: id, ScanToken: scanToken, PollToken: pollToken, TTL: m.ttl}, nil
}

var qrScanScript = redis.NewScript(`
local key = KEYS[1]
if redis.call('EXISTS', key) == 0 then return 'missing' end
if redis.call('HGET', key, 'scan_hash') ~= ARGV[1] then return 'missing' end
if redis.call('HGET', key, 'status') ~= 'pending' then return 'conflict' end
redis.call('HSET', key, 'status', 'scanned', 'scan_user_id', ARGV[2], 'auth_version', ARGV[3])
return 'ok'
`)

// Scan 将票据从 pending 置为 scanned，只有第一个扫码者成功。
func (m *QRManager) Scan(ctx context.Context, id, scanToken string, userID int64, version uint64) (ip, ua string, remaining time.Duration, err error) {
	key := qrKey(id)
	result, err := qrScanScript.Run(ctx, m.client, []string{key},
		sha256Hex(scanToken), strconv.FormatInt(userID, 10), strconv.FormatUint(version, 10),
	).Text()
	if err != nil {
		return "", "", 0, fmt.Errorf("扫码登记: %w", err)
	}
	switch result {
	case "missing":
		return "", "", 0, ErrTicketInvalid
	case "conflict":
		return "", "", 0, ErrTicketConflict
	case "ok":
	default:
		return "", "", 0, fmt.Errorf("扫码脚本返回异常")
	}
	values, err := m.client.HGetAll(ctx, key).Result()
	if err != nil {
		return "", "", 0, fmt.Errorf("读取扫码票据: %w", err)
	}
	ttl, err := m.client.PTTL(ctx, key).Result()
	if err != nil {
		return "", "", 0, fmt.Errorf("读取扫码票据 TTL: %w", err)
	}
	if ttl < 0 {
		ttl = 0
	}
	return values["ip"], values["ua"], ttl, nil
}

var qrConfirmScript = redis.NewScript(`
local key = KEYS[1]
if redis.call('EXISTS', key) == 0 then return 'missing' end
if redis.call('HGET', key, 'scan_hash') ~= ARGV[1] then return 'missing' end
if redis.call('HGET', key, 'status') ~= 'scanned' then return 'conflict' end
if redis.call('HGET', key, 'scan_user_id') ~= ARGV[2] then return 'conflict' end
if redis.call('HGET', key, 'auth_version') ~= ARGV[3] then return 'conflict' end
local status = 'confirmed'
if ARGV[4] == 'deny' then status = 'denied' end
redis.call('HSET', key, 'status', status)
return 'ok'
`)

// Confirm 由同一扫码账号确认或拒绝登录。
func (m *QRManager) Confirm(ctx context.Context, id, scanToken string, userID int64, version uint64, action string) error {
	if action != "confirm" && action != "deny" {
		return invalid("action 必须是 confirm 或 deny")
	}
	result, err := qrConfirmScript.Run(ctx, m.client, []string{qrKey(id)},
		sha256Hex(scanToken), strconv.FormatInt(userID, 10), strconv.FormatUint(version, 10), action,
	).Text()
	if err != nil {
		return fmt.Errorf("扫码确认: %w", err)
	}
	switch result {
	case "missing":
		return ErrTicketInvalid
	case "conflict":
		return ErrTicketConflict
	case "ok":
		return nil
	default:
		return fmt.Errorf("扫码确认脚本返回异常")
	}
}

// QRPollResult 是轮询结果。
type QRPollResult struct {
	Status      string
	ExpiresIn   time.Duration
	UserID      int64
	AuthVersion uint64
}

var qrPollScript = redis.NewScript(`
local key = KEYS[1]
if redis.call('EXISTS', key) == 0 then return {'missing', '0', '', ''} end
if redis.call('HGET', key, 'poll_hash') ~= ARGV[1] then return {'missing', '0', '', ''} end
local status = redis.call('HGET', key, 'status')
local ttl = redis.call('PTTL', key)
if ttl < 0 then ttl = 0 end
if status == 'pending' or status == 'scanned' or status == 'denied' then
  return {status, tostring(ttl), '', ''}
end
if status == 'confirmed' then
  local uid = redis.call('HGET', key, 'scan_user_id')
  local ver = redis.call('HGET', key, 'auth_version')
  redis.call('DEL', key)
  return {'confirmed', '0', uid or '', ver or ''}
end
return {'missing', '0', '', ''}
`)

// Poll 查询票据状态；确认状态原子消费，只允许一个轮询者拿到登录资格。
func (m *QRManager) Poll(ctx context.Context, id, pollToken string) (*QRPollResult, error) {
	values, err := qrPollScript.Run(ctx, m.client, []string{qrKey(id)}, sha256Hex(pollToken)).StringSlice()
	if err != nil {
		return nil, fmt.Errorf("轮询扫码票据: %w", err)
	}
	if len(values) < 4 || values[0] == "missing" {
		return nil, ErrTicketInvalid
	}
	ttlMS, _ := strconv.ParseInt(values[1], 10, 64)
	result := &QRPollResult{Status: values[0], ExpiresIn: time.Duration(ttlMS) * time.Millisecond}
	if values[0] == "confirmed" {
		uid, err := strconv.ParseInt(values[2], 10, 64)
		if err != nil {
			return nil, ErrTicketInvalid
		}
		ver, err := strconv.ParseUint(values[3], 10, 64)
		if err != nil {
			return nil, ErrTicketInvalid
		}
		result.UserID = uid
		result.AuthVersion = ver
	}
	return result, nil
}

var qrCancelScript = redis.NewScript(`
local key = KEYS[1]
if redis.call('EXISTS', key) == 0 then return 0 end
if redis.call('HGET', key, 'poll_hash') ~= ARGV[1] then return 0 end
redis.call('DEL', key)
return 1
`)

// Cancel 由创建者取消票据。
func (m *QRManager) Cancel(ctx context.Context, id, pollToken string) error {
	result, err := qrCancelScript.Run(ctx, m.client, []string{qrKey(id)}, sha256Hex(pollToken)).Int()
	if err != nil {
		return fmt.Errorf("取消扫码票据: %w", err)
	}
	if result == 0 {
		return ErrTicketInvalid
	}
	return nil
}
