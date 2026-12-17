import { cx } from '../styles/classes'
import { useEffect, useState, type FormEvent } from 'react'
import { useQuery, type InfiniteData } from '@tanstack/react-query'
import { queryClient } from '../app/queryClient'
import { Link, useLocation, useParams } from 'react-router-dom'
import {
  ApiError,
  request,
  StaleSessionError,
  unknownResult,
} from '../api/http'
import type { Comment, Post, Page } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session } from '../auth/session'
import { patchPost, resetPages, usePages } from '../features/posts'
import { PostCard } from '../components/PostCard'
import { Avatar, Failure, Skeleton } from '../components/ui/UI'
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
    <div className={cx('gp-card gp-empty')}>
      <h1 tabIndex={-1}>帖子不存在或已被删除</h1>
      <Link to="/hot">返回热榜</Link>
    </div>
  )
}
function PostDetail({ id }: { id: string }) {
  const feedback = useFeedback(),
    [copy, setCopy] = useState(false)
  const query = useQuery({
    queryKey: ['post', id],
    queryFn: ({ signal }) => request<Post>(`/posts/${id}`, { signal }),
  })
  if (query.error instanceof ApiError && query.error.status === 404)
    return <Missing />
  return (
    <>
      <div className={cx('gp-page-heading')}>
        <Link to="/hot">← 返回热榜</Link>
        <button
          onClick={() =>
            void (async () => {
              try {
                await navigator.clipboard.writeText(window.location.href)
                feedback('链接已复制')
              } catch {
                setCopy(true)
              }
            })()
          }
        >
          复制链接
        </button>
      </div>
      {copy && (
        <label>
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
          <h1 className={cx('gp-visually-hidden')} tabIndex={-1}>
            帖子详情
          </h1>
          <PostCard post={query.data} full />
          <CommentsWrapper
            id={id}
            count={query.data.comment_count}
            refreshPost={() => void query.refetch()}
          />
        </>
      )}
    </>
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
  const query = usePages<Comment>(key, `/posts/${id}/comments`)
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
  const row = (comment: Comment) => (
    <article
      id={`comment-${comment.id}`}
      key={comment.id}
      className={cx('gp-comment')}
    >
      <header>
        <Link className={cx('gp-author')} to={`/users/${comment.author.id}`}>
          <Avatar user={comment.author} />
          <div>
            <strong>{comment.author.nickname}</strong>
            <br />
            <time title={exactTime(comment.created_at)}>
              {time(comment.created_at)}
            </time>
          </div>
        </Link>
      </header>
      <p className={cx('gp-content')}>{comment.content}</p>
    </article>
  )
  return (
    <section id="comments" className={cx('gp-card')}>
      <h2>评论 {count}</h2>
      {auth.user ? (
        <form
          onSubmit={(event) => {
            if (uncertain) event.preventDefault()
            else void publish(event)
          }}
        >
          <label htmlFor="comment-content">发表评论</label>
          <textarea
            id="comment-content"
            value={content}
            disabled={busy}
            onChange={(event) => setContent(event.target.value)}
            aria-describedby="comment-length"
          />
          <p id="comment-length">
            {codepoints(content.trim())} / 1000
            {content &&
              contentError(content, 1000) &&
              ` · ${contentError(content, 1000)}`}
          </p>
          {!!error && <Failure error={error} />}
          {uncertain ? (
            <div role="alert">
              <p>评论可能已经发布，请先确认再重试。</p>
              <button
                type="button"
                onClick={() => {
                  refreshPost()
                  void resetPages(key)
                }}
              >
                刷新帖子与评论确认
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => void publish()}
              >
                未发布，重新提交
              </button>
            </div>
          ) : (
            <button
              className={cx('gp-primary')}
              disabled={busy || !!contentError(content, 1000)}
            >
              {busy ? '正在发布…' : '发表评论'}
            </button>
          )}
        </form>
      ) : (
        <Link
          to={`/login?next=${encodeURIComponent(location.pathname + '#comments')}`}
        >
          登录后参与评论
        </Link>
      )}
      {pending.length > 0 && (
        <section>
          <h3>刚刚发表</h3>
          {pending.map(row)}
        </section>
      )}
      <p className={cx('gp-meta')}>
        评论按发布顺序排列。重新加载将从第一页开始。
      </p>
      <button disabled={query.isFetching} onClick={() => void resetPages(key)}>
        重新从第一页加载评论
      </button>
      {target && !found && !query.isPending && (
        <p role="status">目标评论尚未加载，可继续加载评论查看。</p>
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
      {!query.isPending && !items.length && (
        <p className={cx('gp-empty')}>还没有评论。</p>
      )}
      {items.map(row)}
      {query.hasNextPage ? (
        <button
          className={cx('gp-load')}
          disabled={query.isFetching}
          onClick={() => void query.fetchNextPage()}
        >
          加载更多
        </button>
      ) : (
        items.length > 0 && <p className={cx('gp-empty')}>没有更多了</p>
      )}
    </section>
  )
}
