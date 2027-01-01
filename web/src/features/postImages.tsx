/* eslint-disable react/only-export-components -- Hook 与编辑器在同一模块共享状态类型。 */
import { useEffect, useId, useRef, useState } from 'react'
import { ApiError, uploadImage } from '../api/http'
import type { PostImage } from '../api/types'
import { Icon } from '../components/Icon'

export const MAX_POST_IMAGES = 9
export const MAX_IMAGE_BYTES = 5 * 1024 * 1024

type DraftStatus = 'uploading' | 'ready' | 'failed'

export interface ImageDraft {
  key: string
  id?: string
  url: string
  width: number
  height: number
  file?: File
  status: DraftStatus
  error?: unknown
}

export interface ImageDraftsController {
  items: ImageDraft[]
  notice: string
  disabled: boolean
  allReady: boolean
  readyIds: string[]
  addFiles: (files: File[]) => void
  remove: (key: string) => void
  move: (key: string, offset: -1 | 1) => void
  retry: (key: string) => void
  clear: () => void
}

let nextKey = 0
const makeKey = () => `image-${++nextKey}`

function canPreview() {
  return typeof URL !== 'undefined' && typeof URL.createObjectURL === 'function'
}

export function useImageDrafts(
  initial: PostImage[] = [],
): ImageDraftsController {
  const [items, setItems] = useState<ImageDraft[]>(() =>
    initial.map((image, index) => ({
      key: `existing-${image.id}-${index}`,
      id: image.id,
      url: image.url,
      width: image.width,
      height: image.height,
      status: 'ready',
    })),
  )
  const [notice, setNotice] = useState('')
  const objectUrls = useRef(new Set<string>())

  useEffect(
    () => () => {
      for (const url of objectUrls.current) URL.revokeObjectURL(url)
      objectUrls.current.clear()
    },
    [],
  )

  async function startUpload(item: ImageDraft) {
    if (!item.file) return
    try {
      const uploaded = await uploadImage(item.file)
      setItems((previous) =>
        previous.map((current) =>
          current.key === item.key
            ? {
                ...current,
                id: uploaded.id,
                width: uploaded.width,
                height: uploaded.height,
                status: 'ready',
                error: undefined,
              }
            : current,
        ),
      )
    } catch (error) {
      setItems((previous) =>
        previous.map((current) =>
          current.key === item.key && current.status === 'uploading'
            ? { ...current, status: 'failed', error }
            : current,
        ),
      )
    }
  }

  function addFiles(files: File[]) {
    const accepted: ImageDraft[] = []
    let overLimit = false
    let badType = false
    let tooLarge = false
    for (const file of files) {
      if (items.length + accepted.length >= MAX_POST_IMAGES) {
        overLimit = true
        break
      }
      if (file.type !== 'image/jpeg' && file.type !== 'image/png') {
        badType = true
        continue
      }
      if (file.size > MAX_IMAGE_BYTES) {
        tooLarge = true
        continue
      }
      let url = ''
      if (canPreview()) {
        try {
          url = URL.createObjectURL(file)
          if (url) objectUrls.current.add(url)
        } catch {
          // 测试或受限环境下预览不可用时仍继续上传，只显示占位。
          url = ''
        }
      }
      accepted.push({
        key: makeKey(),
        url,
        width: 0,
        height: 0,
        file,
        status: 'uploading',
      })
    }
    const messages: string[] = []
    if (overLimit) messages.push(`每篇帖子最多 ${MAX_POST_IMAGES} 张图片。`)
    if (badType) messages.push('只支持 JPEG 和 PNG 图片。')
    if (tooLarge) messages.push('单张图片不能超过 5 MiB。')
    setNotice(messages.join(' '))
    if (accepted.length === 0) return
    setItems((previous) => [...previous, ...accepted])
    for (const item of accepted) void startUpload(item)
  }

  function remove(key: string) {
    const target = items.find((item) => item.key === key)
    if (target && objectUrls.current.delete(target.url)) {
      URL.revokeObjectURL(target.url)
    }
    setItems((previous) => previous.filter((item) => item.key !== key))
  }

  function move(key: string, offset: -1 | 1) {
    setItems((previous) => {
      const index = previous.findIndex((item) => item.key === key)
      const target = index + offset
      if (index < 0 || target < 0 || target >= previous.length) return previous
      const next = [...previous]
      ;[next[index], next[target]] = [next[target], next[index]]
      return next
    })
  }

  function retry(key: string) {
    const target = items.find((item) => item.key === key)
    if (!target?.file) return
    setNotice('')
    setItems((previous) =>
      previous.map((item) =>
        item.key === key
          ? { ...item, status: 'uploading', error: undefined }
          : item,
      ),
    )
    void startUpload({ ...target, status: 'uploading', error: undefined })
  }

  function clear() {
    for (const url of objectUrls.current) URL.revokeObjectURL(url)
    objectUrls.current.clear()
    setItems([])
    setNotice('')
  }

  const allReady = items.every((item) => item.status === 'ready')
  const readyIds = items
    .filter((item) => item.status === 'ready' && item.id)
    .map((item) => item.id!)
  return {
    items,
    notice,
    disabled: !allReady,
    allReady,
    readyIds,
    addFiles,
    remove,
    move,
    retry,
    clear,
  }
}

