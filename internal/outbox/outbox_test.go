package outbox

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestEventTypeValuesMatchDatabaseDesign(t *testing.T) {
	// 取值必须与 outbox_events.type 列注释和数据库设计文档一致。
	cases := map[Type]string{
		TypePostCreated:         "post_created",
		TypeFollowCreated:       "follow_created",
		TypeLikeCreated:         "like_created",
		TypeCommentCreated:      "comment_created",
		TypeCommentReplyCreated: "comment_reply_created",
		TypeCommentLikeCreated:  "comment_like_created",
	}
	for got, want := range cases {
		if string(got) != want {
			t.Errorf("事件类型 = %q, want %q", got, want)
		}
	}
}

func TestNewPostCreatedPayload(t *testing.T) {
	payload := NewPostCreated(2131807509009141760, 42, 1700000000123)

	if payload.PostID != "2131807509009141760" {
		t.Errorf("post_id = %q，应为不带前导零的十进制字符串", payload.PostID)
	}
	if payload.ActorID != "42" {
		t.Errorf("actor_id = %q, want 42", payload.ActorID)
	}
	if payload.PublishedAtMS != 1700000000123 {
		t.Errorf("published_at_ms = %d", payload.PublishedAtMS)
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	// 必需字段只有三个，且 ID 是字符串、时间是 JSON 数字。
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	if len(fields) != 3 {
		t.Errorf("payload 字段 = %v，应只含 post_id/actor_id/published_at_ms", fields)
	}
	if _, ok := fields["post_id"].(string); !ok {
		t.Errorf("post_id 必须是 JSON 字符串，实际为 %T", fields["post_id"])
	}
	if _, ok := fields["actor_id"].(string); !ok {
		t.Errorf("actor_id 必须是 JSON 字符串，实际为 %T", fields["actor_id"])
	}
	if _, ok := fields["published_at_ms"].(float64); !ok {
		t.Errorf("published_at_ms 必须是 JSON 数字，实际为 %T", fields["published_at_ms"])
	}
}

func TestNewFollowCreatedPayload(t *testing.T) {
	payload := NewFollowCreated(7, 9)

	if payload.ActorID != "7" || payload.ReceiverID != "9" {
		t.Errorf("payload = %+v，want actor_id=7 receiver_id=9", payload)
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	// follow_created 不携带关系 ID，与数据库设计的必需字段保持一致。
	if string(raw) != `{"actor_id":"7","receiver_id":"9"}` {
		t.Errorf("payload = %s", raw)
	}
}

func TestFormatIDHasNoLeadingZeros(t *testing.T) {
	cases := map[int64]string{
		0:                   "0",
		1:                   "1",
		42:                  "42",
		2131807509009141760: "2131807509009141760",
	}
	for id, want := range cases {
		if got := FormatID(id); got != want {
			t.Errorf("FormatID(%d) = %q, want %q", id, got, want)
		}
	}
}

func TestAppendRejectsUnserializablePayload(t *testing.T) {
	// payload 无法序列化时必须在执行 SQL 之前失败：这里传 nil 事务，
	// 一旦先访问事务就会 panic，测试通过即说明序列化先于写入。
	err := Append(context.Background(), nil, Event{
		ID:        1,
		Type:      TypePostCreated,
		Payload:   make(chan int),
		CreatedAt: time.Time{},
	})
	if err == nil {
		t.Fatal("无法序列化的 payload 应返回错误")
	}
}
