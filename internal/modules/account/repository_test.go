package account

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/infra/mysql"
	"gopulse/internal/modules/user"
)

func openAccountTestDB(t *testing.T) *sql.DB {
	t.Helper()
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.MySQL.PingTimeout = time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	db, err := mysql.Open(ctx, cfg.MySQL)
	if err != nil {
		t.Skipf("MySQL 不可用，跳过账号仓储测试: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func insertAccountTestUser(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatal(err)
	}
	id := time.Now().UnixNano()
	now := time.Now().UTC().Truncate(time.Millisecond)
	email := "acc_" + hex.EncodeToString(buf[:]) + "@example.com"
	_, err := db.Exec(`
		INSERT INTO users (id, username, password_hash, nickname, email, email_verified_at, status, created_at, updated_at)
		VALUES (?, ?, 'hash', '账号测试', ?, ?, 0, ?, ?)`,
		id, "at_"+hex.EncodeToString(buf[:]), email, now, now, now,
	)
	if err != nil {
		t.Fatalf("插入测试账号失败: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM user_oauth_identities WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM comments WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM comment_likes WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM comment_likes WHERE comment_id IN (SELECT id FROM comments WHERE user_id = ?)", id)
		_, _ = db.Exec("DELETE FROM post_likes WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM post_collects WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM follows WHERE follower_id = ? OR followee_id = ?", id, id)
		_, _ = db.Exec("DELETE FROM notifications WHERE receiver_id = ? OR actor_id = ?", id, id)
		_, _ = db.Exec("DELETE FROM posts WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM email_tasks WHERE user_id = ?", id)
		_, _ = db.Exec("DELETE FROM users WHERE id = ?", id)
	})
	return id
}

func TestRepositoryEmailPasswordAndDelete(t *testing.T) {
	db := openAccountTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	id := insertAccountTestUser(t, db)
	a, err := repo.FindByID(ctx, id)
	if err != nil {
		t.Fatalf("FindByID: %v", err)
	}
	if a.Email == nil || a.AuthVersion != 0 {
		t.Fatalf("账号字段异常: %+v", a)
	}
	if err := repo.UpdateEmailIfVersion(ctx, id, "new_"+*a.Email, a.AuthVersion, time.Now().UTC()); err != nil {
		t.Fatalf("更新邮箱失败: %v", err)
	}
	updated, err := repo.FindByID(ctx, id)
	if err != nil || updated.AuthVersion != 1 {
		t.Fatalf("版本未递增: %+v %v", updated, err)
	}
	if err := repo.UpdatePasswordIfVersion(ctx, id, "newhash", updated.AuthVersion, time.Now().UTC()); err != nil {
		t.Fatalf("更新密码失败: %v", err)
	}
	updated, _ = repo.FindByID(ctx, id)
	if err := repo.UpdateEmailIfVersion(ctx, id, "conflict@example.com", 0, time.Now().UTC()); !errors.Is(err, ErrConflict) {
		t.Fatalf("错误版本应冲突: %v", err)
	}
	if err := repo.DeleteAccountIfVersion(ctx, id, updated.AuthVersion, time.Now().UTC()); err != nil {
		t.Fatalf("注销失败: %v", err)
	}
	deleted, err := repo.FindByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if deleted.Status != user.StatusDeleted || deleted.Email != nil || deleted.PasswordHash != "" {
		t.Fatalf("注销后字段未清除: %+v", deleted)
	}
}

