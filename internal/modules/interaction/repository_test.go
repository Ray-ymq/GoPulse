package interaction

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/snowflake"

	"gopulse/internal/config"
	"gopulse/internal/infra/mysql"
	"gopulse/internal/modules/post"
	"gopulse/internal/outbox"
)

var (
	nodeOnce sync.Once
	sharedID *snowflake.Node
	nodeErr  error
)

// testNode 返回包内共享的雪花节点。
// 仓储测试使用节点 1002，与 post 包的 1000、follow 包的 1001 区分，避免 outbox ID 冲突。
func testNode(t *testing.T) *snowflake.Node {
	t.Helper()
	nodeOnce.Do(func() { sharedID, nodeErr = snowflake.NewNode(1002) })
	if nodeErr != nil {
		t.Fatalf("创建雪花节点失败: %v", nodeErr)
	}
	return sharedID
}

// openTestDB 连接本地 MySQL；不可用时跳过，保证无依赖环境下 `go test ./...` 仍可通过。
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
		t.Skipf("MySQL 不可用，跳过仓储测试: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// newTestUser 写入一个测试账号并注册清理逻辑，返回账号 ID。
func newTestUser(t *testing.T, db *sql.DB) int64 {
	t.Helper()

	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("生成随机用户名失败: %v", err)
	}
	id := time.Now().UnixNano()
	now := time.Now().UTC().Truncate(time.Millisecond)

	_, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, avatar_url, status, created_at, updated_at)
		VALUES (?, ?, 'hash', '互动测试', 'https://example.com/a.png', 0, ?, ?)`,
		id, "it_"+hex.EncodeToString(buf[:]), now, now,
	)
	if err != nil {
		t.Fatalf("写入测试账号失败: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM post_likes WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM post_collects WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM comment_likes WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM comment_likes WHERE comment_id IN (SELECT id FROM comments WHERE user_id = ?)", id)
		_, _ = db.Exec("DELETE FROM comments WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM users WHERE id = ?", id)
	})
	return id
}

// newTestPost 写入一条帖子并注册清理逻辑，返回帖子 ID。
func newTestPost(t *testing.T, db *sql.DB, authorID int64, status uint8) int64 {
	t.Helper()

	id := testNode(t).Generate()
	createdAt := time.UnixMilli(id.Time()).UTC()
	_, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, '互动测试帖子', 0, 0, 0, ?, ?, ?)`,
		id.Int64(), authorID, status, createdAt, createdAt,
	)
	if err != nil {
		t.Fatalf("写入测试帖子失败: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM post_likes WHERE post_id = ?", id.Int64())
		_, _ = db.Exec("DELETE FROM post_collects WHERE post_id = ?", id.Int64())
		_, _ = db.Exec("DELETE FROM comment_likes WHERE comment_id IN (SELECT id FROM comments WHERE post_id = ?)", id.Int64())
		_, _ = db.Exec("DELETE FROM comments WHERE post_id = ?", id.Int64())
		_, _ = db.Exec("DELETE FROM posts WHERE id = ?", id.Int64())
	})
	return id.Int64()
}

// cleanupEvent 注册事件清理逻辑。
func cleanupEvent(t *testing.T, db *sql.DB, id int64) {
	t.Helper()
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM outbox_events WHERE id = ?", id) })
}

// postCounts 读取帖子的三个计数。
func postCounts(t *testing.T, db *sql.DB, postID int64) (int64, int64, int64) {
	t.Helper()

	var like, comment, collect int64
	err := db.QueryRow(
		"SELECT like_count, comment_count, collect_count FROM posts WHERE id = ?", postID,
	).Scan(&like, &comment, &collect)
	if err != nil {
		t.Fatalf("读取帖子计数失败: %v", err)
	}
	return like, comment, collect
}

// countRows 统计满足条件的行数。
func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()

	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("统计行数失败: %v", err)
	}
	return n
}

