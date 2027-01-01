package post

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
	"gopulse/internal/modules/media"
	"gopulse/internal/outbox"
)

var (
	nodeOnce sync.Once
	sharedID *snowflake.Node
	nodeErr  error
)

// testNode 返回包内共享的雪花节点。
// 仓储测试使用节点 1000，与 follow 包的 1001 区分，避免 outbox ID 冲突。
func testNode(t *testing.T) *snowflake.Node {
	t.Helper()
	nodeOnce.Do(func() { sharedID, nodeErr = snowflake.NewNode(1000) })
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

// newTestAuthor 写入一个测试账号并注册清理逻辑，返回账号 ID。
func newTestAuthor(t *testing.T, db *sql.DB, status uint8) int64 {
	t.Helper()

	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("生成随机用户名失败: %v", err)
	}
	id := time.Now().UnixNano()
	now := time.Now().UTC().Truncate(time.Millisecond)

	_, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, avatar_url, status, created_at, updated_at)
		VALUES (?, ?, 'hash', '测试作者', 'https://example.com/a.png', ?, ?, ?)`,
		id, "pt_"+hex.EncodeToString(buf[:]), status, now, now,
	)
	if err != nil {
		t.Fatalf("写入测试账号失败: %v", err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DELETE FROM users WHERE id = ?", id); err != nil {
			t.Logf("清理测试账号失败: %v", err)
		}
	})
	return id
}

// newTestPost 构造一条待写入的帖子与对应事件，并注册清理逻辑。
func newTestPost(t *testing.T, db *sql.DB, authorID int64) (*Post, outbox.Event) {
	t.Helper()

	id := testNode(t).Generate()
	createdAt := time.UnixMilli(id.Time()).UTC()
	p := &Post{
		ID:        id.Int64(),
		AuthorID:  authorID,
		Content:   "集成测试正文",
		Status:    StatusNormal,
		CreatedAt: createdAt,
		UpdatedAt: createdAt,
	}
	ev := outbox.Event{
		ID:        testNode(t).Generate().Int64(),
		Type:      outbox.TypePostCreated,
		Payload:   outbox.NewPostCreated(p.ID, authorID, createdAt.UnixMilli()),
		CreatedAt: createdAt,
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM posts WHERE id = ?", p.ID)
		_, _ = db.Exec("DELETE FROM outbox_events WHERE id = ?", ev.ID)
	})
	return p, ev
}

// insertPost 直接写入一条已提交的帖子，用于构造分页场景。
func insertPost(t *testing.T, db *sql.DB, id snowflake.ID, authorID int64, content string) int64 {
	t.Helper()

	createdAt := time.UnixMilli(id.Time()).UTC()
	_, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, ?, 0, 0, 0, 0, ?, ?)`,
		id.Int64(), authorID, content, createdAt, createdAt,
	)
	if err != nil {
		t.Fatalf("写入测试帖子失败: %v", err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DELETE FROM posts WHERE id = ?", id.Int64()); err != nil {
			t.Logf("清理测试帖子失败: %v", err)
		}
	})
	return id.Int64()
}