func TestRepositoryEmailTaskLifecycle(t *testing.T) {
	db := openAccountTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	id := insertAccountTestUser(t, db)
	now := time.Now().UTC().Truncate(time.Millisecond)
	userID := id
	task := &EmailTask{
		ID:          now.UnixNano(),
		Scene:       SceneEmailBind,
		Email:       "target@example.com",
		UserID:      &userID,
		AuthVersion: ptrUint64(0),
		AvailableAt: now,
		CreatedAt:   now,
	}
	// 使用雪花 ID 避免与时间戳碰撞时重复；这里生成随机整数即可。
	var buf [4]byte
	_, _ = rand.Read(buf[:])
	task.ID = int64(len(buf)) + now.UnixNano()
	if err := repo.EnqueueEmailTask(ctx, task); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	claimed, err := repo.ClaimEmailTask(ctx, now.Add(time.Second), 30*time.Second)
	if err != nil || claimed == nil || claimed.ID != task.ID {
		t.Fatalf("领取任务失败: %+v %v", claimed, err)
	}
	expires := now.Add(10 * time.Minute)
	task.CodeCiphertext = []byte("cipher")
	task.CodeExpiresAt = &expires
	if err := repo.SaveEmailTaskCode(ctx, task); err != nil {
		t.Fatalf("保存验证码失败: %v", err)
	}
	if err := repo.FinishEmailTask(ctx, task.ID, 2, now); err != nil {
		t.Fatalf("结束任务失败: %v", err)
	}
	if err := repo.PurgeEmailTasks(ctx, now.Add(time.Hour)); err != nil {
		t.Fatalf("清理任务失败: %v", err)
	}
}

func ptrUint64(v uint64) *uint64 { return &v }

func TestDeletionWorkerCleansData(t *testing.T) {
	db := openAccountTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	userA := insertAccountTestUser(t, db)
	userB := insertAccountTestUser(t, db)
	now := time.Now().UTC().Truncate(time.Millisecond)
	postA := now.UnixNano()
	postB := postA + 1
	if _, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, 'a post', 0, 0, 0, 0, ?, ?), (?, ?, 'b post', 1, 1, 1, 0, ?, ?)`,
		postA, userA, now, now, postB, userB, now, now,
	); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM posts WHERE id IN (?, ?)", postA, postB)
		_, _ = db.Exec("DELETE FROM comments WHERE post_id IN (?, ?)", postA, postB)
		_, _ = db.Exec("DELETE FROM post_likes WHERE post_id IN (?, ?)", postA, postB)
		_, _ = db.Exec("DELETE FROM post_collects WHERE post_id IN (?, ?)", postA, postB)
		_, _ = db.Exec("DELETE FROM post_images WHERE id IN (?, ?, ?)", postA+8, postA+9, postA+10)
	})
	if _, err := db.Exec(`
		INSERT INTO comments (id, post_id, user_id, content, status, created_at)
		VALUES (?, ?, ?, 'comment', 0, ?)`, postA+2, postB, userA, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO post_likes (id, user_id, post_id, created_at) VALUES (?, ?, ?, ?)`,
		postA+3, userA, postB, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO post_collects (id, user_id, post_id, created_at) VALUES (?, ?, ?, ?)`,
		postA+4, userA, postB, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO follows (id, follower_id, followee_id, created_at) VALUES (?, ?, ?, ?), (?, ?, ?, ?)`,
		postA+5, userA, userB, now, postA+6, userB, userA, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO notifications (id, receiver_id, actor_id, type, post_id, comment_id, is_read, created_at)
		VALUES (?, ?, ?, 3, 0, 0, 0, ?)`, postA+7, userB, userA, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO post_images
			(id, user_id, post_id, position, media_type, width, height, byte_size, status, upload_expires_at, created_at, updated_at)
		VALUES (?, ?, ?, 0, 1, 1, 1, 1, 1, NULL, ?, ?),
		       (?, ?, NULL, 0, 1, 1, 1, 1, 0, NULL, ?, ?),
		       (?, ?, NULL, 0, 1, 1, 1, 1, 3, ?, ?, ?)`,
		postA+8, userA, postA, now, now, postA+9, userA, now, now,
		postA+10, userA, now.Add(time.Hour), now, now,
	); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteAccountIfVersion(ctx, userA, 0, now); err != nil {
		t.Fatal(err)
	}
	worker := NewDeletionWorker(db, config.AccountDeletionConfig{Interval: time.Second, BatchSize: 10}, nil)
	// zap 日志不是本测试重点，注入最小可用 logger。
	worker.log = zap.NewNop()
	processed, err := worker.processOne(ctx)
	if err != nil || !processed {
		t.Fatalf("清理失败: processed=%v err=%v", processed, err)
	}
	var likeCount, collectCount, commentCount int
	if err := db.QueryRow("SELECT like_count, collect_count, comment_count FROM posts WHERE id = ?", postB).
		Scan(&likeCount, &collectCount, &commentCount); err != nil {
		t.Fatal(err)
	}
	if likeCount != 0 || collectCount != 0 || commentCount != 0 {
		t.Fatalf("计数未清理: like=%d collect=%d comment=%d", likeCount, collectCount, commentCount)
	}
	var status int
	if err := db.QueryRow("SELECT status FROM posts WHERE id = ?", postA).Scan(&status); err != nil || status != 1 {
		t.Fatalf("帖子未软删除: status=%d err=%v", status, err)
	}
	var remaining int
	if err := db.QueryRow("SELECT COUNT(*) FROM follows WHERE follower_id = ? OR followee_id = ?", userA, userA).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("关注关系未清理: %d %v", remaining, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM user_oauth_identities WHERE user_id = ?", userA).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("身份未清理: %d %v", remaining, err)
	}
	if err := db.QueryRow(`
		SELECT COUNT(*) FROM post_images
		WHERE id IN (?, ?, ?) AND status = 2 AND post_id IS NULL AND upload_expires_at IS NULL`,
		postA+8, postA+9, postA+10).
		Scan(&remaining); err != nil || remaining != 3 {
		t.Fatalf("注销账号图片未标记待清理: %d %v", remaining, err)
	}
	var purged sql.NullTime
	if err := db.QueryRow("SELECT purged_at FROM users WHERE id = ?", userA).Scan(&purged); err != nil || !purged.Valid {
		t.Fatalf("purged_at 未写入: %v %v", purged, err)
	}
}