func TestRepositoryLikeWritesRelationCountAndEventInOneTx(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)

	now := time.Now().UTC().Truncate(time.Millisecond)
	like := &Like{ID: testNode(t).Generate().Int64(), UserID: actorID, PostID: postID, CreatedAt: now}
	ev := &outbox.Event{
		ID:        testNode(t).Generate().Int64(),
		Type:      outbox.TypeLikeCreated,
		Payload:   outbox.NewLikeCreated(postID, actorID, authorID),
		CreatedAt: now,
	}
	cleanupEvent(t, db, ev.ID)

	count, err := repo.Like(context.Background(), like, ev)
	if err != nil {
		t.Fatalf("点赞失败: %v", err)
	}
	if count != 1 {
		t.Errorf("like_count = %d, want 1", count)
	}

	// 关系行：created_at 显式写入，不依赖数据库默认值。
	var createdAt time.Time
	if err := db.QueryRow(
		"SELECT created_at FROM post_likes WHERE user_id = ? AND post_id = ?", actorID, postID,
	).Scan(&createdAt); err != nil {
		t.Fatalf("读取点赞关系失败: %v", err)
	}
	if !createdAt.Equal(now) {
		t.Errorf("created_at = %s, want %s", createdAt, now)
	}

	likeCount, _, _ := postCounts(t, db, postID)
	if likeCount != 1 {
		t.Errorf("posts.like_count = %d, want 1", likeCount)
	}

	// 事件行：类型、待发送、payload 三个 ID 都是十进制字符串。
	var (
		eventType   string
		payload     []byte
		eventStatus uint8
		sentAt      sql.NullTime
	)
	if err := db.QueryRow(
		"SELECT type, payload, status, sent_at FROM outbox_events WHERE id = ?", ev.ID,
	).Scan(&eventType, &payload, &eventStatus, &sentAt); err != nil {
		t.Fatalf("读取 outbox 事件失败: %v", err)
	}
	if eventType != string(outbox.TypeLikeCreated) {
		t.Errorf("type = %q, want like_created", eventType)
	}
	if eventStatus != 0 || sentAt.Valid {
		t.Errorf("事件应为待发送状态: status=%d sent_at=%v", eventStatus, sentAt)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("payload 不是合法 JSON: %v", err)
	}
	if len(decoded) != 3 {
		t.Errorf("payload 字段 = %v，应只含 post_id/actor_id/receiver_id", decoded)
	}
	if decoded["post_id"] != formatID(postID) || decoded["actor_id"] != formatID(actorID) ||
		decoded["receiver_id"] != formatID(authorID) {
		t.Errorf("payload = %v", decoded)
	}
}

func TestRepositoryLikeIsIdempotent(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Millisecond)
	first := &Like{ID: testNode(t).Generate().Int64(), UserID: actorID, PostID: postID, CreatedAt: now}
	ev := &outbox.Event{
		ID:        testNode(t).Generate().Int64(),
		Type:      outbox.TypeLikeCreated,
		Payload:   outbox.NewLikeCreated(postID, actorID, authorID),
		CreatedAt: now,
	}
	cleanupEvent(t, db, ev.ID)

	if _, err := repo.Like(ctx, first, ev); err != nil {
		t.Fatalf("首次点赞失败: %v", err)
	}

	// 重复点赞：返回 errRelationExists 与当前计数，不写事件。
	second := &Like{ID: testNode(t).Generate().Int64(), UserID: actorID, PostID: postID, CreatedAt: now}
	dupEvent := &outbox.Event{
		ID:        testNode(t).Generate().Int64(),
		Type:      outbox.TypeLikeCreated,
		Payload:   outbox.NewLikeCreated(postID, actorID, authorID),
		CreatedAt: now,
	}
	cleanupEvent(t, db, dupEvent.ID)

	count, err := repo.Like(ctx, second, dupEvent)
	if !errors.Is(err, errRelationExists) {
		t.Fatalf("重复点赞应返回 errRelationExists，实际为 %v", err)
	}
	if count != 1 {
		t.Errorf("重复点赞 like_count = %d, want 1", count)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM post_likes WHERE post_id = ?", postID); n != 1 {
		t.Errorf("点赞关系数 = %d, want 1", n)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM outbox_events WHERE id = ?", dupEvent.ID); n != 0 {
		t.Errorf("重复点赞不应写事件，实际 %d 行", n)
	}
	if likeCount, _, _ := postCounts(t, db, postID); likeCount != 1 {
		t.Errorf("like_count = %d, want 1", likeCount)
	}
}

