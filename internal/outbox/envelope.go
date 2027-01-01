package outbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"
)

// ExchangeName 是所有业务事件共用的 topic exchange，routing key 为事件类型。
const ExchangeName = "gopulse.events"

// maxCreatedAtMS 是 MySQL DATETIME(3) 可保存的最大 UTC 毫秒时间戳。
const maxCreatedAtMS int64 = 253402300799999 // 9999-12-31 23:59:59.999 UTC

// Envelope 是发布到 RabbitMQ 的自包含消息体，payload 与 outbox_events.payload 完全一致。
//
// 信封与 payload 都在本包定义与校验，relay 与消费者不各自拼 JSON。
type Envelope struct {
	// ID 是事件 ID 的十进制字符串，同时作为 AMQP message_id 与 notifications.id。
	ID string `json:"id"`
	// Type 是事件类型，与 outbox_events.type 一致。
	Type Type `json:"type"`
	// CreatedAtMS 是事件创建时间的 Unix 毫秒。
	// AMQP timestamp 只有秒精度，不能用于 notifications.created_at，因此放入消息体。
	CreatedAtMS int64 `json:"created_at_ms"`
	// Payload 原样透传 outbox 中的 JSON 对象，消费方按 Type 解码。
	Payload json.RawMessage `json:"payload"`
}

// NewEnvelope 由待发送事件构造信封。payload 必须是 JSON 对象，ID 必须为正数。
func NewEnvelope(id int64, typ Type, createdAtMS int64, payload json.RawMessage) (Envelope, error) {
	if id <= 0 {
		return Envelope{}, fmt.Errorf("事件 ID 必须为正整数，当前为 %d", id)
	}
	if typ == "" {
		return Envelope{}, errors.New("事件类型不能为空")
	}
	if createdAtMS <= 0 || createdAtMS > maxCreatedAtMS {
		return Envelope{}, fmt.Errorf("事件 %d 的创建时间必须为 1 到 %d 之间的毫秒时间戳，当前为 %d", id, maxCreatedAtMS, createdAtMS)
	}
	if err := validatePayloadObject(payload); err != nil {
		return Envelope{}, fmt.Errorf("事件 %d 的 payload 非法: %w", id, err)
	}
	return Envelope{
		ID:          FormatID(id),
		Type:        typ,
		CreatedAtMS: createdAtMS,
		Payload:     payload,
	}, nil
}

// CreatedAt 返回事件创建时间的 UTC 时间。
func (e Envelope) CreatedAt() time.Time {
	return time.UnixMilli(e.CreatedAtMS).UTC()
}

// EventID 把信封 ID 解析为 int64。DecodeEnvelope 已校验过格式，正常不会失败。
func (e Envelope) EventID() (int64, error) { return ParseID(e.ID) }

// Marshal 把信封序列化为消息体。
func (e Envelope) Marshal() ([]byte, error) {
	body, err := json.Marshal(e)
	if err != nil {
		return nil, fmt.Errorf("序列化事件 %s 的信封: %w", e.ID, err)
	}
	return body, nil
}

// DecodeEnvelope 解析并校验消息体。任何字段缺失、ID 非法、payload 不是 JSON 对象、
// 未定义字段或尾随内容都视为非法信封。
func DecodeEnvelope(body []byte) (Envelope, error) {
	var env Envelope
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&env); err != nil {
		return Envelope{}, describeDecodeError(err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Envelope{}, errors.New("消息体只能包含一个 JSON 对象")
	}

	if _, err := env.EventID(); err != nil {
		return Envelope{}, err
	}
	if env.Type == "" {
		return Envelope{}, errors.New("消息体缺少 type")
	}
	if env.CreatedAtMS <= 0 || env.CreatedAtMS > maxCreatedAtMS {
		return Envelope{}, fmt.Errorf("消息体 created_at_ms 必须在 [1, %d] 范围内，当前为 %d", maxCreatedAtMS, env.CreatedAtMS)
	}
	if err := validatePayloadObject(env.Payload); err != nil {
		return Envelope{}, err
	}
	return env, nil
}

