package relation_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/bwmarrin/snowflake"
	"github.com/redis/go-redis/v9"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/infra/mysql"
	"gopulse/internal/modules/feed"
	"gopulse/internal/modules/hot"
	"gopulse/internal/modules/interaction"
	"gopulse/internal/modules/notification"
	"gopulse/internal/modules/post"
	"gopulse/internal/modules/relation"
	"gopulse/internal/modules/user"
	"gopulse/internal/viewer"
)

func openVisibilityDB(t *testing.T) (*sql.DB, *snowflake.Node) {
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
		t.Skipf("MySQL 不可用，跳过可见性集成测试: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	node, err := snowflake.NewNode(1005)
	if err != nil {
		t.Fatalf("创建雪花节点失败: %v", err)
	}
	return db, node
}

func visibilityUser(t *testing.T, db *sql.DB, node *snowflake.Node) int64 {
	t.Helper()
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("生成随机用户名失败: %v", err)
	}
	id := node.Generate().Int64()
	now := time.Now().UTC().Truncate(time.Millisecond)
	if _, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, status, created_at, updated_at)
		VALUES (?, ?, 'hash', '可见性测试', 0, ?, ?)`,
		id, "vt_"+hex.EncodeToString(buf[:]), now, now); err != nil {
		t.Fatalf("写入测试账号失败: %v", err)
	}
	t.Cleanup(func() {
		failed := false
		for _, stmt := range []struct {
			query string
			args  []any
		}{
			{"DELETE FROM notifications WHERE receiver_id = ? OR actor_id = ?", []any{id, id}},
			{"DELETE FROM comments WHERE user_id = ?", []any{id}},
			{"DELETE FROM posts WHERE user_id = ?", []any{id}},
			{"DELETE FROM follows WHERE follower_id = ? OR followee_id = ?", []any{id, id}},
			{"DELETE FROM friend_group_members WHERE user_id = ? OR friend_id = ?", []any{id, id}},
			{"DELETE FROM friend_groups WHERE user_id = ?", []any{id}},
			{"DELETE FROM friend_requests WHERE from_user_id = ? OR to_user_id = ?", []any{id, id}},
			{"DELETE FROM user_blocks WHERE blocker_id = ? OR blocked_id = ?", []any{id, id}},
			{"DELETE FROM user_mutes WHERE muter_id = ? OR muted_id = ?", []any{id, id}},
			{`DELETE FROM outbox_events WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.actor_id')) = ?`, []any{strconv.FormatInt(id, 10)}},
		} {
			if _, err := db.Exec(stmt.query, stmt.args...); err != nil {
				t.Errorf("清理测试账号 %d 的关联数据失败，语句 %q: %v", id, stmt.query, err)
				failed = true
			}
		}
		if failed {
			return
		}
		if _, err := db.Exec("DELETE FROM users WHERE id = ?", id); err != nil {
			t.Errorf("删除测试账号 %d 失败: %v", id, err)
		}
	})
	return id
}