func TestRepositoryLikeRollsBackWhenOutboxFails(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)

	now := time.Now().UTC().Truncate(time.Millisecond)
	like := &Like{ID: testNode(t).Generate().Int64(), UserID: actorID, PostID: postID, CreatedAt: now}
	// payload 无法序列化：outbox 写入失败，关系行与计数都应回滚。
	ev := &outbox.Event{
		ID:        testNode(t).Generate().Int64(),
		Type:      outbox.TypeLikeCreated,
		Payload:   make(chan int),
		CreatedAt: now,
	}

	if _, err := repo.Like(context.Background(), like, ev); err == nil {
		t.Fatal("outbox 写入失败应返回错误")
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM post_likes WHERE post_id = ?", postID); n != 0 {
		t.Errorf("点赞关系残留 %d 行，事务应整体回滚", n)
	}
	if likeCount, _, _ := postCounts(t, db, postID); likeCount != 0 {
		t.Errorf("like_count = %d, want 0", likeCount)
	}
}

func TestRepositoryLikeRejectsSoftDeletedPost(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 1)

	now := time.Now().UTC().Truncate(time.Millisecond)
	like := &Like{ID: testNode(t).Generate().Int64(), UserID: actorID, PostID: postID, CreatedAt: now}
	ev := &outbox.Event{
		ID:        testNode(t).Generate().Int64(),
		Type:      outbox.TypeLikeCreated,
		Payload:   outbox.NewLikeCreated(postID, actorID, authorID),
		CreatedAt: now,
	}
	cleanupEvent(t, db, ev.ID)

	// 预检已过滤，这里验证事务内的 status = 0 复查：影响 0 行即回滚并返回 404。
	if _, err := repo.Like(context.Background(), like, ev); !errors.Is(err, ErrNotFound) {
		t.Fatalf("已删除帖子应返回 ErrNotFound，实际为 %v", err)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM post_likes WHERE post_id = ?", postID); n != 0 {
		t.Errorf("已删除帖子不应产生点赞关系，实际 %d 行", n)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM outbox_events WHERE id = ?", ev.ID); n != 0 {
		t.Errorf("已删除帖子不应写事件，实际 %d 行", n)
	}
}

// TestRepositoryDuplicateLikeRejectsInvisiblePost 覆盖“预检后目标变为不可见”的重复 PUT：
// 关系已存在时不再走计数更新，必须由计数回读的当前读重新校验可见性并返回 404。
func TestRepositoryDuplicateLikeRejectsInvisiblePost(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)

	// 先建立关系，再把帖子软删除，模拟预检与写事务之间的状态变化。
	now := time.Now().UTC().Truncate(time.Millisecond)
	if _, err := db.Exec(
		"INSERT INTO post_likes (id, user_id, post_id, created_at) VALUES (?, ?, ?, ?)",
		testNode(t).Generate().Int64(), actorID, postID, now,
	); err != nil {
		t.Fatalf("写入点赞关系失败: %v", err)
	}
	if _, err := db.Exec("UPDATE posts SET status = 1 WHERE id = ?", postID); err != nil {
		t.Fatalf("更新帖子状态失败: %v", err)
	}

	like := &Like{ID: testNode(t).Generate().Int64(), UserID: actorID, PostID: postID, CreatedAt: now}
	ev := &outbox.Event{
		ID:        testNode(t).Generate().Int64(),
		Type:      outbox.TypeLikeCreated,
		Payload:   outbox.NewLikeCreated(postID, actorID, authorID),
		CreatedAt: now,
	}
	cleanupEvent(t, db, ev.ID)

	if _, err := repo.Like(context.Background(), like, ev); !errors.Is(err, ErrNotFound) {
		t.Fatalf("重复点赞遇到已删除帖子应返回 ErrNotFound，实际为 %v", err)
	}
	// 关系与事件都不因这次请求变化。
	if n := countRows(t, db, "SELECT COUNT(*) FROM post_likes WHERE post_id = ?", postID); n != 1 {
		t.Errorf("点赞关系数 = %d, want 1", n)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM outbox_events WHERE id = ?", ev.ID); n != 0 {
		t.Errorf("重复点赞不应写事件，实际 %d 行", n)
	}
}

