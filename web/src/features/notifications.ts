import { useEffect, useRef } from 'react'
import { useQuery } from '@tanstack/react-query'
import { request } from '../api/http'
import { useAuth } from '../auth/AuthProvider'
import { sessionKey } from '../auth/session'
import { queryClient } from '../app/queryClient'
export function useUnread(poll = true) {
  const failures = useRef(0),
    lastError = useRef(0)
  const auth = useAuth(),
    key = sessionKey(auth.snapshot.epoch, 'unread-count')
  const query = useQuery({
    queryKey: key,
    queryFn: ({ signal }) =>
      request<{ unread_count: number }>('/notifications/unread-count', {
        signal,
        auth: true,
      }),
    enabled: !!auth.user,
    refetchInterval: (query) => {
      if (query.state.errorUpdatedAt > lastError.current) {
        failures.current++
        lastError.current = query.state.errorUpdatedAt
      }
      if (query.state.dataUpdatedAt > query.state.errorUpdatedAt)
        failures.current = 0
      return !poll || document.visibilityState === 'hidden'
        ? false
        : Math.min(300000, 30000 * 2 ** Math.min(failures.current, 4))
    },
    refetchIntervalInBackground: false,
    retry: false,
  })
  useEffect(() => {
    if (!poll) return
    const key = sessionKey(auth.snapshot.epoch, 'unread-count')
    const refresh = () => {
      if (
        auth.user &&
        document.visibilityState !== 'hidden' &&
        Date.now() - (queryClient.getQueryState(key)?.dataUpdatedAt ?? 0) >
          10000
      )
        void queryClient.invalidateQueries({ queryKey: key })
    }
    window.addEventListener('focus', refresh)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      window.removeEventListener('focus', refresh)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [auth.user, auth.snapshot.epoch, poll])
  return query
}
