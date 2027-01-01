package relation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	driver "github.com/go-sql-driver/mysql"

	"gopulse/internal/outbox"
)

// erDupEntry 是 MySQL 唯一索引冲突的错误号。
const erDupEntry = 1062

// Repository 读写关系扩展相关表，全部使用参数化 SQL 并传递请求上下文。
type Repository struct {
	db *sql.DB
}

// NewRepository 创建关系扩展仓储。
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

func lowHigh(a, b int64) (int64, int64) {
	if a < b {
		return a, b
	}
	return b, a
}

// lockPairForUpdateTx 按用户 ID 升序对两个账号行加排他锁，并复核操作者状态与版本。
// 所有会改变双方关系的事务都复用这一顺序，避免与账号注销、关注和通知写入互相死锁。
func lockPairForUpdateTx(ctx context.Context, tx *sql.Tx, actorID int64, authVersion uint64, otherID int64) (uint8, error) {
	ids := []int64{actorID, otherID}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	unique := ids[:0]
	for _, id := range ids {
		if len(unique) == 0 || unique[len(unique)-1] != id {
			unique = append(unique, id)
		}
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(unique)), ",")
	args := make([]any, 0, len(unique))
	for _, id := range unique {
		args = append(args, id)
	}
	rows, err := tx.QueryContext(ctx,
		"SELECT id, status, auth_version FROM users WHERE id IN ("+placeholders+") ORDER BY id FOR UPDATE",
		args...,
	)
	if err != nil {
		return 0, fmt.Errorf("锁定关系账号: %w", err)
	}
	defer func() { _ = rows.Close() }()

	statuses := make(map[int64]uint8, len(unique))
	versions := make(map[int64]uint64, len(unique))
	for rows.Next() {
		var (
			id      int64
			status  uint8
			version uint64
		)
		if err := rows.Scan(&id, &status, &version); err != nil {
			return 0, fmt.Errorf("读取关系账号: %w", err)
		}
		statuses[id] = status
		versions[id] = version
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("遍历关系账号: %w", err)
	}
	actorStatus, actorOK := statuses[actorID]
	if !actorOK || actorStatus != 0 || versions[actorID] != authVersion {
		return 0, ErrAccountChanged
	}
	otherStatus, otherOK := statuses[otherID]
	if !otherOK {
		return 0, ErrNotFound
	}
	return otherStatus, nil
}

// lockActorForUpdateTx 只锁定操作者账号行并复核状态与版本。
func lockActorForUpdateTx(ctx context.Context, tx *sql.Tx, actorID int64, authVersion uint64) error {
	var (
		status  uint8
		version uint64
	)
	err := tx.QueryRowContext(ctx,
		"SELECT status, auth_version FROM users WHERE id = ? FOR UPDATE", actorID,
	).Scan(&status, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAccountChanged
	}
	if err != nil {
		return fmt.Errorf("锁定操作者账号: %w", err)
	}
	if status != 0 || version != authVersion {
		return ErrAccountChanged
	}
	return nil
}

