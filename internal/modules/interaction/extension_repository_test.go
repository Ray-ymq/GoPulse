package interaction

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"gopulse/internal/outbox"
	"gopulse/internal/viewer"
)

func createTestComment(t *testing.T, db *sql.DB, repo *Repository, postID, authorID int64, content string, parentID int64) (*CreateCommentOutcome, *Comment) {
	t.Helper()
	id := testNode(t).Generate()
	c := &Comment{
		ID:        id.Int64(),
		PostID:    postID,
		AuthorID:  authorID,
		Content:   content,
		Status:    StatusNormal,
		CreatedAt: time.UnixMilli(id.Time()).UTC(),
	}
	params := CreateCommentParams{Comment: c, ActorVersion: 0}
	var err error
	if parentID != 0 {
		var parent struct {
			rootID   int64
			authorID int64
		}
		if err := db.QueryRow("SELECT root_id, user_id FROM comments WHERE id = ?", parentID).Scan(&parent.rootID, &parent.authorID); err != nil {
			t.Fatalf("读取父评论失败: %v", err)
		}
		rootID := parentID
		if parent.rootID != 0 {
			rootID = parent.rootID
		}
		c.RootID = rootID
		c.ParentID = parentID
		c.ReplyToUserID = parent.authorID
		params.ParentAuthorID = parent.authorID
	}
	if err := db.QueryRow("SELECT user_id FROM posts WHERE id = ?", postID).Scan(&params.PostAuthorID); err != nil {
		t.Fatalf("读取帖子作者失败: %v", err)
	}
	outcome, err := repo.CreateComment(context.Background(), params)
	if err != nil {
		t.Fatalf("创建评论失败: %v", err)
	}
	return outcome, c
}

