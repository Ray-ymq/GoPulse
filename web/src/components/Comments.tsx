import {
  useEffect,
  useRef,
  useState,
  type FormEvent,
  type ReactNode,
} from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import type { InfiniteData } from '@tanstack/react-query'
import {
  ApiError,
  request,
  StaleSessionError,
  unknownResult,
} from '../api/http'
import type {
  Comment,
  CreateCommentResult,
  Page,
} from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session, type Session } from '../auth/session'
import { queryClient } from '../app/queryClient'
import { useFeedback } from '../app/Feedback'
import { patchPost, resetPages, usePages } from '../features/posts'
import { useDraft } from '../features/drafts'
import {
  applyPublishedReply,
  commentsKey,
  fetchAllReplies,
  findReplyInPages,
  mergeComments,
  patchCommentInCaches,
  patchRootAfterReply,
  repliesKey,
  setReplyCacheComplete,
} from '../features/comments'
import { Avatar, Failure, Skeleton } from './ui/UI'
import { Icon } from './Icon'
import { codepoints, contentError, exactTime, time, unique } from '../lib/utils'

function loginHref(location: ReturnType<typeof useLocation>) {
  return `/login?next=${encodeURIComponent(
    location.pathname + location.search + location.hash,
  )}`
}

function commentCount(value: number | undefined) {
  return value ?? 0
}

function CommentRelationBadges({ comment }: { comment: Comment }) {
  const relation = comment.relation
  if (!relation) return null
  return (
    <>
      {relation.mutual && (
        <span className="comment-mutual-badge" title="互相关注">
          <Icon name="users" />
          互关
        </span>
      )}
      {relation.group && (
        <span className="comment-group-tag" title="仅自己可见">
          {relation.group.name}
        </span>
      )}
      {relation.friend_status === 'incoming' && (
        <Link
          className="comment-friend-hint"
          to={`/users/${comment.author.id}`}
        >
          对方已申请加你为好友
        </Link>
      )}
      {relation.friend_status === 'outgoing' && (
        <Link
          className="comment-friend-hint"
          to={`/users/${comment.author.id}`}
        >
          已发送好友申请
        </Link>
      )}
    </>
  )
}

