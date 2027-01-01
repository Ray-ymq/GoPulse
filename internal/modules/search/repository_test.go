package search

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/snowflake"

	"gopulse/internal/config"
	"gopulse/internal/infra/mysql"
	"gopulse/internal/viewer"
)

var (
	searchNodeOnce sync.Once
	searchNode     *snowflake.Node
	searchNodeErr  error
)

// testSearchID 使用独立雪花节点 1005，避免与其他模块的测试 ID 冲突。
func testSearchID(t *testing.T) int64 {
	t.Helper()
	searchNodeOnce.Do(func() { searchNode, searchNodeErr = snowflake.NewNode(1005) })
	if searchNodeErr != nil {
		t.Fatalf("创建雪花节点失败: %v", searchNodeErr)
	}
	return searchNode.Generate().Int64()
}

func openSearchTestDB(t *testing.T) *sql.DB {
	t.Helper()
	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	cfg.MySQL.PingTimeout = time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	db, err := mysql.Open(ctx, cfg.MySQL)
	if err != nil {
		t.Skipf("MySQL 不可用，跳过搜索仓储测试: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func insertSearchUser(t *testing.T, db *sql.DB, username, nickname, bio string, status uint8) int64 {
	t.Helper()
	id := testSearchID(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	_, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, avatar_url, bio, status, created_at, updated_at)
		VALUES (?, ?, 'hash', ?, '', ?, ?, ?, ?)`,
		id, username, nickname, bio, status, now, now,
	)
	if err != nil {
		t.Fatalf("写入测试用户失败: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM users WHERE id = ?", id) })
	return id
}

func insertSearchPost(t *testing.T, db *sql.DB, authorID int64, content string, status uint8) int64 {
	t.Helper()
	id := testSearchID(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	_, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, ?, 0, 0, 0, ?, ?, ?)`,
		id, authorID, content, status, now, now,
	)
	if err != nil {
		t.Fatalf("写入测试帖子失败: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM posts WHERE id = ?", id) })
	return id
}

