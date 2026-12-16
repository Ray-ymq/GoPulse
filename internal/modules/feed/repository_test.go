package feed

import (
	"context"
	"database/sql"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/snowflake"

	"gopulse/internal/config"
	"gopulse/internal/infra/mysql"
)

var (
	feedNodeOnce sync.Once
	feedNode     *snowflake.Node
	feedNodeErr  error
)

// testID 使用独立雪花节点 1003，避免与其他模块的测试 ID 冲突。
func testID(t *testing.T) int64 {
	t.Helper()
	feedNodeOnce.Do(func() { feedNode, feedNodeErr = snowflake.NewNode(1003) })
	if feedNodeErr != nil {
		t.Fatalf("创建雪花节点失败: %v", feedNodeErr)
	}
	return feedNode.Generate().Int64()
}

func openTestDB(t *testing.T) *sql.DB {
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
		t.Skipf("MySQL 不可用，跳过 Feed 仓储测试: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func insertTestUser(t *testing.T, db *sql.DB, status uint8) int64 {
	t.Helper()
	id := testID(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	_, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, status, created_at, updated_at)
		VALUES (?, ?, 'hash', 'Feed 测试', ?, ?, ?)`,
		id, "feed_"+strconv.FormatInt(id, 10), status, now, now,
	)
	if err != nil {
		t.Fatalf("写入测试用户失败: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM users WHERE id = ?", id) })
	return id
}

func insertTestFollow(t *testing.T, db *sql.DB, followerID, followeeID int64) int64 {
	t.Helper()
	id := testID(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	_, err := db.Exec(`
		INSERT INTO follows (id, follower_id, followee_id, created_at)
		VALUES (?, ?, ?, ?)`,
		id, followerID, followeeID, now,
	)
	if err != nil {
		t.Fatalf("写入测试关注关系失败: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM follows WHERE id = ?", id) })
	return id
}

func insertTestPost(t *testing.T, db *sql.DB, id, authorID int64, status uint8, createdAt time.Time) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, ?, 0, 0, 0, ?, ?, ?)`,
		id, authorID, "feed 仓储测试", status, createdAt, createdAt,
	)
	if err != nil {
		t.Fatalf("写入测试帖子失败: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM posts WHERE id = ?", id) })
}

func TestRepositoryFollowersKeysetPagination(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()

	authorID := insertTestUser(t, db, 0)
	followerA := insertTestUser(t, db, 0)
	followerB := insertTestUser(t, db, 0)
	followerC := insertTestUser(t, db, 0)
	firstID := insertTestFollow(t, db, followerA, authorID)
	secondID := insertTestFollow(t, db, followerB, authorID)
	thirdID := insertTestFollow(t, db, followerC, authorID)
	// 另一个被关注者的粉丝不应混入。
	insertTestFollow(t, db, followerA, insertTestUser(t, db, 0))

	first, err := repo.Followers(ctx, authorID, 0, 2)
	if err != nil {
		t.Fatalf("查询第一页失败: %v", err)
	}
	if len(first) != 2 || first[0].ID != firstID || first[0].FollowerID != followerA ||
		first[1].ID != secondID || first[1].FollowerID != followerB {
		t.Fatalf("第一页粉丝 = %+v", first)
	}
	second, err := repo.Followers(ctx, authorID, secondID, 2)
	if err != nil {
		t.Fatalf("查询第二页失败: %v", err)
	}
	if len(second) != 1 || second[0].ID != thirdID || second[0].FollowerID != followerC {
		t.Fatalf("第二页粉丝 = %+v", second)
	}
	if next, err := repo.Followers(ctx, authorID, thirdID, 2); err != nil || len(next) != 0 {
		t.Fatalf("末页粉丝 = %+v, err = %v", next, err)
	}
}

