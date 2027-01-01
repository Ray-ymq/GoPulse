import { useState, type FormEvent } from 'react'
import { request, StaleSessionError, unknownResult } from '../api/http'
import type { Post } from '../api/types'
import { useFeedback } from '../app/Feedback'
import { queryClient } from '../app/queryClient'
import { session, sessionKey } from '../auth/session'
import { Dialog, Failure } from '../components/ui/UI'
import { codepoints, contentError } from '../lib/utils'
import { patchPost } from './posts'
import { ImageDraftsEditor, useImageDrafts } from './postImages'

const sameOrder = (left: string[], right: string[]) =>
  left.length === right.length && left.every((id, index) => id === right[index])

export function EditPost({
  post,
  onClose,
  onReload,
}: {
  post: Post
  onClose: () => void
  onReload: () => Promise<void>
}) {
  const feedback = useFeedback()
  const [content, setContent] = useState(post.content)
  const imageDrafts = useImageDrafts(post.images ?? [])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const [unknown, setUnknown] = useState(false)
  const [reloading, setReloading] = useState(false)
  const initialIds = (post.images ?? []).map((image) => image.id)
  const imagesChanged = !sameOrder(initialIds, imageDrafts.readyIds)
  const contentChanged = content.trim() !== post.content
  const hasImages = imageDrafts.items.length > 0
  const invalid = contentError(content, 2000, hasImages)
  const over =
    content.includes('\0') ||
    codepoints(content.trim()) > 2000 ||
    (!hasImages && codepoints(content.trim()) < 1)
  const unchanged = !contentChanged && !imagesChanged

  async function save(event?: FormEvent) {
    event?.preventDefault()
    if (busy || invalid || !imageDrafts.allReady || unchanged) return
    const captured = session.get()
    setBusy(true)
    setError(undefined)
    setUnknown(false)
    try {
      const body: { content?: string; image_ids?: string[] } = {}
      if (contentChanged) body.content = content.trim()
      if (imagesChanged) body.image_ids = imageDrafts.readyIds
      const updated = await request<Post>(`/posts/${post.id}`, {
        method: 'PATCH',
        body,
        auth: true,
      })
      if (!session.owns(captured)) return
      patchPost(post.id, updated)
      void queryClient.invalidateQueries({
        queryKey: sessionKey(captured.epoch, 'discover'),
      })
      void queryClient.invalidateQueries({
        queryKey: sessionKey(captured.epoch, 'search'),
      })
      onClose()
      feedback('帖子已更新')
    } catch (failure) {
      if (session.owns(captured) && !(failure instanceof StaleSessionError)) {
        setError(failure)
        setUnknown(unknownResult(failure))
      }
    } finally {
      if (session.owns(captured)) setBusy(false)
    }
  }

  async function reload() {
    if (reloading) return
    setReloading(true)
    setError(undefined)
    try {
      await onReload()
      onClose()
    } catch (failure) {
      setError(failure)
    } finally {
      setReloading(false)
    }
  }
  function close() {
    if (!busy) onClose()
  }

  return (
    <Dialog title="编辑帖子" subtitle="修改正文或调整图片顺序。" close={close} kind="compose">
      <form
        onSubmit={(event) => {
          if (unknown) event.preventDefault()
          else void save(event)
        }}
      >
        <label className="sr-only" htmlFor="edit-post-content">
          帖子正文
        </label>
        <div className="compose-box">
          <textarea
            className="compose-textarea"
            id="edit-post-content"
            placeholder="正文可以为空，但需要至少保留一张图片……"
            value={content}
            disabled={busy}
            onChange={(event) => setContent(event.target.value)}
            aria-describedby="edit-post-length"
          />
          <div className="compose-box-foot">
            <p
              id="edit-post-length"
              className={`char-count${over ? ' is-over' : ''}`}
            >
              {codepoints(content.trim())} / 2000
              {over && ` · ${invalid}`}
            </p>
          </div>
        </div>
        <ImageDraftsEditor drafts={imageDrafts} disabled={busy} />
        {!!error && <Failure error={error} />}
        {unknown ? (
          <div role="alert" className="warning-box">
            <p>编辑结果可能已经生效。请重新读取帖子确认，避免重复使用已移除的图片。</p>
            <div className="modal-actions">
              <button
                type="button"
                className="btn btn--primary"
                disabled={reloading}
                onClick={() => void reload()}
              >
                {reloading ? '正在读取…' : '重新读取帖子'}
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
              type="submit"
              className="btn btn--primary"
              disabled={
                busy ||
                !!invalid ||
                !imageDrafts.allReady ||
                unchanged
              }
            >
              {busy ? '正在保存…' : '保存修改'}
            </button>
          </div>
        )}
      </form>
    </Dialog>
  )
}
