import { useEffect, useState, type FormEvent } from 'react'
import { useQuery, type InfiniteData } from '@tanstack/react-query'
import { queryClient } from '../app/queryClient'
import { Link, useLocation, useNavigate, useParams } from 'react-router-dom'
import {
  ApiError,
  request,
  StaleSessionError,
  unknownResult,
} from '../api/http'
import type { Comment, Post, Page } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session } from '../auth/session'
import { patchPost, removePost, resetPages, usePages } from '../features/posts'
import { EditPost } from '../features/EditPost'
import { PostActions } from '../components/PostActions'
import { FollowButton } from '../components/FollowButton'
import { PostImages } from '../components/PostImages'
import { Avatar, Dialog, Failure, Skeleton } from '../components/ui/UI'
import { Icon } from '../components/Icon'
import { codepoints, contentError, exactTime, time, unique } from '../lib/utils'
import { useFeedback } from '../app/Feedback'
import { useDraft } from '../features/drafts'

export default function PostPage() {
  const { postId = '' } = useParams()
  if (!/^[1-9][0-9]*$/.test(postId)) return <Missing />
  return <PostDetail key={postId} id={postId} />
}

function Missing() {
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
}

function PostDetail({ id }: { id: string }) {
  const navigate = useNavigate(),
    auth = useAuth(),
    feedback = useFeedback(),
    [copy, setCopy] = useState(false),
    [editing, setEditing] = useState(false),
    [confirmDelete, setConfirmDelete] = useState(false),
    [deleting, setDeleting] = useState(false),
    [deleteError, setDeleteError] = useState<unknown>(),
    [deleteUnknown, setDeleteUnknown] = useState(false)
  const query = useQuery({
    queryKey: ['post', id],
    queryFn: ({ signal }) =>
      request<Post>(`/posts/${id}`, { signal, auth: 'optional' }),
  })
  if (!editing && query.error instanceof ApiError && query.error.status === 404)
    return <Missing />
  function closeDelete() {
    if (deleting) return
    setConfirmDelete(false)
    setDeleteError(undefined)
    setDeleteUnknown(false)
  }
  function finishDelete() {
    const authorId = query.data?.author.id
    removePost(id)
    if (authorId) {
      void queryClient.invalidateQueries({
        queryKey: ['user', authorId],
        exact: true,
      })
      void queryClient.invalidateQueries({
        queryKey: ['user-posts', authorId],
        exact: true,
      })
    }
    setConfirmDelete(false)
    feedback('帖子已删除')
    navigate(authorId ? `/users/${authorId}` : '/hot', { replace: true })
  }
  async function deletePost() {
    if (deleting) return
    const captured = session.get()
    setDeleting(true)
    setDeleteError(undefined)
    setDeleteUnknown(false)
    try {
      await request(`/posts/${id}`, { method: 'DELETE', auth: true })
      if (!session.owns(captured)) return
      finishDelete()
    } catch (failure) {
      if (
        !session.owns(captured) ||
        failure instanceof StaleSessionError
      )
        return
      if (failure instanceof ApiError && failure.status === 404) {
        finishDelete()
        return
      }
      if (unknownResult(failure)) {
        try {
          await request<Post>(`/posts/${id}`, { auth: 'optional' })
          if (!session.owns(captured)) return
          setDeleteError(failure)
          setDeleteUnknown(true)
        } catch (checkFailure) {
          if (!session.owns(captured)) return
          if (
            checkFailure instanceof ApiError &&
            checkFailure.status === 404
          ) {
            finishDelete()
            return
          }
          setDeleteError(failure)
          setDeleteUnknown(true)
        }
      } else setDeleteError(failure)
    } finally {
      if (session.owns(captured)) setDeleting(false)
    }
  }
  async function copyLink() {
    try {
      await navigator.clipboard.writeText(window.location.href)
      feedback('链接已复制')
    } catch {
      setCopy(true)
    }
  }
  return (
    <div className="page-wrap page-wrap--narrow">
      <div className="detail-top">
        <button type="button" className="text-btn" onClick={() => navigate(-1)}>
          <Icon name="arrow-left" />
          返回
        </button>
        <button
          type="button"
          className="text-btn"
          onClick={() => void copyLink()}
        >
          <Icon name="link" />
          复制链接
        </button>
      </div>
      {copy && (
        <label className="copy-link-field">
          请手动复制链接
          <input
            readOnly
            value={window.location.href}
            onFocus={(event) => event.target.select()}
          />
        </label>
      )}
      {query.isPending && <Skeleton />}
      {query.isError && (
        <Failure error={query.error} retry={() => void query.refetch()} />
      )}
      {query.data && (
        <>
          <h1 className="sr-only" tabIndex={-1}>
            帖子详情
          </h1>
          <article className="detail-card">
            <header className="detail-author-row">
              <Link
                className="detail-author-link"
                to={`/users/${query.data.author.id}`}
              >
                <Avatar user={query.data.author} size="md" />
                <div className="detail-byline">
                  <div className="detail-author-name">
                    {query.data.author.nickname}
                  </div>
                  <div className="detail-author-meta">
                    @{query.data.author.username}
                    <span aria-hidden="true"> · </span>
                    <time
                      dateTime={query.data.created_at}
                      title={exactTime(query.data.created_at)}
                    >
                      {time(query.data.created_at)}
                    </time>
                    {query.data.edited_at && (
                      <>
                        <span aria-hidden="true"> · </span>
                        <span title={exactTime(query.data.edited_at)}>
                          已编辑
                        </span>
                      </>
                    )}
                  </div>
                </div>
              </Link>
              {auth.user?.id === query.data.author.id ? (
                <div className="detail-owner-actions">
                  <button
                    type="button"
                    className="btn btn--quiet btn--small"
                    onClick={() => setEditing(true)}
                  >
                    编辑
                  </button>
                  <button
                    type="button"
                    className="btn btn--quiet btn--small"
                    onClick={() => setConfirmDelete(true)}
                  >
                    删除
                  </button>
                </div>
              ) : auth.user ? (
                <FollowButton userId={query.data.author.id} />
              ) : null}
            </header>
            {query.data.content && (
              <p className="detail-content">{query.data.content}</p>
            )}
            <PostImages
              images={query.data.images}
              className="detail-images"
            />
            <PostActions
              post={query.data}
              className="detail-actions"
              detail
            >
              <button
                type="button"
                className="copy-btn"
                onClick={() => void copyLink()}
              >
                <Icon name="link" />
                复制链接
              </button>
            </PostActions>
          </article>
          <CommentsWrapper
            id={id}
            count={query.data.comment_count}
            refreshPost={() => void query.refetch()}
          />
          {editing && (
            <EditPost
              post={query.data}
              onClose={() => setEditing(false)}
              onReload={async () => {
                const result = await query.refetch({ throwOnError: true })
                if (result.data) patchPost(id, result.data)
              }}
            />
          )}
          {confirmDelete && (
            <Dialog
              title="删除这条帖子？"
              subtitle="删除后帖子及其图片将不可访问，且无法恢复。"
              close={closeDelete}
              kind="confirm"
            >
              <p className="confirm-copy">
                评论、点赞和收藏记录会保留在系统内部，但帖子不会再出现在任何列表或通知跳转中。
              </p>
              {!!deleteError && <Failure error={deleteError} />}
              {deleteUnknown ? (
                <div role="alert" className="warning-box">
                  <p>删除结果可能未生效，请重新读取帖子确认当前状态。</p>
                  <div className="modal-actions">
                    <button
                      type="button"
                      className="btn btn--primary"
                      onClick={() => {
                        closeDelete()
                        void query.refetch()
                      }}
                    >
                      重新读取帖子
                    </button>
                  </div>
                </div>
              ) : (
                <div className="modal-actions">
                  <button
                    type="button"
                    className="btn btn--quiet"
                    onClick={closeDelete}
                    disabled={deleting}
                  >
                    取消
                  </button>
                  <button
                    type="button"
                    className="btn btn--danger"
                    onClick={() => void deletePost()}
                    disabled={deleting}
                  >
                    {deleting ? '正在删除…' : '确认删除'}
                  </button>
                </div>
              )}
            </Dialog>
          )}
        </>
      )}
    </div>
  )
}

