export interface Credentials {
  accessToken: string
  expiresAt: number
}
export interface Session extends Partial<Credentials> {
  epoch: number
  reason?: string
}
const key = 'gopulse.auth.v1'
let current: Session = { epoch: 0 }
const listeners = new Set<() => void>()
export const session = {
  get: () => current,
  owns: (snapshot: Session) =>
    snapshot.epoch === current.epoch &&
    snapshot.accessToken === current.accessToken,
  subscribe: (listener: () => void) => {
    listeners.add(listener)
    return () => {
      listeners.delete(listener)
    }
  },
  replace(
    credentials?: Credentials,
    persist = true,
    reason = credentials ? 'login' : 'logout',
  ) {
    current = { ...credentials, epoch: current.epoch + 1, reason }
    if (persist) {
      try {
        if (credentials) localStorage.setItem(key, JSON.stringify(credentials))
        else localStorage.removeItem(key)
      } catch {
        /* 内存会话仍然可用。 */
      }
    }
    listeners.forEach((listener) => listener())
  },
}
export function readCredentials(): Credentials | undefined {
  try {
    const value = JSON.parse(localStorage.getItem(key) ?? 'null')
    if (
      value &&
      typeof value.accessToken === 'string' &&
      value.accessToken &&
      Number.isFinite(value.expiresAt) &&
      value.expiresAt > Date.now()
    )
      return { accessToken: value.accessToken, expiresAt: value.expiresAt }
    localStorage.removeItem(key)
  } catch {
    /* 无效存储按游客处理。 */
  }
}
export function synchronizeSession() {
  const next = readCredentials()
  if (next?.accessToken !== session.get().accessToken)
    session.replace(next, false, 'sync')
}
export const storageKey = key
export const sessionKey = (epoch: number, ...parts: string[]) =>
  ['session', epoch, ...parts] as const