func TestRepositoryCreateWritesPostAndEventInOneTx(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestAuthor(t, db, 0)
	p, ev := newTestPost(t, db, authorID)

	if err := repo.Create(context.Background(), authorID, 0, p, nil, ev); err != nil {
		t.Fatalf("发帖失败: %v", err)
	}

	// 帖子行：status=0，三个计数为 0，created_at 等于雪花 ID 的毫秒时间且 updated_at 相同。
	var (
		status                            uint8
		likeCount, commentCount, collects int64
		createdAt, updatedAt              time.Time
	)
	err := db.QueryRow(`
		SELECT status, like_count, comment_count, collect_count, created_at, updated_at
		FROM posts WHERE id = ?`, p.ID,
	).Scan(&status, &likeCount, &commentCount, &collects, &createdAt, &updatedAt)
	if err != nil {
		t.Fatalf("读取帖子失败: %v", err)
	}
	if status != uint8(StatusNormal) {
		t.Errorf("status = %d, want 0", status)
	}
	if likeCount != 0 || commentCount != 0 || collects != 0 {
		t.Errorf("计数 = %d/%d/%d, want 0", likeCount, commentCount, collects)
	}
	if createdAt.UnixMilli() != snowflake.ID(p.ID).Time() {
		t.Errorf("created_at = %s，应为帖子 ID 的毫秒时间", createdAt)
	}
	if !createdAt.Equal(updatedAt) {
		t.Errorf("updated_at = %s, want %s", updatedAt, createdAt)
	}

	// 事件行：独立 ID、待发送、未发送时间、payload 只含三个必需字段。
	var (
		eventType   string
		payload     []byte
		eventStatus uint8
		sentAt      sql.NullTime
		eventTime   time.Time
	)
	err = db.QueryRow(`
		SELECT type, payload, status, sent_at, created_at
		FROM outbox_events WHERE id = ?`, ev.ID,
	).Scan(&eventType, &payload, &eventStatus, &sentAt, &eventTime)
	if err != nil {
		t.Fatalf("读取 outbox 事件失败: %v", err)
	}
	if eventType != string(outbox.TypePostCreated) {
		t.Errorf("type = %q, want post_created", eventType)
	}
	if ev.ID == p.ID {
		t.Error("事件 ID 不得复用帖子 ID")
	}
	if eventStatus != 0 {
		t.Errorf("status = %d, want 0（待发送）", eventStatus)
	}
	if sentAt.Valid {
		t.Errorf("sent_at = %s, want NULL", sentAt.Time)
	}
	if !eventTime.Equal(createdAt) {
		t.Errorf("事件 created_at = %s, 应与帖子一致", eventTime)
	}

	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("payload 不是合法 JSON: %v", err)
	}
	if len(decoded) != 3 {
		t.Errorf("payload 字段 = %v，应只含 post_id/actor_id/published_at_ms", decoded)
	}
	if decoded["post_id"] != formatID(p.ID) {
		t.Errorf("post_id = %v, want %q", decoded["post_id"], formatID(p.ID))
	}
	if decoded["actor_id"] != formatID(authorID) {
		t.Errorf("actor_id = %v, want %q", decoded["actor_id"], formatID(authorID))
	}
	if decoded["published_at_ms"] != float64(createdAt.UnixMilli()) {
		t.Errorf("published_at_ms = %v, want %d", decoded["published_at_ms"], createdAt.UnixMilli())
	}
}

func TestRepositoryCreateRollsBackWhenOutboxFails(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestAuthor(t, db, 0)
	p, ev := newTestPost(t, db, authorID)

	// payload 无法序列化：outbox 写入失败，事务整体回滚。
	ev.Payload = make(chan int)
	if err := repo.Create(context.Background(), authorID, 0, p, nil, ev); err == nil {
		t.Fatal("outbox 写入失败应返回错误")
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM posts WHERE id = ?", p.ID).Scan(&count); err != nil {
		t.Fatalf("统计帖子失败: %v", err)
	}
	if count != 0 {
		t.Errorf("posts 残留 %d 行，事务应整体回滚", count)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM outbox_events WHERE id = ?", ev.ID).Scan(&count); err != nil {
		t.Fatalf("统计事件失败: %v", err)
	}
	if count != 0 {
		t.Errorf("outbox_events 残留 %d 行", count)
	}
}

