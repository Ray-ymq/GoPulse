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
import { session, sessionKey } from '../auth/session'
import { queryClient } from '../app/queryClient'
import { Dialog, Failure } from '../components/ui/UI'
import { useFeedback } from '../app/Feedback'
import { codepoints, contentError } from '../lib/utils'
import { useDraft } from './drafts'
import { ImageDraftsEditor, useImageDrafts } from './postImages'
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
  const imageDrafts = useImageDrafts()
  const hasImages = imageDrafts.items.length > 0
  const imageBusy = !imageDrafts.allReady
  const [error, setError] = useState<unknown>()
  const blocker = useBlocker(
    ({ historyAction, currentLocation, nextLocation }) =>
      historyAction === 'POP' &&
      (!!content || hasImages) &&
      new URLSearchParams(currentLocation.search).get('compose') === '1' &&
      new URLSearchParams(nextLocation.search).get('compose') !== '1',
  )
  useEffect(() => {
    if (blocker.state !== 'blocked') return
    if (
      window.confirm(
        '要关闭发帖窗口吗？未发布的正文会保留到下次打开发帖窗口，图片需要重新选择。',
      )
    )
      blocker.proceed()
    else blocker.reset()
  }, [blocker])
  if (params.get('compose') !== '1' || !auth.user) return null
  function close() {
    if (
      busy ||
      ((content || hasImages) &&
        !window.confirm('要丢弃未发布的内容和图片吗？'))
    )
      return
    clear()
    imageDrafts.clear()
    setError(undefined)
    const next = new URLSearchParams(params)
    next.delete('compose')
    setParams(next, { replace: true })
  }
  async function publish(event?: FormEvent) {
    event?.preventDefault()
    if (
      contentError(content, 2000, hasImages) ||
      !imageDrafts.allReady ||
      !startSubmission()
    )
      return
    const captured = session.get()
    setError(undefined)
    try {
      const body: { content: string; image_ids?: string[] } = {
        content: content.trim(),
      }
      if (imageDrafts.readyIds.length > 0)
        body.image_ids = imageDrafts.readyIds
      const post = await request<Post>('/posts', {
        method: 'POST',
        body,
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
      void queryClient.invalidateQueries({
        queryKey: sessionKey(captured.epoch, 'discover'),
      })
      void queryClient.invalidateQueries({
        queryKey: sessionKey(captured.epoch, 'search'),
      })
      clear()
      imageDrafts.clear()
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
  const over =
    content.includes('\0') ||
    codepoints(content.trim()) > 2000 ||
    (!hasImages && codepoints(content.trim()) < 1)
  return (
    <Dialog
      title="写一条新帖子"
      subtitle="此刻在想什么？正文会以纯文本显示，也可以添加图片。"
      close={close}
      kind="compose"
    >
      <form
        onSubmit={(event) => {
          if (unknown) event.preventDefault()
          else void publish(event)
        }}
      >
        <label className="sr-only" htmlFor="post-content">
          分享此刻的想法
        </label>
        <div className="compose-box">
          <textarea
            className="compose-textarea"
            id="post-content"
            placeholder="分享此刻的想法……"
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
          <div className="compose-box-foot">
            <p
              id="post-length"
              className={`char-count${over ? ' is-over' : ''}`}
            >
              {codepoints(content.trim())} / 2000
              {over && ` · ${contentError(content, 2000, hasImages)}`}
            </p>
          </div>
        </div>
        <ImageDraftsEditor drafts={imageDrafts} disabled={busy} />
        {!!error && <Failure error={error} />}
        {unknown ? (
          <div role="alert" className="warning-box">
            <p>
              {hasImages
                ? '帖子可能已经发布。含图片的帖子请先确认是否已发布，再决定是否重新提交。'
                : '帖子可能已经发布，请先确认再重试。'}
            </p>
            <div className="modal-actions">
              <Link className="btn btn--quiet" to="/settings/profile">
                先到我的帖子确认
              </Link>
              <button
                type="button"
                className="btn btn--primary"
                disabled={busy || imageBusy}
                onClick={() => void publish()}
              >
                确认未发布，重新提交
              </button>
            </div>
          </div>
        ) : (
          <div className="modal-actions">
            <button
              type="button"
              className="btn btn--quiet"
              onClick={close}
              disabled={busy}
            >
              取消
            </button>
            <button
              className="btn btn--primary"
              disabled={busy || over || imageBusy}
            >
              {busy ? '正在发布…' : '发帖'}
            </button>
          </div>
        )}
      </form>
    </Dialog>
  )
}
