package post

import (
	"errors"
	"strings"
	"testing"
	"time"

	"gopulse/internal/config"
	"gopulse/internal/modules/media"
)

func TestValidateContent(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"1 个码点", "a", "a", false},
		{"去除首尾空白", "  hello \n\t", "hello", false},
		{"去除首尾 Unicode 空白", "\u00a0你好\u2003", "你好", false},
		{"保留内部空白与换行", " a \n b ", "a \n b", false},
		{"2000 个码点", strings.Repeat("字", 2000), strings.Repeat("字", 2000), false},
		{"2001 个码点", strings.Repeat("字", 2001), "", true},
		{"空字符串", "", "", true},
		{"全空白", " \t\n\r", "", true},
		{"含 NUL", "a\x00b", "", true},
		{"只有 NUL", "\x00", "", true},
		// 组合 emoji 占 7 个码点，按码点而非字素簇计算：200 个组合共 1400 码点。
		{"组合 emoji 按码点计算", strings.Repeat("👨‍👩‍👧‍👦", 200), strings.Repeat("👨‍👩‍👧‍👦", 200), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validateContent(tc.in)
			if tc.wantErr {
				var validation *ValidationError
				if !errors.As(err, &validation) {
					t.Fatalf("应返回 ValidationError，实际为 %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("不应报错: %v", err)
			}
			if got != tc.want {
				t.Errorf("正文 = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDecodeCreatePost(t *testing.T) {
	in, err := decodeCreatePost([]byte(`{"content":"  你好  "}`))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if in.Content == nil || *in.Content != "  你好  " {
		t.Errorf("content = %v，解析阶段不应改写正文", in.Content)
	}

	// 缺失字段解析为 nil；显式 null 在解析阶段拒绝。
	in, err = decodeCreatePost([]byte(`{}`))
	if err != nil {
		t.Fatalf("缺失字段解析失败: %v", err)
	}
	if in.Content != nil {
		t.Errorf("缺失 content 应为 nil，实际为 %q", *in.Content)
	}
	var validation *ValidationError
	if _, err := decodeCreatePost([]byte(`{"content":null}`)); !errors.As(err, &validation) {
		t.Fatalf("content null 应返回 ValidationError，实际为 %v", err)
	}

	invalidBodies := map[string]string{
		"类型错误":       `{"content":123}`,
		"未定义字段":      `{"content":"a","author_id":"1"}`,
		"空请求体":       ``,
		"数组":         `[1]`,
		"多个 JSON 对象": `{"content":"a"}{"content":"b"}`,
		"尾随内容":       `{"content":"a"} trailing`,
	}
	for name, body := range invalidBodies {
		t.Run(name, func(t *testing.T) {
			var validation *ValidationError
			if _, err := decodeCreatePost([]byte(body)); !errors.As(err, &validation) {
				t.Fatalf("应返回 ValidationError，实际为 %v", err)
			}
		})
	}
}

func TestParsePage(t *testing.T) {
	cfg := config.PostPageConfig{DefaultLimit: 20, MaxLimit: 50}

	page, err := parsePage(ListInput{}, cfg)
	if err != nil {
		t.Fatalf("默认分页不应报错: %v", err)
	}
	if page.Cursor != 0 || page.Limit != 20 {
		t.Errorf("默认分页 = %+v, want cursor=0 limit=20", page)
	}

	page, err = parsePage(ListInput{Cursor: "123", Limit: "50"}, cfg)
	if err != nil {
		t.Fatalf("合法分页不应报错: %v", err)
	}
	if page.Cursor != 123 || page.Limit != 50 {
		t.Errorf("分页 = %+v, want cursor=123 limit=50", page)
	}

	invalid := []ListInput{
		{Limit: "0"},
		{Limit: "51"},
		{Limit: "-1"},
		{Limit: "1.5"},
		{Limit: " 1"},
		{Limit: "05"},
		{Limit: "abc"},
		{Cursor: "0"},
		{Cursor: "-1"},
		{Cursor: "01"},
		{Cursor: " 1"},
		{Cursor: "abc"},
		{Cursor: "99999999999999999999"},
	}
	for _, in := range invalid {
		t.Run("非法分页 "+in.Cursor+"/"+in.Limit, func(t *testing.T) {
			var validation *ValidationError
			if _, err := parsePage(in, cfg); !errors.As(err, &validation) {
				t.Fatalf("应返回 ValidationError，实际为 %v", err)
			}
		})
	}

	// 上限来自配置：max_limit 为 100 时 100 可用。
	page, err = parsePage(ListInput{Limit: "100"}, config.PostPageConfig{DefaultLimit: 20, MaxLimit: 100})
	if err != nil || page.Limit != 100 {
		t.Fatalf("limit=100 应被接受: page=%+v err=%v", page, err)
	}
}

func TestParsePathID(t *testing.T) {
	id, err := parsePathID("2131807509009141760", "postId")
	if err != nil || id != 2131807509009141760 {
		t.Fatalf("合法 ID 解析失败: id=%d err=%v", id, err)
	}

	invalid := []string{"", "0", "-1", "+1", " 1", "1 ", "01", "1.0", "abc", "99999999999999999999"}
	for _, raw := range invalid {
		t.Run("非法 ID "+raw, func(t *testing.T) {
			var validation *ValidationError
			if _, err := parsePathID(raw, "postId"); !errors.As(err, &validation) {
				t.Fatalf("应返回 ValidationError，实际为 %v", err)
			}
		})
	}
}

func TestNewPageResponseSerializesEmptyItems(t *testing.T) {
	// items 为空时必须是 []，不能是 null；末页 next_cursor 为 null。
	resp := newPageResponse(Page{})
	if resp.Items == nil {
		t.Fatal("空列表的 items 不能是 nil")
	}
	if resp.NextCursor != nil {
		t.Error("末页 next_cursor 应为 nil")
	}

	cursor := int64(42)
	resp = newPageResponse(Page{Items: []Item{{Post: Post{ID: 1}}}, NextCursor: &cursor})
	if resp.NextCursor == nil || *resp.NextCursor != "42" {
		t.Errorf("next_cursor = %v, want 42", resp.NextCursor)
	}
}

func TestDecodePostImageFields(t *testing.T) {
	in, err := decodeCreatePost([]byte(`{"image_ids":["12","11"]}`))
	if err != nil {
		t.Fatalf("纯图片发帖解析失败: %v", err)
	}
	if in.Content != nil || len(in.ImageIDs) != 2 {
		t.Errorf("解析结果 = %+v", in)
	}
	for _, body := range []string{
		`{"image_ids":null}`,
		`{"image_ids":[1]}`,
		`{"content":"a","image_ids":"12"}`,
	} {
		var validation *ValidationError
		if _, err := decodeCreatePost([]byte(body)); !errors.As(err, &validation) {
			t.Errorf("%s 应返回 ValidationError，实际为 %v", body, err)
		}
	}

	update, err := decodeUpdatePost([]byte(`{"image_ids":[]}`))
	if err != nil || !update.ImageIDsSet || len(update.ImageIDs) != 0 {
		t.Errorf("空图片列表解析结果 = %+v, err=%v", update, err)
	}
	var validation *ValidationError
	for _, body := range []string{`{}`, `{"content":null}`, `{"image_ids":null}`} {
		if _, err := decodeUpdatePost([]byte(body)); !errors.As(err, &validation) {
			t.Errorf("%s 应返回 ValidationError，实际为 %v", body, err)
		}
	}
}

func TestItemResponseIncludesImagesAndEditedAt(t *testing.T) {
	edited := time.Date(2026, 12, 18, 1, 2, 3, 0, time.UTC)
	resp := NewItemResponse(Item{
		Post: Post{
			ID: 1, Content: "", CreatedAt: edited, UpdatedAt: edited, EditedAt: &edited,
			Images: []media.Image{{ID: 2, Width: 640, Height: 480}},
		},
		Author: Author{ID: 7, Username: "alice"},
	})
	if resp.EditedAt == nil || *resp.EditedAt != "2026-12-18T01:02:03Z" {
		t.Errorf("edited_at = %v", resp.EditedAt)
	}
	if len(resp.Images) != 1 || resp.Images[0].ID != "2" ||
		resp.Images[0].URL != "/api/v1/images/2" ||
		resp.Images[0].Width != 640 || resp.Images[0].Height != 480 {
		t.Errorf("images = %+v", resp.Images)
	}
	empty := NewItemResponse(Item{Post: Post{ID: 1}})
	if empty.Images == nil || len(empty.Images) != 0 {
		t.Error("无图片时 images 应为空数组，不能是 nil")
	}
	if empty.EditedAt != nil {
		t.Error("未编辑时 edited_at 应为 nil")
	}
}
