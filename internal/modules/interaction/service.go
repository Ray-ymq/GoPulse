package interaction

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bwmarrin/snowflake"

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
	// CreateComment 在单个事务内写入评论、计数与事件，返回写入后的评论数。
	CreateComment(ctx context.Context, c *Comment, ev *outbox.Event) (int64, error)
	// ListComments 按评论 ID 正序返回评论。
	ListComments(ctx context.Context, postID, cursor int64, limit int) ([]CommentItem, error)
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

// CreateComment 发表评论。评论不幂等：重复提交会创建两条评论与两条事件。
// 评论自己的帖子允许，但不产生通知事件。
func (s *Service) CreateComment(ctx context.Context, actorID, postID int64, in CreateCommentInput) (*CommentResult, error) {
	if in.Content == nil {
		return nil, invalid("评论内容不能为空")
	}
	content, err := validateCommentContent(*in.Content)
	if err != nil {
		return nil, err
	}

	postAuthorID, err := s.targetAuthor(ctx, actorID, postID)
	if err != nil {
		return nil, err
	}
	// 作者信息在写入前读取，提交成功后不再查询数据库。
	author, err := s.repo.FindAuthor(ctx, actorID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// 鉴权已确认账号存在，这里只用于兜底：作者行缺失时不落库。
			return nil, ErrUserNotFound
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
		AuthorID:  actorID,
		Content:   content,
		Status:    StatusNormal,
		CreatedAt: createdAt,
	}

	// 事件 ID 单独生成，不复用评论 ID；作者是自己时不写事件。
	var event *outbox.Event
	if actorID != postAuthorID {
		event = &outbox.Event{
			ID:        s.ids.Generate().Int64(),
			Type:      outbox.TypeCommentCreated,
			Payload:   outbox.NewCommentCreated(postID, comment.ID, actorID, postAuthorID),
			CreatedAt: createdAt,
		}
	}

	count, err := s.repo.CreateComment(ctx, comment, event)
	switch {
	case err == nil:
		return &CommentResult{
			Comment:      CommentItem{Comment: *comment, Author: *author},
			CommentCount: count,
		}, nil
	case errors.Is(err, ErrNotFound):
		return nil, ErrNotFound
	case errors.Is(err, ErrCommitUncertain):
		return nil, err
	default:
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
}

// ListComments 按评论 ID 正序返回评论列表。所属帖子不可见时返回 ErrNotFound。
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

	page := &CommentPage{Items: items}
	if len(items) > query.Limit {
		page.Items = items[:query.Limit]
		cursor := items[query.Limit-1].Comment.ID
		page.NextCursor = &cursor
	}
	return page, nil
}

// LikedPosts 按点赞时间倒序返回当前用户赞过的帖子，游标是关系 ID。
func (s *Service) LikedPosts(ctx context.Context, actorID int64, in ListInput) (*PostPage, error) {
	return s.listPosts(ctx, actorID, in, s.repo.LikedPosts)
}

// CollectedPosts 按收藏时间倒序返回当前用户收藏的帖子，游标是关系 ID。
func (s *Service) CollectedPosts(ctx context.Context, actorID int64, in ListInput) (*PostPage, error) {
	return s.listPosts(ctx, actorID, in, s.repo.CollectedPosts)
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