function CommentRow({
  comment,
  onReply,
  onPatch,
  tag,
  highlight = false,
  showReplyTo = false,
  interactive = true,
  variant = 'root',
  children,
}: {
  comment: Comment
  onReply?: (comment: Comment) => void
  onPatch: (commentId: string, patch: Partial<Comment>) => void
  tag?: string
  highlight?: boolean
  showReplyTo?: boolean
  interactive?: boolean
  variant?: 'root' | 'reply'
  children?: ReactNode
}) {
  const auth = useAuth(),
    location = useLocation(),
    navigate = useNavigate()
  const [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>()
  const locked = useRef(false)
  const liked = comment.liked ?? false,
    likeCount = commentCount(comment.like_count)
  async function toggleLike() {
    if (!auth.user) {
      navigate(loginHref(location))
      return
    }
    if (locked.current) return
    locked.current = true
    setBusy(true)
    setError(undefined)
    const captured = session.get(),
      previous = liked
    onPatch(comment.id, { liked: !previous })
    try {
      const result = await request<{ liked: boolean; like_count: number }>(
        `/comments/${comment.id}/like`,
        { method: previous ? 'DELETE' : 'PUT', auth: true },
      )
      if (!session.owns(captured)) return
      onPatch(comment.id, {
        liked: result.liked,
        like_count: result.like_count,
      })
    } catch (failure) {
      if (!session.owns(captured) || failure instanceof StaleSessionError)
        return
      onPatch(comment.id, { liked: previous })
      setError(failure)
    } finally {
      locked.current = false
      if (session.owns(captured)) setBusy(false)
    }
  }
  function startReply() {
    if (!auth.user) {
      navigate(loginHref(location))
      return
    }
    onReply?.(comment)
  }
  return (
    <article
      id={`comment-${comment.id}`}
      className={`comment${variant === 'reply' ? ' comment--reply' : ''}${
        tag ? ' comment--new' : ''
      }${highlight ? ' comment--highlight' : ''}`}
    >
      <Avatar user={comment.author} size="sm" />
      <div className="comment-body">
        <div className="comment-head">
          <Link
            className="comment-author-link"
            to={`/users/${comment.author.id}`}
          >
            <span className="comment-author">{comment.author.nickname}</span>
            <span className="comment-handle">
              @{comment.author.username}
            </span>
          </Link>
          <CommentRelationBadges comment={comment} />
          {tag && <span className="comment-tag">{tag}</span>}
          <time
            className="comment-time"
            dateTime={comment.created_at}
            title={exactTime(comment.created_at)}
          >
            {time(comment.created_at)}
          </time>
        </div>
        {showReplyTo && comment.reply_to_user && (
          <p className="comment-reply-to">
            回复{' '}
            <Link to={`/users/${comment.reply_to_user.id}`}>
              @{comment.reply_to_user.nickname}
            </Link>
          </p>
        )}
        <p className="comment-text">{comment.content}</p>
        {interactive && (
          <div className="comment-actions">
            <button
              type="button"
              className={`comment-action${liked ? ' is-active' : ''}`}
              disabled={busy}
              aria-pressed={liked}
              aria-label={`${liked ? '取消点赞' : '点赞'}，当前 ${likeCount} 次`}
              title={liked ? '取消点赞' : '点赞'}
              onClick={() => void toggleLike()}
            >
              <Icon name="heart" />
              <span>{commentCount(comment.like_count)}</span>
            </button>
            <button
              type="button"
              className="comment-action"
              onClick={startReply}
            >
              回复
            </button>
          </div>
        )}
        {!!error && <Failure error={error} />}
        {children}
      </div>
    </article>
  )
}

function ReplyForm({
  postId,
  rootId,
  parent,
  refreshPost,
  refreshComments,
  onExpandRoot,
  confirmStatus,
  setConfirmStatus,
  onSuccess,
  onCancel,
}: {
  postId: string
  rootId: string
  parent: Comment
  refreshPost: () => Promise<void>
  refreshComments: () => Promise<void>
  onExpandRoot: () => void
  confirmStatus: string
  setConfirmStatus: (status: string) => void
  onSuccess: (result: CreateCommentResult, captured: Session) => Promise<void>
  onCancel: () => void
}) {
  const auth = useAuth()
  const {
    content,
    setContent,
    uncertain,
    setUncertain,
    busy,
    startSubmission,
    finishSubmission,
    clear,
  } = useDraft(`reply:${postId}:${parent.id}`, { persist: true })
  const [error, setError] = useState<unknown>(),
    [confirming, setConfirming] = useState(false)
  const over = !!content && !!contentError(content, 1000)
  const nickname = parent.author.nickname
  async function publish(event?: FormEvent) {
    event?.preventDefault()
    if (contentError(content, 1000) || !startSubmission()) return
    const captured = session.get()
    setError(undefined)
    setConfirmStatus('')
    let done = false
    try {
      const result = await request<CreateCommentResult>(
        `/posts/${postId}/comments`,
        {
          method: 'POST',
          body: { content: content.trim(), parent_id: parent.id },
          auth: true,
        },
      )
      if (!session.owns(captured)) return
      clear()
      finishSubmission()
      done = true
      await onSuccess(result, captured)
    } catch (failure) {
      if (session.owns(captured) && !(failure instanceof StaleSessionError)) {
        setError(failure)
        setUncertain(unknownResult(failure))
      }
    } finally {
      if (!done && session.owns(captured)) finishSubmission()
    }
  }
  async function confirmRefresh() {
    if (confirming || busy) return
    const captured = session.get()
    setConfirming(true)
    setError(undefined)
    setConfirmStatus('')
    try {
      await refreshPost()
      if (!session.owns(captured)) return
      await refreshComments()
      if (!session.owns(captured)) return
      const { pages, pageParams } = await fetchAllReplies(postId, rootId)
      if (!session.owns(captured)) return
      setReplyCacheComplete(postId, rootId, pages, pageParams)
      onExpandRoot()
      const found = findReplyInPages(
        pages,
        auth.user?.id ?? '',
        parent.id,
        content.trim(),
      )
      setConfirmStatus(
        found
          ? '已找到刚发布的回复，请核对后再操作。'
          : '已重新读取该楼层全部回复，仍未找到刚发布的回复，可确认后重新提交。',
      )
    } catch (failure) {
      if (session.owns(captured) && !(failure instanceof StaleSessionError))
        setError(failure)
    } finally {
      if (session.owns(captured)) setConfirming(false)
    }
  }
  return (
    <form
      className="comment-form comment-form--reply"
      onSubmit={(event) => {
        if (uncertain) event.preventDefault()
        else void publish(event)
      }}
    >
      <div className="comment-form-row">
        <Avatar user={auth.user ?? parent.author} size="sm" me />
        <label className="sr-only" htmlFor={`reply-content-${parent.id}`}>
          回复 @{nickname}
        </label>
        <textarea
          id={`reply-content-${parent.id}`}
          rows={2}
          placeholder={`回复 @${nickname}`}
          value={content}
          disabled={busy}
          onChange={(event) => setContent(event.target.value)}
          aria-describedby={`reply-length-${parent.id}`}
        />
      </div>
      <div className="comment-form-foot">
        <p
          id={`reply-length-${parent.id}`}
          className={`char-count${over ? ' is-over' : ''}`}
        >
          {codepoints(content.trim())} / 1000
          {over && ` · ${contentError(content, 1000)}`}
        </p>
        {uncertain ? (
          <div role="alert" className="warning-box">
            <p>回复可能已经发布，请先确认再重试。</p>
            {!!confirmStatus && <p role="status">{confirmStatus}</p>}
            <button
              type="button"
              className="btn btn--quiet btn--small"
              disabled={confirming}
              onClick={() => void confirmRefresh()}
            >
              {confirming ? '正在核对…' : '刷新帖子与评论确认'}
            </button>
            <button
              type="button"
              className="btn btn--primary btn--small"
              disabled={busy || confirming}
              onClick={() => void publish()}
            >
              未发布，重新提交
            </button>
          </div>
        ) : (
          <div className="comment-form-buttons">
            <button
              type="button"
              className="btn btn--quiet btn--small"
              disabled={busy}
              onClick={onCancel}
            >
              取消
            </button>
            <button
              type="submit"
              className="btn btn--primary btn--small"
              disabled={busy || over}
            >
              {busy ? '正在回复…' : '发表回复'}
            </button>
          </div>
        )}
      </div>
      {!!error && <Failure error={error} />}
    </form>
  )
}

function ReplySection({
  postId,
  root,
  focusId,
  recent,
  onSeenReply,
  setReplyingTo,
  replyForm,
  onPatch,
}: {
  postId: string
  root: Comment
  focusId?: string
  recent: Comment[]
  onSeenReply: (rootId: string, replyId: string) => void
  setReplyingTo: (comment: Comment | null) => void
  replyForm: (parent: Comment) => ReactNode
  onPatch: (commentId: string, patch: Partial<Comment>) => void
}) {
  const key = repliesKey(postId, root.id)
  const query = usePages<Comment>(
    key,
    `/posts/${postId}/comments/${root.id}/replies`,
    'optional',
  )
  const items = unique(query.data?.pages.flatMap((page) => page.items) ?? [])
  const focusFound = !!focusId && items.some((item) => item.id === focusId)
  useEffect(() => {
    if (
      focusId &&
      !focusFound &&
      query.hasNextPage &&
      !query.isFetchingNextPage &&
      !query.isError
    )
      void query.fetchNextPage()
  }, [
    focusId,
    focusFound,
    query.hasNextPage,
    query.isFetchingNextPage,
    query.isError,
    query,
  ])
  useEffect(() => {
    if (focusId && focusFound)
      document
        .getElementById(`comment-${focusId}`)
        ?.scrollIntoView({ block: 'center' })
  }, [focusId, focusFound])
  useEffect(() => {
    for (const reply of recent) {
      if (items.some((item) => item.id === reply.id))
        onSeenReply(root.id, reply.id)
    }
  }, [items, recent, root.id, onSeenReply])
  return (
    <div className="comment-replies">
      {query.isPending && <Skeleton />}
      {query.isError && (
        <Failure
          error={query.error}
          retry={() =>
            void (query.isFetchNextPageError
              ? query.fetchNextPage()
              : query.refetch())
          }
        />
      )}
      {items.map((reply) => (
        <CommentRow
          key={reply.id}
          comment={reply}
          variant="reply"
          showReplyTo
          highlight={focusId === reply.id}
          onReply={setReplyingTo}
          onPatch={onPatch}
        >
          {replyForm(reply)}
        </CommentRow>
      ))}
      {focusId &&
        !focusFound &&
        !query.isPending &&
        !query.hasNextPage &&
        !query.isError && (
          <p role="status" className="list-end">
            目标评论尚未加载，可继续加载评论查看。
          </p>
        )}
      {query.hasNextPage && (
        <button
          type="button"
          className="btn btn--quiet comment-more"
          disabled={query.isFetching}
          onClick={() => void query.fetchNextPage()}
        >
          {query.isFetchingNextPage ? '正在加载…' : '加载更多回复'}
        </button>
      )}
    </div>
  )
}

export function CommentsSection({
  id,
  count,
  refreshPost,
}: {
  id: string
  count: number
  refreshPost: () => Promise<void>
}) {
  const auth = useAuth(),
    location = useLocation(),
    feedback = useFeedback(),
    key = commentsKey(id)
  const query = usePages<Comment>(key, `/posts/${id}/comments`, 'optional')
  const {
    content,
    setContent,
    uncertain,
    setUncertain,
    busy,
    startSubmission,
    finishSubmission,
    clear,
  } = useDraft(`comment:${id}`)
  const [error, setError] = useState<unknown>(),
    [recent, setRecent] = useState<Comment[]>([]),
    [expanded, setExpanded] = useState<Set<string>>(() => new Set()),
    [replyingTo, setReplyingTo] = useState<Comment | null>(null),
    [replyConfirmation, setReplyConfirmation] = useState<{
      parentId: string
      status: string
    }>(),
    [recentReplies, setRecentReplies] = useState<Record<string, Comment[]>>(
      {},
    )
  const items = unique(query.data?.pages.flatMap((page) => page.items) ?? []),
    pending = recent.filter(
      (item) => !items.some((loaded) => loaded.id === item.id),
    )
  const params = new URLSearchParams(location.search)
  const rawRoot = params.get('root')
  const targetRoot =
    rawRoot && /^[1-9][0-9]*$/.test(rawRoot) ? rawRoot : undefined
  const target = /^#comment-([1-9][0-9]*)$/.exec(location.hash)?.[1]
  const targetRootComment =
    targetRoot && target
      ? items.find((item) => item.id === targetRoot)
      : undefined
  const found =
    !!target &&
    [...items, ...pending].some(
      (item) =>
        item.id === target ||
        (item.preview_replies ?? []).some((reply) => reply.id === target),
    )
  const rootTargetFound = !!target && (targetRoot ? !!targetRootComment : found)

  useEffect(() => {
    if (location.hash === '#comments')
      document.getElementById('comments')?.scrollIntoView({ block: 'start' })
  }, [location.hash])
  useEffect(() => {
    if (found)
      document
        .getElementById(`comment-${target}`)
        ?.scrollIntoView({ block: 'center' })
  }, [target, found])
  useEffect(() => {
    if (
      targetRoot &&
      target &&
      !targetRootComment &&
      query.hasNextPage &&
      !query.isFetchingNextPage &&
      !query.isError
    )
      void query.fetchNextPage()
  }, [
    targetRoot,
    target,
    targetRootComment,
    query.hasNextPage,
    query.isFetchingNextPage,
    query.isError,
    query,
  ])
  useEffect(() => {
    if (targetRoot && target && targetRootComment)
      setExpanded((old) =>
        old.has(targetRoot) ? old : new Set(old).add(targetRoot),
      )
  }, [targetRoot, target, targetRootComment])

  const refreshComments = async () => {
    await queryClient.invalidateQueries({ queryKey: key, exact: true })
  }
  function expandRoot(rootId: string) {
    setExpanded((old) => (old.has(rootId) ? old : new Set(old).add(rootId)))
  }
  function toggleRoot(rootId: string) {
    setExpanded((old) => {
      const next = new Set(old)
      if (next.has(rootId)) next.delete(rootId)
      else next.add(rootId)
      return next
    })
  }
  function seenReply(rootId: string, replyId: string) {
    setRecentReplies((old) => {
      const list = old[rootId]
      if (!list?.some((item) => item.id === replyId)) return old
      const nextList = list.filter((item) => item.id !== replyId)
      const next = { ...old }
      if (nextList.length) next[rootId] = nextList
      else delete next[rootId]
      return next
    })
  }
  function patchComment(commentId: string, patch: Partial<Comment>) {
    patchCommentInCaches(id, commentId, patch)
    function patchList(list: Comment[]): Comment[] {
      return list.map((item) => {
        if (item.id === commentId) return { ...item, ...patch }
        if (item.preview_replies?.some((reply) => reply.id === commentId))
          return { ...item, preview_replies: patchList(item.preview_replies) }
        return item
      })
    }
    setRecent((old) => patchList(old))
    setRecentReplies((old) =>
      Object.fromEntries(
        Object.entries(old).map(([rootId, replies]) => [rootId, patchList(replies)]),
      ),
    )
  }
  async function publish(event?: FormEvent) {
    event?.preventDefault()
    if (contentError(content, 1000) || !startSubmission()) return
    const captured = session.get()
    setError(undefined)
    try {
      const result = await request<CreateCommentResult>(
        `/posts/${id}/comments`,
        {
          method: 'POST',
          body: { content: content.trim() },
          auth: true,
        },
      )
      if (!session.owns(captured)) return
      const before = queryClient.getQueryData<InfiniteData<Page<Comment>>>(key)
      if (before?.pages.at(-1)?.next_cursor === null)
        await queryClient.cancelQueries({ queryKey: key, exact: true })
      if (!session.owns(captured)) return
      patchPost(id, { comment_count: result.comment_count })
      const cached = queryClient.getQueryData<InfiniteData<Page<Comment>>>(key)
      if (cached?.pages.at(-1)?.next_cursor === null) {
        queryClient.setQueryData<InfiniteData<Page<Comment>>>(key, (old) =>
          old
            ? {
                ...old,
                pages: old.pages.map((page, index) =>
                  index === old.pages.length - 1
                    ? {
                        ...page,
                        items: unique([...page.items, result.comment]),
                      }
                    : page,
                ),
              }
            : old,
        )
      } else setRecent((old) => [...old, result.comment])
      clear()
      feedback('评论已发布')
    } catch (failure) {
      if (session.owns(captured) && !(failure instanceof StaleSessionError)) {
        setError(failure)
        setUncertain(unknownResult(failure))
      }
    } finally {
      if (session.owns(captured)) finishSubmission()
    }
  }
  async function handleReplySuccess(
    rootId: string,
    result: CreateCommentResult,
    captured: Session,
  ) {
    if (!session.owns(captured)) return
    await applyPublishedReply(id, rootId, result.comment, captured.epoch)
    if (!session.owns(captured)) return
    patchPost(id, { comment_count: result.comment_count })
    const comments = queryClient.getQueryData<InfiniteData<Page<Comment>>>(key)
    const root =
      comments?.pages
        .flatMap((page) => page.items)
        .find((item) => item.id === rootId) ??
      recent.find((item) => item.id === rootId)
    const replyCount = result.root?.reply_count ?? (root?.reply_count ?? 0) + 1
    patchRootAfterReply(id, rootId, replyCount, result.comment)
    setRecent((old) =>
      old.map((item) =>
        item.id === rootId
          ? {
              ...item,
              reply_count: replyCount,
              preview_replies: mergeComments(
                item.preview_replies ?? [],
                [result.comment],
              ).slice(0, 2),
            }
          : item,
      ),
    )
    setRecentReplies((old) => {
      const list = old[rootId] ?? []
      if (list.some((item) => item.id === result.comment.id)) return old
      return { ...old, [rootId]: [...list, result.comment] }
    })
    setReplyingTo(null)
    feedback('回复已发布')
  }
  if (query.error instanceof ApiError && query.error.status === 404)
    return (
      <div className="page-wrap page-wrap--narrow post-detail-empty">
        <div className="empty-state">
          <h1 tabIndex={-1}>帖子不存在或已被删除</h1>
          <Link className="btn btn--primary" to="/hot">
            返回热榜
          </Link>
        </div>
      </div>
    )
  const over = !!content && !!contentError(content, 1000)
  const replyForm = (rootId: string, parent: Comment) =>
    replyingTo?.id === parent.id ? (
      <ReplyForm
        key={`${rootId}:${parent.id}`}
        postId={id}
        rootId={rootId}
        parent={parent}
        refreshPost={refreshPost}
        refreshComments={refreshComments}
        onExpandRoot={() => expandRoot(rootId)}
        confirmStatus={
          replyConfirmation?.parentId === parent.id ? replyConfirmation.status : ''
        }
        setConfirmStatus={(status) =>
          setReplyConfirmation({ parentId: parent.id, status })
        }
        onSuccess={(result, captured) =>
          handleReplySuccess(rootId, result, captured)
        }
        onCancel={() => setReplyingTo(null)}
      />
    ) : null
  const renderThread = (comment: Comment, tag?: string) => {
    const previews = comment.preview_replies ?? []
    const expandedRoot = expanded.has(comment.id)
    const recentForRoot = recentReplies[comment.id] ?? []
    const cachedReplies = expandedRoot
      ? queryClient.getQueryData<InfiniteData<Page<Comment>>>(
          repliesKey(id, comment.id),
        )
      : undefined
    const cachedIDs = new Set(
      cachedReplies?.pages.flatMap((page) =>
        page.items.map((item) => item.id),
      ) ?? [],
    )
    const previewIDs = new Set(previews.map((item) => item.id))
    const tempReplies = recentForRoot.filter(
      (reply) =>
        !previewIDs.has(reply.id) &&
        !(expandedRoot && cachedIDs.has(reply.id)),
    )
    const replyCount = commentCount(comment.reply_count)
    return (
      <CommentRow
        key={comment.id}
        comment={comment}
        highlight={!targetRoot && target === comment.id}
        tag={tag}
        onPatch={patchComment}
        onReply={setReplyingTo}
      >
        {replyForm(comment.id, comment)}
        {!expandedRoot && previews.length > 0 && (
          <div className="comment-previews">
            {previews.map((reply) => (
              <CommentRow
                key={reply.id}
                comment={reply}
                variant="reply"
                showReplyTo
                highlight={!targetRoot && target === reply.id}
                onReply={setReplyingTo}
                onPatch={patchComment}
              >
                {replyForm(comment.id, reply)}
              </CommentRow>
            ))}
          </div>
        )}
        {(replyCount > 0 || expandedRoot) && (
          <button
            type="button"
            className="comment-replies-toggle"
            onClick={() => toggleRoot(comment.id)}
          >
            {expandedRoot
              ? '收起回复'
              : `查看全部 ${replyCount} 条回复`}
          </button>
        )}
        {expandedRoot && (
          <ReplySection
            postId={id}
            root={comment}
            focusId={targetRoot === comment.id ? target : undefined}
            recent={recentForRoot}
            onSeenReply={seenReply}
            setReplyingTo={setReplyingTo}
            replyForm={(parent) => replyForm(comment.id, parent)}
            onPatch={patchComment}
          />
        )}
        {tempReplies.length > 0 && (
          <div className="comment-previews">
            {tempReplies.map((reply) => (
              <CommentRow
                key={reply.id}
                comment={reply}
                variant="reply"
                showReplyTo
                tag="刚刚回复"
                interactive={false}
                onPatch={patchComment}
              />
            ))}
          </div>
        )}
      </CommentRow>
    )
  }
  const showTargetMissing =
    !!target &&
    !rootTargetFound &&
    !query.isPending &&
    !query.hasNextPage &&
    !(targetRoot && targetRootComment)
  return (
    <section id="comments" className="comments-section">
      <div className="section-head">
        <h2 id="commentsTitle">
          评论 <span className="section-count">{count}</span>
        </h2>
        <span className="section-note">按时间 · 从早到晚</span>
      </div>
      {auth.user ? (
        <form
          className="comment-form"
          onSubmit={(event) => {
            if (uncertain) event.preventDefault()
            else void publish(event)
          }}
        >
          <div className="comment-form-row">
            <Avatar user={auth.user} size="sm" me />
            <label className="sr-only" htmlFor="comment-content">
              发表评论
            </label>
            <textarea
              id="comment-content"
              rows={2}
              placeholder="写下你的想法……"
              value={content}
              disabled={busy}
              onChange={(event) => setContent(event.target.value)}
              aria-describedby="comment-length"
            />
          </div>
          <div className="comment-form-foot">
            <p
              id="comment-length"
              className={`char-count${over ? ' is-over' : ''}`}
            >
              {codepoints(content.trim())} / 1000
              {over && ` · ${contentError(content, 1000)}`}
            </p>
            {uncertain ? (
              <div role="alert" className="warning-box">
                <p>评论可能已经发布，请先确认再重试。</p>
                <button
                  type="button"
                  className="btn btn--quiet btn--small"
                  onClick={() => {
                    void refreshPost()
                    void resetPages(key)
                  }}
                >
                  刷新帖子与评论确认
                </button>
                <button
                  type="button"
                  className="btn btn--primary btn--small"
                  disabled={busy}
                  onClick={() => void publish()}
                >
                  未发布，重新提交
                </button>
              </div>
            ) : (
              <button
                type="submit"
                className="btn btn--primary btn--small"
                disabled={busy || over}
              >
                {busy ? '正在发布…' : '发表评论'}
              </button>
            )}
          </div>
          {!!error && <Failure error={error} />}
        </form>
      ) : (
        <Link
          className="btn btn--primary"
          to={`/login?next=${encodeURIComponent(location.pathname + '#comments')}`}
        >
          登录后参与评论
        </Link>
      )}
      {pending.length > 0 && (
        <div className="posted-comments">
          {pending.map((comment) => renderThread(comment, '刚刚发表'))}
        </div>
      )}
      {query.isPending && <Skeleton />}
      {query.isError && (
        <Failure
          error={query.error}
          retry={() =>
            void (query.isFetchNextPageError
              ? query.fetchNextPage()
              : query.refetch())
          }
        />
      )}
      {!query.isPending && !items.length && !pending.length && (
        <p className="empty-state">还没有评论。</p>
      )}
      {showTargetMissing && (
        <p role="status" className="list-end">
          目标评论尚未加载，可继续加载评论查看。
        </p>
      )}
      <div className="comment-list">
        {items.map((comment) => renderThread(comment))}
      </div>
      <button
        type="button"
        className="btn btn--quiet comment-more"
        disabled={query.isFetching}
        onClick={() =>
          void resetPages(key).then(() => scrollCommentsToTop())
        }
      >
        重新从第一页加载评论
      </button>
      {query.hasNextPage ? (
        <button
          type="button"
          className="btn btn--quiet comment-more"
          disabled={query.isFetching}
          onClick={() => void query.fetchNextPage()}
        >
          {query.isFetchingNextPage ? '正在加载…' : '加载更多评论'}
        </button>
      ) : (
        items.length > 0 && <p className="list-end">没有更多了</p>
      )}
    </section>
  )
}

function scrollCommentsToTop() {
  document.getElementById('comments')?.scrollIntoView({ block: 'start' })
}
