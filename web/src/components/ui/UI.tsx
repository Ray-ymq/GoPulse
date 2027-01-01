import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ApiError } from '../../api/http'
import type { Author } from '../../api/types'
import { Icon } from '../Icon'

const AVATAR_VARIANTS = ['clay', 'pine', 'indigo', 'coffee', 'olive', 'ink'] as const

export function Avatar({
  user,
  size,
  me = false,
}: {
  user: Author
  size?: 'sm' | 'md' | 'lg'
  me?: boolean
}) {
  const [failedUrl, setFailedUrl] = useState('')
  const hash = Array.from(user.id).reduce(
    (sum, char) => sum + char.charCodeAt(0),
    0,
  )
  const variant = me ? 'me' : AVATAR_VARIANTS[hash % AVATAR_VARIANTS.length]
  const name = user.nickname || user.username
  return (
    <span
      className={[
        'av',
        `av--${variant}`,
        size === 'sm' ? 'av--sm' : size === 'md' ? 'av--md' : size === 'lg' ? 'av--lg' : '',
      ]
        .filter(Boolean)
        .join(' ')}
      aria-hidden="true"
    >
      {user.avatar_url && failedUrl !== user.avatar_url ? (
        <img
          src={user.avatar_url}
          alt=""
          loading="lazy"
          referrerPolicy="no-referrer"
          onError={() => setFailedUrl(user.avatar_url)}
        />
      ) : (
        Array.from(name)[0] ?? '?'
      )}
    </span>
  )
}

export function Failure({
  error,
  retry,
}: {
  error: unknown
  retry?: () => void
}) {
  return (
    <div role="alert" className="failure">
      <p>
        {error instanceof ApiError
          ? error.message
          : '暂时无法完成请求，请重试。'}
      </p>
      {error instanceof ApiError && error.requestId && (
        <label>
          请求 ID
          <input
            aria-label="请求 ID，可选中复制"
            readOnly
            value={error.requestId}
            onFocus={(event) => event.target.select()}
          />
        </label>
      )}
      {retry && (
        <button type="button" className="btn btn--quiet btn--small" onClick={retry}>
          重试
        </button>
      )}
    </div>
  )
}

export function Skeleton() {
  return (
    <div aria-label="正在加载" role="status" className="loading-skeleton">
      <span />
      <span />
      <span />
    </div>
  )
}

export function Dialog({
  title,
  subtitle,
  children,
  close,
  kind = 'confirm',
}: {
  title: string
  subtitle?: string
  children: ReactNode
  close: () => void
  kind?: 'compose' | 'confirm'
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const closeRef = useRef(close)
  useEffect(() => {
    closeRef.current = close
  }, [close])
  useEffect(() => {
    const previous = document.activeElement as HTMLElement | null
    const dialog = ref.current!
    dialog.showModal()
    const cancel = (event: Event) => {
      event.preventDefault()
      closeRef.current()
    }
    const trapFocus = (event: KeyboardEvent) => {
      if (event.key !== 'Tab') return
      const nodes = Array.from(
        dialog.querySelectorAll<HTMLElement>(
          'button:not(:disabled), a[href], input:not(:disabled), textarea:not(:disabled), [tabindex="0"]',
        ),
      ).filter((node) => node.getClientRects().length > 0)
      const first = nodes[0],
        last = nodes.at(-1)
      if (!first || !last) {
        event.preventDefault()
        dialog.focus()
        return
      }
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault()
        last.focus()
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault()
        first.focus()
      }
    }
    dialog.addEventListener('keydown', trapFocus)
    dialog.addEventListener('cancel', cancel)
    return () => {
      dialog.removeEventListener('keydown', trapFocus)
      dialog.removeEventListener('cancel', cancel)
      if (dialog.open) dialog.close()
      previous?.focus()
    }
  }, [])
  return (
    <dialog
      ref={ref}
      className={kind === 'compose' ? 'compose-dialog' : 'confirm-dialog'}
      aria-labelledby="dialog-title"
    >
      <div className="modal-head">
        <div>
          <h2 className="modal-title" id="dialog-title">
            {title}
          </h2>
          {subtitle && <p className="modal-sub">{subtitle}</p>}
        </div>
        <button
          type="button"
          className="icon-btn"
          aria-label={
            kind === 'compose' ? '关闭发帖弹层' : '关闭确认对话框'
          }
          onClick={close}
        >
          <Icon name="x" />
        </button>
      </div>
      {children}
    </dialog>
  )
}
