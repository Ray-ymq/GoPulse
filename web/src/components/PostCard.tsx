import { cx } from '../styles/classes'
import { useEffect, useRef, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { ApiError, request, StaleSessionError } from '../api/http'
import type { Interaction, Post } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { queryClient } from '../app/queryClient'
import { patchPost } from '../features/posts'
import { exactTime, number, time } from '../lib/utils'
import { Avatar, Failure } from './ui/UI'
let running = 0
const waiting: (() => void)[] = []
async function limit<T>(
  signal: AbortSignal,
  work: () => Promise<T>,
): Promise<T> {
  if (running >= 3)
    await new Promise<void>((resolve, reject) => {
      const start = () => {
        signal.removeEventListener('abort', abort)
        running++
        resolve()
      }
      const abort = () => {
        const index = waiting.indexOf(start)
        if (index >= 0) waiting.splice(index, 1)
        reject(new DOMException('Aborted', 'AbortError'))
      }
      waiting.push(start)
      signal.addEventListener('abort', abort, { once: true })
    })
  else running++
  if (signal.aborted) {
    running--
    waiting.shift()?.()
    signal.throwIfAborted()
  }
  try {
    return await work()
  } finally {
    running--
    waiting.shift()?.()
  }
}
export function PostCard({
  post,
  full = false,
  rank,
}: {
  post: Post
  full?: boolean
  rank?: number
}) {
  return (
    <article className={cx(`gp-card gp-post ${full ? 'gp-post-full' : ''}`)}>
      {rank && (
        <span
          className={cx(`gp-rank ${rank <= 3 ? 'gp-top' : ''}`)}
          aria-label={`第 ${rank} 名`}
        >
          {String(rank).padStart(2, '0')}
        </span>
      )}
      <header>
        <Link className={cx('gp-author')} to={`/users/${post.author.id}`}>
          <Avatar user={post.author} />
          <span className={cx('gp-author-text')}>
            <strong>{post.author.nickname}</strong>
            <span className={cx('gp-meta')}> @{post.author.username}</span>
            <br />
            <time title={exactTime(post.created_at)} dateTime={post.created_at}>
              {time(post.created_at)}
            </time>
          </span>
        </Link>
      </header>
      {full ? (
        <p className={cx('gp-content')}>{post.content}</p>
      ) : (
        <Link className={cx('gp-post-link')} to={`/posts/${post.id}`}>
          <p className={cx('gp-content gp-excerpt')}>{post.content}</p>
          <span className={cx('gp-detail')}>查看全文 →</span>
        </Link>
      )}
      <Actions post={post} />
      <Link className={cx('gp-detail')} to={`/posts/${post.id}#comments`}>
        评论 {number(post.comment_count)}
      </Link>
    </article>
  )
}
function Actions({ post }: { post: Post }) {
  const auth = useAuth()
  return <SessionActions key={auth.snapshot.epoch} post={post} />
}
function SessionActions({ post }: { post: Post }) {
  const auth = useAuth(),
    location = useLocation(),
    navigate = useNavigate()
  const ref = useRef<HTMLDivElement>(null),
    locked = useRef(false)
  const [visible, setVisible] = useState(
      () => typeof IntersectionObserver === 'undefined',
    ),
    [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>(),
    [missing, setMissing] = useState(false)
  const key = sessionKey(auth.snapshot.epoch, 'interaction', post.id)
  useEffect(() => {
    if (typeof IntersectionObserver === 'undefined') return
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          setVisible(true)
          observer.disconnect()
        }
      },
      { rootMargin: '200px' },
    )
    if (ref.current) observer.observe(ref.current)
    return () => observer.disconnect()
  }, [])
  const state = useQuery({
    queryKey: key,
    enabled: !!auth.user && visible && !missing,
    queryFn: ({ signal }) =>
      limit(signal, () =>
        request<Interaction>(`/posts/${post.id}/interaction`, {
          auth: true,
          signal,
        }),
      ),
  })
  async function toggle(kind: 'like' | 'collect') {
    if (!auth.user) {
      navigate(
        `/login?next=${encodeURIComponent(location.pathname + location.search + location.hash)}`,
      )
      return
    }
    if (locked.current || missing) return
    locked.current = true
    setBusy(true)
    setError(undefined)
    const captured = session.get()
    await queryClient.cancelQueries({ queryKey: key })
    const old = queryClient.getQueryData<Interaction>(key)
    const field = kind === 'like' ? 'liked' : 'collected'
    queryClient.setQueryData(key, { ...old, [field]: !old?.[field] })
    try {
      const result = await request<
        Interaction & {
          like_count?: number
          collect_count?: number
        }
      >(`/posts/${post.id}/${kind}`, {
        method: old?.[field] ? 'DELETE' : 'PUT',
        auth: true,
      })
      if (!session.owns(captured)) return
      queryClient.setQueryData(key, {
        ...queryClient.getQueryData<Interaction>(key),
        ...result,
      })
      patchPost(
        post.id,
        kind === 'like'
          ? { like_count: result.like_count! }
          : { collect_count: result.collect_count! },
      )
      // 我赞过 / 我收藏列表按关系维护，写入成功后重新读取缓存中的列表。
      void queryClient.invalidateQueries({
        queryKey: sessionKey(
          captured.epoch,
          kind === 'like' ? 'likes' : 'collects',
        ),
        exact: true,
      })
    } catch (failure) {
      if (!session.owns(captured) || failure instanceof StaleSessionError)
        return
      queryClient.setQueryData(key, old ?? {})
      setError(failure)
      if (failure instanceof ApiError && failure.status === 404)
        setMissing(true)
    } finally {
      locked.current = false
      if (session.owns(captured)) setBusy(false)
    }
  }
  return (
    <div ref={ref} className={cx('gp-actions')}>
      <button
        disabled={busy || missing}
        aria-pressed={state.data?.liked ?? false}
        onClick={() => void toggle('like')}
      >
        {state.data?.liked ? '♥ 已赞' : '♡ 赞'} {number(post.like_count)}
      </button>
      <button
        disabled={busy || missing}
        aria-pressed={state.data?.collected ?? false}
        onClick={() => void toggle('collect')}
      >
        {state.data?.collected ? '★ 已收藏' : '☆ 收藏'}{' '}
        {number(post.collect_count)}
      </button>
      {!!error && <Failure error={error} />}
    </div>
  )
}