function CommentsWrapper(props: {
  id: string
  count: number
  refreshPost: () => void
}) {
  const auth = useAuth()
  return <Comments key={`${auth.snapshot.epoch}:${auth.user?.id}`} {...props} />
}

function Comments({
  id,
  count,
  refreshPost,
}: {
  id: string
  count: number
  refreshPost: () => void
}) {
  const auth = useAuth(),
    location = useLocation(),
    feedback = useFeedback(),
    key = ['comments', id]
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
    [recent, setRecent] = useState<Comment[]>([])
  const items = unique(query.data?.pages.flatMap((page) => page.items) ?? []),
    pending = recent.filter(
      (item) => !items.some((loaded) => loaded.id === item.id),
    )
  const target = /^#comment-([1-9][0-9]*)$/.exec(location.hash)?.[1],
    found = target && [...items, ...pending].some((item) => item.id === target)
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
  async function publish(event?: FormEvent) {
    event?.preventDefault()
    if (contentError(content, 1000) || !startSubmission()) return
    const captured = session.get()
    setError(undefined)
    try {
      const result = await request<{
        comment: Comment
        comment_count: number
      }>(`/posts/${id}/comments`, {
        method: 'POST',
        body: { content: content.trim() },
        auth: true,
      })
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
  if (query.error instanceof ApiError && query.error.status === 404)
    return <Missing />
  const row = (comment: Comment, isPending = false) => (
    <article
      id={`comment-${comment.id}`}
      key={comment.id}
      className={`comment${isPending ? ' comment--new' : ''}`}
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
          {isPending && <span className="comment-tag">刚刚发表</span>}
          <time
            className="comment-time"
            dateTime={comment.created_at}
            title={exactTime(comment.created_at)}
          >
            {time(comment.created_at)}
          </time>
        </div>
        <p className="comment-text">{comment.content}</p>
      </div>
    </article>
  )
  const over = !!content && !!contentError(content, 1000)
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
                    refreshPost()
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
          {pending.map((comment) => row(comment, true))}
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
      {target && !found && !query.isPending && (
        <p role="status" className="list-end">
          目标评论尚未加载，可继续加载评论查看。
        </p>
      )}
      <div className="comment-list">
        {items.map((comment) => row(comment))}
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
