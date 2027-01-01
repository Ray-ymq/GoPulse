package interaction

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bwmarrin/snowflake"

	"gopulse/internal/auth"
	"gopulse/internal/config"
	"gopulse/internal/modules/post"
	"gopulse/internal/outbox"
	"gopulse/internal/viewer"
)

// Store 是 Service 依赖的互动存储能力，便于替换实现与测试。
type Store interface {
	// TargetAuthor 校验帖子可见性并返回作者 ID，不可见时返回 ErrNotFound。
	TargetAuthor(ctx context.Context, postID int64) (int64, error)
	// FindAuthor 读取作者展示信息，作者行缺失时返回 ErrNotFound。
	FindAuthor(ctx context.Context, userID int64) (*post.Author, error)
	// Like 在单个事务内写入点赞关系、计数与事件，返回最新计数。
	Like(ctx context.Context, l *Like, ev *outbox.Event) (int64, error)
	// Unlike 在单个事务内删除点赞关系并减少计数，返回最新计数。
	Unlike(ctx context.Context, userID, postID int64) (int64, error)
	// Collect 在单个事务内写入收藏关系并增加计数，返回最新计数。
	Collect(ctx context.Context, c *Collect) (int64, error)
	// Uncollect 在单个事务内删除收藏关系并减少计数，返回最新计数。
	Uncollect(ctx context.Context, userID, postID int64) (int64, error)
	// ParentTarget 预检父评论可见性，返回直接父评论信息。
	ParentTarget(ctx context.Context, postID, parentID int64) (*ParentTarget, error)
	// CommentTarget 预检评论点赞目标可见性。
	CommentTarget(ctx context.Context, commentID int64) (*CommentTarget, error)
	// CreateComment 在单个事务内写入评论/回复、计数与事件。
	CreateComment(ctx context.Context, params CreateCommentParams) (*CreateCommentOutcome, error)
	// ListComments 按评论 ID 正序返回一级评论，含预览回复与关系信息。
	ListComments(ctx context.Context, postID, cursor int64, limit int) ([]CommentItem, error)
	// ListReplies 按回复 ID 正序返回楼层下的回复。
	ListReplies(ctx context.Context, postID, rootID, cursor int64, limit int) ([]CommentItem, error)
	// LikeComment 在单个事务内写入评论点赞关系、计数与事件。
	LikeComment(ctx context.Context, like *CommentLike, ev *outbox.Event, actorVersion uint64, target CommentTarget) (int64, error)
	// UnlikeComment 在单个事务内删除评论点赞关系并减少计数。
	UnlikeComment(ctx context.Context, userID, commentID int64, actorVersion uint64) (int64, error)
	// State 读取当前用户对单帖的点赞与收藏状态。
	State(ctx context.Context, userID, postID int64) (bool, bool, error)
	// LikedPosts 按点赞关系 ID 倒序返回帖子。
	LikedPosts(ctx context.Context, userID, cursor int64, limit int) ([]PostItem, error)
	// CollectedPosts 按收藏关系 ID 倒序返回帖子。
	CollectedPosts(ctx context.Context, userID, cursor int64, limit int) ([]PostItem, error)
}

// Options 是构造 Service 所需的依赖。
type Options struct {
	Repo Store
	IDs  *snowflake.Node
	Page config.InteractionPageConfig
	// Now 为 nil 时使用 time.Now。
	Now func() time.Time
}

// Service 实现点赞、收藏与评论业务逻辑。
type Service struct {
	repo Store
	ids  *snowflake.Node
	page config.InteractionPageConfig
	now  func() time.Time
}

// NewService 创建互动服务。
func NewService(opts Options) *Service {
	svc := &Service{repo: opts.Repo, ids: opts.IDs, page: opts.Page, now: opts.Now}
	if svc.now == nil {
		svc.now = time.Now
	}
	return svc
}