func TestDeletionWorkerLocksPostsOnlyAfterCommentChanges(t *testing.T) {
	db := openAccountTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	userA := insertAccountTestUser(t, db)
	userB := insertAccountTestUser(t, db)
	now := time.Now().UTC().Truncate(time.Millisecond)
	postID := now.UnixNano()
	rootID := postID + 1
	if _, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, 'post', 0, 1, 0, 0, ?, ?)`, postID, userB, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO comments
			(id, post_id, root_id, parent_id, reply_to_user_id, user_id, content, like_count, reply_count, status, created_at)
		VALUES (?, ?, 0, 0, 0, ?, 'root', 0, 0, 0, ?)`, rootID, postID, userA, now); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM comments WHERE post_id = ?", postID)
		_, _ = db.Exec("DELETE FROM posts WHERE id = ?", postID)
	})
	if err := repo.DeleteAccountIfVersion(ctx, userA, 0, now); err != nil {
		t.Fatal(err)
	}

	// 外部事务先持有帖子行锁；worker 必须在完成全部评论修改后才尝试锁定帖子。
	lockTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lockTx.Rollback() }()
	var locked int64
	if err := lockTx.QueryRow("SELECT id FROM posts WHERE id = ? FOR UPDATE", postID).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	reached := make(chan struct{})
	release := make(chan struct{})
	worker := NewDeletionWorker(db, config.AccountDeletionConfig{Interval: time.Second, BatchSize: 10}, zap.NewNop())
	worker.afterCommentChange = func() {
		close(reached)
		<-release
	}
	done := make(chan error, 1)
	go func() {
		_, err := worker.processOne(ctx)
		done <- err
	}()
	select {
	case <-reached:
	case <-time.After(3 * time.Second):
		t.Fatal("worker 在持有帖子锁时未完成评论阶段")
	}
	close(release)
	if err := lockTx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("worker 失败: %v", err)
	}
	var status int
	if err := db.QueryRow("SELECT status FROM comments WHERE id = ?", rootID).Scan(&status); err != nil || status != 1 {
		t.Fatalf("评论未软删除: status=%d err=%v", status, err)
	}
}