func describeDecodeError(err error) error {
	if errors.Is(err, io.EOF) {
		return errors.New("消息体不能为空")
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		if typeErr.Field == "" {
			return errors.New("消息体字段类型错误")
		}
		return fmt.Errorf("消息体字段 %s 类型错误", typeErr.Field)
	}
	return errors.New("消息体不是合法的 JSON 对象")
}

// validatePayloadObject 要求 payload 是 JSON 对象，避免把 null、数组或标量当成事件数据。
func validatePayloadObject(payload json.RawMessage) error {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return errors.New("payload 不能为空")
	}
	if trimmed[0] != '{' {
		return errors.New("payload 必须是 JSON 对象")
	}
	if !json.Valid(trimmed) {
		return errors.New("payload 不是合法的 JSON")
	}
	return nil
}

// DecodeFollowCreated 解码并校验 follow_created 的 payload。
// 未知字段、缺失字段与非正整数 ID 都返回错误。
func DecodeFollowCreated(payload json.RawMessage) (FollowCreated, error) {
	var p FollowCreated
	if err := decodePayload(payload, &p); err != nil {
		return FollowCreated{}, fmt.Errorf("解码 follow_created payload: %w", err)
	}
	if _, err := ParseID(p.ActorID); err != nil {
		return FollowCreated{}, fmt.Errorf("payload actor_id 非法: %w", err)
	}
	if _, err := ParseID(p.ReceiverID); err != nil {
		return FollowCreated{}, fmt.Errorf("payload receiver_id 非法: %w", err)
	}
	return p, nil
}

// DecodePostCreated 解码并校验 post_created 的 payload。
// 未知字段、缺失字段、非法 ID 与越界的 published_at_ms 都返回错误。
func DecodePostCreated(payload json.RawMessage) (PostCreated, error) {
	var p PostCreated
	if err := decodePayload(payload, &p); err != nil {
		return PostCreated{}, fmt.Errorf("解码 post_created payload: %w", err)
	}
	if _, err := ParseID(p.PostID); err != nil {
		return PostCreated{}, fmt.Errorf("payload post_id 非法: %w", err)
	}
	if _, err := ParseID(p.ActorID); err != nil {
		return PostCreated{}, fmt.Errorf("payload actor_id 非法: %w", err)
	}
	if p.PublishedAtMS <= 0 || p.PublishedAtMS > maxCreatedAtMS {
		return PostCreated{}, fmt.Errorf(
			"payload published_at_ms 必须在 [1, %d] 范围内，当前为 %d",
			maxCreatedAtMS, p.PublishedAtMS,
		)
	}
	return p, nil
}

// DecodeLikeCreated 解码并校验 like_created 的 payload。
// 未知字段、缺失字段与非正整数 ID 都返回错误。
func DecodeLikeCreated(payload json.RawMessage) (LikeCreated, error) {
	var p LikeCreated
	if err := decodePayload(payload, &p); err != nil {
		return LikeCreated{}, fmt.Errorf("解码 like_created payload: %w", err)
	}
	if _, err := ParseID(p.PostID); err != nil {
		return LikeCreated{}, fmt.Errorf("payload post_id 非法: %w", err)
	}
	if _, err := ParseID(p.ActorID); err != nil {
		return LikeCreated{}, fmt.Errorf("payload actor_id 非法: %w", err)
	}
	if _, err := ParseID(p.ReceiverID); err != nil {
		return LikeCreated{}, fmt.Errorf("payload receiver_id 非法: %w", err)
	}
	return p, nil
}

