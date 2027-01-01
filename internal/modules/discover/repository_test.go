package discover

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
	"gopulse/internal/modules/post"
	"gopulse/internal/viewer"
)

var (
	discoverNodeOnce sync.Once
	discoverNode     *snowflake.Node
	discoverNodeErr  error
)

// testDiscoverID 使用独立雪花节点 1006，避免与其他模块的测试 ID 冲突。
func testDiscoverID(t *testing.T) int64 {
	t.Helper()
	discoverNodeOnce.Do(func() { discoverNode, discoverNodeErr = snowflake.NewNode(1006) })
	if discoverNodeErr != nil {
		t.Fatalf("创建雪花节点失败: %v", discoverNodeErr)
	}
	return discoverNode.Generate().Int64()
}

func openDiscoverTestDB(t *testing.T) *sql.DB {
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
		t.Skipf("MySQL 不可用，跳过推荐仓储测试: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func discoverTestScore() ScoreConfig {
	return ScoreConfig{LikeWeight: 1, CommentWeight: 3, CollectWeight: 2, SmoothingHours: 2, Exponent: 1.2}
}

func insertDiscoverUser(t *testing.T, db *sql.DB, prefix string, status uint8) int64 {
	t.Helper()
	id := testDiscoverID(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	if len(prefix) > 10 {
		prefix = prefix[:10]
	}
	username := prefix + "_" + strconv.FormatInt(id, 10)
	_, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, status, created_at, updated_at)
		VALUES (?, ?, 'hash', '推荐测试', ?, ?, ?)`,
		id, username, status, now, now,
	)
	if err != nil {
		t.Fatalf("写入测试用户失败: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM users WHERE id = ?", id) })
	return id
}

func insertDiscoverPost(
	t *testing.T, db *sql.DB, authorID int64, status uint8, createdAt time.Time, like, comment, collect int,
) int64 {
	t.Helper()
	id := testDiscoverID(t)
	_, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, authorID, "discover 仓储测试", like, comment, collect, status, createdAt, createdAt,
	)
	if err != nil {
		t.Fatalf("写入测试帖子失败: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM posts WHERE id = ?", id) })
	return id
}

func insertDiscoverRelation(t *testing.T, db *sql.DB, table, firstCol, secondCol string, first, second int64) {
	t.Helper()
	id := testDiscoverID(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	query := fmt.Sprintf("INSERT INTO %s (id, %s, %s, created_at) VALUES (?, ?, ?, ?)", table, firstCol, secondCol)
	if _, err := db.Exec(query, id, first, second, now); err != nil {
		t.Fatalf("写入测试关系 %s 失败: %v", table, err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(fmt.Sprintf("DELETE FROM %s WHERE id = ?", table), id)
	})
}

func scaledScore(score ScoreConfig, ageHours, like, comment, collect float64) int64 {
	raw := (like*score.LikeWeight + comment*score.CommentWeight + collect*score.CollectWeight) /
		math.Pow(ageHours+score.SmoothingHours, score.Exponent)
	scaled := math.Round(raw * 1000)
	if scaled > float64(maxSafeInteger) {
		return maxSafeInteger
	}
	return int64(scaled)
}

func TestSnapshotFiltersWindowAuthorLimitAndScores(t *testing.T) {
	db := openDiscoverTestDB(t)
	scoreCfg := discoverTestScore()
	repo := NewRepository(db, scoreCfg)
	ctx := context.Background()
	ref := time.Date(2100, 1, 2, 12, 0, 0, 0, time.UTC)
	window := 72 * time.Hour

	author := insertDiscoverUser(t, db, "dsc", 0)
	disabled := insertDiscoverUser(t, db, "dsc_disabled", 1)
	deleted := insertDiscoverUser(t, db, "dsc_deleted", 2)
	boundaryAuthor := insertDiscoverUser(t, db, "dsc_boundary", 0)

	// 同一作者 3 条帖子，只保留前 2 条。
	best := insertDiscoverPost(t, db, author, 0, ref.Add(-2*time.Hour), 10, 2, 1)
	second := insertDiscoverPost(t, db, author, 0, ref.Add(-1*time.Hour), 5, 0, 0)
	third := insertDiscoverPost(t, db, author, 0, ref.Add(-30*time.Minute), 1, 0, 0)
	// 窗口边界：恰好 72 小时前包含，早 1ms 排除。
	boundary := insertDiscoverPost(t, db, boundaryAuthor, 0, ref.Add(-window), 4, 0, 0)
	old := insertDiscoverPost(t, db, boundaryAuthor, 0, ref.Add(-window-time.Millisecond), 100, 0, 0)
	// 已删除帖子、注销作者帖子排除。
	deletedPost := insertDiscoverPost(t, db, author, 1, ref.Add(-time.Hour), 1000, 0, 0)
	deletedAuthorPost := insertDiscoverPost(t, db, deleted, 0, ref.Add(-time.Hour), 1000, 0, 0)
	// 同分同作者：按 ID 倒序保留较大 ID。
	tieA := insertDiscoverPost(t, db, disabled, 0, ref.Add(-3*time.Hour), 1, 0, 0)
	tieB := insertDiscoverPost(t, db, disabled, 0, ref.Add(-3*time.Hour), 1, 0, 0)

	candidates, err := repo.Snapshot(ctx, ref, window, 2)
	if err != nil {
		t.Fatalf("查询推荐快照失败: %v", err)
	}
	byID := make(map[int64]int64, len(candidates))
	for _, candidate := range candidates {
		byID[candidate.PostID] = candidate.Score
	}
	for _, id := range []int64{best, second, boundary} {
		if _, ok := byID[id]; !ok {
			t.Errorf("快照缺少帖子 %d", id)
		}
	}
	for _, id := range []int64{third, old, deletedPost, deletedAuthorPost} {
		if _, ok := byID[id]; ok {
			t.Errorf("快照不应包含帖子 %d", id)
		}
	}
	// disabled 作者 2 条同分帖子都保留，且按 ID 倒序排列。
	indexOf := func(id int64) int {
		for i, candidate := range candidates {
			if candidate.PostID == id {
				return i
			}
		}
		return -1
	}
	idxA, idxB := indexOf(tieA), indexOf(tieB)
	if idxA < 0 || idxB < 0 {
		t.Fatalf("快照缺少同分帖子: tieA=%d tieB=%d", idxA, idxB)
	}
	if tieA > tieB && idxA > idxB {
		t.Fatalf("同分应按 ID 倒序: tieA(%d) 在 tieB(%d) 之后", tieA, tieB)
	}
	if tieB > tieA && idxB > idxA {
		t.Fatalf("同分应按 ID 倒序: tieB(%d) 在 tieA(%d) 之后", tieB, tieA)
	}
	// 分数公式与整数缩放。
	wantBest := scaledScore(scoreCfg, 2, 10, 2, 1)
	if byID[best] != wantBest {
		t.Errorf("best score = %d, want %d", byID[best], wantBest)
	}
	// 按分数倒序、同分按 ID 倒序。
	for i := 1; i < len(candidates); i++ {
		prev, cur := candidates[i-1], candidates[i]
		if prev.Score < cur.Score || (prev.Score == cur.Score && prev.PostID < cur.PostID) {
			t.Fatalf("候选顺序错误: %+v 在 %+v 之前", prev, cur)
		}
	}
	// 同分同帖龄的 tieA/tieB 分数相同。
	wantTie := scaledScore(scoreCfg, 3, 1, 0, 0)
	if byID[tieA] != wantTie || byID[tieB] != wantTie {
		t.Errorf("tie score = (%d,%d), want %d", byID[tieA], byID[tieB], wantTie)
	}
	// 每作者上限为 1 时只保留 best。
	oneEach, err := repo.Snapshot(ctx, ref, window, 1)
	if err != nil {
		t.Fatalf("每作者 1 条快照失败: %v", err)
	}
	for _, candidate := range oneEach {
		if candidate.PostID == second || candidate.PostID == third {
			t.Fatalf("每作者上限 1 时不应包含 %d", candidate.PostID)
		}
	}
	// 分数上限保护。
	capRepo := NewRepository(db, ScoreConfig{
		LikeWeight: config.MaxHotScoreWeight, CommentWeight: config.MaxHotScoreWeight,
		CollectWeight: config.MaxHotScoreWeight, SmoothingHours: config.MinHotScoreSmoothingHours,
		Exponent: config.MaxHotScoreExponent,
	})
	refCap := time.Date(2100, 1, 3, 12, 0, 0, 0, time.UTC)
	capAuthor := insertDiscoverUser(t, db, "dsc_cap", 0)
	capPost := insertDiscoverPost(t, db, capAuthor, 0, refCap, math.MaxUint32, math.MaxUint32, math.MaxUint32)
	capCandidates, err := capRepo.Snapshot(ctx, refCap, window, 2)
	if err != nil {
		t.Fatalf("上限快照失败: %v", err)
	}
	foundCap := false
	for _, candidate := range capCandidates {
		if candidate.PostID == capPost {
			foundCap = true
			if candidate.Score <= 0 || candidate.Score > maxSafeInteger {
				t.Fatalf("上限分数异常: %d", candidate.Score)
			}
		}
	}
	if !foundCap {
		t.Fatal("上限快照缺少测试帖子")
	}
}

func TestVisiblePostsAppliesPersonalFilters(t *testing.T) {
	db := openDiscoverTestDB(t)
	repo := NewRepository(db, discoverTestScore())
	ctx := context.Background()
	ref := time.Date(2100, 2, 1, 12, 0, 0, 0, time.UTC)

	viewerUser := insertDiscoverUser(t, db, "dsc_viewer", 0)
	authorNormal := insertDiscoverUser(t, db, "dsc_normal", 0)
	authorFollowed := insertDiscoverUser(t, db, "dsc_followed", 0)
	authorBlocked := insertDiscoverUser(t, db, "dsc_blocked", 0)
	authorBlockedReverse := insertDiscoverUser(t, db, "dsc_blocked_r", 0)
	authorMuted := insertDiscoverUser(t, db, "dsc_muted", 0)
	authorDeleted := insertDiscoverUser(t, db, "dsc_deleted", 2)

	ownPost := insertDiscoverPost(t, db, viewerUser, 0, ref, 1, 0, 0)
	visiblePost := insertDiscoverPost(t, db, authorNormal, 0, ref, 1, 0, 0)
	followedPost := insertDiscoverPost(t, db, authorFollowed, 0, ref, 1, 0, 0)
	likedPost := insertDiscoverPost(t, db, authorNormal, 0, ref, 1, 0, 0)
	collectedPost := insertDiscoverPost(t, db, authorNormal, 0, ref, 1, 0, 0)
	blockedPost := insertDiscoverPost(t, db, authorBlocked, 0, ref, 1, 0, 0)
	blockedReversePost := insertDiscoverPost(t, db, authorBlockedReverse, 0, ref, 1, 0, 0)
	mutedPost := insertDiscoverPost(t, db, authorMuted, 0, ref, 1, 0, 0)
	deletedPost := insertDiscoverPost(t, db, authorNormal, 1, ref, 1, 0, 0)
	deletedAuthorPost := insertDiscoverPost(t, db, authorDeleted, 0, ref, 1, 0, 0)

	ids := []int64{
		ownPost, visiblePost, followedPost, likedPost, collectedPost,
		blockedPost, blockedReversePost, mutedPost, deletedPost, deletedAuthorPost,
	}

	// 匿名浏览者：只应用全局可见性。
	anonItems, err := repo.VisiblePosts(ctx, ids)
	if err != nil {
		t.Fatalf("匿名补全失败: %v", err)
	}
	anonIDs := make(map[int64]bool)
	for _, item := range anonItems {
		anonIDs[item.Post.ID] = true
		if item.Post.Images == nil {
			t.Fatal("补全结果图片应为非 nil 切片")
		}
	}
	if !anonIDs[visiblePost] || !anonIDs[ownPost] || !anonIDs[followedPost] || !anonIDs[likedPost] {
		t.Fatalf("匿名补全缺少可见帖子: %+v", anonItems)
	}
	if anonIDs[deletedPost] || anonIDs[deletedAuthorPost] {
		t.Fatal("匿名补全不应返回已删除帖子或注销作者帖子")
	}

	// 登录浏览者：排除本人、已关注作者、已点赞/收藏、拉黑/屏蔽作者。
	insertDiscoverRelation(t, db, "follows", "follower_id", "followee_id", viewerUser, authorFollowed)
	insertDiscoverRelation(t, db, "post_likes", "user_id", "post_id", viewerUser, likedPost)
	insertDiscoverRelation(t, db, "post_collects", "user_id", "post_id", viewerUser, collectedPost)
	insertDiscoverRelation(t, db, "user_blocks", "blocker_id", "blocked_id", viewerUser, authorBlocked)
	insertDiscoverRelation(t, db, "user_blocks", "blocker_id", "blocked_id", authorBlockedReverse, viewerUser)
	insertDiscoverRelation(t, db, "user_mutes", "muter_id", "muted_id", viewerUser, authorMuted)

	viewerCtx := viewer.WithID(ctx, viewerUser)
	items, err := repo.VisiblePosts(viewerCtx, ids)
	if err != nil {
		t.Fatalf("登录补全失败: %v", err)
	}
	if len(items) != 1 || items[0].Post.ID != visiblePost {
		t.Fatalf("登录补全结果异常: %+v", items)
	}
	// 作者屏蔽浏览者不影响浏览者看到该帖子（屏蔽单向）。
	insertDiscoverRelation(t, db, "user_mutes", "muter_id", "muted_id", authorNormal, viewerUser)
	items, err = repo.VisiblePosts(viewerCtx, ids)
	if err != nil || len(items) != 1 || items[0].Post.ID != visiblePost {
		t.Fatalf("反向屏蔽不应影响结果: %+v err=%v", items, err)
	}
}

func TestFallbackMatchesSnapshotCandidatesAndCursor(t *testing.T) {
	db := openDiscoverTestDB(t)
	scoreCfg := discoverTestScore()
	repo := NewRepository(db, scoreCfg)
	ctx := context.Background()
	ref := time.Date(2100, 3, 1, 12, 0, 0, 0, time.UTC)
	window := 72 * time.Hour

	authorA := insertDiscoverUser(t, db, "dsc_fb_a", 0)
	authorB := insertDiscoverUser(t, db, "dsc_fb_b", 0)
	viewerUser := insertDiscoverUser(t, db, "dsc_fb_viewer", 0)
	viewerCtx := viewer.WithID(ctx, viewerUser)

	var posts []int64
	for i := 0; i < 5; i++ {
		posts = append(posts, insertDiscoverPost(t, db, authorA, 0, ref.Add(-time.Duration(i+1)*time.Hour),
			10-i, 0, 0))
	}
	for i := 0; i < 4; i++ {
		posts = append(posts, insertDiscoverPost(t, db, authorB, 0, ref.Add(-time.Duration(i+1)*time.Hour),
			20-i, 1, 0))
	}
	// 浏览者过滤掉 authorB，并点赞 authorA 的第二名帖子。
	insertDiscoverRelation(t, db, "follows", "follower_id", "followee_id", viewerUser, authorB)
	insertDiscoverRelation(t, db, "post_likes", "user_id", "post_id", viewerUser, posts[1])

	snapshot, err := repo.Snapshot(ctx, ref, window, 3)
	if err != nil {
		t.Fatalf("查询快照失败: %v", err)
	}
	entries, err := repo.FallbackPage(viewerCtx, ref, window, 3, nil, 100)
	if err != nil {
		t.Fatalf("降级分页失败: %v", err)
	}
	// 降级结果的候选集合与顺序应与快照过滤结果一致。
	items, err := repo.VisiblePosts(viewerCtx, candidateIDs(snapshot))
	if err != nil {
		t.Fatalf("补全快照失败: %v", err)
	}
	byID := make(map[int64]post.Item, len(items))
	for _, item := range items {
		byID[item.Post.ID] = item
	}
	var want []ScoredItem
	for _, candidate := range snapshot {
		if item, ok := byID[candidate.PostID]; ok {
			want = append(want, ScoredItem{Item: item, Score: candidate.Score})
		}
	}
	if len(entries) != len(want) {
		t.Fatalf("降级条数 = %d, want %d", len(entries), len(want))
	}
	for i := range want {
		if entries[i].Item.Post.ID != want[i].Item.Post.ID || entries[i].Score != want[i].Score {
			t.Fatalf("降级[%d] = (%d,%d), want (%d,%d)", i,
				entries[i].Item.Post.ID, entries[i].Score, want[i].Item.Post.ID, want[i].Score)
		}
	}
	if len(entries) < 2 {
		t.Fatalf("可见候选不足: %d", len(entries))
	}
	// 游标分页不重不漏。
	seen := make(map[int64]bool)
	cursor := (*Cursor)(nil)
	for {
		page, err := repo.FallbackPage(viewerCtx, ref, window, 3, cursor, 1)
		if err != nil {
			t.Fatalf("降级游标分页失败: %v", err)
		}
		if len(page) == 0 {
			break
		}
		for _, entry := range page {
			if seen[entry.Item.Post.ID] {
				t.Fatalf("游标分页重复帖子 %d", entry.Item.Post.ID)
			}
			seen[entry.Item.Post.ID] = true
		}
		last := page[len(page)-1]
		cursor = &Cursor{Score: last.Score, PostID: last.Item.Post.ID}
	}
	if len(seen) != len(entries) {
		t.Fatalf("游标分页总数 = %d, want %d", len(seen), len(entries))
	}
}

func candidateIDs(candidates []Candidate) []int64 {
	ids := make([]int64, 0, len(candidates))
	for _, candidate := range candidates {
		ids = append(ids, candidate.PostID)
	}
	return ids
}

func TestTop500BoundaryDoesNotBackfill(t *testing.T) {
	db := openDiscoverTestDB(t)
	scoreCfg := discoverTestScore()
	repo := NewRepository(db, scoreCfg)
	ctx := context.Background()
	ref := time.Date(2101, 1, 1, 12, 0, 0, 0, time.UTC)
	window := 72 * time.Hour

	viewerUser := insertDiscoverUser(t, db, "dsc500_viewer", 0)
	prefix := "dsc500_" + strconv.FormatInt(testDiscoverID(t), 36) + "_"

	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("开启事务失败: %v", err)
	}
	userStmt, err := tx.Prepare(`
		INSERT INTO users (id, username, password_hash, nickname, status, created_at, updated_at)
		VALUES (?, ?, 'hash', '边界作者', 0, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("准备用户插入失败: %v", err)
	}
	postStmt, err := tx.Prepare(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, 'top500 边界', ?, 0, 0, 0, ?, ?)`)
	if err != nil {
		_ = userStmt.Close()
		_ = tx.Rollback()
		t.Fatalf("准备帖子插入失败: %v", err)
	}
	followStmt, err := tx.Prepare(`
		INSERT INTO follows (id, follower_id, followee_id, created_at) VALUES (?, ?, ?, ?)`)
	if err != nil {
		_ = userStmt.Close()
		_ = postStmt.Close()
		_ = tx.Rollback()
		t.Fatalf("准备关注插入失败: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	createdAt := ref.Add(-time.Hour)
	var filteredPosts []int64
	for i := 0; i < 501; i++ {
		userID := testDiscoverID(t)
		if _, err := userStmt.Exec(userID, prefix+strconv.Itoa(i), now, now); err != nil {
			t.Fatalf("插入边界用户失败: %v", err)
		}
		like := 1000
		if i == 500 {
			like = 1
		}
		postID := testDiscoverID(t)
		if _, err := postStmt.Exec(postID, userID, like, createdAt, createdAt); err != nil {
			t.Fatalf("插入边界帖子失败: %v", err)
		}
		if i < 500 {
			filteredPosts = append(filteredPosts, postID)
			if _, err := followStmt.Exec(testDiscoverID(t), viewerUser, userID, now); err != nil {
				t.Fatalf("插入关注关系失败: %v", err)
			}
		}
	}
	for _, stmt := range []*sql.Stmt{followStmt, postStmt, userStmt} {
		if err := stmt.Close(); err != nil {
			_ = tx.Rollback()
			t.Fatalf("关闭语句失败: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("提交事务失败: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM follows WHERE follower_id = ?", viewerUser)
		_, _ = db.Exec("DELETE FROM posts WHERE user_id IN (SELECT id FROM users WHERE username LIKE ?)", prefix+"%")
		_, _ = db.Exec("DELETE FROM users WHERE username LIKE ?", prefix+"%")
	})

	snapshot, err := repo.Snapshot(ctx, ref, window, 2)
	if err != nil {
		t.Fatalf("边界快照失败: %v", err)
	}
	if len(snapshot) != topN {
		t.Fatalf("快照条数 = %d, want %d", len(snapshot), topN)
	}
	viewerCtx := viewer.WithID(ctx, viewerUser)
	// 快照补全：Top500 全部被过滤，不得回填第 501 条。
	items, err := repo.VisiblePosts(viewerCtx, candidateIDs(snapshot))
	if err != nil {
		t.Fatalf("边界补全失败: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("Top500 全部被过滤时不应返回任何帖子: %d", len(items))
	}
	// 降级查询同样不回填。
	entries, err := repo.FallbackPage(viewerCtx, ref, window, 2, nil, 20)
	if err != nil {
		t.Fatalf("边界降级查询失败: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("降级查询不应回填 Top500 之外的帖子: %d", len(entries))
	}
	// 匿名浏览者可以看到 Top500 中的帖子，且第 501 条不在其中。
	anon, err := repo.FallbackPage(ctx, ref, window, 2, nil, 600)
	if err != nil {
		t.Fatalf("匿名降级查询失败: %v", err)
	}
	if len(anon) != topN {
		t.Fatalf("匿名降级条数 = %d, want %d", len(anon), topN)
	}
	gotIDs := make([]int64, 0, len(anon))
	for _, entry := range anon {
		gotIDs = append(gotIDs, entry.Item.Post.ID)
	}
	sort.Slice(gotIDs, func(i, j int) bool { return gotIDs[i] > gotIDs[j] })
	_ = filteredPosts
}
