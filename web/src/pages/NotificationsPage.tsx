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
import { Icon } from '../components/Icon'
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

function notificationText(type: Notification['type']) {
  return type === 1
    ? '赞了你的帖子'
    : type === 2
      ? '评论了你的帖子'
      : type === 3
        ? '关注了你'
        : type === 4
          ? '回复了你的评论'
          : '赞了你的评论'
}

function notificationTypeName(type: Notification['type']) {
  return type === 1
    ? '点赞'
    : type === 2
      ? '评论'
      : type === 3
        ? '关注'
        : type === 4
          ? '回复'
          : '评论点赞'
}

function notificationKind(type: Notification['type']) {
  return type === 1
    ? 'like'
    : type === 2
      ? 'comment'
      : type === 3
        ? 'follow'
        : type === 4
          ? 'reply'
          : 'comment-like'
}

function notificationIcon(type: Notification['type']) {
  return type === 1
    ? 'heart'
    : type === 2 || type === 4
      ? 'message'
      : type === 3
        ? 'user-plus'
        : 'heart'
}

function notificationHref(item: Notification) {
  if (item.type === 3) return `/users/${item.actor.id}`
  if (item.type === 4 || item.type === 5) {
    if (!item.post_id) return `/users/${item.actor.id}`
    const hash = item.comment_id ? `#comment-${item.comment_id}` : ''
    return item.root_id
      ? `/posts/${item.post_id}?root=${item.root_id}${hash}`
      : `/posts/${item.post_id}${hash}`
  }
  return item.post_id
    ? `/posts/${item.post_id}${item.comment_id ? `#comment-${item.comment_id}` : ''}`
    : `/users/${item.actor.id}`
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
  const groups: { label: string; items: Notification[] }[] = []
  for (const item of items) {
    const label = notificationDay(item.created_at)
    const last = groups.at(-1)
    if (last?.label === label) last.items.push(item)
    else groups.push({ label, items: [item] })
  }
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
  const unreadCount = unread.data?.unread_count
  return (
    <div className="page-wrap page-wrap--narrow notification-page">
      <header className="page-head">
        <div>
          <p className="kicker">INBOX · NO. 04</p>
          <h1 tabIndex={-1}>通知</h1>
          <p className="page-desc">有人对你的文字产生了回应。</p>
        </div>
        <div className="page-head-actions">
          <span
            className={`notice-summary${unreadCount ? '' : ' is-zero'}`}
          >
            {unread.data
              ? `${unread.data.unread_count} 条未读`
              : '未读数暂不可用'}
          </span>
          <button
            type="button"
            className="btn btn--quiet"
            disabled={busy || query.isFetching}
            onClick={() => void synchronize()}
          >
            <Icon name="refresh" />
            刷新
          </button>
          <button
            type="button"
            className="btn"
            disabled={busy || !unreadCount}
            onClick={() => setConfirm(true)}
          >
            <Icon name="check" />
            全部标为已读
          </button>
        </div>
      </header>
      {unsynced && (
        <p role="status" className="unsynced-note">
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
        <div className="empty-state">还没有通知。</div>
      )}
      {groups.map((group) => (
        <Fragment key={group.label}>
          <h2 className="group-label">{group.label}</h2>
          <div className="notice-list">
            {group.items.map((item) => {
              const text = notificationText(item.type)
              const href = notificationHref(item)
              const content = (
                <>
                  <span className="notice-avatar-wrap">
                    <Avatar user={item.actor} />
                    <span
                      className={`notice-type notice-type--${notificationKind(item.type)}`}
                      aria-hidden="true"
                    >
                      <Icon name={notificationIcon(item.type)} />
                    </span>
                  </span>
                  <span className="notice-copy">
                    <span className="notice-title">
                      <strong>{item.actor.nickname}</strong>{' '}
                      <span>{text}</span>
                    </span>
                    <span
                      className="notice-meta"
                      style={{ display: 'block' }}
                    >
                      <time
                        dateTime={item.created_at}
                        title={exactTime(item.created_at)}
                      >
                        {time(item.created_at)}
                      </time>
                    </span>
                  </span>
                  {!item.is_read && (
                    <>
                      <span className="unread-dot" aria-hidden="true" />
                      <span className="sr-only unread-a11y">未读</span>
                    </>
                  )}
                </>
              )
              return (
                <article
                  key={item.id}
                  className={`notice-item${item.is_read ? '' : ' is-unread'}`}
                >
                  <Link
                    className="notice-main"
                    to={href}
                    onClick={() => {
                      if (!item.is_read) void read(item.id)
                    }}
                  >
                    {content}
                  </Link>
                  {!item.is_read && (
                    <button
                      type="button"
                      className="notice-read"
                      disabled={busy}
                      aria-label={`将${item.actor.nickname}的${notificationTypeName(item.type)}通知标为已读`}
                      title="标为已读"
                      onClick={() => void read(item.id)}
                    >
                      <Icon name="check" />
                    </button>
                  )}
                </article>
              )
            })}
          </div>
        </Fragment>
      ))}
      {query.hasNextPage ? (
        <button
          type="button"
          className="load-more"
          disabled={query.isFetching || busy}
          onClick={() => void query.fetchNextPage()}
        >
          {query.isFetchingNextPage ? '正在加载…' : '加载更多'}
        </button>
      ) : (
        items.length > 0 && <p className="list-end">已经到底了</p>
      )}
      {confirm && (
        <Dialog
          title="全部标为已读？"
          close={() => {
            if (!busy) setConfirm(false)
          }}
          kind="confirm"
        >
          <p className="confirm-text">
            当前已知有 {unreadCount ?? 0}{' '}
            条未读通知。服务端执行前新到的通知也可能被标为已读。
          </p>
          <div className="modal-actions">
            <button
              type="button"
              className="btn btn--quiet"
              disabled={busy}
              onClick={() => setConfirm(false)}
            >
              取消
            </button>
            <button
              type="button"
              className="btn btn--primary"
              disabled={busy}
              onClick={() => void read()}
            >
              {busy ? '正在处理…' : '确认全部标为已读'}
            </button>
          </div>
        </Dialog>
      )}
    </div>
  )
}