func TestRepositoryUnlikeDecrementsAndIsIdempotent(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Millisecond)
	like := &Like{ID: testNode(t).Generate().Int64(), UserID: actorID, PostID: postID, CreatedAt: now}
	ev := &outbox.Event{
		ID:        testNode(t).Generate().Int64(),
		Type:      outbox.TypeLikeCreated,
		Payload:   outbox.NewLikeCreated(postID, actorID, authorID),
		CreatedAt: now,
	}
	cleanupEvent(t, db, ev.ID)
	if _, err := repo.Like(ctx, like, ev); err != nil {
		t.Fatalf("点赞失败: %v", err)
	}

	count, err := repo.Unlike(ctx, actorID, postID)
	if err != nil {
		t.Fatalf("取消点赞失败: %v", err)
	}
	if count != 0 {
		t.Errorf("like_count = %d, want 0", count)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM post_likes WHERE post_id = ?", postID); n != 0 {
		t.Error("取消点赞应物理删除关系")
	}

	// 重复取消：计数不变，仍返回成功。
	if count, err = repo.Unlike(ctx, actorID, postID); err != nil || count != 0 {
		t.Fatalf("重复取消应成功: count=%d err=%v", count, err)
	}

	// 帖子被软删除后仍可取消，避免关系残留。
	if _, err := db.Exec("UPDATE posts SET status = 1 WHERE id = ?", postID); err != nil {
		t.Fatalf("更新帖子状态失败: %v", err)
	}
	if count, err = repo.Unlike(ctx, actorID, postID); err != nil || count != 0 {
		t.Fatalf("软删除后取消点赞应成功: count=%d err=%v", count, err)
	}

	// posts 行不存在时返回 404。
	if _, err := repo.Unlike(ctx, actorID, testNode(t).Generate().Int64()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("posts 行不存在应返回 ErrNotFound，实际为 %v", err)
	}
}

func TestRepositoryUnlikeDoesNotUnderflow(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)
	ctx := context.Background()

	// 人工制造“关系存在但计数为 0”的不一致：守卫应阻止下溢，偏差接受。
	now := time.Now().UTC().Truncate(time.Millisecond)
	if _, err := db.Exec(`
		INSERT INTO post_likes (id, user_id, post_id, created_at) VALUES (?, ?, ?, ?)`,
		testNode(t).Generate().Int64(), actorID, postID, now,
	); err != nil {
		t.Fatalf("写入点赞关系失败: %v", err)
	}

	count, err := repo.Unlike(ctx, actorID, postID)
	if err != nil {
		t.Fatalf("计数为 0 时取消点赞不应报错: %v", err)
	}
	if count != 0 {
		t.Errorf("like_count = %d, want 0", count)
	}
	if likeCount, _, _ := postCounts(t, db, postID); likeCount != 0 {
		t.Errorf("like_count = %d, want 0（不得下溢）", likeCount)
	}
}

func TestRepositoryCollectNeverWritesEvent(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Millisecond)
	collect := &Collect{ID: testNode(t).Generate().Int64(), UserID: actorID, PostID: postID, CreatedAt: now}

	count, err := repo.Collect(ctx, collect)
	if err != nil {
		t.Fatalf("收藏失败: %v", err)
	}
	if count != 1 {
		t.Errorf("collect_count = %d, want 1", count)
	}
	_, _, collectCount := postCounts(t, db, postID)
	if collectCount != 1 {
		t.Errorf("posts.collect_count = %d, want 1", collectCount)
	}
	// 收藏没有对应事件类型：整个库中不应出现新事件。
	if n := countRows(t, db, "SELECT COUNT(*) FROM outbox_events WHERE payload->>'$.post_id' = ?", formatID(postID)); n != 0 {
		t.Errorf("收藏不应写事件，实际 %d 行", n)
	}

	// 重复收藏幂等。
	dup := &Collect{ID: testNode(t).Generate().Int64(), UserID: actorID, PostID: postID, CreatedAt: now}
	if count, err = repo.Collect(ctx, dup); !errors.Is(err, errRelationExists) || count != 1 {
		t.Fatalf("重复收藏应返回 errRelationExists 与计数 1: count=%d err=%v", count, err)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM post_collects WHERE post_id = ?", postID); n != 1 {
		t.Errorf("收藏关系数 = %d, want 1", n)
	}

	// 取消收藏后计数归零。
	if count, err = repo.Uncollect(ctx, actorID, postID); err != nil || count != 0 {
		t.Fatalf("取消收藏失败: count=%d err=%v", count, err)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM post_collects WHERE post_id = ?", postID); n != 0 {
		t.Error("取消收藏应物理删除关系")
	}
}