func TestDeletionWorkerSeesReplyCommittedBeforeRootLock(t *testing.T) {
	db := openAccountTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	userA := insertAccountTestUser(t, db)
	userB := insertAccountTestUser(t, db)
	now := time.Now().UTC().Truncate(time.Millisecond)
	postID := now.UnixNano()
	rootID := postID + 1
	replyID := postID + 2
	if _, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, 'post', 0, 1, 0, 0, ?, ?)`, postID, userB, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO comments
			(id, post_id, root_id, parent_id, reply_to_user_id, user_id, content, like_count, reply_count, status, created_at)
		VALUES (?, ?, 0, 0, 0, ?, 'root', 0, 0, 0, ?)`, rootID, postID, userA, now); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM comments WHERE post_id = ?", postID)
		_, _ = db.Exec("DELETE FROM posts WHERE id = ?", postID)
	})
	if err := repo.DeleteAccountIfVersion(ctx, userA, 0, now); err != nil {
		t.Fatal(err)
	}

	worker := NewDeletionWorker(db, config.AccountDeletionConfig{Interval: time.Second, BatchSize: 10}, zap.NewNop())
	before := make(chan struct{})
	release := make(chan struct{})
	worker.beforeRootLock = func() {
		close(before)
		<-release
	}
	done := make(chan error, 1)
	go func() {
		_, err := worker.processOne(ctx)
		done <- err
	}()
	<-before
	// worker 已确定目标楼层但尚未取得楼层锁：此时另一用户提交回复。
	if _, err := db.Exec(`
		INSERT INTO comments
			(id, post_id, root_id, parent_id, reply_to_user_id, user_id, content, like_count, reply_count, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 'late reply', 0, 0, 0, ?)`,
		replyID, postID, rootID, rootID, userA, userB, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE comments SET reply_count = reply_count + 1 WHERE id = ?", rootID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE posts SET comment_count = comment_count + 1 WHERE id = ?", postID); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("worker 失败: %v", err)
	}
	var status int
	if err := db.QueryRow("SELECT status FROM comments WHERE id = ?", replyID).Scan(&status); err != nil || status != 1 {
		t.Fatalf("晚提交回复未级联删除: status=%d err=%v", status, err)
	}
	var commentCount int
	if err := db.QueryRow("SELECT comment_count FROM posts WHERE id = ?", postID).Scan(&commentCount); err != nil {
		t.Fatal(err)
	}
	if commentCount != 0 {
		t.Errorf("comment_count = %d, want 0（按实际删除条数扣减）", commentCount)
	}
}