func existsQuery(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, query string, args ...any) (bool, error) {
	var found int
	err := q.QueryRowContext(ctx, query, args...).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func blockedEitherWay(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, a, b int64) (bool, error) {
	return existsQuery(ctx, q, `
		SELECT 1 FROM user_blocks
		WHERE (blocker_id = ? AND blocked_id = ?) OR (blocker_id = ? AND blocked_id = ?)
		LIMIT 1`, a, b, b, a)
}

// Block 在一个事务内写入拉黑关系，并解除双方关注、好友分组归属与待处理好友申请。
// 重复拉黑返回 changed=false；目标不存在或非正常返回 ErrNotFound。
func (r *Repository) Block(ctx context.Context, actorID int64, authVersion uint64, b *Block) (bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("开启拉黑事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	status, err := lockPairForUpdateTx(ctx, tx, actorID, authVersion, b.BlockedID)
	if err != nil {
		return false, err
	}
	if status != 0 {
		return false, ErrNotFound
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO user_blocks (id, blocker_id, blocked_id, created_at)
		VALUES (?, ?, ?, ?)`, b.ID, b.BlockerID, b.BlockedID, b.CreatedAt)
	if err != nil {
		var mysqlErr *driver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == erDupEntry {
			exists, lookupErr := existsQuery(ctx, tx, `
				SELECT 1 FROM user_blocks
				WHERE blocker_id = ? AND blocked_id = ? FOR SHARE`, b.BlockerID, b.BlockedID)
			if lookupErr != nil {
				return false, fmt.Errorf("确认拉黑关系: %w", lookupErr)
			}
			if exists {
				return false, nil
			}
		}
		return false, fmt.Errorf("写入拉黑关系: %w", err)
	}

	// 拉黑立即解除双方关注；互关身份由关注关系推导，因此好友关系同步消失。
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM follows
		WHERE (follower_id = ? AND followee_id = ?) OR (follower_id = ? AND followee_id = ?)`,
		actorID, b.BlockedID, b.BlockedID, actorID); err != nil {
		return false, fmt.Errorf("解除拉黑双方关注: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM friend_group_members
		WHERE (user_id = ? AND friend_id = ?) OR (user_id = ? AND friend_id = ?)`,
		actorID, b.BlockedID, b.BlockedID, actorID); err != nil {
		return false, fmt.Errorf("移除拉黑双方好友分组: %w", err)
	}
	low, high := lowHigh(actorID, b.BlockedID)
	if _, err := tx.ExecContext(ctx, `
		UPDATE friend_requests
		SET status = ?, updated_at = ?, handled_at = ?
		WHERE status = ? AND user_low = ? AND user_high = ?`,
		RequestCancelled, b.CreatedAt, b.CreatedAt, RequestPending, low, high); err != nil {
		return false, fmt.Errorf("取消拉黑双方待处理好友申请: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return true, nil
}

// Unblock 删除当前用户对目标的拉黑关系；关系不存在也返回成功，不校验目标状态。
func (r *Repository) Unblock(ctx context.Context, actorID int64, authVersion uint64, targetID int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启解除拉黑事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockActorForUpdateTx(ctx, tx, actorID, authVersion); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM user_blocks WHERE blocker_id = ? AND blocked_id = ?", actorID, targetID); err != nil {
		return fmt.Errorf("解除拉黑: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return nil
}

// Mute 写入单向屏蔽关系；重复屏蔽返回 changed=false。
func (r *Repository) Mute(ctx context.Context, actorID int64, authVersion uint64, m *Mute) (bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("开启屏蔽事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	status, err := lockPairForUpdateTx(ctx, tx, actorID, authVersion, m.MutedID)
	if err != nil {
		return false, err
	}
	if status != 0 {
		return false, ErrNotFound
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO user_mutes (id, muter_id, muted_id, created_at)
		VALUES (?, ?, ?, ?)`, m.ID, m.MuterID, m.MutedID, m.CreatedAt)
	if err != nil {
		var mysqlErr *driver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == erDupEntry {
			exists, lookupErr := existsQuery(ctx, tx, `
				SELECT 1 FROM user_mutes
				WHERE muter_id = ? AND muted_id = ? FOR SHARE`, m.MuterID, m.MutedID)
			if lookupErr != nil {
				return false, fmt.Errorf("确认屏蔽关系: %w", lookupErr)
			}
			if exists {
				return false, nil
			}
		}
		return false, fmt.Errorf("写入屏蔽关系: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return true, nil
}

// Unmute 删除当前用户对目标的屏蔽关系；关系不存在也返回成功。
func (r *Repository) Unmute(ctx context.Context, actorID int64, authVersion uint64, targetID int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启解除屏蔽事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockActorForUpdateTx(ctx, tx, actorID, authVersion); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM user_mutes WHERE muter_id = ? AND muted_id = ?", actorID, targetID); err != nil {
		return fmt.Errorf("解除屏蔽: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return nil
}

// ListBlocks 按拉黑关系 ID 倒序返回列表。
func (r *Repository) ListBlocks(ctx context.Context, userID, cursor int64, limit int) ([]RelationEntry, error) {
	return r.listRelations(ctx, "user_blocks", "blocker_id", "blocked_id", userID, cursor, limit)
}

// ListMutes 按屏蔽关系 ID 倒序返回列表。
func (r *Repository) ListMutes(ctx context.Context, userID, cursor int64, limit int) ([]RelationEntry, error) {
	return r.listRelations(ctx, "user_mutes", "muter_id", "muted_id", userID, cursor, limit)
}

// listRelations 查询拉黑或屏蔽列表，表名与列名只来自本包常量。
func (r *Repository) listRelations(
	ctx context.Context, table, ownerCol, targetCol string, userID, cursor int64, limit int,
) ([]RelationEntry, error) {
	var query strings.Builder
	query.WriteString(`
		SELECT r.id, u.id, u.username, u.nickname, u.avatar_url, r.created_at
		FROM ` + table + ` r
		JOIN users u ON u.id = r.` + targetCol + ` AND u.status <> 2
		WHERE r.` + ownerCol + ` = ?`)
	args := make([]any, 0, 3)
	args = append(args, userID)
	if cursor != 0 {
		query.WriteString(" AND r.id < ?")
		args = append(args, cursor)
	}
	query.WriteString(" ORDER BY r.id DESC LIMIT ?")
	args = append(args, limit)

	rows, err := r.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("查询关系列表: %w", err)
	}
	defer func() { _ = rows.Close() }()
	items := make([]RelationEntry, 0, limit)
	for rows.Next() {
		var item RelationEntry
		if err := rows.Scan(
			&item.ID, &item.User.ID, &item.User.Username, &item.User.Nickname, &item.User.AvatarURL, &item.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("读取关系列表: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历关系列表: %w", err)
	}
	return items, nil
}

// FindBrief 读取正常账号的展示信息。
func (r *Repository) FindBrief(ctx context.Context, userID int64) (*UserBrief, error) {
	var u UserBrief
	err := r.db.QueryRowContext(ctx, `
		SELECT id, username, nickname, avatar_url
		FROM users WHERE id = ? AND status = 0`, userID,
	).Scan(&u.ID, &u.Username, &u.Nickname, &u.AvatarURL)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("读取用户信息: %w", err)
	}
	return &u, nil
}

// Summary 读取当前用户对目标用户的关系摘要。目标不存在、非正常或存在拉黑关系统一返回 ErrNotFound。
func (r *Repository) Summary(ctx context.Context, viewerID, targetID int64) (*Summary, error) {
	var (
		u      UserBrief
		status uint8
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT id, username, nickname, avatar_url, status
		FROM users WHERE id = ?`, targetID,
	).Scan(&u.ID, &u.Username, &u.Nickname, &u.AvatarURL, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("读取关系目标: %w", err)
	}
	if status != 0 {
		return nil, ErrNotFound
	}
	blocked, err := blockedEitherWay(ctx, r.db, viewerID, targetID)
	if err != nil {
		return nil, fmt.Errorf("查询拉黑关系: %w", err)
	}
	if blocked {
		return nil, ErrNotFound
	}

	summary := &Summary{User: u, FriendStatus: FriendStatusNone}
	if summary.Following, err = existsQuery(ctx, r.db,
		"SELECT 1 FROM follows WHERE follower_id = ? AND followee_id = ? LIMIT 1", viewerID, targetID); err != nil {
		return nil, fmt.Errorf("查询关注状态: %w", err)
	}
	if summary.FollowedBy, err = existsQuery(ctx, r.db,
		"SELECT 1 FROM follows WHERE follower_id = ? AND followee_id = ? LIMIT 1", targetID, viewerID); err != nil {
		return nil, fmt.Errorf("查询被关注状态: %w", err)
	}
	if summary.Muted, err = existsQuery(ctx, r.db,
		"SELECT 1 FROM user_mutes WHERE muter_id = ? AND muted_id = ? LIMIT 1", viewerID, targetID); err != nil {
		return nil, fmt.Errorf("查询屏蔽状态: %w", err)
	}
	summary.Mutual = summary.Following && summary.FollowedBy
	if summary.Mutual {
		summary.FriendStatus = FriendStatusFriends
		group, err := r.findMemberGroup(ctx, viewerID, targetID)
		if err != nil {
			return nil, err
		}
		summary.Group = group
		return summary, nil
	}

	low, high := lowHigh(viewerID, targetID)
	var (
		requestID int64
		fromID    int64
	)
	err = r.db.QueryRowContext(ctx, `
		SELECT id, from_user_id FROM friend_requests
		WHERE user_low = ? AND user_high = ? AND pending_flag = 1`, low, high,
	).Scan(&requestID, &fromID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return summary, nil
	case err != nil:
		return nil, fmt.Errorf("查询待处理好友申请: %w", err)
	}
	summary.FriendRequestID = &requestID
	if fromID == viewerID {
		summary.FriendStatus = FriendStatusOutgoing
	} else {
		summary.FriendStatus = FriendStatusIncoming
	}
	return summary, nil
}

func (r *Repository) findMemberGroup(ctx context.Context, ownerID, friendID int64) (*GroupRef, error) {
	var g GroupRef
	err := r.db.QueryRowContext(ctx, `
		SELECT g.id, g.name
		FROM friend_group_members m
		JOIN friend_groups g ON g.id = m.group_id AND g.user_id = m.user_id
		WHERE m.user_id = ? AND m.friend_id = ?`, ownerID, friendID,
	).Scan(&g.ID, &g.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("查询好友分组归属: %w", err)
	}
	return &g, nil
}

// SendRequest 在事务内创建好友申请。同一方向已有待处理申请时幂等返回该申请；
// 反方向已有待处理申请返回 ErrRequestPending；已经互关返回 ErrAlreadyFriends。
func (r *Repository) SendRequest(ctx context.Context, req *FriendRequest, actorVersion uint64) (*FriendRequest, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("开启好友申请事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	status, err := lockPairForUpdateTx(ctx, tx, req.FromUserID, actorVersion, req.ToUserID)
	if err != nil {
		return nil, err
	}
	if status != 0 {
		return nil, ErrNotFound
	}
	blocked, err := blockedEitherWay(ctx, tx, req.FromUserID, req.ToUserID)
	if err != nil {
		return nil, fmt.Errorf("查询拉黑关系: %w", err)
	}
	if blocked {
		return nil, ErrBlocked
	}
	following, err := existsQuery(ctx, tx,
		"SELECT 1 FROM follows WHERE follower_id = ? AND followee_id = ? LIMIT 1", req.FromUserID, req.ToUserID)
	if err != nil {
		return nil, fmt.Errorf("查询关注关系: %w", err)
	}
	followedBy, err := existsQuery(ctx, tx,
		"SELECT 1 FROM follows WHERE follower_id = ? AND followee_id = ? LIMIT 1", req.ToUserID, req.FromUserID)
	if err != nil {
		return nil, fmt.Errorf("查询被关注关系: %w", err)
	}
	if following && followedBy {
		return nil, ErrAlreadyFriends
	}

	low, high := lowHigh(req.FromUserID, req.ToUserID)
	existing, err := pendingRequestTx(ctx, tx, low, high)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if existing.FromUserID == req.FromUserID {
			return existing, nil
		}
		return nil, ErrRequestPending
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO friend_requests
			(id, from_user_id, to_user_id, status, user_low, user_high, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		req.ID, req.FromUserID, req.ToUserID, RequestPending, low, high, req.CreatedAt, req.UpdatedAt)
	if err != nil {
		var mysqlErr *driver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == erDupEntry {
			existing, lookupErr := pendingRequestTx(ctx, tx, low, high)
			if lookupErr != nil {
				return nil, lookupErr
			}
			if existing != nil {
				if existing.FromUserID == req.FromUserID {
					return existing, nil
				}
				return nil, ErrRequestPending
			}
		}
		return nil, fmt.Errorf("写入好友申请: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return req, nil
}

func pendingRequestTx(ctx context.Context, tx *sql.Tx, low, high int64) (*FriendRequest, error) {
	var (
		req       FriendRequest
		handledAt sql.NullTime
	)
	err := tx.QueryRowContext(ctx, `
		SELECT id, from_user_id, to_user_id, status, created_at, updated_at, handled_at
		FROM friend_requests
		WHERE user_low = ? AND user_high = ? AND pending_flag = 1
		FOR UPDATE`, low, high,
	).Scan(&req.ID, &req.FromUserID, &req.ToUserID, &req.Status, &req.CreatedAt, &req.UpdatedAt, &handledAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("查询待处理好友申请: %w", err)
	}
	if handledAt.Valid {
		t := handledAt.Time
		req.HandledAt = &t
	}
	return &req, nil
}

// ListRequests 按申请 ID 倒序返回当前用户待处理的好友申请。
func (r *Repository) ListRequests(ctx context.Context, userID int64, query RequestPageQuery) ([]FriendRequestItem, error) {
	var condition string
	if query.Direction == "outgoing" {
		condition = "r.from_user_id = ?"
	} else {
		condition = "r.to_user_id = ?"
	}
	var sqlText strings.Builder
	sqlText.WriteString(`
		SELECT r.id, r.from_user_id, r.to_user_id, r.status, r.created_at, r.updated_at, r.handled_at,
		       u.id, u.username, u.nickname, u.avatar_url
		FROM friend_requests r
		JOIN users u ON u.id = IF(r.from_user_id = ?, r.to_user_id, r.from_user_id) AND u.status = 0
		WHERE r.status = ? AND ` + condition)
	args := make([]any, 0, 4)
	args = append(args, userID, RequestPending, userID)
	if query.Cursor != 0 {
		sqlText.WriteString(" AND r.id < ?")
		args = append(args, query.Cursor)
	}
	sqlText.WriteString(" ORDER BY r.id DESC LIMIT ?")
	args = append(args, query.Limit)

	rows, err := r.db.QueryContext(ctx, sqlText.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("查询好友申请列表: %w", err)
	}
	defer func() { _ = rows.Close() }()
	items := make([]FriendRequestItem, 0, query.Limit)
	for rows.Next() {
		var (
			item      FriendRequestItem
			handledAt sql.NullTime
		)
		if err := rows.Scan(
			&item.Request.ID, &item.Request.FromUserID, &item.Request.ToUserID, &item.Request.Status,
			&item.Request.CreatedAt, &item.Request.UpdatedAt, &handledAt,
			&item.Other.ID, &item.Other.Username, &item.Other.Nickname, &item.Other.AvatarURL,
		); err != nil {
			return nil, fmt.Errorf("读取好友申请: %w", err)
		}
		if handledAt.Valid {
			t := handledAt.Time
			item.Request.HandledAt = &t
		}
		item.Direction = query.Direction
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历好友申请列表: %w", err)
	}
	return items, nil
}

// AcceptRequest 在事务内接受好友申请：补齐双向关注并写入缺失方向的 follow_created 事件。
// 返回申请涉及的双方 ID，供 service 失效双方 Feed。
func (r *Repository) AcceptRequest(
	ctx context.Context, actorID int64, actorVersion uint64, requestID int64,
	now time.Time, senderToActor FollowSeed, actorToSender FollowSeed,
) (*FriendRequest, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("开启接受好友申请事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var fromID, toID int64
	err = tx.QueryRowContext(ctx,
		"SELECT from_user_id, to_user_id FROM friend_requests WHERE id = ?", requestID,
	).Scan(&fromID, &toID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("读取好友申请: %w", err)
	}
	if actorID != fromID && actorID != toID {
		return nil, ErrNotFound
	}
	otherID := fromID
	if actorID == fromID {
		otherID = toID
	}

	status, err := lockPairForUpdateTx(ctx, tx, actorID, actorVersion, otherID)
	if err != nil {
		return nil, err
	}
	if status != 0 {
		return nil, ErrNotFound
	}

	req, err := lockRequestTx(ctx, tx, requestID)
	if err != nil {
		return nil, err
	}
	if req.ToUserID != actorID {
		if req.FromUserID == actorID {
			return nil, ErrForbidden
		}
		return nil, ErrNotFound
	}
	if req.Status != RequestPending {
		return nil, ErrRequestHandled
	}
	blocked, err := blockedEitherWay(ctx, tx, actorID, otherID)
	if err != nil {
		return nil, fmt.Errorf("查询拉黑关系: %w", err)
	}
	if blocked {
		return nil, ErrBlocked
	}

	// 接受后双方必须互相关注：先补齐“申请方 → 接受方”，再补齐反方向。
	if err := ensureFollowTx(ctx, tx, req.FromUserID, req.ToUserID, senderToActor, now); err != nil {
		return nil, err
	}
	if err := ensureFollowTx(ctx, tx, req.ToUserID, req.FromUserID, actorToSender, now); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE friend_requests
		SET status = ?, updated_at = ?, handled_at = ?
		WHERE id = ? AND status = ?`,
		RequestAccepted, now, now, requestID, RequestPending); err != nil {
		return nil, fmt.Errorf("更新好友申请状态: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	req.Status = RequestAccepted
	req.UpdatedAt = now
	req.HandledAt = &now
	return req, nil
}

func lockRequestTx(ctx context.Context, tx *sql.Tx, requestID int64) (*FriendRequest, error) {
	var (
		req       FriendRequest
		handledAt sql.NullTime
	)
	err := tx.QueryRowContext(ctx, `
		SELECT id, from_user_id, to_user_id, status, created_at, updated_at, handled_at
		FROM friend_requests WHERE id = ? FOR UPDATE`, requestID,
	).Scan(&req.ID, &req.FromUserID, &req.ToUserID, &req.Status, &req.CreatedAt, &req.UpdatedAt, &handledAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("锁定好友申请: %w", err)
	}
	if handledAt.Valid {
		t := handledAt.Time
		req.HandledAt = &t
	}
	return &req, nil
}

// ensureFollowTx 确保关注边存在；只在真正插入新边时写入对应的 follow_created 事件。
func ensureFollowTx(ctx context.Context, tx *sql.Tx, followerID, followeeID int64, seed FollowSeed, now time.Time) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO follows (id, follower_id, followee_id, created_at)
		VALUES (?, ?, ?, ?)`, seed.FollowID, followerID, followeeID, now)
	if err != nil {
		var mysqlErr *driver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == erDupEntry {
			exists, lookupErr := existsQuery(ctx, tx, `
				SELECT 1 FROM follows WHERE follower_id = ? AND followee_id = ? FOR SHARE`,
				followerID, followeeID)
			if lookupErr != nil {
				return fmt.Errorf("确认关注关系: %w", lookupErr)
			}
			if exists {
				return nil
			}
		}
		return fmt.Errorf("补齐好友关注关系: %w", err)
	}
	ev := outbox.Event{
		ID:        seed.EventID,
		Type:      outbox.TypeFollowCreated,
		Payload:   outbox.NewFollowCreated(followerID, followeeID),
		CreatedAt: now,
	}
	return outbox.Append(ctx, tx, ev)
}

// RejectRequest 由接收人拒绝好友申请。
func (r *Repository) RejectRequest(ctx context.Context, actorID int64, actorVersion uint64, requestID int64, now time.Time) error {
	return r.finishRequest(ctx, actorID, actorVersion, requestID, now, RequestRejected, false)
}

// CancelRequest 由申请人撤回待处理好友申请。
func (r *Repository) CancelRequest(ctx context.Context, actorID int64, actorVersion uint64, requestID int64, now time.Time) error {
	return r.finishRequest(ctx, actorID, actorVersion, requestID, now, RequestCancelled, true)
}

func (r *Repository) finishRequest(
	ctx context.Context, actorID int64, actorVersion uint64, requestID int64, now time.Time, status uint8, sender bool,
) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启处理好友申请事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockActorForUpdateTx(ctx, tx, actorID, actorVersion); err != nil {
		return err
	}
	req, err := lockRequestTx(ctx, tx, requestID)
	if err != nil {
		return err
	}
	if sender {
		if req.FromUserID != actorID {
			if req.ToUserID == actorID {
				return ErrForbidden
			}
			return ErrNotFound
		}
	} else if req.ToUserID != actorID {
		if req.FromUserID == actorID {
			return ErrForbidden
		}
		return ErrNotFound
	}
	if req.Status != RequestPending {
		return ErrRequestHandled
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE friend_requests
		SET status = ?, updated_at = ?, handled_at = ?
		WHERE id = ? AND status = ?`, status, now, now, requestID, RequestPending); err != nil {
		return fmt.Errorf("更新好友申请状态: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return nil
}

// ListFriends 按好友用户 ID 倒序返回当前用户的互关好友与所属分组。
func (r *Repository) ListFriends(ctx context.Context, userID int64, query FriendPageQuery) ([]FriendItem, error) {
	var sqlText strings.Builder
	sqlText.WriteString(`
		SELECT u.id, u.username, u.nickname, u.avatar_url, g.id, g.name
		FROM follows f1
		JOIN follows f2 ON f2.follower_id = f1.followee_id AND f2.followee_id = f1.follower_id
		JOIN users u ON u.id = f1.followee_id AND u.status = 0
		LEFT JOIN friend_group_members m ON m.user_id = f1.follower_id AND m.friend_id = f1.followee_id
		LEFT JOIN friend_groups g ON g.id = m.group_id AND g.user_id = f1.follower_id
		WHERE f1.follower_id = ?`)
	args := make([]any, 0, 4)
	args = append(args, userID)
	if query.Ungrouped {
		sqlText.WriteString(" AND m.friend_id IS NULL")
	} else if query.GroupID != 0 {
		sqlText.WriteString(" AND m.group_id = ?")
		args = append(args, query.GroupID)
	}
	if query.Cursor != 0 {
		sqlText.WriteString(" AND u.id < ?")
		args = append(args, query.Cursor)
	}
	sqlText.WriteString(" ORDER BY u.id DESC LIMIT ?")
	args = append(args, query.Limit)

	rows, err := r.db.QueryContext(ctx, sqlText.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("查询好友列表: %w", err)
	}
	defer func() { _ = rows.Close() }()
	items := make([]FriendItem, 0, query.Limit)
	for rows.Next() {
		var (
			item     FriendItem
			groupID  sql.NullInt64
			groupNam sql.NullString
		)
		if err := rows.Scan(
			&item.User.ID, &item.User.Username, &item.User.Nickname, &item.User.AvatarURL,
			&groupID, &groupNam,
		); err != nil {
			return nil, fmt.Errorf("读取好友列表: %w", err)
		}
		if groupID.Valid && groupNam.Valid {
			item.Group = &GroupRef{ID: groupID.Int64, Name: groupNam.String}
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历好友列表: %w", err)
	}
	return items, nil
}

// FindGroup 查询属于指定用户的分组引用。
func (r *Repository) FindGroup(ctx context.Context, userID, groupID int64) (*GroupRef, error) {
	var g GroupRef
	err := r.db.QueryRowContext(ctx,
		"SELECT id, name FROM friend_groups WHERE id = ? AND user_id = ?", groupID, userID,
	).Scan(&g.ID, &g.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrGroupNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询好友分组: %w", err)
	}
	return &g, nil
}

// ListGroups 返回用户的全部分组与未分组好友数。
func (r *Repository) ListGroups(ctx context.Context, userID int64) ([]Group, int64, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT g.id, g.user_id, g.name, g.created_at, g.updated_at,
		       (SELECT COUNT(*) FROM friend_group_members m WHERE m.group_id = g.id AND m.user_id = g.user_id)
		FROM friend_groups g
		WHERE g.user_id = ?
		ORDER BY g.id ASC`, userID)
	if err != nil {
		return nil, 0, fmt.Errorf("查询好友分组: %w", err)
	}
	defer func() { _ = rows.Close() }()
	groups := make([]Group, 0)
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.UserID, &g.Name, &g.CreatedAt, &g.UpdatedAt, &g.MemberCount); err != nil {
			return nil, 0, fmt.Errorf("读取好友分组: %w", err)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("遍历好友分组: %w", err)
	}
	var ungrouped int64
	if err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM follows f1
		JOIN follows f2 ON f2.follower_id = f1.followee_id AND f2.followee_id = f1.follower_id
		JOIN users u ON u.id = f1.followee_id AND u.status = 0
		LEFT JOIN friend_group_members m ON m.user_id = f1.follower_id AND m.friend_id = f1.followee_id
		WHERE f1.follower_id = ? AND m.friend_id IS NULL`, userID,
	).Scan(&ungrouped); err != nil {
		return nil, 0, fmt.Errorf("统计未分组好友: %w", err)
	}
	return groups, ungrouped, nil
}

// CreateGroup 创建好友分组，校验数量上限与名称唯一。
func (r *Repository) CreateGroup(ctx context.Context, actorID int64, authVersion uint64, g *Group) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启创建分组事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockActorForUpdateTx(ctx, tx, actorID, authVersion); err != nil {
		return err
	}
	var count int64
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM friend_groups WHERE user_id = ?", actorID).Scan(&count); err != nil {
		return fmt.Errorf("统计好友分组: %w", err)
	}
	if count >= MaxGroupsPerUser {
		return ErrGroupLimit
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO friend_groups (id, user_id, name, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)`, g.ID, g.UserID, g.Name, g.CreatedAt, g.UpdatedAt)
	if err != nil {
		var mysqlErr *driver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == erDupEntry {
			return ErrGroupNameTaken
		}
		return fmt.Errorf("写入好友分组: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return nil
}

// RenameGroup 重命名好友分组。
func (r *Repository) RenameGroup(ctx context.Context, actorID int64, authVersion uint64, groupID int64, name string, now time.Time) (*Group, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("开启重命名分组事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockActorForUpdateTx(ctx, tx, actorID, authVersion); err != nil {
		return nil, err
	}
	var (
		g          Group
		memberCnt  int64
		existingAt time.Time
	)
	err = tx.QueryRowContext(ctx, `
		SELECT id, user_id, name, created_at, updated_at
		FROM friend_groups WHERE id = ? AND user_id = ? FOR UPDATE`, groupID, actorID,
	).Scan(&g.ID, &g.UserID, &g.Name, &g.CreatedAt, &existingAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrGroupNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("锁定好友分组: %w", err)
	}
	g.UpdatedAt = existingAt
	if g.Name != name {
		if _, err := tx.ExecContext(ctx,
			"UPDATE friend_groups SET name = ?, updated_at = ? WHERE id = ? AND user_id = ?",
			name, now, groupID, actorID); err != nil {
			var mysqlErr *driver.MySQLError
			if errors.As(err, &mysqlErr) && mysqlErr.Number == erDupEntry {
				return nil, ErrGroupNameTaken
			}
			return nil, fmt.Errorf("更新好友分组: %w", err)
		}
		g.Name = name
		g.UpdatedAt = now
	}
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM friend_group_members WHERE group_id = ? AND user_id = ?", groupID, actorID,
	).Scan(&memberCnt); err != nil {
		return nil, fmt.Errorf("统计分组成员: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	g.MemberCount = memberCnt
	return &g, nil
}

// DeleteGroup 删除好友分组并解除成员归属，好友本身不受影响。
func (r *Repository) DeleteGroup(ctx context.Context, actorID int64, authVersion uint64, groupID int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启删除分组事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockActorForUpdateTx(ctx, tx, actorID, authVersion); err != nil {
		return err
	}
	var found int
	err = tx.QueryRowContext(ctx,
		"SELECT 1 FROM friend_groups WHERE id = ? AND user_id = ? FOR UPDATE", groupID, actorID,
	).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrGroupNotFound
	}
	if err != nil {
		return fmt.Errorf("锁定好友分组: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM friend_group_members WHERE group_id = ? AND user_id = ?", groupID, actorID); err != nil {
		return fmt.Errorf("移除分组成员: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM friend_groups WHERE id = ? AND user_id = ?", groupID, actorID); err != nil {
		return fmt.Errorf("删除好友分组: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return nil
}

// AssignFriendGroup 把互关好友放入分组；好友已在其他分组时移动过去。
func (r *Repository) AssignFriendGroup(
	ctx context.Context, actorID int64, authVersion uint64, groupID, friendID int64, now time.Time,
) (*GroupRef, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("开启设置好友分组事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	status, err := lockPairForUpdateTx(ctx, tx, actorID, authVersion, friendID)
	if err != nil {
		return nil, err
	}
	if status != 0 {
		return nil, ErrNotFound
	}
	var group GroupRef
	err = tx.QueryRowContext(ctx, `
		SELECT id, name FROM friend_groups
		WHERE id = ? AND user_id = ? FOR SHARE`, groupID, actorID,
	).Scan(&group.ID, &group.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrGroupNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("锁定好友分组: %w", err)
	}

	// 锁定双向关注边，确保与取关/拉黑事务串行：对方取关提交后这里读不到双向边。
	rows, err := tx.QueryContext(ctx, `
		SELECT follower_id FROM follows
		WHERE (follower_id = ? AND followee_id = ?) OR (follower_id = ? AND followee_id = ?)
		FOR SHARE`, actorID, friendID, friendID, actorID)
	if err != nil {
		return nil, fmt.Errorf("锁定互关关系: %w", err)
	}
	edges := 0
	for rows.Next() {
		var followerID int64
		if err := rows.Scan(&followerID); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("读取互关关系: %w", err)
		}
		edges++
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("遍历互关关系: %w", err)
	}
	_ = rows.Close()
	if edges != 2 {
		return nil, ErrNotFriends
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO friend_group_members (user_id, friend_id, group_id, created_at)
		VALUES (?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE group_id = ?`, actorID, friendID, groupID, now, groupID); err != nil {
		return nil, fmt.Errorf("写入好友分组归属: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return &group, nil
}

// RemoveFriendGroupMember 把好友移出指定分组；关系不存在也返回成功。
func (r *Repository) RemoveFriendGroupMember(ctx context.Context, actorID int64, authVersion uint64, groupID, friendID int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启移除分组成员事务: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockActorForUpdateTx(ctx, tx, actorID, authVersion); err != nil {
		return err
	}
	var found int
	err = tx.QueryRowContext(ctx,
		"SELECT 1 FROM friend_groups WHERE id = ? AND user_id = ? FOR SHARE", groupID, actorID,
	).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrGroupNotFound
	}
	if err != nil {
		return fmt.Errorf("确认好友分组: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM friend_group_members
		WHERE user_id = ? AND friend_id = ? AND group_id = ?`, actorID, friendID, groupID); err != nil {
		return fmt.Errorf("移除好友分组归属: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %w", ErrCommitUncertain, err)
	}
	return nil
}
