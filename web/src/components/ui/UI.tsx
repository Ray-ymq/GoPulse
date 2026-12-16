import { cx } from '../../styles/classes'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ApiError } from '../../api/http'
import type { Author } from '../../api/types'
export function Avatar({ user }: { user: Author }) {
  const [failedUrl, setFailedUrl] = useState('')
  return (
    <span
      className={cx(
        `gp-avatar gp-avatar-${Array.from(user.id).reduce((sum, char) => sum + char.charCodeAt(0), 0) % 3}`,
      )}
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
        (user.nickname || user.username).slice(0, 1)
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
    <div role="alert" className={cx('gp-error')}>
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
      {retry && <button onClick={retry}>重试</button>}
    </div>
  )
}
export function Skeleton() {
  return (
    <div aria-label="正在加载" role="status" className={cx('gp-skeleton')}>
      <span />
      <span />
      <span />
    </div>
  )
}
export function Dialog({
  title,
  children,
  close,
}: {
  title: string
  children: ReactNode
  close: () => void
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
      dialog.close()
      previous?.focus()
    }
  }, [])
  return (
    <dialog
      ref={ref}
      className={cx('gp-dialog')}
      aria-labelledby="dialog-title"
    >
      <header>
        <h2 id="dialog-title">{title}</h2>
        <button aria-label="关闭对话框" onClick={close}>
          关闭
        </button>
      </header>
      {children}
    </dialog>
  )
}