func TestRepositoryReplyWritesOutboxEvent(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	postAuthor := newTestUser(t, db)
	rootAuthor := newTestUser(t, db)
	replier := newTestUser(t, db)
	postID := newTestPost(t, db, postAuthor, 0)
	_, root := createTestComment(t, db, repo, postID, rootAuthor, "楼层", 0)

	replyID := testNode(t).Generate()
	createdAt := time.UnixMilli(replyID.Time()).UTC()
	reply := &Comment{
		ID: replyID.Int64(), PostID: postID, RootID: root.ID, ParentID: root.ID,
		ReplyToUserID: rootAuthor, AuthorID: replier, Content: "回复",
		Status: StatusNormal, CreatedAt: createdAt,
	}
	evID := testNode(t).Generate().Int64()
	cleanupEvent(t, db, evID)
	ev := &outbox.Event{
		ID: evID, Type: outbox.TypeCommentReplyCreated,
		Payload:   outbox.NewCommentReplyCreated(postID, reply.ID, root.ID, root.ID, replier, rootAuthor),
		CreatedAt: createdAt,
	}
	outcome, err := repo.CreateComment(context.Background(), CreateCommentParams{
		Comment: reply, Event: ev, ActorVersion: 0,
		PostAuthorID: postAuthor, ParentAuthorID: rootAuthor,
	})
	if err != nil {
		t.Fatalf("创建回复失败: %v", err)
	}
	if outcome.CommentCount != 2 || outcome.RootReplyCount != 1 {
		t.Fatalf("outcome = %+v", outcome)
	}
	if ev.ID == reply.ID {
		t.Error("事件 ID 不得复用回复 ID")
	}
	var (
		eventType string
		payload   []byte
	)
	if err := db.QueryRow("SELECT type, payload FROM outbox_events WHERE id = ?", ev.ID).
		Scan(&eventType, &payload); err != nil {
		t.Fatal(err)
	}
	if eventType != string(outbox.TypeCommentReplyCreated) {
		t.Errorf("type = %q", eventType)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["comment_id"] != formatID(reply.ID) || decoded["root_id"] != formatID(root.ID) ||
		decoded["parent_id"] != formatID(root.ID) || decoded["receiver_id"] != formatID(rootAuthor) {
		t.Errorf("payload = %v", decoded)
	}
}

func TestRepositoryReplyAndCommentLikeFlow(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	postAuthor := newTestUser(t, db)
	actor := newTestUser(t, db)
	replier := newTestUser(t, db)
	postID := newTestPost(t, db, postAuthor, 0)
	ctx := context.Background()

	rootOutcome, root := createTestComment(t, db, repo, postID, actor, "一级评论", 0)
	if rootOutcome.CommentCount != 1 || rootOutcome.RootReplyCount != 0 {
		t.Fatalf("root outcome = %+v", rootOutcome)
	}
	var rootID, parentID, replyTo, replyCount, likeCount int64
	if err := db.QueryRow(`
		SELECT root_id, parent_id, reply_to_user_id, reply_count, like_count
		FROM comments WHERE id = ?`, root.ID,
	).Scan(&rootID, &parentID, &replyTo, &replyCount, &likeCount); err != nil {
		t.Fatal(err)
	}
	if rootID != 0 || parentID != 0 || replyTo != 0 || replyCount != 0 || likeCount != 0 {
		t.Fatalf("root columns = %d/%d/%d/%d/%d", rootID, parentID, replyTo, replyCount, likeCount)
	}

	// 回复一级评论。
	replyOutcome, reply1 := createTestComment(t, db, repo, postID, replier, "回复一级", root.ID)
	if replyOutcome.CommentCount != 2 || replyOutcome.RootReplyCount != 1 {
		t.Fatalf("reply1 outcome = %+v", replyOutcome)
	}
	var rRoot, rParent, rReplyTo int64
	if err := db.QueryRow("SELECT root_id, parent_id, reply_to_user_id FROM comments WHERE id = ?", reply1.ID).
		Scan(&rRoot, &rParent, &rReplyTo); err != nil {
		t.Fatal(err)
	}
	if rRoot != root.ID || rParent != root.ID || rReplyTo != actor {
		t.Fatalf("reply1 columns = %d/%d/%d", rRoot, rParent, rReplyTo)
	}

	// 回复回复：仍归属同一楼层。
	replyOutcome, reply2 := createTestComment(t, db, repo, postID, actor, "回复回复", reply1.ID)
	if replyOutcome.CommentCount != 3 || replyOutcome.RootReplyCount != 2 {
		t.Fatalf("reply2 outcome = %+v", replyOutcome)
	}
	if err := db.QueryRow("SELECT root_id, parent_id, reply_to_user_id FROM comments WHERE id = ?", reply2.ID).
		Scan(&rRoot, &rParent, &rReplyTo); err != nil {
		t.Fatal(err)
	}
	if rRoot != root.ID || rParent != reply1.ID || rReplyTo != replier {
		t.Fatalf("reply2 columns = %d/%d/%d", rRoot, rParent, rReplyTo)
	}

	// 一级评论列表返回 reply_count、最多 2 条预览回复与作者信息。
	viewCtx := viewer.WithID(ctx, actor)
	items, err := repo.ListComments(viewCtx, postID, 0, 10)
	if err != nil {
		t.Fatalf("ListComments: %v", err)
	}
	if len(items) != 1 || items[0].Comment.ReplyCount != 2 || len(items[0].PreviewReplies) != 2 {
		t.Fatalf("ListComments = %+v", items)
	}
	if items[0].PreviewReplies[0].Comment.ID != reply1.ID || items[0].PreviewReplies[1].Comment.ID != reply2.ID {
		t.Errorf("预览回复顺序不符")
	}
	if items[0].PreviewReplies[0].ReplyTo == nil || items[0].PreviewReplies[0].ReplyTo.ID != actor {
		t.Errorf("预览回复 reply_to_user 缺失: %+v", items[0].PreviewReplies[0].ReplyTo)
	}

	// 回复列表按 ID 正序。
	replies, err := repo.ListReplies(viewCtx, postID, root.ID, 0, 10)
	if err != nil {
		t.Fatalf("ListReplies: %v", err)
	}
	if len(replies) != 2 || replies[0].Comment.ID != reply1.ID || replies[1].Comment.ID != reply2.ID {
		t.Fatalf("replies = %+v", replies)
	}
	if replies[0].ReplyTo == nil || replies[0].ReplyTo.ID != actor {
		t.Errorf("回复 reply_to_user 缺失")
	}

	// 评论点赞首次、重复、取消、重新点赞。
	now := time.Now().UTC().Truncate(time.Millisecond)
	like := &CommentLike{ID: testNode(t).Generate().Int64(), UserID: replier, CommentID: root.ID, CreatedAt: now}
	ev := &outbox.Event{
		ID: testNode(t).Generate().Int64(), Type: outbox.TypeCommentLikeCreated,
		Payload: outbox.NewCommentLikeCreated(postID, root.ID, 0, replier, actor), CreatedAt: now,
	}
	cleanupEvent(t, db, ev.ID)
	target := CommentTarget{PostID: postID, PostAuthorID: postAuthor, AuthorID: actor, RootID: 0}
	count, err := repo.LikeComment(ctx, like, ev, 0, target)
	if err != nil || count != 1 {
		t.Fatalf("LikeComment = %d, %v", count, err)
	}
	dupEvent := &outbox.Event{
		ID: testNode(t).Generate().Int64(), Type: outbox.TypeCommentLikeCreated,
		Payload: outbox.NewCommentLikeCreated(postID, root.ID, 0, replier, actor), CreatedAt: now,
	}
	cleanupEvent(t, db, dupEvent.ID)
	dupLike := &CommentLike{ID: testNode(t).Generate().Int64(), UserID: replier, CommentID: root.ID, CreatedAt: now}
	count, err = repo.LikeComment(ctx, dupLike, dupEvent, 0, target)
	if !errors.Is(err, errRelationExists) || count != 1 {
		t.Fatalf("重复 LikeComment = %d, %v", count, err)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM outbox_events WHERE id = ?", dupEvent.ID); n != 0 {
		t.Errorf("重复点赞不应写事件")
	}
	// 列表 liked 按当前浏览者计算。
	items, err = repo.ListComments(viewer.WithID(ctx, replier), postID, 0, 10)
	if err != nil || !items[0].Liked || items[0].Comment.LikeCount != 1 {
		t.Fatalf("liked 列表不符: %+v err=%v", items, err)
	}
	anon, err := repo.ListComments(ctx, postID, 0, 10)
	if err != nil || anon[0].Liked {
		t.Fatalf("匿名 liked 应为 false: %+v err=%v", anon, err)
	}
	// 取消点赞与软删除后取消。
	if count, err = repo.UnlikeComment(ctx, replier, root.ID, 0); err != nil || count != 0 {
		t.Fatalf("UnlikeComment = %d, %v", count, err)
	}
	if _, err := db.Exec("UPDATE comments SET status = 1 WHERE id = ?", root.ID); err != nil {
		t.Fatal(err)
	}
	if count, err = repo.UnlikeComment(ctx, replier, root.ID, 0); err != nil || count != 0 {
		t.Fatalf("软删除后 UnlikeComment = %d, %v", count, err)
	}
	if _, err := db.Exec("UPDATE comments SET status = 0 WHERE id = ?", root.ID); err != nil {
		t.Fatal(err)
	}

	// 回复点赞事件 root_id 为所属楼层。
	replyLike := &CommentLike{ID: testNode(t).Generate().Int64(), UserID: actor, CommentID: reply1.ID, CreatedAt: now}
	replyEv := &outbox.Event{
		ID: testNode(t).Generate().Int64(), Type: outbox.TypeCommentLikeCreated,
		Payload: outbox.NewCommentLikeCreated(postID, reply1.ID, root.ID, actor, replier), CreatedAt: now,
	}
	cleanupEvent(t, db, replyEv.ID)
	replyTarget := CommentTarget{PostID: postID, PostAuthorID: postAuthor, AuthorID: replier, RootID: root.ID}
	if count, err = repo.LikeComment(ctx, replyLike, replyEv, 0, replyTarget); err != nil || count != 1 {
		t.Fatalf("回复 LikeComment = %d, %v", count, err)
	}
	var payload []byte
	if err := db.QueryRow("SELECT payload FROM outbox_events WHERE id = ?", replyEv.ID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["root_id"] != formatID(root.ID) || decoded["comment_id"] != formatID(reply1.ID) {
		t.Errorf("payload = %v", decoded)
	}
}

func TestRepositoryCommentRelationsAndVisibility(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	postAuthor := newTestUser(t, db)
	viewerID := newTestUser(t, db)
	alice := newTestUser(t, db)
	bob := newTestUser(t, db)
	carol := newTestUser(t, db)
	postID := newTestPost(t, db, postAuthor, 0)
	ctx := viewer.WithID(context.Background(), viewerID)
	now := time.Now().UTC().Truncate(time.Millisecond)

	_, rootA := createTestComment(t, db, repo, postID, alice, "Alice 评论", 0)
	createTestComment(t, db, repo, postID, bob, "Bob 评论", 0)
	createTestComment(t, db, repo, postID, carol, "Carol 评论", 0)
	createTestComment(t, db, repo, postID, alice, "Alice 回复", rootA.ID)
	createTestComment(t, db, repo, postID, bob, "Bob 回复", rootA.ID)

	// 互关 + 分组：viewer 与 alice 互关并放入分组；bob 向 viewer 发申请；viewer 向 carol 发申请。
	for _, edge := range [][2]int64{{viewerID, alice}, {alice, viewerID}} {
		if _, err := db.Exec("INSERT INTO follows (id, follower_id, followee_id, created_at) VALUES (?, ?, ?, ?)",
			testNode(t).Generate().Int64(), edge[0], edge[1], now); err != nil {
			t.Fatal(err)
		}
	}
	groupID := testNode(t).Generate().Int64()
	if _, err := db.Exec("INSERT INTO friend_groups (id, user_id, name, created_at, updated_at) VALUES (?, ?, '同事', ?, ?)",
		groupID, viewerID, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO friend_group_members (user_id, friend_id, group_id, created_at) VALUES (?, ?, ?, ?)",
		viewerID, alice, groupID, now); err != nil {
		t.Fatal(err)
	}
	low, high := viewerID, bob
	if low > high {
		low, high = high, low
	}
	if _, err := db.Exec(`INSERT INTO friend_requests (id, from_user_id, to_user_id, status, user_low, user_high, created_at, updated_at)
		VALUES (?, ?, ?, 0, ?, ?, ?, ?)`, testNode(t).Generate().Int64(), bob, viewerID, low, high, now, now); err != nil {
		t.Fatal(err)
	}
	low2, high2 := viewerID, carol
	if low2 > high2 {
		low2, high2 = high2, low2
	}
	if _, err := db.Exec(`INSERT INTO friend_requests (id, from_user_id, to_user_id, status, user_low, user_high, created_at, updated_at)
		VALUES (?, ?, ?, 0, ?, ?, ?, ?)`, testNode(t).Generate().Int64(), viewerID, carol, low2, high2, now, now); err != nil {
		t.Fatal(err)
	}

	items, err := repo.ListComments(ctx, postID, 0, 10)
	if err != nil {
		t.Fatalf("ListComments: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("items = %d", len(items))
	}
	relByAuthor := map[int64]*CommentRelation{}
	for _, item := range items {
		relByAuthor[item.Author.ID] = item.Relation
	}
	if r := relByAuthor[alice]; r == nil || !r.Mutual || r.FriendStatus != "friends" || r.Group == nil || r.Group.Name != "同事" {
		t.Errorf("alice relation = %+v", r)
	}
	if r := relByAuthor[bob]; r == nil || r.Mutual || r.FriendStatus != "incoming" || r.Group != nil {
		t.Errorf("bob relation = %+v", r)
	}
	if r := relByAuthor[carol]; r == nil || r.Mutual || r.FriendStatus != "outgoing" || r.Group != nil {
		t.Errorf("carol relation = %+v", r)
	}
	// 预览回复也应带关系与作者信息。
	if len(items[0].PreviewReplies) != 2 {
		t.Fatalf("preview replies = %d", len(items[0].PreviewReplies))
	}
	if items[0].PreviewReplies[0].Relation == nil || items[0].PreviewReplies[0].Relation.FriendStatus != "friends" {
		t.Errorf("preview relation = %+v", items[0].PreviewReplies[0].Relation)
	}

	// 匿名不输出关系。
	anon, err := repo.ListComments(context.Background(), postID, 0, 10)
	if err != nil || anon[0].Relation != nil || anon[0].Liked {
		t.Fatalf("匿名列表 = %+v err=%v", anon, err)
	}

	// 屏蔽 bob：Bob 的一级评论与回复都隐藏，计数不变。
	if _, err := db.Exec("INSERT INTO user_mutes (id, muter_id, muted_id, created_at) VALUES (?, ?, ?, ?)",
		testNode(t).Generate().Int64(), viewerID, bob, now); err != nil {
		t.Fatal(err)
	}
	items, err = repo.ListComments(ctx, postID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("屏蔽后一级评论 = %d, want 2", len(items))
	}
	if items[0].Comment.ReplyCount != 2 || len(items[0].PreviewReplies) != 1 {
		t.Errorf("屏蔽后计数/预览不符: reply_count=%d previews=%d", items[0].Comment.ReplyCount, len(items[0].PreviewReplies))
	}
	replies, err := repo.ListReplies(ctx, postID, rootA.ID, 0, 10)
	if err != nil || len(replies) != 1 || replies[0].Author.ID != alice {
		t.Fatalf("屏蔽后回复列表 = %+v err=%v", replies, err)
	}

	// 拉黑 alice：Alice 的楼层对 viewer 不可见，回复列表返回 ErrCommentNotFound。
	if _, err := db.Exec("INSERT INTO user_blocks (id, blocker_id, blocked_id, created_at) VALUES (?, ?, ?, ?)",
		testNode(t).Generate().Int64(), viewerID, alice, now); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ListReplies(ctx, postID, rootA.ID, 0, 10); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("拉黑楼层作者应返回 ErrCommentNotFound，实际 %v", err)
	}
	if _, err := repo.CommentTarget(ctx, rootA.ID); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("拉黑后点赞预检应返回 ErrCommentNotFound，实际 %v", err)
	}

	// 禁用作者的历史评论仍可见，但不输出 relation。
	if _, err := db.Exec("UPDATE users SET status = 1 WHERE id = ?", carol); err != nil {
		t.Fatal(err)
	}
	items, err = repo.ListComments(ctx, postID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	var foundCarol bool
	for _, item := range items {
		if item.Author.ID == carol {
			foundCarol = true
			if item.Relation != nil {
				t.Errorf("禁用作者不应输出 relation: %+v", item.Relation)
			}
		}
	}
	if !foundCarol {
		t.Error("禁用作者的历史评论应可见")
	}

	// 已注销作者的内容过滤。
	if _, err := db.Exec("UPDATE users SET status = 2 WHERE id = ?", carol); err != nil {
		t.Fatal(err)
	}
	items, err = repo.ListComments(ctx, postID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Author.ID == carol {
			t.Error("已注销作者的内容不应可见")
		}
	}
}

func TestRepositoryCommentAuthRecheck(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	postAuthor := newTestUser(t, db)
	actor := newTestUser(t, db)
	postID := newTestPost(t, db, postAuthor, 0)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	rootOutcome, root := createTestComment(t, db, repo, postID, actor, "评论", 0)
	_ = rootOutcome

	// 版本不匹配：评论、回复、点赞、取消点赞都返回 ErrAccountUnauthorized 且不写入。
	newID := testNode(t).Generate()
	c := &Comment{
		ID: newID.Int64(), PostID: postID, AuthorID: actor, Content: "不应写入",
		Status: StatusNormal, CreatedAt: time.UnixMilli(newID.Time()).UTC(),
	}
	_, err := repo.CreateComment(ctx, CreateCommentParams{Comment: c, ActorVersion: 9, PostAuthorID: postAuthor})
	if !errors.Is(err, ErrAccountUnauthorized) {
		t.Fatalf("版本不匹配应返回 ErrAccountUnauthorized，实际 %v", err)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM comments WHERE id = ?", c.ID); n != 0 {
		t.Error("版本不匹配不应写入评论")
	}

	like := &CommentLike{ID: testNode(t).Generate().Int64(), UserID: actor, CommentID: root.ID, CreatedAt: now}
	target := CommentTarget{PostID: postID, PostAuthorID: postAuthor, AuthorID: actor, RootID: 0}
	if _, err := repo.LikeComment(ctx, like, nil, 9, target); !errors.Is(err, ErrAccountUnauthorized) {
		t.Fatalf("版本不匹配点赞应返回 ErrAccountUnauthorized，实际 %v", err)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM comment_likes WHERE user_id = ?", actor); n != 0 {
		t.Error("版本不匹配不应写入评论点赞")
	}
	if _, err := repo.UnlikeComment(ctx, actor, root.ID, 9); !errors.Is(err, ErrAccountUnauthorized) {
		t.Fatalf("版本不匹配取消点赞应返回 ErrAccountUnauthorized，实际 %v", err)
	}

	// 禁用账号返回 ErrAccountForbidden。
	if _, err := db.Exec("UPDATE users SET status = 1 WHERE id = ?", actor); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateComment(ctx, CreateCommentParams{Comment: c, ActorVersion: 0, PostAuthorID: postAuthor}); !errors.Is(err, ErrAccountForbidden) {
		t.Fatalf("禁用账号应返回 ErrAccountForbidden，实际 %v", err)
	}
	if _, err := repo.LikeComment(ctx, like, nil, 0, target); !errors.Is(err, ErrAccountForbidden) {
		t.Fatalf("禁用账号点赞应返回 ErrAccountForbidden，实际 %v", err)
	}
	if _, err := repo.UnlikeComment(ctx, actor, root.ID, 0); !errors.Is(err, ErrAccountForbidden) {
		t.Fatalf("禁用账号取消点赞应返回 ErrAccountForbidden，实际 %v", err)
	}

	// 已注销返回 ErrAccountUnauthorized。
	if _, err := db.Exec("UPDATE users SET status = 2 WHERE id = ?", actor); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateComment(ctx, CreateCommentParams{Comment: c, ActorVersion: 0, PostAuthorID: postAuthor}); !errors.Is(err, ErrAccountUnauthorized) {
		t.Fatalf("已注销账号应返回 ErrAccountUnauthorized，实际 %v", err)
	}
}

func TestRepositoryCommentLikeRejectsDeletedPostAfterPrecheck(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	postAuthor := newTestUser(t, db)
	actor := newTestUser(t, db)
	postID := newTestPost(t, db, postAuthor, 0)
	_, root := createTestComment(t, db, repo, postID, postAuthor, "评论", 0)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	target := CommentTarget{PostID: postID, PostAuthorID: postAuthor, AuthorID: postAuthor, RootID: 0}

	// 预检通过后帖子被软删除：首次点赞必须回滚。
	if _, err := db.Exec("UPDATE posts SET status = 1 WHERE id = ?", postID); err != nil {
		t.Fatal(err)
	}
	like := &CommentLike{ID: testNode(t).Generate().Int64(), UserID: actor, CommentID: root.ID, CreatedAt: now}
	evID := testNode(t).Generate().Int64()
	cleanupEvent(t, db, evID)
	ev := &outbox.Event{
		ID: evID, Type: outbox.TypeCommentLikeCreated,
		Payload: outbox.NewCommentLikeCreated(postID, root.ID, 0, actor, postAuthor), CreatedAt: now,
	}
	if _, err := repo.LikeComment(ctx, like, ev, 0, target); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("帖子删除后首次点赞应返回 ErrCommentNotFound，实际 %v", err)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM comment_likes WHERE comment_id = ?", root.ID); n != 0 {
		t.Error("不应写入评论点赞关系")
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM outbox_events WHERE id = ?", evID); n != 0 {
		t.Error("不应写入事件")
	}

	// 恢复帖子并建立关系后再次删除：重复点赞返回 404 且保留既有关系。
	if _, err := db.Exec("UPDATE posts SET status = 0 WHERE id = ?", postID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LikeComment(ctx, like, nil, 0, target); err != nil {
		t.Fatalf("首次点赞失败: %v", err)
	}
	if _, err := db.Exec("UPDATE posts SET status = 1 WHERE id = ?", postID); err != nil {
		t.Fatal(err)
	}
	dup := &CommentLike{ID: testNode(t).Generate().Int64(), UserID: actor, CommentID: root.ID, CreatedAt: now}
	if _, err := repo.LikeComment(ctx, dup, nil, 0, target); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("重复点赞遇到已删除帖子应返回 ErrCommentNotFound，实际 %v", err)
	}
	if n := countRows(t, db, "SELECT COUNT(*) FROM comment_likes WHERE comment_id = ?", root.ID); n != 1 {
		t.Errorf("重复点赞应保留既有关系，实际 %d", n)
	}
}