export function ImageDraftsEditor({
  drafts,
  disabled = false,
}: {
  drafts: ImageDraftsController
  disabled?: boolean
}) {
  const inputId = useId()
  const locked = disabled
  return (
    <div className="image-editor">
      {drafts.items.length > 0 && (
        <div className="image-edit-grid">
          {drafts.items.map((item, index) => (
            <figure
              className={`image-edit-tile is-${item.status}`}
              key={item.key}
            >
              {item.url ? (
                <img
                  src={item.url}
                  alt={`已选图片 ${index + 1}`}
                  loading="lazy"
                  decoding="async"
                />
              ) : (
                <span className="image-edit-placeholder">图片预览不可用</span>
              )}
              <div className="image-edit-tools">
                <button
                  type="button"
                  className="icon-btn"
                  aria-label={`图片 ${index + 1} 左移`}
                  title="左移"
                  disabled={locked || index === 0}
                  onClick={() => drafts.move(item.key, -1)}
                >
                  <Icon name="arrow-left" />
                </button>
                <button
                  type="button"
                  className="icon-btn"
                  aria-label={`图片 ${index + 1} 右移`}
                  title="右移"
                  disabled={locked || index === drafts.items.length - 1}
                  onClick={() => drafts.move(item.key, 1)}
                >
                  <Icon name="arrow-right" />
                </button>
                <button
                  type="button"
                  className="icon-btn"
                  aria-label={`移除图片 ${index + 1}`}
                  title="移除"
                  disabled={locked}
                  onClick={() => drafts.remove(item.key)}
                >
                  <Icon name="x" />
                </button>
              </div>
              {item.status === 'uploading' && (
                <span className="image-edit-state" role="status">
                  上传中…
                </span>
              )}
              {item.status === 'failed' && (
                <div className="image-edit-failed">
                  <span>
                    {item.error instanceof ApiError
                      ? item.error.message
                      : '上传失败，请重试。'}
                  </span>
                  <button
                    type="button"
                    className="text-btn"
                    disabled={locked}
                    onClick={() => drafts.retry(item.key)}
                  >
                    重试
                  </button>
                </div>
              )}
            </figure>
          ))}
        </div>
      )}
      <div className="image-picker-row">
        <label
          className={`btn btn--quiet btn--small image-picker${locked ? ' is-disabled' : ''}`}
          htmlFor={inputId}
        >
          <Icon name="plus" />
          添加图片
        </label>
        <input
          id={inputId}
          className="sr-only"
          type="file"
          accept="image/jpeg,image/png"
          multiple
          disabled={locked}
          onChange={(event) => {
            drafts.addFiles(Array.from(event.target.files ?? []))
            event.target.value = ''
          }}
        />
        <span className="image-hint" aria-live="polite">
          {drafts.items.length} / {MAX_POST_IMAGES} 张 · JPEG/PNG，单张不超过 5 MiB
        </span>
      </div>
      {drafts.notice && (
        <p className="image-notice" role="alert">
          {drafts.notice}
        </p>
      )}
    </div>
  )
}
