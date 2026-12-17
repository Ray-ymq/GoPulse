import { cx } from '../styles/classes'
import { useEffect, useState, type FormEvent } from 'react'
import {
  Link,
  useLocation,
  useNavigate,
  useSearchParams,
  useBlocker,
} from 'react-router-dom'
import { request, StaleSessionError, unknownResult } from '../api/http'
import type { Post } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session } from '../auth/session'
import { queryClient } from '../app/queryClient'
import { Dialog, Failure } from '../components/ui/UI'
import { useFeedback } from '../app/Feedback'
import { codepoints, contentError } from '../lib/utils'
import { useDraft } from './drafts'
export function Compose() {
  const auth = useAuth()
  return auth.user ? <ComposeSession key={auth.snapshot.epoch} /> : null
}
function ComposeSession() {
  const auth = useAuth(),
    [params, setParams] = useSearchParams(),
    location = useLocation(),
    navigate = useNavigate(),
    feedback = useFeedback()
  const {
    content,
    setContent,
    uncertain: unknown,
    setUncertain: setUnknown,
    busy,
    startSubmission,
    finishSubmission,
    clear,
  } = useDraft('post')
  const [error, setError] = useState<unknown>()
  const blocker = useBlocker(
    ({ historyAction, currentLocation, nextLocation }) =>
      historyAction === 'POP' &&
      !!content &&
      new URLSearchParams(currentLocation.search).get('compose') === '1' &&
      new URLSearchParams(nextLocation.search).get('compose') !== '1',
  )
  useEffect(() => {
    if (blocker.state !== 'blocked') return
    if (
      window.confirm('要关闭发帖窗口吗？未发布的内容会保留到下次打开发帖窗口。')
    )
      blocker.proceed()
    else blocker.reset()
  }, [blocker])
  if (params.get('compose') !== '1' || !auth.user) return null
  function close() {
    if (busy || (content && !window.confirm('要丢弃未发布的内容吗？'))) return
    clear()
    setError(undefined)
    const next = new URLSearchParams(params)
    next.delete('compose')
    setParams(next, { replace: true })
  }
  async function publish(event?: FormEvent) {
    event?.preventDefault()
    if (contentError(content, 2000) || !startSubmission()) return
    const captured = session.get()
    setError(undefined)
    try {
      const post = await request<Post>('/posts', {
        method: 'POST',
        body: { content: content.trim() },
        auth: true,
      })
      if (!session.owns(captured)) return
      void queryClient.invalidateQueries({
        queryKey: ['user', post.author.id],
        exact: true,
      })
      void queryClient.invalidateQueries({
        queryKey: ['user-posts', post.author.id],
        exact: true,
      })
      clear()
      navigate(`/posts/${post.id}`, { state: { from: location.pathname } })
      feedback('已发布')
    } catch (failure) {
      if (session.owns(captured) && !(failure instanceof StaleSessionError)) {
        setError(failure)
        setUnknown(unknownResult(failure))
      }
    } finally {
      if (session.owns(captured)) finishSubmission()
    }
  }
  return (
    <Dialog title="发布帖子" close={close}>
      <form
        onSubmit={(event) => {
          if (unknown) event.preventDefault()
          else void publish(event)
        }}
      >
        <label htmlFor="post-content">分享此刻的想法</label>
        <textarea
          id="post-content"
          autoFocus
          value={content}
          disabled={busy}
          onChange={(event) => {
            setContent(event.target.value)
            event.target.style.height = 'auto'
            event.target.style.height = `${event.target.scrollHeight}px`
          }}
          aria-describedby="post-length"
        />
        <p id="post-length">
          {codepoints(content.trim())} / 2000
          {content &&
            contentError(content, 2000) &&
            ` · ${contentError(content, 2000)}`}
        </p>
        {!!error && <Failure error={error} />}
        {unknown ? (
          <div role="alert">
            <p>帖子可能已经发布，请先确认再重试。</p>
            <Link to="/settings/profile">先到我的帖子确认</Link>
            <button
              type="button"
              disabled={busy}
              onClick={() => void publish()}
            >
              确认未发布，重新提交
            </button>
          </div>
        ) : (
          <button
            className={cx('gp-primary')}
            disabled={busy || !!contentError(content, 2000)}
          >
            {busy ? '正在发布…' : '发帖'}
          </button>
        )}
      </form>
    </Dialog>
  )
}