func TestDeletionWorkerCleansRepliesAndCommentLikes(t *testing.T) {
	db := openAccountTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	userA := insertAccountTestUser(t, db)
	userB := insertAccountTestUser(t, db)
	userC := insertAccountTestUser(t, db)
	now := time.Now().UTC().Truncate(time.Millisecond)

	postID := now.UnixNano()
	if _, err := db.Exec(`
		INSERT INTO posts (id, user_id, content, like_count, comment_count, collect_count, status, created_at, updated_at)
		VALUES (?, ?, 'post', 1, 4, 1, 0, ?, ?)`, postID, userB, now, now); err != nil {
		t.Fatal(err)
	}
	rootB := postID + 1
	replyA := postID + 2
	replyC := postID + 3
	rootA := postID + 4
	replyCUnderA := postID + 5
	// rootB: B 的一级评论，2 条回复（A、C）；rootA: A 的一级评论，C 回复；另有 A 对 rootB 与 replyC 的点赞。
	if _, err := db.Exec(`
		INSERT INTO comments
			(id, post_id, root_id, parent_id, reply_to_user_id, user_id, content, like_count, reply_count, status, created_at)
		VALUES
			(?, ?, 0, 0, 0, ?, 'B root', 1, 2, 0, ?),
			(?, ?, ?, ?, ?, ?, 'A reply', 0, 0, 0, ?),
			(?, ?, ?, ?, ?, ?, 'C reply', 1, 0, 0, ?),
			(?, ?, 0, 0, 0, ?, 'A root', 1, 1, 0, ?),
			(?, ?, ?, ?, ?, ?, 'C under A', 0, 0, 0, ?)`,
		rootB, postID, userB, now,
		replyA, postID, rootB, rootB, userB, userA, now,
		replyC, postID, rootB, rootB, userB, userC, now,
		rootA, postID, userA, now,
		replyCUnderA, postID, rootA, rootA, userA, userC, now,
	); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM comments WHERE post_id = ?", postID)
		_, _ = db.Exec("DELETE FROM comment_likes WHERE comment_id IN (?, ?, ?, ?, ?)", rootB, replyA, replyC, rootA, replyCUnderA)
		_, _ = db.Exec("DELETE FROM post_likes WHERE post_id = ?", postID)
		_, _ = db.Exec("DELETE FROM post_collects WHERE post_id = ?", postID)
		_, _ = db.Exec("DELETE FROM posts WHERE id = ?", postID)
	})
	if _, err := db.Exec(`
		INSERT INTO comment_likes (id, user_id, comment_id, created_at)
		VALUES (?, ?, ?, ?), (?, ?, ?, ?), (?, ?, ?, ?)`,
		postID+10, userA, rootB, now,
		postID+11, userA, replyC, now,
		postID+12, userC, rootA, now,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO post_likes (id, user_id, post_id, created_at) VALUES (?, ?, ?, ?)`,
		postID+13, userA, postID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO post_collects (id, user_id, post_id, created_at) VALUES (?, ?, ?, ?)`,
		postID+14, userA, postID, now); err != nil {
		t.Fatal(err)
	}

	if err := repo.DeleteAccountIfVersion(ctx, userA, 0, now); err != nil {
		t.Fatal(err)
	}
	worker := NewDeletionWorker(db, config.AccountDeletionConfig{Interval: time.Second, BatchSize: 2}, zap.NewNop())
	processed, err := worker.processOne(ctx)
	if err != nil || !processed {
		t.Fatalf("清理失败: processed=%v err=%v", processed, err)
	}

	statuses := map[int64]int{}
	rows, err := db.Query("SELECT id, status FROM comments WHERE post_id = ?", postID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		var status int
		if err := rows.Scan(&id, &status); err != nil {
			t.Fatal(err)
		}
		statuses[id] = status
	}
	_ = rows.Close()
	want := map[int64]int{rootB: 0, replyA: 1, replyC: 0, rootA: 1, replyCUnderA: 1}
	for id, status := range want {
		if statuses[id] != status {
			t.Errorf("comment %d status = %d, want %d", id, statuses[id], status)
		}
	}

	var replyCount, likeCount int
	if err := db.QueryRow("SELECT reply_count, like_count FROM comments WHERE id = ?", rootB).
		Scan(&replyCount, &likeCount); err != nil {
		t.Fatal(err)
	}
	if replyCount != 1 || likeCount != 0 {
		t.Errorf("rootB reply_count=%d like_count=%d, want 1/0", replyCount, likeCount)
	}
	if err := db.QueryRow("SELECT like_count FROM comments WHERE id = ?", replyC).Scan(&likeCount); err != nil {
		t.Fatal(err)
	}
	if likeCount != 0 {
		t.Errorf("replyC like_count = %d, want 0", likeCount)
	}
	if err := db.QueryRow("SELECT like_count FROM comments WHERE id = ?", rootA).Scan(&likeCount); err != nil {
		t.Fatal(err)
	}
	if likeCount != 1 {
		t.Errorf("rootA like_count = %d, want 1（他人点赞保留）", likeCount)
	}
	var postLike, postComment, postCollect int
	if err := db.QueryRow("SELECT like_count, comment_count, collect_count FROM posts WHERE id = ?", postID).
		Scan(&postLike, &postComment, &postCollect); err != nil {
		t.Fatal(err)
	}
	if postLike != 0 || postComment != 1 || postCollect != 0 {
		t.Errorf("post counts = %d/%d/%d, want 0/1/0", postLike, postComment, postCollect)
	}
	var remaining int
	if err := db.QueryRow("SELECT COUNT(*) FROM comment_likes WHERE user_id = ?", userA).Scan(&remaining); err != nil || remaining != 0 {
		t.Errorf("userA comment_likes = %d err=%v", remaining, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM comment_likes WHERE comment_id = ?", rootA).Scan(&remaining); err != nil || remaining != 1 {
		t.Errorf("他人对 A 评论的点赞应保留: %d err=%v", remaining, err)
	}

	// 重复执行幂等：重置 purged_at 再清理，不应重复扣减计数。
	if _, err := db.Exec("UPDATE users SET purged_at = NULL WHERE id = ?", userA); err != nil {
		t.Fatal(err)
	}
	processed, err = worker.processOne(ctx)
	if err != nil || !processed {
		t.Fatalf("重复清理失败: processed=%v err=%v", processed, err)
	}
	if err := db.QueryRow("SELECT like_count, comment_count, collect_count FROM posts WHERE id = ?", postID).
		Scan(&postLike, &postComment, &postCollect); err != nil {
		t.Fatal(err)
	}
	if postLike != 0 || postComment != 1 || postCollect != 0 {
		t.Errorf("重复清理后 post counts = %d/%d/%d, want 0/1/0", postLike, postComment, postCollect)
	}
}

