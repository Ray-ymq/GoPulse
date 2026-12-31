package outbox

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

func TestNewEnvelopeRoundTrip(t *testing.T) {
	payload := json.RawMessage(`{"actor_id":"2131807509009141000","receiver_id":"2131807509009142000"}`)
	env, err := NewEnvelope(2131807509009141760, TypeFollowCreated, 1797147882000, payload)
	if err != nil {
		t.Fatalf("构造信封失败: %v", err)
	}
	if env.ID != "2131807509009141760" {
		t.Errorf("id = %q", env.ID)
	}
	if env.CreatedAt().UnixMilli() != 1797147882000 {
		t.Errorf("created_at = %v", env.CreatedAt())
	}

	body, err := env.Marshal()
	if err != nil {
		t.Fatalf("序列化信封失败: %v", err)
	}
	decoded, err := DecodeEnvelope(body)
	if err != nil {
		t.Fatalf("解码信封失败: %v", err)
	}
	if decoded.ID != env.ID || decoded.Type != env.Type || decoded.CreatedAtMS != env.CreatedAtMS {
		t.Errorf("往返后信封不一致: %+v", decoded)
	}
	// payload 必须原样保留，不重新排序或压缩。
	if string(decoded.Payload) != string(payload) {
		t.Errorf("payload 被改写: %s", decoded.Payload)
	}
}

func TestNewEnvelopeRejectsInvalidInput(t *testing.T) {
	valid := json.RawMessage(`{}`)
	cases := []struct {
		name        string
		id          int64
		typ         Type
		createdAtMS int64
		payload     json.RawMessage
	}{
		{"ID 为零", 0, TypeFollowCreated, 1, valid},
		{"ID 为负", -1, TypeFollowCreated, 1, valid},
		{"类型为空", 1, "", 1, valid},
		{"时间为零", 1, TypeFollowCreated, 0, valid},
		{"payload 为空", 1, TypeFollowCreated, 1, nil},
		{"payload 是数组", 1, TypeFollowCreated, 1, json.RawMessage(`[]`)},
		{"payload 是 null", 1, TypeFollowCreated, 1, json.RawMessage(`null`)},
		{"payload 非法 JSON", 1, TypeFollowCreated, 1, json.RawMessage(`{`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewEnvelope(tc.id, tc.typ, tc.createdAtMS, tc.payload); err == nil {
				t.Fatal("期望构造失败，实际通过")
			}
		})
	}
}

func TestEnvelopeCreatedAtRange(t *testing.T) {
	lastMS := time.Date(9999, time.December, 31, 23, 59, 59, 999000000, time.UTC).UnixMilli()
	cases := []struct {
		name        string
		createdAtMS int64
		wantErr     bool
	}{
		{"最小 int64", math.MinInt64, true},
		{"负时间", -1, true},
		{"零时间", 0, true},
		{"最小合法时间", 1, false},
		{"最大合法时间", lastMS, false},
		{"公元 10000 年", lastMS + 1, true},
		{"最大 int64", math.MaxInt64, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewEnvelope(1, TypeFollowCreated, tc.createdAtMS, json.RawMessage(`{}`)); (err != nil) != tc.wantErr {
				t.Errorf("NewEnvelope(%d) 错误 = %v，预期失败 = %v", tc.createdAtMS, err, tc.wantErr)
			}

			// 直接序列化，验证外部消息不能绕过构造函数的时间限制。
			body, err := json.Marshal(Envelope{
				ID: "1", Type: TypeFollowCreated, CreatedAtMS: tc.createdAtMS, Payload: json.RawMessage(`{}`),
			})
			if err != nil {
				t.Fatalf("序列化信封失败: %v", err)
			}
			if _, err := DecodeEnvelope(body); (err != nil) != tc.wantErr {
				t.Errorf("DecodeEnvelope(%d) 错误 = %v，预期失败 = %v", tc.createdAtMS, err, tc.wantErr)
			}
		})
	}
}