func TestRepositoryImageLifecycleOnCreateEditDelete(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	mediaRepo := media.NewRepository(db)
	authorID := newTestAuthor(t, db, 0)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	imageIDs := []int64{
		testNode(t).Generate().Int64(),
		testNode(t).Generate().Int64(),
	}
	for _, id := range imageIDs {
		img := &media.Image{
			ID: id, UserID: authorID, Type: media.TypeJPEG,
			Width: 640, Height: 480, ByteSize: 1024,
			Status: media.StatusDraft, CreatedAt: now, UpdatedAt: now,
		}
		if err := mediaRepo.InsertDraft(ctx, img); err != nil {
			t.Fatalf("插入待关联图片失败: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM post_images WHERE id IN (?, ?)", imageIDs[0], imageIDs[1])
	})

	p, ev := newTestPost(t, db, authorID)
	p.Content = ""
	if err := repo.Create(ctx, authorID, 0, p, imageIDs, ev); err != nil {
		t.Fatalf("带图片发帖失败: %v", err)
	}
	if len(p.Images) != 2 || p.Images[0].ID != imageIDs[0] || p.Images[0].Position != 0 {
		t.Fatalf("创建后的图片 = %+v", p.Images)
	}
	item, err := repo.FindByID(ctx, p.ID)
	if err != nil {
		t.Fatalf("读取详情失败: %v", err)
	}
	if len(item.Post.Images) != 2 || item.Post.Images[1].ID != imageIDs[1] {
		t.Fatalf("详情图片 = %+v", item.Post.Images)
	}

	content := "编辑后的正文"
	updated, err := repo.Update(ctx, authorID, 0, p.ID, UpdatePatch{
		Content: &content, ImageIDs: []int64{imageIDs[1], imageIDs[0]}, ImageIDsSet: true,
	})
	if err != nil {
		t.Fatalf("编辑失败: %v", err)
	}
	if updated.Content != content || updated.EditedAt == nil ||
		len(updated.Images) != 2 || updated.Images[0].ID != imageIDs[1] {
		t.Fatalf("编辑结果 = %+v", updated)
	}
	editedAt := *updated.EditedAt
	updatedAt := updated.UpdatedAt
	unchanged, err := repo.Update(ctx, authorID, 0, p.ID, UpdatePatch{
		Content: &content, ImageIDs: []int64{imageIDs[1], imageIDs[0]}, ImageIDsSet: true,
	})
	if err != nil {
		t.Fatalf("无变化编辑失败: %v", err)
	}
	if unchanged.EditedAt == nil || !unchanged.EditedAt.Equal(editedAt) || !unchanged.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("内容未变化不应刷新编辑时间: edited_at=%v updated_at=%v", unchanged.EditedAt, unchanged.UpdatedAt)
	}

	updated, err = repo.Update(ctx, authorID, 0, p.ID, UpdatePatch{
		ImageIDs: []int64{imageIDs[1]}, ImageIDsSet: true,
	})
	if err != nil {
		t.Fatalf("移除图片失败: %v", err)
	}
	if len(updated.Images) != 1 || updated.Images[0].ID != imageIDs[1] {
		t.Fatalf("移除后图片 = %+v", updated.Images)
	}
	var status uint8
	var postID sql.NullInt64
	if err := db.QueryRow("SELECT status, post_id FROM post_images WHERE id = ?", imageIDs[0]).
		Scan(&status, &postID); err != nil {
		t.Fatal(err)
	}
	if status != uint8(media.StatusPendingDelete) || postID.Valid {
		t.Errorf("移除图片 status=%d postID=%v, want 2/NULL", status, postID)
	}

	if err := repo.Delete(ctx, authorID, 0, p.ID); err != nil {
		t.Fatalf("删除帖子失败: %v", err)
	}
	if err := db.QueryRow("SELECT status, post_id FROM post_images WHERE id = ?", imageIDs[1]).
		Scan(&status, &postID); err != nil {
		t.Fatal(err)
	}
	if status != uint8(media.StatusPendingDelete) || postID.Valid {
		t.Errorf("删除后图片 status=%d postID=%v, want 2/NULL", status, postID)
	}
	if _, err := repo.FindByID(ctx, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("删除后详情应为 ErrNotFound，实际为 %v", err)
	}
	if err := repo.Delete(ctx, authorID, 0, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("重复删除应为 ErrNotFound，实际为 %v", err)
	}
}