func TestRepositoryVisibleFeedQueries(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	followerID := insertTestUser(t, db, 0)
	activeAuthor := insertTestUser(t, db, 0)
	disabledAuthor := insertTestUser(t, db, 1)
	unfollowedAuthor := insertTestUser(t, db, 0)
	missingAuthor := testID(t)

	insertTestFollow(t, db, followerID, activeAuthor)
	insertTestFollow(t, db, followerID, disabledAuthor)
	insertTestFollow(t, db, followerID, missingAuthor)
	insertTestFollow(t, db, followerID, unfollowedAuthor)
	// 模拟已取关：显式删除该关系。
	if _, err := db.Exec("DELETE FROM follows WHERE follower_id = ? AND followee_id = ?",
		followerID, unfollowedAuthor); err != nil {
		t.Fatalf("删除测试关注关系失败: %v", err)
	}

	activeID := testID(t)
	disabledID := testID(t)
	deletedID := testID(t)
	missingID := testID(t)
	unfollowedID := testID(t)
	// activeID 与 disabledID 使用同一毫秒，验证 (created_at, id) 的 tie-break。
	insertTestPost(t, db, activeID, activeAuthor, 0, now)
	insertTestPost(t, db, disabledID, disabledAuthor, 0, now)
	insertTestPost(t, db, deletedID, activeAuthor, 1, now.Add(time.Second))
	insertTestPost(t, db, missingID, missingAuthor, 0, now.Add(time.Second))
	insertTestPost(t, db, unfollowedID, unfollowedAuthor, 0, now.Add(time.Second))

	expectedOrder := []int64{disabledID, activeID}
	if disabledID < activeID {
		expectedOrder = []int64{activeID, disabledID}
	}

	candidates, err := repo.RebuildCandidates(ctx, followerID, maxCandidates)
	if err != nil {
		t.Fatalf("查询重建候选失败: %v", err)
	}
	if len(candidates) != 2 {
		t.Fatalf("重建候选 = %+v, want 2 条可见候选", candidates)
	}
	for i, wantID := range expectedOrder {
		if candidates[i].PostID != wantID || candidates[i].PublishedAtMS != now.UnixMilli() {
			t.Fatalf("候选[%d] = %+v, want post=%d score=%d", i, candidates[i], wantID, now.UnixMilli())
		}
	}
	// 禁用作者不被过滤；已删除、未关注与作者缺失都被过滤。
	if candidates[0].PostID == deletedID || candidates[0].PostID == unfollowedID || candidates[0].PostID == missingID {
		t.Fatalf("候选包含不可见帖子: %+v", candidates)
	}

	visibles, err := repo.VisiblePosts(ctx, followerID, []int64{activeID, disabledID, deletedID, missingID, unfollowedID})
	if err != nil {
		t.Fatalf("补全帖子失败: %v", err)
	}
	gotVisible := map[int64]bool{}
	for _, item := range visibles {
		gotVisible[item.Post.ID] = true
		if item.Author.ID == 0 || item.Post.Content == "" {
			t.Fatalf("帖子未正确补全作者或正文: %+v", item)
		}
	}
	if len(gotVisible) != 2 || !gotVisible[activeID] || !gotVisible[disabledID] {
		t.Fatalf("可见帖子 = %v, want active 与 disabled 两条", gotVisible)
	}

	page, err := repo.FallbackPage(ctx, followerID, nil, 10)
	if err != nil {
		t.Fatalf("降级分页失败: %v", err)
	}
	if len(page) != 2 || page[0].Post.ID != expectedOrder[0] || page[1].Post.ID != expectedOrder[1] {
		t.Fatalf("降级分页 = %+v, want order %v", page, expectedOrder)
	}

	// 双键 cursor 排他：同一毫秒下跳过第一条，只返回 id 更小的那条。
	cursor := &Cursor{PublishedAtMS: now.UnixMilli(), PostID: expectedOrder[0]}
	next, err := repo.FallbackPage(ctx, followerID, cursor, 10)
	if err != nil {
		t.Fatalf("游标降级分页失败: %v", err)
	}
	if len(next) != 1 || next[0].Post.ID != expectedOrder[1] {
		t.Fatalf("游标降级分页 = %+v, want post %d", next, expectedOrder[1])
	}
}

func TestFallbackPageAppliesLatest500Window(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()

	followerID := insertTestUser(t, db, 0)
	authorID := insertTestUser(t, db, 0)
	insertTestFollow(t, db, followerID, authorID)
	base := time.Now().UTC().Truncate(time.Millisecond).Add(-2 * time.Second)
	ids := make([]int64, 0, maxCandidates+5)
	for i := 0; i < maxCandidates+5; i++ {
		id := testID(t)
		ids = append(ids, id)
		insertTestPost(t, db, id, authorID, 0, base.Add(time.Duration(i)*time.Millisecond))
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM posts WHERE user_id = ?", authorID) })

	items, err := repo.FallbackPage(ctx, followerID, nil, maxCandidates+50)
	if err != nil {
		t.Fatalf("降级分页失败: %v", err)
	}
	if len(items) != maxCandidates {
		t.Fatalf("窗口内条数 = %d, want %d", len(items), maxCandidates)
	}
	// 最新 500 条是 i=5..504；游标落在最旧的那条，窗口内不再有更早帖子。
	if items[0].Post.ID != ids[maxCandidates+4] {
		t.Fatalf("最前帖子 = %d, want %d", items[0].Post.ID, ids[maxCandidates+4])
	}
	if items[len(items)-1].Post.ID != ids[5] {
		t.Fatalf("窗口末尾帖子 = %d, want %d", items[len(items)-1].Post.ID, ids[5])
	}
	last := items[len(items)-1]
	cursor := &Cursor{
		PublishedAtMS: last.Post.CreatedAt.UTC().UnixMilli(),
		PostID:        last.Post.ID,
	}
	older, err := repo.FallbackPage(ctx, followerID, cursor, 50)
	if err != nil {
		t.Fatalf("游标降级分页失败: %v", err)
	}
	if len(older) != 0 {
		t.Fatalf("窗口外的更早帖子不应返回，实际 %d 条", len(older))
	}
}
