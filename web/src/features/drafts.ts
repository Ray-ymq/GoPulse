import { useEffect, useRef, useState } from 'react'
import { session } from '../auth/session'
import { useAuth } from '../auth/AuthProvider'
interface Draft {
  userId: string
  content: string
  uncertain: boolean
}
const draftKey = 'gopulse.drafts.v1'
function read(): Record<string, Draft> {
  try {
    const value: unknown = JSON.parse(sessionStorage.getItem(draftKey) ?? '{}')
    if (!value || typeof value !== 'object' || Array.isArray(value)) return {}
    return Object.fromEntries(
      Object.entries(value).filter(
        ([, draft]) =>
          draft &&
          typeof draft.userId === 'string' &&
          typeof draft.content === 'string' &&
          typeof draft.uncertain === 'boolean',
      ),
    )
  } catch {
    return {}
  }
}
export function clearDrafts() {
  try {
    sessionStorage.removeItem(draftKey)
  } catch {
    /* 存储可能不可用。 */
  }
}
export function useDraft(name: string, { persist = false } = {}) {
  const auth = useAuth()
  const [initial] = useState(() => {
    const saved = read()[name]
    return saved?.userId === auth.user?.id ? saved : undefined
  })
  const [content, setContent] = useState(initial?.content ?? ''),
    [uncertain, setUncertain] = useState(initial?.uncertain ?? false),
    [busy, setBusy] = useState(false)
  const submitting = useRef(false)
  useEffect(() => {
    if (!persist || !auth.user || !session.owns(auth.snapshot)) return
    try {
      const drafts = read()
      if (content || uncertain || busy)
        drafts[name] = {
          userId: auth.user.id,
          content,
          uncertain: uncertain || busy,
        }
      else delete drafts[name]
      sessionStorage.setItem(draftKey, JSON.stringify(drafts))
    } catch {
      /* 存储可能不可用。 */
    }
  }, [persist, name, auth.user, auth.snapshot, content, uncertain, busy])
  useEffect(() => {
    if (!auth.user) return
    const captured = session.get(),
      userId = auth.user.id
    return session.subscribe(() => {
      const next = session.get()
      if (session.owns(captured)) return
      try {
        if (next.reason === 'expired' || next.reason === 'unauthorized') {
          const drafts = read()
          drafts[name] = {
            userId,
            content,
            uncertain: uncertain || submitting.current,
          }
          sessionStorage.setItem(draftKey, JSON.stringify(drafts))
        } else if (next.reason === 'logout' || next.reason === 'sync')
          clearDrafts()
      } catch {
        /* 存储失败不影响会话清理。 */
      }
    })
  }, [name, auth.user, auth.snapshot.epoch, content, uncertain])
  function startSubmission() {
    if (submitting.current) return false
    submitting.current = true
    setBusy(true)
    return true
  }
  function finishSubmission() {
    submitting.current = false
    setBusy(false)
  }
  function clear() {
    setContent('')
    setUncertain(false)
    try {
      const drafts = read()
      delete drafts[name]
      sessionStorage.setItem(draftKey, JSON.stringify(drafts))
    } catch {
      /* 存储可能不可用。 */
    }
  }
  return {
    content,
    setContent,
    uncertain,
    setUncertain,
    busy,
    startSubmission,
    finishSubmission,
    clear,
  }
}
