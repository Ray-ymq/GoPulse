package interaction

import (
	"errors"
	"strings"
	"testing"

	"gopulse/internal/config"
)

// testPageConfig 是处理器与 service 测试共用的分页参数。
var testPageConfig = config.InteractionPageConfig{DefaultLimit: 20, MaxLimit: 50}

func TestValidateCommentContent(t *testing.T) {
	valid := map[string]string{
		"单个字符":    "好",
		"恰好 1000": strings.Repeat("好", 1000),
		"首尾空白被去除": "  你好  ",
		"内部空白保留":  "你 好\n第二行",
	}
	for name, raw := range valid {
		t.Run(name, func(t *testing.T) {
			content, err := validateCommentContent(raw)
			if err != nil {
				t.Fatalf("应通过校验: %v", err)
			}
			if content != strings.TrimSpace(raw) {
				t.Errorf("content = %q, want %q", content, strings.TrimSpace(raw))
			}
		})
	}

	invalid := map[string]string{
		"空字符串":    "",
		"全空白":     "   \n\t ",
		"超过 1000": strings.Repeat("好", 1001),
		"含 NUL":   "a\x00b",
		"仅 NUL":   "\x00",
	}
	for name, raw := range invalid {
		t.Run(name, func(t *testing.T) {
			var validation *ValidationError
			if _, err := validateCommentContent(raw); !errors.As(err, &validation) {
				t.Fatalf("应返回 ValidationError，实际为 %v", err)
			}
		})
	}
}

func TestDecodeCreateComment(t *testing.T) {
	in, err := decodeCreateComment([]byte(`{"content":" hi "}`))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if in.Content == nil || *in.Content != " hi " {
		t.Errorf("content = %v", in.Content)
	}

	// null 与缺少字段都落到 Content == nil，由 service 统一报参数错误。
	for _, body := range []string{`{"content":null}`, `{}`} {
		in, err := decodeCreateComment([]byte(body))
		if err != nil {
			t.Fatalf("%s 解析失败: %v", body, err)
		}
		if in.Content != nil {
			t.Errorf("%s content = %v, want nil", body, in.Content)
		}
	}

	cases := map[string]string{
		"空请求体":   ``,
		"非 JSON": `not-json`,
		"字段类型错误": `{"content":1}`,
		"未定义字段":  `{"content":"a","user_id":"9"}`,
		"尾随内容":   `{"content":"a"}{}`,
		"数组":     `[]`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			var validation *ValidationError
			if _, err := decodeCreateComment([]byte(body)); !errors.As(err, &validation) {
				t.Fatalf("应返回 ValidationError，实际为 %v", err)
			}
		})
	}
}

func TestParsePathID(t *testing.T) {
	if id, err := parsePathID("2131807509009141760", "postId"); err != nil || id != 2131807509009141760 {
		t.Fatalf("合法 ID 解析失败: id=%d err=%v", id, err)
	}
	for _, raw := range []string{"", "0", "-1", "+1", " 1", "1 ", "01", "abc", "1.0", "9223372036854775808"} {
		var validation *ValidationError
		if _, err := parsePathID(raw, "postId"); !errors.As(err, &validation) {
			t.Fatalf("id=%q 应返回 ValidationError，实际为 %v", raw, err)
		}
	}
}

func TestParsePage(t *testing.T) {
	query, err := parsePage(ListInput{}, testPageConfig)
	if err != nil {
		t.Fatalf("空参数应使用默认值: %v", err)
	}
	if query.Limit != 20 || query.Cursor != 0 {
		t.Errorf("query = %+v, want limit=20 cursor=0", query)
	}

	query, err = parsePage(ListInput{Cursor: "100", Limit: "50"}, testPageConfig)
	if err != nil {
		t.Fatalf("边界参数应通过: %v", err)
	}
	if query.Limit != 50 || query.Cursor != 100 {
		t.Errorf("query = %+v, want limit=50 cursor=100", query)
	}

	// 空字符串按未提供处理。
	if query, err = parsePage(ListInput{Cursor: "", Limit: ""}, testPageConfig); err != nil {
		t.Fatalf("空字符串应按未提供处理: %v", err)
	}
	if query.Limit != 20 || query.Cursor != 0 {
		t.Errorf("query = %+v, want 默认值", query)
	}

	invalid := []ListInput{
		{Limit: "0"},
		{Limit: "51"},
		{Limit: "abc"},
		{Limit: "01"},
		{Cursor: "0"},
		{Cursor: "abc"},
		{Cursor: "01"},
		{Cursor: "-1"},
	}
	for _, in := range invalid {
		var validation *ValidationError
		if _, err := parsePage(in, testPageConfig); !errors.As(err, &validation) {
			t.Fatalf("%+v 应返回 ValidationError，实际为 %v", in, err)
		}
	}
}
