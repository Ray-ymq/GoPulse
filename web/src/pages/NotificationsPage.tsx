import { cx } from '../styles/classes'
import { Fragment, useState } from 'react'
import { Link } from 'react-router-dom'
import type { InfiniteData } from '@tanstack/react-query'
import type { Notification, Page } from '../api/types'
import { request, StaleSessionError } from '../api/http'
import { useAuth } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { queryClient } from '../app/queryClient'
import { useUnread } from '../features/notifications'
import { resetPages, usePages } from '../features/posts'
import { Avatar, Dialog, Failure, Skeleton } from '../components/ui/UI'
import { exactTime, time, unique } from '../lib/utils'
function notificationDay(value: string) {
  const date = new Date(value),
    today = new Date(),
    yesterday = new Date()
  yesterday.setDate(today.getDate() - 1)
  return date.toDateString() === today.toDateString()
    ? '今天'
    : date.toDateString() === yesterday.toDateString()
      ? '昨天'
      : '更早 · ' + date.toLocaleDateString('zh-CN')
}
export default function NotificationsPage() {
  const auth = useAuth(),
    key = sessionKey(auth.snapshot.epoch, 'notifications'),
    countKey = sessionKey(auth.snapshot.epoch, 'unread-count')
  const query = usePages<Notification>(key, '/notifications', true),
    unread = useUnread(false)
  const [confirm, setConfirm] = useState(false),
    [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>(),
    [unsynced, setUnsynced] = useState(false)
  const items = unique(query.data?.pages.flatMap((page) => page.items) ?? [])
  async function synchronize() {
    const captured = session.get()
    setUnsynced(true)
    await resetPages(key)
    if (!session.owns(captured)) return
    await queryClient.invalidateQueries({ queryKey: countKey, exact: true })
    if (
      session.owns(captured) &&
      !queryClient.getQueryState(key)?.error &&
      !queryClient.getQueryState(countKey)?.error
    )
      setUnsynced(false)
  }
  async function read(id?: string) {
    if (busy) return
    const captured = session.get()
    setBusy(true)
    setError(undefined)
    await Promise.all([
      queryClient.cancelQueries({ queryKey: key }),
      queryClient.cancelQueries({ queryKey: countKey }),
    ])
    const old = queryClient.getQueryData<InfiniteData<Page<Notification>>>(key)
    if (id)
      queryClient.setQueryData<InfiniteData<Page<Notification>>>(key, (data) =>
        data
          ? {
              ...data,
              pages: data.pages.map((page) => ({
                ...page,
                items: page.items.map((item) =>
                  item.id === id ? { ...item, is_read: true } : item,
                ),
              })),
            }
          : data,
      )
    try {
      await request(
        id ? `/notifications/${id}/read` : '/notifications/read-all',
        { method: 'POST', auth: true },
      )
      if (!session.owns(captured)) return
      setConfirm(false)
      await synchronize()
    } catch (failure) {
      if (!session.owns(captured) || failure instanceof StaleSessionError)
        return
      if (id) queryClient.setQueryData(key, old)
      setError(failure)
      await synchronize()
    } finally {
      if (session.owns(captured)) setBusy(false)
    }
  }
  return (
    <>
      <div className={cx('gp-page-heading')}>
        <div>
          <p className={cx('gp-eyebrow')}>与你有关</p>
          <h1 tabIndex={-1}>通知</h1>
          <p>
            {unread.data
              ? `${unread.data.unread_count} 条未读`
              : '未读数暂不可用'}
          </p>
        </div>
        <button
          disabled={busy || !unread.data?.unread_count}
          onClick={() => setConfirm(true)}
        >
          全部标为已读
        </button>
      </div>
      <button
        disabled={busy || query.isFetching}
        onClick={() => void synchronize()}
      >
        刷新
      </button>
      {unsynced && (
        <p role="status">
          通知状态待同步，当前内容可能仍是旧状态。请刷新确认。
        </p>
      )}
      {!!error && <Failure error={error} />}
      {query.isPending && <Skeleton />}
      {query.isError && (
        <Failure
          error={query.error}
          retry={() =>
            void (query.isFetchNextPageError
              ? query.fetchNextPage()
              : query.refetch())
          }
        />
      )}
      {!query.isPending && !query.isError && !items.length && (
        <div className={cx('gp-card gp-empty')}>还没有通知。</div>
      )}
      {items.map((item, index) => (
        <Fragment key={item.id}>
          {(index === 0 ||
            new Date(items[index - 1].created_at).toDateString() !==
              new Date(item.created_at).toDateString()) && (
            <h2 className={cx('gp-date-group')}>
              {notificationDay(item.created_at)}
            </h2>
          )}
          <article
            key={item.id}
            className={cx(
              `gp-card gp-notification ${item.is_read ? '' : 'gp-unread'}`,
            )}
          >
            <header>
              <Avatar user={item.actor} />
              <div>
                <strong>{item.actor.nickname}</strong>
                <p>
                  {item.type === 1
                    ? '赞了你的帖子'
                    : item.type === 2
                      ? '评论了你的帖子'
                      : '关注了你'}
                </p>
                <time title={exactTime(item.created_at)}>
                  {time(item.created_at)}
                </time>
                {!item.is_read && (
                  <span className={cx('gp-unread-label')}> ● 未读</span>
                )}
              </div>
            </header>
            <div className={cx('gp-actions')}>
              {item.type === 3 && (
                <Link
                  to={`/users/${item.actor.id}`}
                  onClick={() => {
                    if (!item.is_read) void read(item.id)
                  }}
                >
                  查看主页 →
                </Link>
              )}
              {item.post_id && (
                <Link
                  to={`/posts/${item.post_id}${item.comment_id ? `#comment-${item.comment_id}` : ''}`}
                  onClick={() => {
                    if (!item.is_read) void read(item.id)
                  }}
                >
                  查看帖子 →
                </Link>
              )}
              {!item.is_read && (
                <button disabled={busy} onClick={() => void read(item.id)}>
                  标为已读
                </button>
              )}
            </div>
          </article>
        </Fragment>
      ))}
      {query.hasNextPage ? (
        <button
          className={cx('gp-load')}
          disabled={query.isFetching || busy}
          onClick={() => void query.fetchNextPage()}
        >
          加载更多
        </button>
      ) : (
        items.length > 0 && <p className={cx('gp-empty')}>没有更多了</p>
      )}
      {confirm && (
        <Dialog
          title="全部标为已读"
          close={() => {
            if (!busy) setConfirm(false)
          }}
        >
          <p>
            当前已知有 {unread.data?.unread_count ?? 0}{' '}
            条未读通知。服务端执行前新到的通知也可能被标为已读。
          </p>
          <button disabled={busy} onClick={() => setConfirm(false)}>
            取消
          </button>
          <button
            className={cx('gp-primary')}
            disabled={busy}
            onClick={() => void read()}
          >
            {busy ? '正在处理…' : '确认全部标为已读'}
          </button>
        </Dialog>
      )}
    </>
  )
}