func TestRepositoryCreateCommentWritesRowCountAndEvent(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)

	id := testNode(t).Generate()
	createdAt := time.UnixMilli(id.Time()).UTC()
	comment := &Comment{
		ID:        id.Int64(),
		PostID:    postID,
		AuthorID:  actorID,
		Content:   "第一条评论",
		Status:    StatusNormal,
		CreatedAt: createdAt,
	}
	ev := &outbox.Event{
		ID:        testNode(t).Generate().Int64(),
		Type:      outbox.TypeCommentCreated,
		Payload:   outbox.NewCommentCreated(postID, comment.ID, actorID, authorID),
		CreatedAt: createdAt,
	}
	cleanupEvent(t, db, ev.ID)

	outcome, err := repo.CreateComment(context.Background(), CreateCommentParams{
		Comment: comment, Event: ev, ActorVersion: 0, PostAuthorID: authorID,
	})
	if err != nil {
		t.Fatalf("发表评论失败: %v", err)
	}
	if outcome.CommentCount != 1 {
		t.Errorf("comment_count = %d, want 1", outcome.CommentCount)
	}

	var (
		status    uint8
		content   string
		storedAt  time.Time
		eventType string
		payload   []byte
	)
	if err := db.QueryRow(
		"SELECT status, content, created_at FROM comments WHERE id = ?", comment.ID,
	).Scan(&status, &content, &storedAt); err != nil {
		t.Fatalf("读取评论失败: %v", err)
	}
	if status != uint8(StatusNormal) {
		t.Errorf("status = %d, want 0", status)
	}
	if content != "第一条评论" {
		t.Errorf("content = %q", content)
	}
	// created_at 等于评论 ID 的毫秒时间。
	if storedAt.UnixMilli() != id.Time() {
		t.Errorf("created_at = %s，应为评论 ID 的毫秒时间", storedAt)
	}
	if _, commentCount, _ := postCounts(t, db, postID); commentCount != 1 {
		t.Errorf("posts.comment_count = %d, want 1", commentCount)
	}

	if err := db.QueryRow(
		"SELECT type, payload FROM outbox_events WHERE id = ?", ev.ID,
	).Scan(&eventType, &payload); err != nil {
		t.Fatalf("读取 outbox 事件失败: %v", err)
	}
	if eventType != string(outbox.TypeCommentCreated) {
		t.Errorf("type = %q, want comment_created", eventType)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("payload 不是合法 JSON: %v", err)
	}
	if decoded["comment_id"] != formatID(comment.ID) {
		t.Errorf("comment_id = %v, want %q", decoded["comment_id"], formatID(comment.ID))
	}
}

func TestRepositoryCreateCommentRollsBackWhenOutboxFails(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)

	id := testNode(t).Generate()
	comment := &Comment{
		ID:        id.Int64(),
		PostID:    postID,
		AuthorID:  actorID,
		Content:   "会被回滚的评论",
		Status:    StatusNormal,
		CreatedAt: time.UnixMilli(id.Time()).UTC(),
	}
	ev := &outbox.Event{
		ID:        testNode(t).Generate().Int64(),
		Type:      outbox.TypeCommentCreated,
		Payload:   make(chan int),
		CreatedAt: comment.CreatedAt,
	}

	if _, err := repo.CreateComment(context.Background(), CreateCommentParams{
		Comment: comment, Event: ev, ActorVersion: 0, PostAuthorID: authorID,
	}); err == nil {
		t.Fatal("outbox 写入失败应返回错误")
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM comments WHERE id = ?", comment.ID); n != 0 {
		t.Errorf("评论残留 %d 行，事务应整体回滚", n)
	}
	if _, commentCount, _ := postCounts(t, db, postID); commentCount != 0 {
		t.Errorf("comment_count = %d, want 0", commentCount)
	}
}