func visibilityPost(t *testing.T, db *sql.DB, node *snowflake.Node, authorID int64, content string) int64 {
	t.Helper()
	sid := node.Generate()
	id := sid.Int64()
	created := time.UnixMilli(sid.Time()).UTC()
	if _, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, ?, 0, 0, 0, 0, ?, ?)`,
		id, authorID, content, created, created); err != nil {
		t.Fatalf("写入测试帖子失败: %v", err)
	}
	return id
}

func visibilityComment(t *testing.T, db *sql.DB, node *snowflake.Node, postID, authorID int64, content string) int64 {
	t.Helper()
	sid := node.Generate()
	id := sid.Int64()
	created := time.UnixMilli(sid.Time()).UTC()
	if _, err := db.Exec(`
		INSERT INTO comments (id, post_id, user_id, content, status, created_at)
		VALUES (?, ?, ?, ?, 0, ?)`, id, postID, authorID, content, created); err != nil {
		t.Fatalf("写入测试评论失败: %v", err)
	}
	return id
}

func visibilityFollow(t *testing.T, db *sql.DB, node *snowflake.Node, follower, followee int64) {
	t.Helper()
	if _, err := db.Exec(
		"INSERT INTO follows (id, follower_id, followee_id, created_at) VALUES (?, ?, ?, ?)",
		node.Generate().Int64(), follower, followee, time.Now().UTC().Truncate(time.Millisecond)); err != nil {
		t.Fatalf("写入测试关注失败: %v", err)
	}
}

func TestUnmuteRestoresFeedAfterMutedRebuild(t *testing.T) {
	db, node := openVisibilityDB(t)
	a := visibilityUser(t, db, node)
	b := visibilityUser(t, db, node)
	c := visibilityUser(t, db, node)
	postB := visibilityPost(t, db, node, b, "解除屏蔽后应恢复的历史帖子")
	visibilityPost(t, db, node, c, "始终可见的帖子")
	visibilityFollow(t, db, node, a, b)
	visibilityFollow(t, db, node, a, c)
	ctx := context.Background()
	actor := auth.Identity{UserID: a}

	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	cache := feed.NewCache(client, 10*time.Second)
	relations := relation.NewService(relation.Options{
		Repo: relation.NewRepository(db), IDs: node, Invalidator: cache,
	})
	feeds := feed.NewService(feed.Options{
		Repo: feed.NewRepository(db), Cache: cache,
		Page: config.FeedPageConfig{DefaultLimit: 20, MaxLimit: 50},
	})

	if err := relations.Mute(ctx, actor, b); err != nil {
		t.Fatalf("屏蔽 B 失败: %v", err)
	}
	page, err := feeds.List(ctx, a, feed.ListInput{})
	if err != nil || len(page.Items) != 1 || page.Items[0].Author.ID != c {
		t.Fatalf("屏蔽期间的 Feed = %+v, err=%v, want 仅 C", page, err)
	}
	if ready, err := cache.IsReady(ctx, a); err != nil || !ready {
		t.Fatalf("屏蔽期间重建后的就绪状态 = %v, err=%v, want true", ready, err)
	}
	candidates, err := cache.ScanAfter(ctx, a, nil, 10)
	if err != nil || len(candidates) != 1 || candidates[0].PostID == postB {
		t.Fatalf("屏蔽期间的候选 = %+v, err=%v, want 不含 B", candidates, err)
	}

	if err := relations.Unmute(ctx, actor, b); err != nil {
		t.Fatalf("解除屏蔽失败: %v", err)
	}
	if ready, err := cache.IsReady(ctx, a); err != nil || ready {
		t.Fatalf("解除屏蔽后的就绪状态 = %v, err=%v, want false", ready, err)
	}
	page, err = feeds.List(ctx, a, feed.ListInput{})
	if err != nil || len(page.Items) != 2 || !listHasAuthor(page.Items, b) || !listHasAuthor(page.Items, c) {
		t.Fatalf("解除屏蔽后的 Feed = %+v, err=%v, want B 和 C", page, err)
	}
}

func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("统计行数失败: %v", err)
	}
	return n
}

func listHasAuthor(items []post.Item, authorID int64) bool {
	for _, item := range items {
		if item.Author.ID == authorID {
			return true
		}
	}
	return false
}

func TestBlockAndMuteVisibilityAcrossModules(t *testing.T) {
	db, node := openVisibilityDB(t)
	a := visibilityUser(t, db, node)
	b := visibilityUser(t, db, node)
	c := visibilityUser(t, db, node)
	ctx := viewer.WithID(context.Background(), a)

	postA := visibilityPost(t, db, node, a, "A 的帖子")
	postB := visibilityPost(t, db, node, b, "B 的帖子")
	postC := visibilityPost(t, db, node, c, "C 的帖子")
	visibilityComment(t, db, node, postC, b, "B 的评论")
	visibilityComment(t, db, node, postC, c, "C 的评论")
	visibilityFollow(t, db, node, a, b)
	visibilityFollow(t, db, node, a, c)

	postRepo := post.NewRepository(db)
	interactionRepo := interaction.NewRepository(db)
	feedRepo := feed.NewRepository(db)
	hotRepo := hot.NewRepository(db, hot.ScoreConfig{LikeWeight: 1, CommentWeight: 3, CollectWeight: 2, SmoothingHours: 2, Exponent: 1.2})
	notificationRepo := notification.NewRepository(db)
	userRepo := user.NewRepository(db)
	relationRepo := relation.NewRepository(db)
	now := time.Now().UTC().Truncate(time.Millisecond)

	n1 := node.Generate().Int64()
	n2 := node.Generate().Int64()
	if err := notificationRepo.Insert(ctx, &notification.Notification{
		ID: n1, ReceiverID: a, ActorID: b, Type: notification.TypeFollow, CreatedAt: now,
	}); err != nil {
		t.Fatalf("写入通知 n1 失败: %v", err)
	}
	if err := notificationRepo.Insert(ctx, &notification.Notification{
		ID: n2, ReceiverID: a, ActorID: c, Type: notification.TypeFollow, CreatedAt: now,
	}); err != nil {
		t.Fatalf("写入通知 n2 失败: %v", err)
	}

	// 基线：全部可见。
	if _, err := postRepo.FindByID(ctx, postB); err != nil {
		t.Fatalf("基线读取 postB 失败: %v", err)
	}
	items, err := postRepo.List(ctx, post.ListParams{Limit: 50})
	if err != nil {
		t.Fatalf("基线帖子列表失败: %v", err)
	}
	if !listHasAuthor(items, a) || !listHasAuthor(items, b) || !listHasAuthor(items, c) {
		t.Fatalf("基线帖子列表缺少测试作者的帖子")
	}
	comments, err := interactionRepo.ListComments(ctx, postC, 0, 10)
	if err != nil || len(comments) != 2 {
		t.Fatalf("基线评论 len=%d err=%v, want 2", len(comments), err)
	}
	candidates, err := feedRepo.RebuildCandidates(ctx, a, 10)
	if err != nil || len(candidates) != 2 {
		t.Fatalf("基线 Feed 候选 len=%d err=%v, want 2", len(candidates), err)
	}
	hotItems, err := hotRepo.VisiblePosts(ctx, []int64{postB, postC})
	if err != nil || len(hotItems) != 2 {
		t.Fatalf("基线热榜补全 len=%d err=%v, want 2", len(hotItems), err)
	}
	notices, err := notificationRepo.List(ctx, notification.ListParams{ReceiverID: a, Limit: 10})
	if err != nil || len(notices) != 2 {
		t.Fatalf("基线通知 len=%d err=%v, want 2", len(notices), err)
	}
	if _, err := userRepo.FindPublicByID(ctx, b); err != nil {
		t.Fatalf("基线读取 B 主页失败: %v", err)
	}

	// 屏蔽 B：列表、Feed、热榜、评论与通知隐藏 B，但直接读取 B 的帖子/主页仍可见。
	if _, err := relationRepo.Mute(ctx, a, 0, &relation.Mute{ID: node.Generate().Int64(), MuterID: a, MutedID: b, CreatedAt: now}); err != nil {
		t.Fatalf("屏蔽 B 失败: %v", err)
	}
	items, err = postRepo.List(ctx, post.ListParams{Limit: 50})
	if err != nil {
		t.Fatalf("屏蔽后帖子列表失败: %v", err)
	}
	if listHasAuthor(items, b) {
		t.Error("屏蔽后全局帖子列表仍包含 B")
	}
	if !listHasAuthor(items, c) {
		t.Error("屏蔽后全局帖子列表缺少 C")
	}
	if _, err := postRepo.FindByID(ctx, postB); err != nil {
		t.Fatalf("屏蔽不应隐藏帖子详情: %v", err)
	}
	comments, err = interactionRepo.ListComments(ctx, postC, 0, 10)
	if err != nil || len(comments) != 1 || comments[0].Author.ID != c {
		t.Fatalf("屏蔽后评论 = %+v err=%v, want 仅 C", comments, err)
	}
	candidates, err = feedRepo.RebuildCandidates(ctx, a, 10)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("屏蔽后 Feed 候选 len=%d err=%v, want 1", len(candidates), err)
	}
	hotItems, err = hotRepo.VisiblePosts(ctx, []int64{postB, postC})
	if err != nil || len(hotItems) != 1 || hotItems[0].Author.ID != c {
		t.Fatalf("屏蔽后热榜 = %+v err=%v, want 仅 C", hotItems, err)
	}
	notices, err = notificationRepo.List(ctx, notification.ListParams{ReceiverID: a, Limit: 10})
	if err != nil || len(notices) != 1 || notices[0].Actor.ID != c {
		t.Fatalf("屏蔽后通知 = %+v err=%v, want 仅 C", notices, err)
	}
	if _, err := userRepo.FindPublicByID(ctx, b); err != nil {
		t.Fatalf("屏蔽不应隐藏 B 的主页: %v", err)
	}
	n3 := node.Generate().Int64()
	if err := notificationRepo.Insert(ctx, &notification.Notification{
		ID: n3, ReceiverID: a, ActorID: b, Type: notification.TypeFollow, CreatedAt: now,
	}); err != nil {
		t.Fatalf("屏蔽后写入通知失败: %v", err)
	}
	if got := countRows(t, db, "SELECT COUNT(*) FROM notifications WHERE id = ?", n3); got != 0 {
		t.Errorf("屏蔽后 B 的通知仍写入 %d 行, want 0", got)
	}
	if err := relationRepo.Unmute(ctx, a, 0, b); err != nil {
		t.Fatalf("解除屏蔽失败: %v", err)
	}

	// 拉黑 B：详情、列表、互动、Feed、热榜、通知、主页均不可见，且关注关系被解除。
	if _, err := relationRepo.Block(ctx, a, 0, &relation.Block{ID: node.Generate().Int64(), BlockerID: a, BlockedID: b, CreatedAt: now}); err != nil {
		t.Fatalf("拉黑 B 失败: %v", err)
	}
	if _, err := postRepo.FindByID(ctx, postB); !errors.Is(err, post.ErrNotFound) {
		t.Fatalf("拉黑后读取 postB 错误 = %v, want ErrNotFound", err)
	}
	if _, err := interactionRepo.TargetAuthor(ctx, postB); !errors.Is(err, interaction.ErrNotFound) {
		t.Fatalf("拉黑后互动目标错误 = %v, want ErrNotFound", err)
	}
	if _, err := userRepo.FindPublicByID(ctx, b); !errors.Is(err, user.ErrNotFound) {
		t.Fatalf("拉黑后读取 B 主页错误 = %v, want ErrNotFound", err)
	}
	candidates, err = feedRepo.RebuildCandidates(ctx, a, 10)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("拉黑后 Feed 候选 len=%d err=%v, want 1", len(candidates), err)
	}
	hotItems, err = hotRepo.VisiblePosts(ctx, []int64{postB, postC})
	if err != nil || len(hotItems) != 1 || hotItems[0].Author.ID != c {
		t.Fatalf("拉黑后热榜 = %+v err=%v, want 仅 C", hotItems, err)
	}
	notices, err = notificationRepo.List(ctx, notification.ListParams{ReceiverID: a, Limit: 10})
	if err != nil || len(notices) != 1 || notices[0].Actor.ID != c {
		t.Fatalf("拉黑后通知 = %+v err=%v, want 仅 C", notices, err)
	}
	n4 := node.Generate().Int64()
	if err := notificationRepo.Insert(ctx, &notification.Notification{
		ID: n4, ReceiverID: a, ActorID: b, Type: notification.TypeFollow, CreatedAt: now,
	}); err != nil {
		t.Fatalf("拉黑后写入通知失败: %v", err)
	}
	if got := countRows(t, db, "SELECT COUNT(*) FROM notifications WHERE id = ?", n4); got != 0 {
		t.Errorf("拉黑后 B 的通知仍写入 %d 行, want 0", got)
	}
	if got := countRows(t, db, "SELECT COUNT(*) FROM follows WHERE follower_id = ? AND followee_id = ?", a, b); got != 0 {
		t.Errorf("拉黑后 A→B 关注关系仍存在")
	}
	// 对称性：B 也不能读取 A 的帖子。
	ctxB := viewer.WithID(context.Background(), b)
	if _, err := postRepo.FindByID(ctxB, postA); !errors.Is(err, post.ErrNotFound) {
		t.Fatalf("被拉黑者读取 A 帖子错误 = %v, want ErrNotFound", err)
	}
}