func TestDecodeEnvelopeRejectsInvalidBody(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"空消息体", ``},
		{"非 JSON", `not-json`},
		{"JSON 数组", `[]`},
		{"缺少 id", `{"type":"follow_created","created_at_ms":1,"payload":{}}`},
		{"id 带前导零", `{"id":"01","type":"follow_created","created_at_ms":1,"payload":{}}`},
		{"id 带符号", `{"id":"+1","type":"follow_created","created_at_ms":1,"payload":{}}`},
		{"id 为负", `{"id":"-1","type":"follow_created","created_at_ms":1,"payload":{}}`},
		{"id 为小数", `{"id":"1.0","type":"follow_created","created_at_ms":1,"payload":{}}`},
		{"id 溢出", `{"id":"9223372036854775808","type":"follow_created","created_at_ms":1,"payload":{}}`},
		{"id 是数字", `{"id":1,"type":"follow_created","created_at_ms":1,"payload":{}}`},
		{"缺少 type", `{"id":"1","created_at_ms":1,"payload":{}}`},
		{"缺少时间", `{"id":"1","type":"follow_created","payload":{}}`},
		{"时间为负", `{"id":"1","type":"follow_created","created_at_ms":-5,"payload":{}}`},
		{"缺少 payload", `{"id":"1","type":"follow_created","created_at_ms":1}`},
		{"payload 是字符串", `{"id":"1","type":"follow_created","created_at_ms":1,"payload":"x"}`},
		{"payload 是数组", `{"id":"1","type":"follow_created","created_at_ms":1,"payload":[]}`},
		{"未定义字段", `{"id":"1","type":"follow_created","created_at_ms":1,"payload":{},"extra":1}`},
		{"尾随内容", `{"id":"1","type":"follow_created","created_at_ms":1,"payload":{}}{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeEnvelope([]byte(tc.body)); err == nil {
				t.Fatal("期望解码失败，实际通过")
			}
		})
	}
}

func TestDecodeEnvelopeAcceptsUnknownType(t *testing.T) {
	// 类型识别由消费者按分支处理，信封层只要求非空。
	body := []byte(`{"id":"1","type":"like_created","created_at_ms":1,"payload":{}}`)
	env, err := DecodeEnvelope(body)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if env.Type != Type("like_created") {
		t.Errorf("type = %q", env.Type)
	}
}

func TestDecodeFollowCreated(t *testing.T) {
	valid := json.RawMessage(`{"actor_id":"1","receiver_id":"2"}`)
	payload, err := DecodeFollowCreated(valid)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if payload.ActorID != "1" || payload.ReceiverID != "2" {
		t.Errorf("payload = %+v", payload)
	}

	invalid := []string{
		`{}`,
		`{"actor_id":"1"}`,
		`{"receiver_id":"2"}`,
		`{"actor_id":"0","receiver_id":"2"}`,
		`{"actor_id":"1","receiver_id":"-2"}`,
		`{"actor_id":1,"receiver_id":"2"}`,
		`{"actor_id":"1","receiver_id":"2","extra":true}`,
		`[]`,
	}
	for _, raw := range invalid {
		if _, err := DecodeFollowCreated(json.RawMessage(raw)); err == nil {
			t.Errorf("%s 应被拒绝", raw)
		}
	}
}

func TestDecodePostCreated(t *testing.T) {
	valid := json.RawMessage(`{"post_id":"10","actor_id":"1","published_at_ms":1797147882000}`)
	payload, err := DecodePostCreated(valid)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if payload.PostID != "10" || payload.ActorID != "1" || payload.PublishedAtMS != 1797147882000 {
		t.Errorf("payload = %+v", payload)
	}

	invalid := []string{
		`{}`,
		`{"post_id":"10","actor_id":"1"}`,
		`{"actor_id":"1","published_at_ms":1797147882000}`,
		`{"post_id":"0","actor_id":"1","published_at_ms":1797147882000}`,
		`{"post_id":"10","actor_id":"01","published_at_ms":1797147882000}`,
		`{"post_id":"10","actor_id":"1","published_at_ms":0}`,
		`{"post_id":"10","actor_id":"1","published_at_ms":-1}`,
		`{"post_id":"10","actor_id":"1","published_at_ms":253402300800000}`,
		`{"post_id":"10","actor_id":"1","published_at_ms":"1797147882000"}`,
		`{"post_id":"10","actor_id":"1","published_at_ms":1797147882000,"extra":true}`,
		`{"post_id":"10","actor_id":"1","published_at_ms":1797147882000}{}`,
		`[]`,
	}
	for _, raw := range invalid {
		if _, err := DecodePostCreated(json.RawMessage(raw)); err == nil {
			t.Errorf("%s 应被拒绝", raw)
		}
	}
}

func TestDecodeLikeCreated(t *testing.T) {
	payload, err := DecodeLikeCreated(json.RawMessage(`{"post_id":"10","actor_id":"1","receiver_id":"2"}`))
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if payload.PostID != "10" || payload.ActorID != "1" || payload.ReceiverID != "2" {
		t.Errorf("payload = %+v", payload)
	}

	invalid := []string{
		`{}`,
		`{"post_id":"10","actor_id":"1"}`,
		`{"actor_id":"1","receiver_id":"2"}`,
		`{"post_id":"0","actor_id":"1","receiver_id":"2"}`,
		`{"post_id":"10","actor_id":"01","receiver_id":"2"}`,
		`{"post_id":"10","actor_id":"1","receiver_id":"-2"}`,
		`{"post_id":10,"actor_id":"1","receiver_id":"2"}`,
		`{"post_id":"10","actor_id":"1","receiver_id":"2","extra":true}`,
		`{"post_id":"10","actor_id":"1","receiver_id":"2"}{}`,
		`[]`,
	}
	for _, raw := range invalid {
		if _, err := DecodeLikeCreated(json.RawMessage(raw)); err == nil {
			t.Errorf("%s 应被拒绝", raw)
		}
	}
}

func TestDecodeCommentCreated(t *testing.T) {
	payload, err := DecodeCommentCreated(
		json.RawMessage(`{"post_id":"10","comment_id":"11","actor_id":"1","receiver_id":"2"}`),
	)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if payload.PostID != "10" || payload.CommentID != "11" || payload.ActorID != "1" || payload.ReceiverID != "2" {
		t.Errorf("payload = %+v", payload)
	}

	invalid := []string{
		`{}`,
		`{"post_id":"10","comment_id":"11","actor_id":"1"}`,
		`{"post_id":"10","comment_id":"0","actor_id":"1","receiver_id":"2"}`,
		`{"post_id":"10","comment_id":"11","actor_id":"1","receiver_id":"02"}`,
		`{"comment_id":"11","actor_id":"1","receiver_id":"2"}`,
		`{"post_id":"10","comment_id":"11","actor_id":"1","receiver_id":"2","extra":true}`,
		`null`,
	}
	for _, raw := range invalid {
		if _, err := DecodeCommentCreated(json.RawMessage(raw)); err == nil {
			t.Errorf("%s 应被拒绝", raw)
		}
	}
}

func TestDecodeCommentReplyCreated(t *testing.T) {
	valid := json.RawMessage(`{"post_id":"10","comment_id":"11","root_id":"12","parent_id":"13","actor_id":"1","receiver_id":"2"}`)
	payload, err := DecodeCommentReplyCreated(valid)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if payload.PostID != "10" || payload.CommentID != "11" || payload.RootID != "12" ||
		payload.ParentID != "13" || payload.ActorID != "1" || payload.ReceiverID != "2" {
		t.Errorf("payload = %+v", payload)
	}
	invalid := []string{
		`{}`,
		`{"post_id":"10","comment_id":"11","root_id":"12","parent_id":"13","actor_id":"1"}`,
		`{"post_id":"10","comment_id":"11","root_id":"0","parent_id":"13","actor_id":"1","receiver_id":"2"}`,
		`{"post_id":"10","comment_id":"011","root_id":"12","parent_id":"13","actor_id":"1","receiver_id":"2"}`,
		`{"post_id":"10","comment_id":"11","root_id":"12","parent_id":"13","actor_id":"1","receiver_id":"2","extra":1}`,
	}
	for _, raw := range invalid {
		if _, err := DecodeCommentReplyCreated(json.RawMessage(raw)); err == nil {
			t.Errorf("%s 应被拒绝", raw)
		}
	}
}

func TestDecodeCommentLikeCreated(t *testing.T) {
	payload, err := DecodeCommentLikeCreated(
		json.RawMessage(`{"post_id":"10","comment_id":"11","root_id":"0","actor_id":"1","receiver_id":"2"}`),
	)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if payload.RootID != "0" || payload.CommentID != "11" {
		t.Errorf("payload = %+v", payload)
	}
	if _, err := DecodeCommentLikeCreated(
		json.RawMessage(`{"post_id":"10","comment_id":"11","root_id":"12","actor_id":"1","receiver_id":"2"}`),
	); err != nil {
		t.Fatalf("回复点赞 payload 应可解码: %v", err)
	}
	invalid := []string{
		`{}`,
		`{"post_id":"10","comment_id":"11","root_id":"0","actor_id":"1"}`,
		`{"post_id":"10","comment_id":"11","root_id":"00","actor_id":"1","receiver_id":"2"}`,
		`{"post_id":"10","comment_id":"11","root_id":"-1","actor_id":"1","receiver_id":"2"}`,
		`{"post_id":"0","comment_id":"11","root_id":"0","actor_id":"1","receiver_id":"2"}`,
		`{"post_id":"10","comment_id":"11","root_id":"0","actor_id":"1","receiver_id":"2","extra":true}`,
	}
	for _, raw := range invalid {
		if _, err := DecodeCommentLikeCreated(json.RawMessage(raw)); err == nil {
			t.Errorf("%s 应被拒绝", raw)
		}
	}
}

func TestNewCommentEventPayloadsFormatIDs(t *testing.T) {
	reply := NewCommentReplyCreated(10, 11, 12, 13, 1, 2)
	if reply.PostID != "10" || reply.CommentID != "11" || reply.RootID != "12" ||
		reply.ParentID != "13" || reply.ActorID != "1" || reply.ReceiverID != "2" {
		t.Errorf("comment_reply_created payload = %+v", reply)
	}
	body, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeCommentReplyCreated(body); err != nil {
		t.Fatalf("构造函数产出的 reply payload 应可解码: %v", err)
	}
	like := NewCommentLikeCreated(10, 11, 0, 1, 2)
	if like.PostID != "10" || like.CommentID != "11" || like.RootID != "0" ||
		like.ActorID != "1" || like.ReceiverID != "2" {
		t.Errorf("comment_like_created payload = %+v", like)
	}
	body, err = json.Marshal(like)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeCommentLikeCreated(body); err != nil {
		t.Fatalf("构造函数产出的 like payload 应可解码: %v", err)
	}
}

// TestPayloadConstructorsFormatIDs 确认 payload 中的 ID 是不带前导零的十进制字符串。
func TestPayloadConstructorsFormatIDs(t *testing.T) {
	like := NewLikeCreated(10, 1, 2)
	if like.PostID != "10" || like.ActorID != "1" || like.ReceiverID != "2" {
		t.Errorf("like_created payload = %+v", like)
	}
	comment := NewCommentCreated(10, 11, 1, 2)
	if comment.PostID != "10" || comment.CommentID != "11" ||
		comment.ActorID != "1" || comment.ReceiverID != "2" {
		t.Errorf("comment_created payload = %+v", comment)
	}

	body, err := json.Marshal(comment)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if _, err := DecodeCommentCreated(body); err != nil {
		t.Fatalf("构造函数产出的 payload 应可解码: %v", err)
	}
}

func TestParseID(t *testing.T) {
	valid := map[string]int64{
		"1":                   1,
		"2131807509009141760": 2131807509009141760,
	}
	for raw, want := range valid {
		got, err := ParseID(raw)
		if err != nil || got != want {
			t.Errorf("ParseID(%q) = %d, %v", raw, got, err)
		}
	}

	invalid := []string{"", "0", "01", "+1", "-1", " 1", "1 ", "1.0", "abc", "9223372036854775808"}
	for _, raw := range invalid {
		if _, err := ParseID(raw); err == nil {
			t.Errorf("ParseID(%q) 应失败", raw)
		}
	}
}

func TestTypeMandatory(t *testing.T) {
	if !TypeFollowCreated.Mandatory() {
		t.Error("follow_created 必须要求 broker 退回无路由消息")
	}
	if !TypeLikeCreated.Mandatory() {
		t.Error("like_created 有消费队列，必须要求退回无路由消息")
	}
	if !TypeCommentCreated.Mandatory() {
		t.Error("comment_created 有消费队列，必须要求退回无路由消息")
	}
	if !TypeCommentReplyCreated.Mandatory() {
		t.Error("comment_reply_created 有消费队列，必须要求退回无路由消息")
	}
	if !TypeCommentLikeCreated.Mandatory() {
		t.Error("comment_like_created 有消费队列，必须要求退回无路由消息")
	}
	if !TypePostCreated.Mandatory() {
		t.Error("post_created 有 Feed 收件箱消费队列，必须要求退回无路由消息")
	}
	if Type("unknown").Mandatory() {
		t.Error("未知类型默认不要求退回")
	}
}

func TestDecodeEnvelopeErrorMentionsField(t *testing.T) {
	_, err := DecodeEnvelope([]byte(`{"id":1,"type":"follow_created","created_at_ms":1,"payload":{}}`))
	if err == nil {
		t.Fatal("期望解码失败")
	}
	if !strings.Contains(err.Error(), "id") {
		t.Errorf("错误信息 %q 未指明字段", err)
	}
}