func TestRepositoryCurrentReadSeesCommittedCount(t *testing.T) {
	db := openTestDB(t)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)
	ctx := context.Background()

	// 在测试事务中建立旧快照。
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("开启测试事务失败: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	var snapshot int64
	if err := tx.QueryRow("SELECT like_count FROM posts WHERE id = ?", postID).Scan(&snapshot); err != nil {
		t.Fatalf("读取快照失败: %v", err)
	}
	if snapshot != 0 {
		t.Fatalf("初始 like_count = %d, want 0", snapshot)
	}

	// 另一事务提交关系与计数。
	now := time.Now().UTC().Truncate(time.Millisecond)
	if _, err := db.Exec(
		"INSERT INTO post_likes (id, user_id, post_id, created_at) VALUES (?, ?, ?, ?)",
		testNode(t).Generate().Int64(), actorID, postID, now,
	); err != nil {
		t.Fatalf("写入点赞关系失败: %v", err)
	}
	if _, err := db.Exec("UPDATE posts SET like_count = like_count + 1 WHERE id = ?", postID); err != nil {
		t.Fatalf("增加点赞数失败: %v", err)
	}

	// 普通 SELECT 仍然读到旧快照。
	var stale int64
	if err := tx.QueryRow("SELECT like_count FROM posts WHERE id = ?", postID).Scan(&stale); err != nil {
		t.Fatalf("读取旧快照失败: %v", err)
	}
	if stale != 0 {
		t.Fatalf("普通 SELECT 读到 %d，应仍是旧快照 0", stale)
	}

	// 当前读必须返回已提交的新计数。
	fresh, err := readVisibleCount(ctx, tx, postID, columnLikeCount)
	if err != nil {
		t.Fatalf("当前读失败: %v", err)
	}
	if fresh != 1 {
		t.Errorf("当前读 like_count = %d, want 1（已提交的新值）", fresh)
	}
}

func TestRepositoryConcurrentDuplicateLikeWritesOnce(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)
	ctx := context.Background()

	const workers = 5
	var wg sync.WaitGroup
	counts := make([]int64, workers)
	errs := make([]error, workers)
	events := make([]int64, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			now := time.Now().UTC().Truncate(time.Millisecond)
			evID := testNode(t).Generate().Int64()
			events[i] = evID
			ev := &outbox.Event{
				ID:        evID,
				Type:      outbox.TypeLikeCreated,
				Payload:   outbox.NewLikeCreated(postID, actorID, authorID),
				CreatedAt: now,
			}
			like := &Like{ID: testNode(t).Generate().Int64(), UserID: actorID, PostID: postID, CreatedAt: now}
			counts[i], errs[i] = repo.Like(ctx, like, ev)
		}(i)
	}
	wg.Wait()
	for _, id := range events {
		cleanupEvent(t, db, id)
	}

	// 只有一次点赞写入；其余请求拿到 errRelationExists，但计数都应是 1。
	winners := 0
	for i := range errs {
		switch {
		case errs[i] == nil:
			winners++
		case errors.Is(errs[i], errRelationExists):
		default:
			t.Fatalf("并发点赞返回意外错误: %v", errs[i])
		}
		if counts[i] != 1 {
			t.Errorf("第 %d 个响应的 like_count = %d, want 1", i, counts[i])
		}
	}
	if winners != 1 {
		t.Errorf("成功写入次数 = %d, want 1", winners)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM post_likes WHERE post_id = ?", postID); n != 1 {
		t.Errorf("点赞关系数 = %d, want 1", n)
	}
	if likeCount, _, _ := postCounts(t, db, postID); likeCount != 1 {
		t.Errorf("like_count = %d, want 1", likeCount)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM outbox_events WHERE type = ? AND payload->>'$.post_id' = ?",
		string(outbox.TypeLikeCreated), formatID(postID)); n != 1 {
		t.Errorf("like_created 事件数 = %d, want 1", n)
	}
}

