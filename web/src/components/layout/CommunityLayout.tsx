import { cx } from '../../styles/classes'
import { Suspense, useEffect, useState } from 'react'
import {
  Link,
  NavLink,
  Outlet,
  useLocation,
  useNavigate,
  useSearchParams,
} from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { useAuth } from '../../auth/AuthProvider'
import { useUnread } from '../../features/notifications'
import { Compose } from '../../features/Compose'
import { Avatar, Failure, Skeleton } from '../ui/UI'
import { request } from '../../api/http'
import type { Post } from '../../api/types'
export default function CommunityLayout() {
  const auth = useAuth(),
    unread = useUnread(),
    location = useLocation(),
    navigate = useNavigate(),
    [params, setParams] = useSearchParams()
  const [wide, setWide] = useState(
    () => matchMedia('(min-width: 1180px)').matches,
  )
  const detail = location.pathname.startsWith('/posts/')
  useEffect(() => {
    const media = matchMedia('(min-width: 1180px)')
    const change = () => setWide(media.matches)
    media.addEventListener('change', change)
    return () => media.removeEventListener('change', change)
  }, [])
  useEffect(() => {
    if (
      params.get('compose') === '1' &&
      !auth.snapshot.accessToken &&
      !auth.checking
    )
      navigate(
        `/login?next=${encodeURIComponent(location.pathname + location.search)}`,
        { replace: true },
      )
  }, [
    params,
    auth.snapshot.accessToken,
    auth.checking,
    location.pathname,
    location.search,
    navigate,
  ])
  function compose() {
    const next = new URLSearchParams(params)
    next.set('compose', '1')
    if (!auth.user)
      navigate(
        `/login?next=${encodeURIComponent(location.pathname + '?' + next.toString())}`,
      )
    else setParams(next)
  }
  const nav = (
    <>
      <NavLink to="/feed">
        ◫ <span>关注</span>
      </NavLink>
      <NavLink to="/hot">
        ↗ <span>热榜</span>
      </NavLink>
      <button
        className={cx('gp-mobile-compose')}
        aria-label="发帖"
        onClick={compose}
      >
        ＋
      </button>
      <NavLink
        to="/notifications"
        aria-label={`通知${auth.user && unread.data ? `，${unread.data.unread_count} 条未读` : ''}`}
      >
        ♧ <span>通知</span>
        {auth.user && !!unread.data?.unread_count && (
          <b className={cx('gp-badge')}>
            {unread.data.unread_count > 99 ? '99+' : unread.data.unread_count}
          </b>
        )}
      </NavLink>
      <NavLink to="/settings/profile">
        ◎ <span>我的</span>
      </NavLink>
    </>
  )
  return (
    <div className={cx(`gp-app ${detail ? 'gp-reading' : ''}`)}>
      <a className={cx('gp-skip')} href="#main">
        跳到主要内容
      </a>
      <aside className={cx('gp-sidebar')}>
        <Link to="/hot" className={cx('gp-brand')}>
          <img src="/favicon.svg" alt="" width={40} height={40} /> GoPulse
        </Link>
        <nav aria-label="主导航">{nav}</nav>
        <button className={cx('gp-primary gp-wide')} onClick={compose}>
          ＋ 发帖
        </button>
        <div className={cx('gp-sidebar-user')}>
          {auth.checking ? (
            <Skeleton />
          ) : auth.user ? (
            <Link to="/settings/profile">
              <Avatar user={auth.user} />
              <span>
                <strong>{auth.user.nickname}</strong>
                <br />@{auth.user.username}
              </span>
            </Link>
          ) : (
            <Link
              to={`/login?next=${encodeURIComponent(location.pathname + location.search)}`}
            >
              登录 / 注册 →
            </Link>
          )}
        </div>
      </aside>
      <header className={cx('gp-mobile-header')}>
        <Link to="/hot" className={cx('gp-brand')}>
          <img src="/favicon.svg" alt="" width={36} height={36} /> GoPulse
        </Link>
        <span>轻社区</span>
      </header>
      <main id="main" className={cx('gp-main')} tabIndex={-1}>
        {auth.error && (
          <Failure error={auth.error} retry={() => void auth.retry()} />
        )}
        <Suspense fallback={<Skeleton />}>
          <Outlet />
        </Suspense>
      </main>
      {wide && location.pathname === '/feed' && <RightRail />}
      {!detail && (
        <nav className={cx('gp-mobile-nav')} aria-label="手机导航">
          {nav}
        </nav>
      )}
      <Compose />
    </div>
  )
}
function RightRail() {
  const auth = useAuth()
  const hot = useQuery({
    queryKey: ['hot'],
    queryFn: ({ signal }) =>
      request<{
        items: Post[]
      }>('/hot', { signal }),
    retry: false,
  })
  return (
    <aside className={cx('gp-right')}>
      <section className={cx('gp-card')}>
        <p className={cx('gp-eyebrow')}>我的资料</p>
        {auth.user && (
          <>
            <Avatar user={auth.user} />
            <h2>{auth.user.nickname}</h2>
            <p>{auth.user.bio || '在这里记录与分享。'}</p>
            <Link to="/settings/profile">编辑资料 →</Link>
          </>
        )}
      </section>
      <section className={cx('gp-card')}>
        <h2>热榜 Top 5</h2>
        {hot.isPending && <Skeleton />}
        {hot.isError && (
          <Failure error={hot.error} retry={() => void hot.refetch()} />
        )}
        {hot.data?.items.length === 0 && <p>暂时没有上榜的内容。</p>}
        {hot.data?.items.slice(0, 5).map((post, index) => (
          <Link
            className={cx('gp-mini-post')}
            key={post.id}
            to={`/posts/${post.id}`}
          >
            <b>{String(index + 1).padStart(2, '0')}</b>
            <span>{post.content}</span>
          </Link>
        ))}
        <Link to="/hot">查看热榜 →</Link>
      </section>
      <footer>
        <Link to="/about">关于</Link> · <Link to="/status">服务状态</Link>
        <p>GoPulse · 与想法相遇</p>
      </footer>
    </aside>
  )
}