func TestRepositoryConcurrentCreateWithSameImageOnlyOneSucceeds(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	mediaRepo := media.NewRepository(db)
	authorID := newTestAuthor(t, db, 0)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	imageID := testNode(t).Generate().Int64()
	img := &media.Image{
		ID: imageID, UserID: authorID, Type: media.TypeJPEG,
		Width: 10, Height: 10, ByteSize: 100,
		Status: media.StatusDraft, CreatedAt: now, UpdatedAt: now,
	}
	if err := mediaRepo.InsertDraft(ctx, img); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM post_images WHERE id = ?", imageID) })

	posts := []*Post{}
	events := []outbox.Event{}
	for i := 0; i < 2; i++ {
		p, ev := newTestPost(t, db, authorID)
		p.Content = ""
		posts = append(posts, p)
		events = append(events, ev)
	}
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- repo.Create(ctx, authorID, 0, posts[i], []int64{imageID}, events[i])
		}(i)
	}
	wg.Wait()
	close(errs)
	success := 0
	var failed error
	for err := range errs {
		if err == nil {
			success++
		} else {
			failed = err
		}
	}
	if success != 1 || !errors.Is(failed, media.ErrImageUnavailable) {
		t.Fatalf("并发发帖成功数 = %d, 失败错误 = %v，期望一个成功一个图片不可用", success, failed)
	}
	var postCount, eventCount int
	for i := 0; i < 2; i++ {
		if err := db.QueryRow("SELECT COUNT(*) FROM posts WHERE id = ?", posts[i].ID).Scan(&postCount); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM outbox_events WHERE id = ?", events[i].ID).Scan(&eventCount); err != nil {
			t.Fatal(err)
		}
		if postCount != eventCount || postCount > 1 {
			t.Fatalf("帖子 %d 与事件 %d 应同时存在或同时回滚: post=%d event=%d", posts[i].ID, events[i].ID, postCount, eventCount)
		}
	}
}

func TestRepositoryFindByIDJoinsAuthorAndFiltersStatus(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestAuthor(t, db, 0)
	p, ev := newTestPost(t, db, authorID)
	ctx := context.Background()

	if err := repo.Create(ctx, authorID, 0, p, nil, ev); err != nil {
		t.Fatalf("发帖失败: %v", err)
	}

	item, err := repo.FindByID(ctx, p.ID)
	if err != nil {
		t.Fatalf("读取详情失败: %v", err)
	}
	if item.Post.Content != p.Content || item.Post.AuthorID != authorID {
		t.Errorf("帖子字段不一致: %+v", item.Post)
	}
	if item.Author.ID != authorID || item.Author.Username == "" || item.Author.Nickname != "测试作者" {
		t.Errorf("作者信息未 JOIN 出来: %+v", item.Author)
	}

	// 已删除帖子在详情中不可见，与不存在同样返回 ErrNotFound。
	if _, err := db.Exec("UPDATE posts SET status = 1 WHERE id = ?", p.ID); err != nil {
		t.Fatalf("更新帖子状态失败: %v", err)
	}
	if _, err := repo.FindByID(ctx, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("已删除帖子应返回 ErrNotFound，实际为 %v", err)
	}
	if _, err := repo.FindByID(ctx, testNode(t).Generate().Int64()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在的帖子应返回 ErrNotFound，实际为 %v", err)
	}
}

