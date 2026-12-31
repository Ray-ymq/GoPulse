import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { request, StaleSessionError } from '../api/http'
import type { FollowState } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { queryClient } from '../app/queryClient'
import { invalidateRelationQueries } from '../features/relations'
import { Failure } from './ui/UI'
import { Icon } from './Icon'

const emptyState: FollowState = {
  following: false,
  followed_by: false,
  mutual: false,
}

export function FollowButton({ userId }: { userId: string }) {
  const auth = useAuth(),
    key = sessionKey(auth.snapshot.epoch, 'follow', userId)
  const state = useQuery({
    queryKey: key,
    queryFn: ({ signal }) =>
      request<FollowState>(`/users/${userId}/follow`, {
        auth: true,
        signal,
      }),
    enabled: !!auth.user,
    staleTime: 0,
    retry: false,
  })
  const [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>()
  if (!auth.user) return null
  async function toggle() {
    if (busy || !state.data || !auth.user) return
    const captured = session.get(),
      following = state.data.following
    setBusy(true)
    setError(undefined)
    await queryClient.cancelQueries({ queryKey: key, exact: true })
    const old = queryClient.getQueryData<FollowState>(key)
    queryClient.setQueryData<FollowState>(key, {
      ...(old ?? emptyState),
      following: !following,
      mutual: false,
    })
    try {
      const result = await request<FollowState>(`/users/${userId}/follow`, {
        method: following ? 'DELETE' : 'PUT',
        auth: true,
      })
      if (!session.owns(captured)) return
      queryClient.setQueryData<FollowState>(key, result)
      await invalidateRelationQueries(captured.epoch)
    } catch (failure) {
      if (!session.owns(captured) || failure instanceof StaleSessionError)
        return
      queryClient.setQueryData<FollowState>(key, old ?? emptyState)
      setError(failure)
    } finally {
      if (session.owns(captured)) setBusy(false)
    }
  }
  const following = state.data?.following ?? false,
    mutual = state.data?.mutual ?? false
  return (
    <>
      <button
        type="button"
        className={`follow-btn${following ? ' is-following' : ''}${mutual ? ' is-mutual' : ''}`}
        disabled={busy || state.isPending || state.isError}
        aria-pressed={following}
        onClick={() => void toggle()}
      >
        {state.isPending ? (
          '读取关注状态…'
        ) : (
          <>
            <Icon name={mutual ? 'users' : following ? 'check' : 'plus'} />
            {mutual ? '互相关注' : following ? '已关注' : '关注'}
          </>
        )}
      </button>
      {state.isError && (
        <Failure error={state.error} retry={() => void state.refetch()} />
      )}
      {!!error && <Failure error={error} />}
    </>
  )
}