type fakeMailer struct {
	sent int
	body string
	err  error
}

func (f *fakeMailer) Send(_ context.Context, _, _, body string) error {
	if f.err != nil {
		return f.err
	}
	f.sent++
	f.body = body
	return nil
}

func TestEmailWorkerEnqueuesAndSendsCode(t *testing.T) {
	db := openAccountTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	id := insertAccountTestUser(t, db)
	var email string
	if err := db.QueryRow("SELECT email FROM users WHERE id = ?", id).Scan(&email); err != nil {
		t.Fatal(err)
	}
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = client.Close() }()
	secret := []byte(strings.Repeat("e", 32))
	codes, err := NewCodeManager(client, secret, 10*time.Minute, time.Minute, 5)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.EmailConfig{
		Enabled: true,
		Secret:  string(secret),
		CodeTTL: 10 * time.Minute,
		Worker: config.EmailWorkerConfig{
			Interval: time.Second, BatchSize: 5, RetryBackoff: time.Second,
			MaxRetryBackoff: time.Minute, Retention: time.Hour,
		},
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	task := &EmailTask{
		ID: now.UnixNano() + 1, Scene: SceneLogin, Email: email,
		AvailableAt: now, CreatedAt: now,
	}
	if err := repo.EnqueueEmailTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM email_tasks WHERE id = ?", task.ID) })
	mailer := &fakeMailer{}
	worker, err := NewEmailWorker(repo, mailer, codes, cfg, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	worker.now = func() time.Time { return now.Add(time.Second) }
	processed, err := worker.processOne(ctx)
	if err != nil || !processed {
		t.Fatalf("worker failed: processed=%v err=%v", processed, err)
	}
	if mailer.sent != 1 {
		t.Fatalf("mailer sent = %d", mailer.sent)
	}
	code := ""
	for i := 0; i+6 <= len(mailer.body); i++ {
		part := mailer.body[i : i+6]
		allDigits := true
		for _, r := range part {
			if r < '0' || r > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			code = part
			break
		}
	}
	if len(code) != 6 {
		t.Fatalf("邮件正文缺少验证码: %q", mailer.body)
	}
	// 使用已验证邮箱查找账号以校验验证码。
	a, err := repo.FindByVerifiedEmail(ctx, email)
	if err != nil {
		t.Fatal(err)
	}
	subject, err := codes.Verify(ctx, SceneLogin, email, code)
	if err != nil || subject.UserID != a.ID {
		t.Fatalf("验证码校验失败: %+v %v", subject, err)
	}
}

func TestBindIdentityWaitsForAccountMutation(t *testing.T) {
	for _, mutation := range []string{"password_reset", "deletion", "disabled"} {
		t.Run(mutation, func(t *testing.T) {
			db := openAccountTestDB(t)
			repo := NewRepository(db)
			id := insertAccountTestUser(t, db)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			var locked int64
			if err := tx.QueryRowContext(ctx, "SELECT id FROM users WHERE id = ? FOR UPDATE", id).Scan(&locked); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				result <- repo.BindIdentity(ctx, id, 0, "github", strconv.FormatInt(id, 10), id, time.Now().UTC())
			}()
			select {
			case err := <-result:
				t.Fatalf("绑定未等待账号事务: %v", err)
			case <-time.After(50 * time.Millisecond):
			}
			query := "UPDATE users SET password_hash = 'reset', auth_version = auth_version + 1 WHERE id = ?"
			want := ErrConflict
			switch mutation {
			case "deletion":
				query = "UPDATE users SET status = 2, auth_version = auth_version + 1 WHERE id = ?"
			case "disabled":
				query = "UPDATE users SET status = 1 WHERE id = ?"
				want = ErrAccountDisabled
			}
			if _, err := tx.ExecContext(ctx, query, id); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-result; !errors.Is(err, want) {
				t.Fatalf("账号变更后不得绑定: %v", err)
			}
			identities, err := repo.ListIdentities(ctx, id)
			if err != nil || len(identities) != 0 {
				t.Fatalf("失效流程留下了身份: %+v %v", identities, err)
			}
		})
	}
}