// DecodeCommentCreated 解码并校验 comment_created 的 payload。
// 未知字段、缺失字段与非正整数 ID 都返回错误。
func DecodeCommentCreated(payload json.RawMessage) (CommentCreated, error) {
	var p CommentCreated
	if err := decodePayload(payload, &p); err != nil {
		return CommentCreated{}, fmt.Errorf("解码 comment_created payload: %w", err)
	}
	if _, err := ParseID(p.PostID); err != nil {
		return CommentCreated{}, fmt.Errorf("payload post_id 非法: %w", err)
	}
	if _, err := ParseID(p.CommentID); err != nil {
		return CommentCreated{}, fmt.Errorf("payload comment_id 非法: %w", err)
	}
	if _, err := ParseID(p.ActorID); err != nil {
		return CommentCreated{}, fmt.Errorf("payload actor_id 非法: %w", err)
	}
	if _, err := ParseID(p.ReceiverID); err != nil {
		return CommentCreated{}, fmt.Errorf("payload receiver_id 非法: %w", err)
	}
	return p, nil
}

// DecodeCommentReplyCreated 解码并校验 comment_reply_created 的 payload。
func DecodeCommentReplyCreated(payload json.RawMessage) (CommentReplyCreated, error) {
	var p CommentReplyCreated
	if err := decodePayload(payload, &p); err != nil {
		return CommentReplyCreated{}, fmt.Errorf("解码 comment_reply_created payload: %w", err)
	}
	for field, raw := range map[string]string{
		"post_id":     p.PostID,
		"comment_id":  p.CommentID,
		"root_id":     p.RootID,
		"parent_id":   p.ParentID,
		"actor_id":    p.ActorID,
		"receiver_id": p.ReceiverID,
	} {
		if _, err := ParseID(raw); err != nil {
			return CommentReplyCreated{}, fmt.Errorf("payload %s 非法: %w", field, err)
		}
	}
	return p, nil
}

// DecodeCommentLikeCreated 解码并校验 comment_like_created 的 payload。
// root_id 在一级评论时为 "0"，其余字段必须为正整数 ID。
func DecodeCommentLikeCreated(payload json.RawMessage) (CommentLikeCreated, error) {
	var p CommentLikeCreated
	if err := decodePayload(payload, &p); err != nil {
		return CommentLikeCreated{}, fmt.Errorf("解码 comment_like_created payload: %w", err)
	}
	for field, raw := range map[string]string{
		"post_id":     p.PostID,
		"comment_id":  p.CommentID,
		"actor_id":    p.ActorID,
		"receiver_id": p.ReceiverID,
	} {
		if _, err := ParseID(raw); err != nil {
			return CommentLikeCreated{}, fmt.Errorf("payload %s 非法: %w", field, err)
		}
	}
	if p.RootID != "0" {
		if _, err := ParseID(p.RootID); err != nil {
			return CommentLikeCreated{}, fmt.Errorf("payload root_id 非法: %w", err)
		}
	}
	return p, nil
}

// decodePayload 把 payload 解码到一个 JSON 对象，拒绝未知字段与尾随内容。
func decodePayload(payload json.RawMessage, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("payload 只能包含一个 JSON 对象")
	}
	return nil
}

// ParseID 只接受正十进制整数，不接受符号、空白与前导零，超出 int64 范围同样报错。
// 事件 ID、payload 中的业务 ID 与路径参数都复用这条规则。
func ParseID(raw string) (int64, error) {
	if raw == "" || raw[0] < '1' || raw[0] > '9' {
		return 0, fmt.Errorf("%q 不是正整数", raw)
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, fmt.Errorf("%q 不是正整数", raw)
		}
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q 不是正整数: %w", raw, err)
	}
	return id, nil
}

// Mandatory 决定该类型事件发布时是否要求 broker 在无法路由时退回。
//
// 六类业务事件都有消费队列，无路由说明拓扑缺失，必须退回并保持待发送。
func (t Type) Mandatory() bool {
	switch t {
	case TypePostCreated, TypeFollowCreated, TypeLikeCreated, TypeCommentCreated,
		TypeCommentReplyCreated, TypeCommentLikeCreated:
		return true
	default:
		return false
	}
}
