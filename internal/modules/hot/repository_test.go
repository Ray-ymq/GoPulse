package hot

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/snowflake"

	"gopulse/internal/config"
	"gopulse/internal/infra/mysql"
)

var (
	hotNodeOnce sync.Once
	hotNode     *snowflake.Node
	hotNodeErr  error
)

// testHotID 使用独立雪花节点 1004，避免与其他模块的测试 ID 冲突。
func testHotID(t *testing.T) int64 {
	t.Helper()
	hotNodeOnce.Do(func() { hotNode, hotNodeErr = snowflake.NewNode(1004) })
	if hotNodeErr != nil {
		t.Fatalf("创建雪花节点失败: %v", hotNodeErr)
	}
	return hotNode.Generate().Int64()
}

func openHotTestDB(t *testing.T) *sql.DB {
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
		t.Skipf("MySQL 不可用，跳过热榜仓储测试: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func hotTestScore() ScoreConfig {
	return ScoreConfig{LikeWeight: 1, CommentWeight: 3, CollectWeight: 2, SmoothingHours: 2, Exponent: 1.2}
}

func insertHotUser(t *testing.T, db *sql.DB, status uint8) int64 {
	t.Helper()
	id := testHotID(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	_, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, status, created_at, updated_at)
		VALUES (?, ?, 'hash', '热榜测试', ?, ?, ?)`,
		id, "hot_"+strconv.FormatInt(id, 10), status, now, now,
	)
	if err != nil {
		t.Fatalf("写入测试用户失败: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM users WHERE id = ?", id) })
	return id
}

func insertHotPost(t *testing.T, db *sql.DB, id, authorID int64, status uint8, createdAt time.Time, like, comment, collect int) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, authorID, "hot 仓储测试", like, comment, collect, status, createdAt, createdAt,
	)
	if err != nil {
		t.Fatalf("写入测试帖子失败: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM posts WHERE id = ?", id) })
}

func TestSnapshotFiltersWindowStatusAndAuthor(t *testing.T) {
	db := openHotTestDB(t)
	repo := NewRepository(db, hotTestScore())
	ctx := context.Background()
	ref := time.Date(2099, 1, 2, 12, 0, 0, 0, time.UTC)

	activeUser := insertHotUser(t, db, 0)
	disabledUser := insertHotUser(t, db, 1)
	missingAuthor := testHotID(t)

	activeID := testHotID(t)
	disabledID := testHotID(t)
	deletedID := testHotID(t)
	oldID := testHotID(t)
	boundaryID := testHotID(t)
	missingID := testHotID(t)
	futureID := testHotID(t)

	insertHotPost(t, db, activeID, activeUser, 0, ref.Add(-time.Hour), 1, 0, 0)
	insertHotPost(t, db, disabledID, disabledUser, 0, ref.Add(-2*time.Hour), 2, 0, 0)
	insertHotPost(t, db, deletedID, activeUser, 1, ref.Add(-time.Hour), 10, 0, 0)
	insertHotPost(t, db, oldID, activeUser, 0, ref.Add(-window-time.Millisecond), 10, 0, 0)
	insertHotPost(t, db, boundaryID, activeUser, 0, ref.Add(-window), 1, 0, 0)
	insertHotPost(t, db, missingID, missingAuthor, 0, ref.Add(-time.Hour), 5, 0, 0)
	insertHotPost(t, db, futureID, activeUser, 0, ref.Add(time.Hour), 1, 0, 0)

	got, err := repo.Snapshot(ctx, ref)
	if err != nil {
		t.Fatalf("查询快照失败: %v", err)
	}
	ids := make(map[int64]bool, len(got))
	for _, candidate := range got {
		if candidate.PostID <= 0 || math.IsNaN(candidate.Score) || candidate.Score < 0 {
			t.Fatalf("候选异常: %+v", candidate)
		}
		ids[candidate.PostID] = true
	}
	for _, want := range []int64{activeID, disabledID, boundaryID, futureID} {
		if !ids[want] {
			t.Errorf("候选缺少帖子 %d", want)
		}
	}
	for _, unwanted := range []int64{deletedID, oldID, missingID} {
		if ids[unwanted] {
			t.Errorf("候选不应包含帖子 %d", unwanted)
		}
	}
}

func TestSnapshotScoreFormulaTieBreakAndOrder(t *testing.T) {
	db := openHotTestDB(t)
	score := hotTestScore()
	repo := NewRepository(db, score)
	ctx := context.Background()
	ref := time.Date(2099, 1, 3, 12, 0, 0, 0, time.UTC)
	author := insertHotUser(t, db, 0)

	olderHigh := testHotID(t)
	newerLow := testHotID(t)
	tieA := testHotID(t)
	tieB := testHotID(t)
	insertHotPost(t, db, olderHigh, author, 0, ref.Add(-2*time.Hour), 10, 2, 1)
	insertHotPost(t, db, newerLow, author, 0, ref.Add(-time.Hour), 5, 0, 0)
	insertHotPost(t, db, tieA, author, 0, ref.Add(-30*time.Minute), 1, 0, 0)
	insertHotPost(t, db, tieB, author, 0, ref.Add(-30*time.Minute), 1, 0, 0)

	got, err := repo.Snapshot(ctx, ref)
	if err != nil {
		t.Fatalf("查询快照失败: %v", err)
	}
	byID := make(map[int64]float64, len(got))
	for _, candidate := range got {
		byID[candidate.PostID] = candidate.Score
	}

	type expectedRow struct {
		id    int64
		score float64
	}
	calc := func(id int64, ageHours, like, comment, collect float64) expectedRow {
		numerator := like*score.LikeWeight + comment*score.CommentWeight + collect*score.CollectWeight
		denominator := math.Pow(ageHours+score.SmoothingHours, score.Exponent)
		return expectedRow{id: id, score: numerator / denominator}
	}
	expected := []expectedRow{
		calc(olderHigh, 2, 10, 2, 1),
		calc(newerLow, 1, 5, 0, 0),
		calc(tieA, 0.5, 1, 0, 0),
		calc(tieB, 0.5, 1, 0, 0),
	}
	for _, row := range expected {
		gotScore, ok := byID[row.id]
		if !ok {
			t.Fatalf("快照缺少帖子 %d", row.id)
		}
		if math.Abs(gotScore-row.score) > 1e-6 {
			t.Errorf("帖子 %d score = %v, want %v", row.id, gotScore, row.score)
		}
	}
	sort.Slice(expected, func(i, j int) bool {
		if expected[i].score != expected[j].score {
			return expected[i].score > expected[j].score
		}
		return expected[i].id > expected[j].id
	})
	// 只比较本篇测试插入的帖子之间的相对顺序。
	gotOrder := make([]int64, 0, len(expected))
	for _, candidate := range got {
		for _, row := range expected {
			if candidate.PostID == row.id {
				gotOrder = append(gotOrder, candidate.PostID)
				break
			}
		}
	}
	wantOrder := make([]int64, len(expected))
	for i, row := range expected {
		wantOrder[i] = row.id
	}
	if fmt.Sprint(gotOrder) != fmt.Sprint(wantOrder) {
		t.Fatalf("顺序 = %v, want %v（同分按 ID 倒序）", gotOrder, wantOrder)
	}
	if byID[tieB] != byID[tieA] {
		t.Fatalf("同分帖子 score 应相同: %v vs %v", byID[tieA], byID[tieB])
	}
}

func TestScoreConfigBoundsAvoidOverflow(t *testing.T) {
	db := openHotTestDB(t)
	ctx := context.Background()
	ref := time.Date(2099, 3, 1, 12, 0, 0, 0, time.UTC)
	author := insertHotUser(t, db, 0)
	newestID, oldestID := testHotID(t), testHotID(t)
	insertHotPost(t, db, newestID, author, 0, ref, math.MaxUint32, math.MaxUint32, math.MaxUint32)
	insertHotPost(t, db, oldestID, author, 0, ref.Add(-window), math.MaxUint32, math.MaxUint32, math.MaxUint32)

	for _, smoothing := range []float64{config.MinHotScoreSmoothingHours, config.MaxHotScoreSmoothingHours} {
		t.Run(strconv.FormatFloat(smoothing, 'g', -1, 64), func(t *testing.T) {
			repo := NewRepository(db, ScoreConfig{
				LikeWeight: config.MaxHotScoreWeight, CommentWeight: config.MaxHotScoreWeight,
				CollectWeight: config.MaxHotScoreWeight, SmoothingHours: smoothing,
				Exponent: config.MaxHotScoreExponent,
			})
			candidates, err := repo.Snapshot(ctx, ref)
			if err != nil {
				t.Fatalf("边界参数构建快照失败: %v", err)
			}
			found := make(map[int64]bool)
			for _, candidate := range candidates {
				if math.IsNaN(candidate.Score) || math.IsInf(candidate.Score, 0) || candidate.Score <= 0 {
					t.Fatalf("边界参数产生非法热度: %+v", candidate)
				}
				found[candidate.PostID] = true
			}
			if !found[newestID] || !found[oldestID] {
				t.Fatalf("边界参数快照缺少测试帖子: %+v", candidates)
			}
			items, err := repo.FallbackTop(ctx, ref, 2)
			if err != nil || len(items) != 2 || items[0].Post.ID != newestID || items[1].Post.ID != oldestID {
				t.Fatalf("边界参数直接回源失败: items=%+v err=%v", items, err)
			}
		})
	}
}

func TestSnapshotReturnsTop100(t *testing.T) {
	db := openHotTestDB(t)
	repo := NewRepository(db, hotTestScore())
	ctx := context.Background()
	ref := time.Date(2099, 2, 3, 12, 0, 0, 0, time.UTC)
	author := insertHotUser(t, db, 0)
	createdAt := ref.Add(-time.Hour)

	ids := make([]int64, 0, 102)
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("开启事务失败: %v", err)
	}
	stmt, err := tx.Prepare(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, 'hot top100', 0, 0, 0, 0, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("准备插入失败: %v", err)
	}
	for i := 0; i < 102; i++ {
		id := testHotID(t)
		ids = append(ids, id)
		if _, err := stmt.Exec(id, author, createdAt, createdAt); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			t.Fatalf("插入测试帖子失败: %v", err)
		}
	}
	if err := stmt.Close(); err != nil {
		_ = tx.Rollback()
		t.Fatalf("关闭语句失败: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("提交事务失败: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM posts WHERE user_id = ?", author) })

	got, err := repo.Snapshot(ctx, ref)
	if err != nil {
		t.Fatalf("查询快照失败: %v", err)
	}
	if len(got) != topN {
		t.Fatalf("快照条数 = %d, want %d", len(got), topN)
	}
	inserted := make(map[int64]bool, len(ids))
	for _, id := range ids {
		inserted[id] = true
	}
	gotIDs := make([]int64, 0, topN)
	for _, candidate := range got {
		if inserted[candidate.PostID] {
			gotIDs = append(gotIDs, candidate.PostID)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] > ids[j] })
	want := ids[:topN]
	if fmt.Sprint(gotIDs) != fmt.Sprint(want) {
		t.Fatalf("Top100 顺序与 ID 倒序不符")
	}
}

func TestVisiblePostsFiltersDeletedAndMissingAuthor(t *testing.T) {
	db := openHotTestDB(t)
	repo := NewRepository(db, hotTestScore())
	ctx := context.Background()
	ref := time.Date(2099, 1, 6, 12, 0, 0, 0, time.UTC)
	author := insertHotUser(t, db, 0)
	activeID := testHotID(t)
	deletedID := testHotID(t)
	missingAuthorID := testHotID(t)
	insertHotPost(t, db, activeID, author, 0, ref, 0, 0, 0)
	insertHotPost(t, db, deletedID, author, 1, ref, 0, 0, 0)
	insertHotPost(t, db, missingAuthorID, testHotID(t), 0, ref, 0, 0, 0)

	items, err := repo.VisiblePosts(ctx, []int64{activeID, deletedID, missingAuthorID, 123456789})
	if err != nil {
		t.Fatalf("批量补全失败: %v", err)
	}
	if len(items) != 1 || items[0].Post.ID != activeID {
		t.Fatalf("补全结果 = %+v, want 仅帖子 %d", items, activeID)
	}
	if empty, err := repo.VisiblePosts(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("空 ID 补全 = %+v err=%v", empty, err)
	}
}

func TestFallbackTopUsesCurrentDataAndLimit(t *testing.T) {
	db := openHotTestDB(t)
	repo := NewRepository(db, hotTestScore())
	ctx := context.Background()
	ref := time.Date(2099, 1, 7, 12, 0, 0, 0, time.UTC)
	author := insertHotUser(t, db, 0)
	disabled := insertHotUser(t, db, 1)

	highID := testHotID(t)
	secondID := testHotID(t)
	deletedID := testHotID(t)
	disabledID := testHotID(t)
	insertHotPost(t, db, highID, author, 0, ref.Add(-time.Hour), 10, 0, 0)
	insertHotPost(t, db, secondID, author, 0, ref.Add(-2*time.Hour), 3, 0, 0)
	insertHotPost(t, db, deletedID, author, 1, ref.Add(-time.Hour), 100, 0, 0)
	insertHotPost(t, db, disabledID, disabled, 0, ref.Add(-time.Hour), 2, 0, 0)

	items, err := repo.FallbackTop(ctx, ref, 2)
	if err != nil {
		t.Fatalf("回源查询失败: %v", err)
	}
	if len(items) != 2 || items[0].Post.ID != highID || items[1].Post.ID != secondID {
		t.Fatalf("回源结果 = %+v", items)
	}
	if items[0].Author.Username == "" || items[0].Post.Content != "hot 仓储测试" {
		t.Fatalf("回源结果缺少帖子或作者字段: %+v", items[0])
	}

	// 计数变化后直接回源应反映当前值，不依赖旧快照。
	if _, err := db.Exec("UPDATE posts SET like_count = 50 WHERE id = ?", secondID); err != nil {
		t.Fatalf("更新计数失败: %v", err)
	}
	items, err = repo.FallbackTop(ctx, ref, 1)
	if err != nil || len(items) != 1 || items[0].Post.ID != secondID {
		t.Fatalf("更新计数后回源 = %+v err=%v, want 帖子 %d", items, err, secondID)
	}

	items, err = repo.FallbackTop(ctx, ref, 3)
	if err != nil {
		t.Fatalf("回源查询失败: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("limit=3 回源条数 = %d", len(items))
	}
	for _, item := range items {
		if item.Post.ID == deletedID {
			t.Fatal("回源不应返回已删除帖子")
		}
	}
	if items[0].Post.ID != secondID || items[1].Post.ID != highID || items[2].Post.ID != disabledID {
		t.Fatalf("回源顺序 = %+v", []int64{items[0].Post.ID, items[1].Post.ID, items[2].Post.ID})
	}
	if empty, err := repo.FallbackTop(ctx, ref, 0); err != nil || len(empty) != 0 {
		t.Fatalf("limit=0 回源 = %+v err=%v", empty, err)
	}
}