func TestConcurrentUnbindRetainsLoginMethod(t *testing.T) {
	db := openAccountTestDB(t)
	repo := NewRepository(db)
	svc := &Service{repo: repo}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id := insertAccountTestUser(t, db)
	if _, err := db.ExecContext(ctx, "UPDATE users SET password_hash = '', email = NULL, email_verified_at = NULL WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	for i, provider := range []string{"github", "google"} {
		if err := repo.BindIdentity(ctx, id, 0, provider, strconv.FormatInt(id, 10), id+int64(i), time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	blocker, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback() }()
	var locked int64
	if err := blocker.QueryRowContext(ctx, `SELECT id FROM user_oauth_identities
		WHERE user_id = ? AND provider = 'github' FOR UPDATE`, id).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var ready sync.WaitGroup
	ready.Add(2)
	for _, provider := range []string{"github", "google"} {
		go func() {
			ready.Done()
			<-start
			results <- svc.UnbindIdentity(ctx, auth.Identity{UserID: id}, provider)
		}()
	}
	ready.Wait()
	close(start)
	select {
	case err := <-results:
		t.Fatalf("解绑未等待同一账号的身份事务: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := blocker.Commit(); err != nil {
		t.Fatal(err)
	}
	succeeded, refused := 0, 0
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrLastMethod):
			refused++
		default:
			t.Fatalf("解绑结果异常: %v", err)
		}
	}
	if succeeded != 1 || refused != 1 {
		t.Fatalf("解绑结果: 成功 %d，拒绝 %d", succeeded, refused)
	}
	identities, err := repo.ListIdentities(ctx, id)
	if err != nil || len(identities) != 1 {
		t.Fatalf("必须保留一个登录方式: %+v %v", identities, err)
	}
}

func TestBindIdentityIdempotencyStillChecksVersion(t *testing.T) {
	db := openAccountTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	id := insertAccountTestUser(t, db)
	for range 2 {
		if err := repo.BindIdentity(ctx, id, 0, "github", strconv.FormatInt(id, 10), id, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.UpdatePasswordIfVersion(ctx, id, "reset", 0, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := repo.BindIdentity(ctx, id, 0, "github", strconv.FormatInt(id, 10), id, time.Now().UTC()); !errors.Is(err, ErrConflict) {
		t.Fatalf("重复绑定也必须校验版本: %v", err)
	}
	if err := repo.UnbindIdentity(ctx, id, 0, "github"); !errors.Is(err, ErrConflict) {
		t.Fatalf("失效登录态不得解绑: %v", err)
	}
}