// Like 点赞。重复点赞是幂等的：不新增关系、不重复写事件、计数不变。
// 点赞自己的帖子允许，但不产生通知事件。
func (s *Service) Like(ctx context.Context, actorID, postID int64) (*LikeState, error) {
	authorID, err := s.targetAuthor(ctx, actorID, postID)
	if err != nil {
		return nil, err
	}

	// 关系 ID 与事件 ID 各自生成；created_at 显式写入当前 UTC 毫秒时间。
	now := s.now().UTC().Truncate(time.Millisecond)
	like := &Like{
		ID:        s.ids.Generate().Int64(),
		UserID:    actorID,
		PostID:    postID,
		CreatedAt: now,
	}
	// 作者是自己时没有通知接收对象，不写事件。
	var event *outbox.Event
	if actorID != authorID {
		event = &outbox.Event{
			ID:        s.ids.Generate().Int64(),
			Type:      outbox.TypeLikeCreated,
			Payload:   outbox.NewLikeCreated(postID, actorID, authorID),
			CreatedAt: now,
		}
	}

	count, err := s.repo.Like(ctx, like, event)
	switch {
	case err == nil, errors.Is(err, errRelationExists):
		// 首次点赞与重复点赞都返回 liked = true 与最新计数。
		return &LikeState{Liked: true, LikeCount: count}, nil
	case errors.Is(err, ErrNotFound):
		return nil, ErrNotFound
	case errors.Is(err, ErrCommitUncertain):
		return nil, err
	default:
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
}

// Unlike 取消点赞。未点赞时同样返回成功，计数不变；帖子被软删除后仍可取消。
func (s *Service) Unlike(ctx context.Context, actorID, postID int64) (*LikeState, error) {
	count, err := s.repo.Unlike(ctx, actorID, postID)
	switch {
	case err == nil:
		return &LikeState{Liked: false, LikeCount: count}, nil
	case errors.Is(err, ErrNotFound):
		return nil, ErrNotFound
	case errors.Is(err, ErrCommitUncertain):
		return nil, err
	default:
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
}

// Collect 收藏。重复收藏是幂等的：不新增关系、计数不变，且从不写事件。
func (s *Service) Collect(ctx context.Context, actorID, postID int64) (*CollectState, error) {
	if _, err := s.targetAuthor(ctx, actorID, postID); err != nil {
		return nil, err
	}

	collect := &Collect{
		ID:        s.ids.Generate().Int64(),
		UserID:    actorID,
		PostID:    postID,
		CreatedAt: s.now().UTC().Truncate(time.Millisecond),
	}
	count, err := s.repo.Collect(ctx, collect)
	switch {
	case err == nil, errors.Is(err, errRelationExists):
		return &CollectState{Collected: true, CollectCount: count}, nil
	case errors.Is(err, ErrNotFound):
		return nil, ErrNotFound
	case errors.Is(err, ErrCommitUncertain):
		return nil, err
	default:
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
}

// Uncollect 取消收藏。未收藏时同样返回成功，计数不变；帖子被软删除后仍可取消。
func (s *Service) Uncollect(ctx context.Context, actorID, postID int64) (*CollectState, error) {
	count, err := s.repo.Uncollect(ctx, actorID, postID)
	switch {
	case err == nil:
		return &CollectState{Collected: false, CollectCount: count}, nil
	case errors.Is(err, ErrNotFound):
		return nil, ErrNotFound
	case errors.Is(err, ErrCommitUncertain):
		return nil, err
	default:
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
}

// State 返回当前用户对单帖的点赞与收藏状态。帖子不可见时返回 ErrNotFound。
func (s *Service) State(ctx context.Context, actorID, postID int64) (*State, error) {
	if _, err := s.targetAuthor(ctx, actorID, postID); err != nil {
		return nil, err
	}

	liked, collected, err := s.repo.State(ctx, actorID, postID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return &State{Liked: liked, Collected: collected}, nil
}

// CreateComment 发表一级评论或回复。评论不幂等：重复提交会创建多条记录与多条事件。
// 操作者身份从上下文读取，事务内会复核账号状态与 auth_version。
func (s *Service) CreateComment(ctx context.Context, postID int64, in CreateCommentInput) (*CommentResult, error) {
	if in.Content == nil {
		return nil, invalid("评论内容不能为空")
	}
	content, err := validateCommentContent(*in.Content)
	if err != nil {
		return nil, err
	}
	var parentID int64
	if in.ParentID != nil {
		parentID, err = parsePositiveDecimal(*in.ParentID)
		if err != nil {
			return nil, invalid("parent_id 必须是正整数")
		}
	}

	identity, ok := auth.IdentityFromContext(ctx)
	if !ok || identity.UserID <= 0 {
		return nil, ErrAccountUnauthorized
	}
	postAuthorID, err := s.targetAuthor(ctx, identity.UserID, postID)
	if err != nil {
		return nil, err
	}
	// 作者信息在写入前读取，提交成功后不再查询数据库。
	author, err := s.repo.FindAuthor(ctx, identity.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// 事务内还会复核账号行；这里提前返回与事务一致的 401。
			return nil, ErrAccountUnauthorized
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	// 评论 ID 使用雪花 ID；created_at 取该 ID 的毫秒时间，
	// 使 created_at 与“按评论 ID 正序”严格一致。
	id := s.ids.Generate()
	createdAt := time.UnixMilli(id.Time()).UTC()
	comment := &Comment{
		ID:        id.Int64(),
		PostID:    postID,
		AuthorID:  identity.UserID,
		Content:   content,
		Status:    StatusNormal,
		CreatedAt: createdAt,
	}

	if parentID == 0 {
		// 一级评论：事件 ID 单独生成，作者是自己时不写事件。
		var event *outbox.Event
		if identity.UserID != postAuthorID {
			event = &outbox.Event{
				ID:        s.ids.Generate().Int64(),
				Type:      outbox.TypeCommentCreated,
				Payload:   outbox.NewCommentCreated(postID, comment.ID, identity.UserID, postAuthorID),
				CreatedAt: createdAt,
			}
		}
		outcome, err := s.repo.CreateComment(ctx, CreateCommentParams{
			Comment:      comment,
			Event:        event,
			ActorVersion: identity.AuthVersion,
			PostAuthorID: postAuthorID,
		})
		if err != nil {
			return nil, mapCommentErr(err)
		}
		return &CommentResult{
			Comment: CommentItem{
				Comment:        *comment,
				Author:         *author,
				PreviewReplies: []CommentItem{},
			},
			CommentCount: outcome.CommentCount,
		}, nil
	}

	// 回复：预检父评论以确定楼层与接收人；事务内重新锁定并复核。
	parent, err := s.repo.ParentTarget(viewer.WithID(ctx, identity.UserID), postID, parentID)
	if err != nil {
		return nil, mapCommentErr(err)
	}
	rootID := parent.ID
	if parent.RootID != 0 {
		rootID = parent.RootID
	}
	comment.RootID = rootID
	comment.ParentID = parent.ID
	comment.ReplyToUserID = parent.AuthorID

	var event *outbox.Event
	if identity.UserID != parent.AuthorID {
		event = &outbox.Event{
			ID:        s.ids.Generate().Int64(),
			Type:      outbox.TypeCommentReplyCreated,
			Payload:   outbox.NewCommentReplyCreated(postID, comment.ID, rootID, parent.ID, identity.UserID, parent.AuthorID),
			CreatedAt: createdAt,
		}
	}
	outcome, err := s.repo.CreateComment(ctx, CreateCommentParams{
		Comment:        comment,
		Event:          event,
		ActorVersion:   identity.AuthVersion,
		PostAuthorID:   postAuthorID,
		ParentAuthorID: parent.AuthorID,
	})
	if err != nil {
		return nil, mapCommentErr(err)
	}
	replyTo := parent.Author
	return &CommentResult{
		Comment: CommentItem{
			Comment:        *comment,
			Author:         *author,
			ReplyTo:        &replyTo,
			PreviewReplies: []CommentItem{},
		},
		CommentCount: outcome.CommentCount,
		Root: &RootRef{
			ID:         rootID,
			ReplyCount: outcome.RootReplyCount,
		},
	}, nil
}

// ListComments 按评论 ID 正序返回一级评论列表。所属帖子不可见时返回 ErrNotFound。
func (s *Service) ListComments(ctx context.Context, postID int64, in ListInput) (*CommentPage, error) {
	query, err := parsePage(in, s.page)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.TargetAuthor(ctx, postID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	// 多取一条判断是否还有下一页，返回 limit 条时丢弃多出的那条。
	items, err := s.repo.ListComments(ctx, postID, query.Cursor, query.Limit+1)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return newCommentPage(items, query.Limit), nil
}

// ListReplies 返回指定一级评论下的回复列表。帖子不可见返回 ErrNotFound，
// 楼层不存在或对浏览者不可见返回 ErrCommentNotFound。
func (s *Service) ListReplies(ctx context.Context, postID, commentID int64, in ListInput) (*CommentPage, error) {
	query, err := parsePage(in, s.page)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.TargetAuthor(ctx, postID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	items, err := s.repo.ListReplies(ctx, postID, commentID, query.Cursor, query.Limit+1)
	if err != nil {
		if errors.Is(err, ErrCommentNotFound) {
			return nil, ErrCommentNotFound
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return newCommentPage(items, query.Limit), nil
}

// LikeComment 点赞评论。重复点赞幂等，自赞不写事件；目标不可见返回 ErrCommentNotFound。
func (s *Service) LikeComment(ctx context.Context, commentID int64) (*LikeState, error) {
	identity, ok := auth.IdentityFromContext(ctx)
	if !ok || identity.UserID <= 0 {
		return nil, ErrAccountUnauthorized
	}
	target, err := s.repo.CommentTarget(viewer.WithID(ctx, identity.UserID), commentID)
	if err != nil {
		return nil, mapCommentErr(err)
	}
	now := s.now().UTC().Truncate(time.Millisecond)
	like := &CommentLike{
		ID:        s.ids.Generate().Int64(),
		UserID:    identity.UserID,
		CommentID: commentID,
		CreatedAt: now,
	}
	var event *outbox.Event
	if identity.UserID != target.AuthorID {
		event = &outbox.Event{
			ID:        s.ids.Generate().Int64(),
			Type:      outbox.TypeCommentLikeCreated,
			Payload:   outbox.NewCommentLikeCreated(target.PostID, commentID, target.RootID, identity.UserID, target.AuthorID),
			CreatedAt: now,
		}
	}
	count, err := s.repo.LikeComment(ctx, like, event, identity.AuthVersion, *target)
	switch {
	case err == nil, errors.Is(err, errRelationExists):
		return &LikeState{Liked: true, LikeCount: count}, nil
	default:
		return nil, mapCommentErr(err)
	}
}

// UnlikeComment 取消评论点赞。未点赞同样成功，评论被软删除后仍可取消。
func (s *Service) UnlikeComment(ctx context.Context, commentID int64) (*LikeState, error) {
	identity, ok := auth.IdentityFromContext(ctx)
	if !ok || identity.UserID <= 0 {
		return nil, ErrAccountUnauthorized
	}
	count, err := s.repo.UnlikeComment(ctx, identity.UserID, commentID, identity.AuthVersion)
	if err != nil {
		return nil, mapCommentErr(err)
	}
	return &LikeState{Liked: false, LikeCount: count}, nil
}

// LikedPosts 按点赞时间倒序返回当前用户赞过的帖子，游标是关系 ID。
func (s *Service) LikedPosts(ctx context.Context, actorID int64, in ListInput) (*PostPage, error) {
	return s.listPosts(ctx, actorID, in, s.repo.LikedPosts)
}

// CollectedPosts 按收藏时间倒序返回当前用户收藏的帖子，游标是关系 ID。
func (s *Service) CollectedPosts(ctx context.Context, actorID int64, in ListInput) (*PostPage, error) {
	return s.listPosts(ctx, actorID, in, s.repo.CollectedPosts)
}

// newCommentPage 复用评论与回复列表的分页裁剪：多取一条判断下一页。
func newCommentPage(items []CommentItem, limit int) *CommentPage {
	page := &CommentPage{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		cursor := items[limit-1].Comment.ID
		page.NextCursor = &cursor
	}
	return page
}

// listPosts 复用两个互动列表的分页逻辑：多取一条判断下一页，游标取关系 ID。
func (s *Service) listPosts(
	ctx context.Context, actorID int64, in ListInput,
	fetch func(context.Context, int64, int64, int) ([]PostItem, error),
) (*PostPage, error) {
	query, err := parsePage(in, s.page)
	if err != nil {
		return nil, err
	}

	items, err := fetch(ctx, actorID, query.Cursor, query.Limit+1)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	page := &PostPage{Items: make([]post.Item, 0, len(items))}
	if len(items) > query.Limit {
		items = items[:query.Limit]
		cursor := items[query.Limit-1].RelationID
		page.NextCursor = &cursor
	}
	for _, item := range items {
		page.Items = append(page.Items, item.Item)
	}
	return page, nil
}

// targetAuthor 校验目标帖子对当前操作者可见并返回作者 ID，把依赖故障统一映射为 ErrUnavailable。
// 操作者 ID 写入上下文，供仓储应用拉黑关系过滤。
func (s *Service) targetAuthor(ctx context.Context, actorID, postID int64) (int64, error) {
	authorID, err := s.repo.TargetAuthor(viewer.WithID(ctx, actorID), postID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return 0, ErrNotFound
		}
		return 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return authorID, nil
}

// mapCommentErr 保留业务错误与提交未知错误，其余依赖故障统一映射为 ErrUnavailable。
func mapCommentErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrCommentNotFound),
		errors.Is(err, ErrAccountUnauthorized), errors.Is(err, ErrAccountForbidden),
		errors.Is(err, ErrCommitUncertain):
		return err
	default:
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
}
