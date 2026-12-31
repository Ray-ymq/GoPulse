/* eslint-disable react/only-export-components -- 路由或 Context 模块同时导出配套接口。 */
import {
  createContext,
  useContext,
  useEffect,
  useSyncExternalStore,
  type ReactNode,
} from 'react'
import { useQuery } from '@tanstack/react-query'
import { request } from '../api/http'
import type { Login, User } from '../api/types'
import { queryClient } from '../app/queryClient'
import {
  readCredentials,
  session,
  sessionKey,
  storageKey,
  synchronizeSession,
} from './session'

session.replace(readCredentials(), false)
const AuthContext = createContext<ReturnType<typeof useAuthState> | null>(null)
function useAuthState() {
  const snapshot = useSyncExternalStore(session.subscribe, session.get)
  const me = useQuery({
    queryKey: sessionKey(snapshot.epoch, 'me'),
    queryFn: ({ signal }) => request<User>('/users/me', { auth: true, signal }),
    enabled: !!snapshot.accessToken,
    retry: false,
  })
  return {
    snapshot,
    user: snapshot.accessToken ? me.data : undefined,
    checking: !!snapshot.accessToken && me.isPending,
    error: snapshot.accessToken ? me.error : null,
    retry: me.refetch,
  }
}
export function AuthProvider({ children }: { children: ReactNode }) {
  const state = useAuthState()
  useEffect(() => {
    const onStorage = (event: StorageEvent) => {
      if (event.key === storageKey || event.key === null) synchronizeSession()
    }
    window.addEventListener('storage', onStorage)
    return () => window.removeEventListener('storage', onStorage)
  }, [])
  useEffect(
    () =>
      session.subscribe(() => {
        const epoch = session.get().epoch
        void queryClient.cancelQueries({
          predicate: (query) =>
            query.queryKey[0] === 'session' && query.queryKey[1] !== epoch,
        })
        queryClient.removeQueries({
          predicate: (query) =>
            query.queryKey[0] === 'session' && query.queryKey[1] !== epoch,
        })
        // 公开读接口会按当前登录态过滤拉黑/屏蔽内容并返回关系标识，切换账号后需重新获取。
        void queryClient.invalidateQueries({
          predicate: (query) => query.queryKey[0] !== 'session',
        })
      }),
    [],
  )
  useEffect(() => {
    if (!state.snapshot.expiresAt) return
    const captured = state.snapshot
    const expire = () => {
      if (session.owns(captured)) session.replace(undefined, true, 'expired')
    }
    const timer = window.setTimeout(
      expire,
      Math.min(2147483647, Math.max(0, captured.expiresAt! - Date.now())),
    )
    const check = () => {
      if (captured.expiresAt! <= Date.now()) expire()
    }
    window.addEventListener('focus', check)
    document.addEventListener('visibilitychange', check)
    return () => {
      clearTimeout(timer)
      window.removeEventListener('focus', check)
      document.removeEventListener('visibilitychange', check)
    }
  }, [state.snapshot])
  return <AuthContext.Provider value={state}>{children}</AuthContext.Provider>
}
export function useAuth() {
  const value = useContext(AuthContext)
  if (!value) throw new Error('缺少 AuthProvider。')
  return value
}
export function acceptLogin(data: Login) {
  try {
    const drafts = JSON.parse(
      sessionStorage.getItem('gopulse.drafts.v1') ?? '{}',
    ) as Record<string, { userId: string }>
    if (Object.values(drafts).some((draft) => draft.userId !== data.user.id))
      sessionStorage.removeItem('gopulse.drafts.v1')
  } catch {
    /* 无效草稿不参与恢复。 */
  }

  session.replace({
    accessToken: data.access_token,
    expiresAt: Date.now() + data.expires_in * 1000,
  })
  queryClient.setQueryData(sessionKey(session.get().epoch, 'me'), data.user)
}