func TestRepositoryListPaginationSkipsDeferredCommit(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestAuthor(t, db, 0)
	node := testNode(t)
	ctx := context.Background()

	// 先提交两条较早的帖子，使游标最终能越过延迟提交帖子的 ID。
	older := []int64{
		insertPost(t, db, node.Generate(), authorID, "更早的帖子"),
		insertPost(t, db, node.Generate(), authorID, "较早的帖子"),
	}

	// 再生成延迟提交的帖子 ID 并暂缓提交。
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
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, '延迟提交', 0, 0, 0, 0, ?, ?)`,
		smallID.Int64(), authorID, smallAt, smallAt,
	); err != nil {
		t.Fatalf("写入延迟帖子失败: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM posts WHERE id = ?", smallID.Int64()) })

	// 再提交两条 ID 更大的帖子。
	newer := []int64{
		insertPost(t, db, node.Generate(), authorID, "较新的帖子"),
		insertPost(t, db, node.Generate(), authorID, "最新的帖子"),
	}

	// 第一页只有已提交的新帖子，按 ID 倒序。
	first, err := repo.List(ctx, ListParams{AuthorID: authorID, Limit: 2})
	if err != nil {
		t.Fatalf("查询第一页失败: %v", err)
	}
	if len(first) != 2 || first[0].Post.ID != newer[1] || first[1].Post.ID != newer[0] {
		t.Fatalf("第一页 = %+v，应按 ID 倒序返回已提交帖子", first)
	}

	// 第二页沿游标继续，游标落到延迟提交帖子的 ID 之下。
	second, err := repo.List(ctx, ListParams{AuthorID: authorID, Cursor: newer[0], Limit: 2})
	if err != nil {
		t.Fatalf("查询第二页失败: %v", err)
	}
	if len(second) != 2 || second[0].Post.ID != older[1] || second[1].Post.ID != older[0] {
		t.Fatalf("第二页 = %+v，应返回较早的两条帖子", second)
	}

	// 延迟事务在游标已越过该 ID 之后提交。
	if err := tx.Commit(); err != nil {
		t.Fatalf("提交延迟事务失败: %v", err)
	}
	committed = true

	// 继续翻页不会返回延迟提交的帖子：它的 ID 位于已翻过的区间。
	third, err := repo.List(ctx, ListParams{AuthorID: authorID, Cursor: older[0], Limit: 2})
	if err != nil {
		t.Fatalf("查询第三页失败: %v", err)
	}
	if len(third) != 0 {
		t.Fatalf("第三页 = %+v，不应返回已越过游标的延迟提交帖子", third)
	}

	// 从第一页重读可以读到延迟提交的帖子。
	again, err := repo.List(ctx, ListParams{AuthorID: authorID, Limit: 10})
	if err != nil {
		t.Fatalf("重读第一页失败: %v", err)
	}
	found := false
	for _, item := range again {
		if item.Post.ID == smallID.Int64() {
			found = true
		}
	}
	if !found {
		t.Errorf("重读第一页应包含延迟提交的帖子 %d", smallID.Int64())
	}
}

func TestRepositoryListFiltersByAuthorAndStatus(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorA := newTestAuthor(t, db, 0)
	authorB := newTestAuthor(t, db, 1)
	node := testNode(t)
	ctx := context.Background()

	postA := insertPost(t, db, node.Generate(), authorA, "A 的帖子")
	postB := insertPost(t, db, node.Generate(), authorB, "B 的帖子（作者已禁用）")
	postDeleted := insertPost(t, db, node.Generate(), authorA, "已删除")
	if _, err := db.Exec("UPDATE posts SET status = 1 WHERE id = ?", postDeleted); err != nil {
		t.Fatalf("更新帖子状态失败: %v", err)
	}

	items, err := repo.List(ctx, ListParams{AuthorID: authorA, Limit: 10})
	if err != nil {
		t.Fatalf("查询作者列表失败: %v", err)
	}
	if len(items) != 1 || items[0].Post.ID != postA {
		t.Fatalf("作者列表 = %+v，应只包含该作者的正常帖子", items)
	}

	// 作者被禁用不影响其历史帖子的可见性：只按 posts.status 过滤。
	items, err = repo.List(ctx, ListParams{AuthorID: authorB, Limit: 10})
	if err != nil {
		t.Fatalf("查询作者列表失败: %v", err)
	}
	if len(items) != 1 || items[0].Post.ID != postB {
		t.Fatalf("禁用作者的帖子应可见: %+v", items)
	}
}

func TestRepositoryUserExists(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestAuthor(t, db, 1)
	ctx := context.Background()

	// 账号存在即可，不区分状态。
	exists, err := repo.UserExists(ctx, authorID)
	if err != nil || !exists {
		t.Fatalf("UserExists(%d) = %t, %v", authorID, exists, err)
	}
	exists, err = repo.UserExists(ctx, testNode(t).Generate().Int64())
	if err != nil || exists {
		t.Fatalf("不存在的用户应返回 false: %t, %v", exists, err)
	}
}

func TestRepositoryFindAuthor(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	authorID := newTestAuthor(t, db, 0)
	ctx := context.Background()

	author, err := repo.FindAuthor(ctx, authorID)
	if err != nil {
		t.Fatalf("读取作者失败: %v", err)
	}
	if author.ID != authorID || author.Nickname != "测试作者" {
		t.Errorf("作者 = %+v", author)
	}
	if _, err := repo.FindAuthor(ctx, testNode(t).Generate().Int64()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("作者不存在应返回 ErrNotFound，实际为 %v", err)
	}
}