func TestRepositoryCommentListPaginationSkipsDeferredCommit(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)
	node := testNode(t)
	ctx := context.Background()

	insertComment := func(id snowflake.ID, content string) {
		t.Helper()
		createdAt := time.UnixMilli(id.Time()).UTC()
		if _, err := db.Exec(`
			INSERT INTO comments (id, post_id, user_id, content, status, created_at)
			VALUES (?, ?, ?, ?, 0, ?)`,
			id.Int64(), postID, actorID, content, createdAt,
		); err != nil {
			t.Fatalf("写入测试评论失败: %v", err)
		}
	}

	// 先提交两条较早的评论，使游标最终能越过延迟提交评论的 ID。
	older := []int64{node.Generate().Int64(), node.Generate().Int64()}
	insertComment(snowflake.ID(older[0]), "更早的评论")
	insertComment(snowflake.ID(older[1]), "较早的评论")

	// 再生成延迟提交的评论 ID 并暂缓提交。
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("开启事务失败: %v", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	smallID := node.Generate()
	smallAt := time.UnixMilli(smallID.Time()).UTC()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO comments (id, post_id, user_id, content, status, created_at)
		VALUES (?, ?, ?, '延迟提交', 0, ?)`,
		smallID.Int64(), postID, actorID, smallAt,
	); err != nil {
		t.Fatalf("写入延迟评论失败: %v", err)
	}

	// 再提交两条 ID 更大的评论。
	newer := []int64{node.Generate().Int64(), node.Generate().Int64()}
	insertComment(snowflake.ID(newer[0]), "较新的评论")
	insertComment(snowflake.ID(newer[1]), "最新的评论")

	// 第一页按评论 ID 正序返回已提交的较早评论：延迟提交的那条此时不可见。
	first, err := repo.ListComments(ctx, postID, 0, 2)
	if err != nil {
		t.Fatalf("查询第一页失败: %v", err)
	}
	if len(first) != 2 || first[0].Comment.ID != older[0] || first[1].Comment.ID != older[1] {
		t.Fatalf("第一页 = %+v，应按 ID 正序返回已提交评论", first)
	}

	// 沿游标续读，读到更大的已提交评论，延迟提交的评论仍不可见。
	second, err := repo.ListComments(ctx, postID, older[1], 10)
	if err != nil {
		t.Fatalf("查询第二页失败: %v", err)
	}
	if len(second) != 2 || second[0].Comment.ID != newer[0] || second[1].Comment.ID != newer[1] {
		t.Fatalf("第二页 = %+v，应返回较新的两条评论", second)
	}

	// 延迟事务在游标已越过该 ID 之后提交。
	if err := tx.Commit(); err != nil {
		t.Fatalf("提交延迟事务失败: %v", err)
	}
	committed = true

	// 继续翻页不会返回延迟提交的评论：它的 ID 位于已翻过的区间。
	third, err := repo.ListComments(ctx, postID, newer[1], 10)
	if err != nil {
		t.Fatalf("查询第三页失败: %v", err)
	}
	if len(third) != 0 {
		t.Fatalf("第三页 = %+v，不应返回已越过游标的延迟提交评论", third)
	}

	// 从第一页完整重读可补齐，并按评论 ID 合并。
	all, err := repo.ListComments(ctx, postID, 0, 10)
	if err != nil {
		t.Fatalf("重读第一页失败: %v", err)
	}
	found := false
	for _, item := range all {
		if item.Comment.ID == smallID.Int64() {
			found = true
		}
	}
	if !found {
		t.Errorf("完整重读应包含延迟提交的评论 %d", smallID.Int64())
	}
}

func TestRepositoryLikedPostsOrderAndSoftDelete(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	ctx := context.Background()

	first := newTestPost(t, db, authorID, 0)
	second := newTestPost(t, db, authorID, 0)
	third := newTestPost(t, db, authorID, 0)

	// 按 first → second → third 的顺序点赞，关系 ID 递增。
	for _, postID := range []int64{first, second, third} {
		now := time.Now().UTC().Truncate(time.Millisecond)
		collect := &Collect{ID: testNode(t).Generate().Int64(), UserID: actorID, PostID: postID, CreatedAt: now}
		if _, err := repo.Collect(ctx, collect); err != nil {
			t.Fatalf("收藏 %d 失败: %v", postID, err)
		}
	}

	items, err := repo.CollectedPosts(ctx, actorID, 0, 10)
	if err != nil {
		t.Fatalf("查询我收藏失败: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("条数 = %d, want 3", len(items))
	}
	// 按关系 ID 倒序：最后收藏的排最前。
	if items[0].Item.Post.ID != third || items[2].Item.Post.ID != first {
		t.Errorf("顺序 = %d/%d/%d, want %d/../%d",
			items[0].Item.Post.ID, items[1].Item.Post.ID, items[2].Item.Post.ID, third, first)
	}
	if items[0].RelationID <= items[1].RelationID {
		t.Error("关系 ID 应严格递减")
	}
	// 帖子对象带作者信息。
	if items[0].Item.Author.ID != authorID || items[0].Item.Author.Nickname != "互动测试" {
		t.Errorf("作者信息未 JOIN 出来: %+v", items[0].Item.Author)
	}

	// 游标是关系 ID：从第一条的关系 ID 续读，只剩更早的两条。
	next, err := repo.CollectedPosts(ctx, actorID, items[0].RelationID, 10)
	if err != nil {
		t.Fatalf("查询第二页失败: %v", err)
	}
	if len(next) != 2 || next[0].Item.Post.ID != second {
		t.Fatalf("第二页 = %+v", next)
	}

	// 帖子被软删除后从列表消失。
	if _, err := db.Exec("UPDATE posts SET status = 1 WHERE id = ?", second); err != nil {
		t.Fatalf("更新帖子状态失败: %v", err)
	}
	items, err = repo.CollectedPosts(ctx, actorID, 0, 10)
	if err != nil {
		t.Fatalf("查询我收藏失败: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("条数 = %d, want 2（已删除帖子不再出现）", len(items))
	}
	for _, item := range items {
		if item.Item.Post.ID == second {
			t.Error("已删除帖子不应出现在我收藏")
		}
	}
}

func TestRepositoryTargetAuthor(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)
	ctx := context.Background()

	got, err := repo.TargetAuthor(ctx, postID)
	if err != nil || got != authorID {
		t.Fatalf("TargetAuthor = %d, %v; want %d", got, err, authorID)
	}

	// 已删除与不存在都返回 ErrNotFound。
	deleted := newTestPost(t, db, authorID, 1)
	for _, id := range []int64{deleted, testNode(t).Generate().Int64()} {
		if _, err := repo.TargetAuthor(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("帖子 %d 应返回 ErrNotFound，实际为 %v", id, err)
		}
	}

	// 作者行缺失同样返回 ErrNotFound。
	orphan := newTestPost(t, db, authorID, 0)
	if _, err := db.Exec("DELETE FROM users WHERE id = ?", authorID); err != nil {
		t.Fatalf("删除作者失败: %v", err)
	}
	if _, err := repo.TargetAuthor(ctx, orphan); !errors.Is(err, ErrNotFound) {
		t.Fatalf("作者行缺失应返回 ErrNotFound，实际为 %v", err)
	}
}

func TestRepositoryFindAuthor(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	userID := newTestUser(t, db)

	author, err := repo.FindAuthor(context.Background(), userID)
	if err != nil {
		t.Fatalf("读取作者失败: %v", err)
	}
	if author.ID != userID || author.Nickname != "互动测试" {
		t.Errorf("author = %+v", author)
	}
	if _, err := repo.FindAuthor(context.Background(), testNode(t).Generate().Int64()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("作者不存在应返回 ErrNotFound，实际为 %v", err)
	}
}

// TestRepositoryPostItemColumnsMatchPostModule 确认互动列表读出的字段与帖子模块一致。
func TestRepositoryPostItemColumnsMatchPostModule(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	postRepo := post.NewRepository(db)
	authorID := newTestUser(t, db)
	actorID := newTestUser(t, db)
	postID := newTestPost(t, db, authorID, 0)
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Millisecond)
	collect := &Collect{ID: testNode(t).Generate().Int64(), UserID: actorID, PostID: postID, CreatedAt: now}
	if _, err := repo.Collect(ctx, collect); err != nil {
		t.Fatalf("收藏失败: %v", err)
	}

	items, err := repo.CollectedPosts(ctx, actorID, 0, 1)
	if err != nil {
		t.Fatalf("查询我收藏失败: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("条数 = %d, want 1", len(items))
	}

	detail, err := postRepo.FindByID(ctx, postID)
	if err != nil {
		t.Fatalf("读取帖子详情失败: %v", err)
	}
	if items[0].Item.Post.Content != detail.Post.Content {
		t.Errorf("content = %q, want %q", items[0].Item.Post.Content, detail.Post.Content)
	}
	if items[0].Item.Author != detail.Author {
		t.Errorf("author = %+v, want %+v", items[0].Item.Author, detail.Author)
	}
	if items[0].Item.Post.CreatedAt.UnixMilli() != detail.Post.CreatedAt.UnixMilli() {
		t.Errorf("created_at 不一致: %s vs %s", items[0].Item.Post.CreatedAt, detail.Post.CreatedAt)
	}
}
