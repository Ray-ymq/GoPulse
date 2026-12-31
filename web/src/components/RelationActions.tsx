import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { request, StaleSessionError } from '../api/http'
import type { RelationSummary } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { invalidateRelationQueries } from '../features/relations'
import { useFeedback } from '../app/Feedback'
import { Failure, Dialog } from './ui/UI'
import { Icon } from './Icon'

export function RelationActions({ userId }: { userId: string }) {
  const auth = useAuth(),
    navigate = useNavigate(),
    feedback = useFeedback()
  const summary = useQuery({
    queryKey: sessionKey(auth.snapshot.epoch, 'user-relation', userId),
    queryFn: ({ signal }) =>
      request<RelationSummary>(`/users/${userId}/relation`, {
        auth: true,
        signal,
      }),
    enabled: !!auth.user && auth.user.id !== userId,
    retry: false,
    staleTime: 0,
  })
  const [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>(),
    [confirmBlock, setConfirmBlock] = useState(false)

  if (!auth.user || auth.user.id === userId) return null
  const data = summary.data

  async function run(
    action: () => Promise<unknown>,
    message: string,
    after?: () => void,
  ) {
    if (busy) return
    const captured = session.get()
    setBusy(true)
    setError(undefined)
    try {
      await action()
      if (!session.owns(captured)) return
      feedback(message)
      await invalidateRelationQueries(captured.epoch)
      if (session.owns(captured)) after?.()
    } catch (failure) {
      if (!session.owns(captured) || failure instanceof StaleSessionError)
        return
      setError(failure)
    } finally {
      if (session.owns(captured)) setBusy(false)
    }
  }

  async function friendAction() {
    if (!data) return
    if (data.friend_status === 'friends') return
    if (data.friend_status === 'incoming' && data.friend_request_id) {
      await run(
        () =>
          request(`/users/me/friend-requests/${data.friend_request_id}/accept`, {
            method: 'POST',
            auth: true,
          }),
        '已接受好友申请，你们现在互相关注',
      )
      return
    }
    if (data.friend_status === 'outgoing' && data.friend_request_id) {
      await run(
        () =>
          request(`/users/me/friend-requests/${data.friend_request_id}`, {
            method: 'DELETE',
            auth: true,
          }),
        '已撤回好友申请',
      )
      return
    }
    await run(
      () =>
        request(`/users/${userId}/friend-requests`, {
          method: 'POST',
          auth: true,
        }),
      '好友申请已发送',
    )
  }

  async function toggleMute() {
    if (!data) return
    const muted = data.muted
    await run(
      () =>
        request(`/users/${userId}/mute`, {
          method: muted ? 'DELETE' : 'PUT',
          auth: true,
        }),
      muted ? '已取消屏蔽' : '已屏蔽，对方的内容不会再出现在你的信息流中',
    )
  }

  async function block() {
    await run(
      () => request(`/users/${userId}/block`, { method: 'PUT', auth: true }),
      '已拉黑，双方关注与好友关系已解除',
      () => navigate('/relations?tab=blocks'),
    )
  }

  if (summary.isError) {
    // 关系摘要不可用（例如对方已拉黑或账号不可见）时不额外展示操作区，避免打断主页阅读。
    return null
  }
  if (summary.isPending || !data) return null

  const friendLabel =
    data.friend_status === 'friends'
      ? '已是好友'
      : data.friend_status === 'incoming'
        ? '接受好友申请'
        : data.friend_status === 'outgoing'
          ? '撤回好友申请'
          : '加为好友'

  return (
    <div className="relation-actions" aria-label="关系操作">
      {data.mutual && (
        <span className="mutual-badge">
          <Icon name="users" />
          互关好友
        </span>
      )}
      <button
        type="button"
        className={`btn btn--small${data.friend_status === 'incoming' ? ' btn--primary' : ''}`}
        disabled={busy || data.friend_status === 'friends'}
        onClick={() => void friendAction()}
      >
        {friendLabel}
      </button>
      <button
        type="button"
        className={`btn btn--small${data.muted ? ' btn--active' : ''}`}
        aria-pressed={data.muted}
        disabled={busy}
        onClick={() => void toggleMute()}
      >
        {data.muted ? '已屏蔽' : '屏蔽'}
      </button>
      <button
        type="button"
        className="btn btn--small btn--danger-quiet"
        disabled={busy}
        onClick={() => setConfirmBlock(true)}
      >
        拉黑
      </button>
      {!!error && <Failure error={error} />}
      {confirmBlock && (
        <Dialog
          title={`拉黑 @${data.user.username}？`}
          subtitle="拉黑后双方无法互相关注、查看主页或互动，好友分组归属与待处理好友申请也会一并解除。"
          close={() => {
            if (!busy) setConfirmBlock(false)
          }}
          kind="confirm"
        >
          <div className="modal-actions">
            <button
              type="button"
              className="btn btn--quiet"
              disabled={busy}
              onClick={() => setConfirmBlock(false)}
            >
              取消
            </button>
            <button
              type="button"
              className="btn btn--danger"
              disabled={busy}
              onClick={() => void block()}
            >
              {busy ? '正在拉黑…' : '确认拉黑'}
            </button>
          </div>
        </Dialog>
      )}
    </div>
  )
}