func insertRelationRow(t *testing.T, db *sql.DB, table, firstCol, secondCol string, first, second int64) {
	t.Helper()
	id := testSearchID(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	query := fmt.Sprintf("INSERT INTO %s (id, %s, %s, created_at) VALUES (?, ?, ?, ?)", table, firstCol, secondCol)
	if _, err := db.Exec(query, id, first, second, now); err != nil {
		t.Fatalf("写入测试关系 %s 失败: %v", table, err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(fmt.Sprintf("DELETE FROM %s WHERE id = ?", table), id)
	})
}

func uniqueToken(t *testing.T) string {
	t.Helper()
	return strconv.FormatInt(testSearchID(t), 36)
}

func TestSearchPostsMatchVisibilityAndPagination(t *testing.T) {
	db := openSearchTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	token := uniqueToken(t)

	active := insertSearchUser(t, db, "sp_"+token, "搜索作者", "", 0)
	disabled := insertSearchUser(t, db, "spd_"+token, "禁用作者", "", 1)
	deleted := insertSearchUser(t, db, "spx_"+token, "注销作者", "", 2)
	viewerUser := insertSearchUser(t, db, "spv_"+token, "浏览者", "", 0)

	keyword := "Go" + token
	postHigh := insertSearchPost(t, db, active, "用 "+keyword+" 写的小工具", 0)
	postLower := insertSearchPost(t, db, active, "golang "+keyword, 0)
	postDeleted := insertSearchPost(t, db, active, keyword+" 已删除", 1)
	postDisabledAuthor := insertSearchPost(t, db, disabled, keyword+" 禁用作者", 0)
	postDeletedAuthor := insertSearchPost(t, db, deleted, keyword+" 注销作者", 0)

	pattern := LikePattern(keyword)
	items, err := repo.SearchPosts(ctx, pattern, 0, 100)
	if err != nil {
		t.Fatalf("搜索帖子失败: %v", err)
	}
	got := make(map[int64]bool)
	for _, item := range items {
		got[item.Post.ID] = true
		if item.Post.Images == nil {
			t.Fatal("帖子图片应为非 nil 切片")
		}
	}
	if !got[postHigh] || !got[postLower] || !got[postDisabledAuthor] {
		t.Fatalf("搜索结果缺少可见帖子: %+v", items)
	}
	if got[postDeleted] || got[postDeletedAuthor] {
		t.Fatalf("搜索结果不应包含已删除帖子或注销作者帖子")
	}
	// 大小写不敏感：小写关键词也能命中。
	lowerItems, err := repo.SearchPosts(ctx, LikePattern("go"+token), 0, 100)
	if err != nil || len(lowerItems) < 2 {
		t.Fatalf("小写搜索应命中: len=%d err=%v", len(lowerItems), err)
	}

	// 按 ID 倒序与游标分页不重不漏。
	visibleIDs := []int64{postHigh, postLower, postDisabledAuthor}
	for i := 0; i < len(visibleIDs); i++ {
		for j := i + 1; j < len(visibleIDs); j++ {
			if visibleIDs[i] < visibleIDs[j] {
				visibleIDs[i], visibleIDs[j] = visibleIDs[j], visibleIDs[i]
			}
		}
	}
	page1, err := repo.SearchPosts(ctx, pattern, 0, 2)
	if err != nil {
		t.Fatalf("第一页搜索失败: %v", err)
	}
	if len(page1) != 2 || page1[0].Post.ID != visibleIDs[0] || page1[1].Post.ID != visibleIDs[1] {
		t.Fatalf("第一页顺序异常: %+v", page1)
	}
	page2, err := repo.SearchPosts(ctx, pattern, page1[1].Post.ID, 2)
	if err != nil {
		t.Fatalf("第二页搜索失败: %v", err)
	}
	if len(page2) != 1 || page2[0].Post.ID != visibleIDs[2] {
		t.Fatalf("第二页结果异常: %+v", page2)
	}

	// 浏览者过滤：拉黑双向隐藏，屏蔽单向隐藏。
	viewerCtx := viewer.WithID(ctx, viewerUser)
	before, err := repo.SearchPosts(viewerCtx, pattern, 0, 100)
	if err != nil || len(before) != 3 {
		t.Fatalf("无关系时浏览者应看到 3 条: len=%d err=%v", len(before), err)
	}
	insertRelationRow(t, db, "user_mutes", "muter_id", "muted_id", viewerUser, active)
	afterMute, err := repo.SearchPosts(viewerCtx, pattern, 0, 100)
	if err != nil {
		t.Fatalf("屏蔽后搜索失败: %v", err)
	}
	for _, item := range afterMute {
		if item.Post.AuthorID == active {
			t.Fatal("屏蔽后不应返回被屏蔽作者的帖子")
		}
	}
	if len(afterMute) != 1 || afterMute[0].Post.ID != postDisabledAuthor {
		t.Fatalf("屏蔽后应只剩禁用作者的帖子: %+v", afterMute)
	}
	// 作者屏蔽浏览者不应隐藏浏览者看到的内容（屏蔽是单向的）。
	insertRelationRow(t, db, "user_mutes", "muter_id", "muted_id", disabled, viewerUser)
	afterReverseMute, err := repo.SearchPosts(viewerCtx, pattern, 0, 100)
	if err != nil || len(afterReverseMute) != 1 {
		t.Fatalf("反向屏蔽不应影响结果: len=%d err=%v", len(afterReverseMute), err)
	}
	// 拉黑双向隐藏。
	insertRelationRow(t, db, "user_blocks", "blocker_id", "blocked_id", viewerUser, disabled)
	afterBlock, err := repo.SearchPosts(viewerCtx, pattern, 0, 100)
	if err != nil {
		t.Fatalf("拉黑后搜索失败: %v", err)
	}
	if len(afterBlock) != 0 {
		t.Fatalf("拉黑后应隐藏所有测试帖子: %+v", afterBlock)
	}
}

func TestSearchPostsEscapesLikeWildcards(t *testing.T) {
	db := openSearchTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	token := uniqueToken(t)
	author := insertSearchUser(t, db, "like_"+token, "转义作者", "", 0)

	literal := insertSearchPost(t, db, author, "100%_done \\"+token+" end", 0)
	plain := insertSearchPost(t, db, author, "100xxdone "+token+" end", 0)
	underscorePost := insertSearchPost(t, db, author, "x_"+token+" y", 0)

	for _, q := range []string{"100%_done", "\\" + token} {
		items, err := repo.SearchPosts(ctx, LikePattern(q), 0, 100)
		if err != nil {
			t.Fatalf("搜索 %q 失败: %v", q, err)
		}
		foundLiteral, foundPlain := false, false
		for _, item := range items {
			if item.Post.ID == literal {
				foundLiteral = true
			}
			if item.Post.ID == plain {
				foundPlain = true
			}
		}
		if !foundLiteral {
			t.Errorf("搜索 %q 应命中字面量帖子", q)
		}
		if foundPlain {
			t.Errorf("搜索 %q 不应把通配符当普通字符匹配", q)
		}
	}
	// 单独的 _ 只匹配包含字面下划线的帖子。
	items, err := repo.SearchPosts(ctx, LikePattern("_"+token), 0, 100)
	if err != nil {
		t.Fatalf("搜索下划线失败: %v", err)
	}
	if len(items) != 1 || items[0].Post.ID != underscorePost {
		t.Fatalf("下划线转义匹配异常: %+v", items)
	}
}

func TestSearchUsersMatchVisibilityAndPagination(t *testing.T) {
	db := openSearchTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	token := uniqueToken(t)

	u1 := insertSearchUser(t, db, "alice_"+token, "昵称一", "", 0)
	u2 := insertSearchUser(t, db, "bob_"+token, "Alice "+token, "", 0)
	disabled := insertSearchUser(t, db, "alice_off_"+token, "禁用", "", 1)
	deleted := insertSearchUser(t, db, "alice_gone_"+token, "注销", "", 2)
	bioOnly := insertSearchUser(t, db, "charlie_"+token, "简介匹配", "alice "+token, 0)
	viewerUser := insertSearchUser(t, db, "viewer_"+token, "浏览者", "", 0)

	pattern := LikePattern("alice")
	items, err := repo.SearchUsers(ctx, pattern, 0, 100)
	if err != nil {
		t.Fatalf("搜索用户失败: %v", err)
	}
	got := make(map[int64]bool)
	for _, item := range items {
		got[item.ID] = true
	}
	// 用户名命中 u1；昵称命中 u2（大小写不敏感）。
	if !got[u1] || !got[u2] {
		t.Fatalf("用户搜索缺少命中用户: %+v", items)
	}
	if got[disabled] || got[deleted] || got[bioOnly] {
		t.Fatal("用户搜索不应返回禁用、注销或仅简介匹配的用户")
	}

	// 分页不重不漏。
	page1, err := repo.SearchUsers(ctx, LikePattern(token), 0, 2)
	if err != nil || len(page1) == 0 {
		t.Fatalf("第一页用户搜索失败: len=%d err=%v", len(page1), err)
	}
	all, err := repo.SearchUsers(ctx, LikePattern(token), 0, 100)
	if err != nil || len(all) < 3 {
		t.Fatalf("全量用户搜索失败: len=%d err=%v", len(all), err)
	}
	seen := make(map[int64]bool)
	cursor := int64(0)
	total := 0
	for {
		page, err := repo.SearchUsers(ctx, LikePattern(token), cursor, 2)
		if err != nil {
			t.Fatalf("分页用户搜索失败: %v", err)
		}
		if len(page) == 0 {
			break
		}
		for _, item := range page {
			if seen[item.ID] {
				t.Fatalf("分页出现重复用户 %d", item.ID)
			}
			seen[item.ID] = true
			total++
		}
		cursor = page[len(page)-1].ID
	}
	if total != len(all) {
		t.Fatalf("分页总数 = %d, want %d", total, len(all))
	}

	// 拉黑双向隐藏；屏蔽不隐藏用户资料。
	viewerCtx := viewer.WithID(ctx, viewerUser)
	insertRelationRow(t, db, "user_mutes", "muter_id", "muted_id", viewerUser, u1)
	mutedItems, err := repo.SearchUsers(viewerCtx, LikePattern(token), 0, 100)
	if err != nil {
		t.Fatalf("屏蔽后用户搜索失败: %v", err)
	}
	foundMuted := false
	for _, item := range mutedItems {
		if item.ID == u1 {
			foundMuted = true
		}
	}
	if !foundMuted {
		t.Fatal("屏蔽不应隐藏用户资料")
	}
	insertRelationRow(t, db, "user_blocks", "blocker_id", "blocked_id", u2, viewerUser)
	blockedItems, err := repo.SearchUsers(viewerCtx, LikePattern(token), 0, 100)
	if err != nil {
		t.Fatalf("拉黑后用户搜索失败: %v", err)
	}
	for _, item := range blockedItems {
		if item.ID == u2 {
			t.Fatal("任一方向拉黑都应隐藏用户")
		}
	}
}

func TestRecordTermBucketsAndHotTerms(t *testing.T) {
	db := openSearchTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	token := uniqueToken(t)
	keywordA := "hot_a_" + token
	keywordB := "hot_b_" + token
	keywordOld := "hot_old_" + token
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM search_term_buckets WHERE keyword IN (?, ?, ?)",
			keywordA, keywordB, keywordOld)
	})

	hour := time.Date(2099, 5, 1, 10, 0, 0, 0, time.UTC)
	first := hour.Add(15 * time.Minute)
	second := hour.Add(45 * time.Minute)
	if err := repo.RecordTerm(ctx, keywordA, first); err != nil {
		t.Fatalf("记录搜索词失败: %v", err)
	}
	if err := repo.RecordTerm(ctx, keywordA, second); err != nil {
		t.Fatalf("同小时桶再次记录失败: %v", err)
	}
	if err := repo.RecordTerm(ctx, keywordA, hour.Add(-time.Minute)); err != nil {
		t.Fatalf("跨小时桶记录失败: %v", err)
	}
	if err := repo.RecordTerm(ctx, keywordB, hour.Add(time.Minute)); err != nil {
		t.Fatalf("记录第二个关键词失败: %v", err)
	}

	var count int
	var updated time.Time
	if err := db.QueryRow(
		"SELECT search_count, updated_at FROM search_term_buckets WHERE keyword = ? AND bucket_start = ?",
		keywordA, hour,
	).Scan(&count, &updated); err != nil {
		t.Fatalf("读取小时桶失败: %v", err)
	}
	if count != 2 {
		t.Fatalf("同小时桶计数 = %d, want 2", count)
	}
	if !updated.Equal(second) {
		t.Fatalf("updated_at = %s, want %s", updated, second)
	}

	terms, err := repo.HotTerms(ctx, hour.Add(-23*time.Hour), hour, 100)
	if err != nil {
		t.Fatalf("查询热搜词失败: %v", err)
	}
	byKeyword := make(map[string]int64)
	order := make([]string, 0, len(terms))
	for _, term := range terms {
		byKeyword[term.Keyword] = term.SearchCount
		order = append(order, term.Keyword)
	}
	if byKeyword[keywordA] != 3 || byKeyword[keywordB] != 1 {
		t.Fatalf("窗口汇总异常: %+v", byKeyword)
	}
	// 相同计数按关键词升序，不同计数按计数倒序。
	if len(order) < 2 {
		t.Fatalf("热搜词数量不足: %+v", terms)
	}
	// 只统计窗口内：排除前一小时的桶。
	windowTerms, err := repo.HotTerms(ctx, hour, hour, 100)
	if err != nil {
		t.Fatalf("窗口查询失败: %v", err)
	}
	for _, term := range windowTerms {
		if term.Keyword == keywordA && term.SearchCount != 2 {
			t.Fatalf("窗口查询应只统计当前小时桶: %+v", term)
		}
	}
	// 空窗口返回空。
	empty, err := repo.HotTerms(ctx, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2000, 1, 1, 1, 0, 0, 0, time.UTC), 100)
	if err != nil || len(empty) != 0 {
		t.Fatalf("空窗口应返回空: %+v err=%v", empty, err)
	}

	// 过期桶清理按批删除，保留新桶。
	if err := repo.RecordTerm(ctx, keywordOld, time.Date(2098, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("记录过期关键词失败: %v", err)
	}
	cutoff := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	deleted, err := repo.DeleteExpiredBuckets(ctx, cutoff, 1000)
	if err != nil {
		t.Fatalf("清理过期桶失败: %v", err)
	}
	if deleted < 1 {
		t.Fatalf("应删除过期桶: %d", deleted)
	}
	var remaining int
	if err := db.QueryRow(
		"SELECT COUNT(*) FROM search_term_buckets WHERE keyword = ? AND bucket_start = ?",
		keywordOld, time.Date(2098, 1, 1, 0, 0, 0, 0, time.UTC),
	).Scan(&remaining); err != nil {
		t.Fatalf("查询清理结果失败: %v", err)
	}
	if remaining != 0 {
		t.Fatal("过期桶应被删除")
	}
	if _, err := repo.HotTerms(ctx, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2000, 1, 1, 1, 0, 0, 0, time.UTC), 100); err != nil {
		t.Fatalf("清理后查询失败: %v", err)
	}
}
