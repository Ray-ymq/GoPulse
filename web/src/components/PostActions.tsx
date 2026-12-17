import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { ApiError, request, StaleSessionError } from '../api/http'
import type { Interaction, Post } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { queryClient } from '../app/queryClient'
import { patchPost } from '../features/posts'
import { number } from '../lib/utils'
import { Failure } from './ui/UI'
import { Icon } from './Icon'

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

export function PostActions({
  post,
  className = 'post-actions',
  detail = false,
  children,
}: {
  post: Post
  className?: string
  detail?: boolean
  children?: ReactNode
}) {
  const auth = useAuth()
  return (
    <SessionActions
      key={auth.snapshot.epoch}
      post={post}
      className={className}
      detail={detail}
    >
      {children}
    </SessionActions>
  )
}

function SessionActions({
  post,
  className,
  detail,
  children,
}: {
  post: Post
  className: string
  detail: boolean
  children?: ReactNode
}) {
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
  const liked = state.data?.liked ?? false,
    collected = state.data?.collected ?? false
  return (
    <div ref={ref} className={className}>
      <button
        type="button"
        className={`action${liked ? ' is-active' : ''}`}
        disabled={busy || missing}
        aria-pressed={liked}
        aria-label={`${liked ? '取消点赞' : '点赞'}，当前 ${post.like_count} 次`}
        title={liked ? '取消点赞' : '点赞'}
        onClick={() => void toggle('like')}
      >
        <Icon name="heart" />
        <span className="action-count">{number(post.like_count)}</span>
      </button>
      <button
        type="button"
        className={`action${collected ? ' is-active' : ''}`}
        disabled={busy || missing}
        aria-pressed={collected}
        aria-label={`${collected ? '取消收藏' : '收藏'}，当前 ${post.collect_count} 次`}
        title={collected ? '取消收藏' : '收藏'}
        onClick={() => void toggle('collect')}
      >
        <Icon name="bookmark" />
        <span className="action-count">{number(post.collect_count)}</span>
      </button>
      {detail ? (
        <a
          className="action comment-link"
          href="#comments"
          aria-label="定位到评论区"
          title="评论"
        >
          <Icon name="message" />
          <span className="action-count">{number(post.comment_count)}</span>
        </a>
      ) : (
        <Link
          className="action comment-link"
          to={`/posts/${post.id}#comments`}
          aria-label={`查看 ${post.comment_count} 条评论`}
          title="评论"
        >
          <Icon name="message" />
          <span className="action-count">{number(post.comment_count)}</span>
        </Link>
      )}
      {children}
      {!!error && <Failure error={error} />}
    </div>
  )
}
