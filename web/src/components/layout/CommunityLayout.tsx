import { Suspense, useEffect, useLayoutEffect, useRef, useState } from 'react'
import {
  Link,
  NavLink,
  Outlet,
  useLocation,
  useNavigate,
  useSearchParams,
} from 'react-router-dom'
import { useAuth } from '../../auth/AuthProvider'
import { useUnread } from '../../features/notifications'
import { Compose } from '../../features/Compose'
import { useComposeOpen } from '../../features/compose'
import { useFeedback } from '../../app/Feedback'
import { Avatar, Failure, Skeleton } from '../ui/UI'
import { BrandMark, Icon, IconSprite } from '../Icon'

function useMobileDevice() {
  const [mobile, setMobile] = useState(
    () =>
      typeof matchMedia !== 'undefined' &&
      matchMedia('(max-width: 760px)').matches,
  )
  useEffect(() => {
    const media = matchMedia('(max-width: 760px)')
    const change = () => setMobile(media.matches)
    change()
    media.addEventListener('change', change)
    return () => media.removeEventListener('change', change)
  }, [])
  return mobile
}

export default function CommunityLayout() {
  const auth = useAuth(),
    unread = useUnread(),
    location = useLocation(),
    navigate = useNavigate(),
    [params] = useSearchParams(),
    feedback = useFeedback(),
    mobile = useMobileDevice(),
    openCompose = useComposeOpen()
  const detail = location.pathname.startsWith('/posts/')
  const scrollRef = useRef<HTMLDivElement>(null)
  const positions = useRef<Record<string, number>>({})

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

  useLayoutEffect(() => {
    const el = scrollRef.current
    if (!el) return
    const store = positions.current
    const path = location.pathname
    el.scrollTop = store[path] ?? 0
    const savePosition = () => {
      store[path] = el.scrollTop
    }
    el.addEventListener('scroll', savePosition, { passive: true })
    return () => el.removeEventListener('scroll', savePosition)
  }, [location.pathname])

  const unreadCount = unread.data?.unread_count ?? 0
  const badge =
    auth.user && unreadCount > 0 ? (
      <span className="nav-badge">
        {unreadCount > 99 ? '99+' : unreadCount}
      </span>
    ) : null

  async function copyLink() {
    try {
      await navigator.clipboard.writeText(window.location.href)
      feedback('链接已复制')
    } catch {
      feedback('请手动复制地址栏中的链接')
    }
  }

  return (
    <div
      className="ui-root device-frame"
      data-device={mobile ? 'mobile' : 'desktop'}
      data-screen={detail ? 'detail' : 'main'}
    >
      <IconSprite />
      <div className="app-shell">
        <aside className="rail" aria-label="主导航">
          <Link className="rail-brand" to="/hot">
            <BrandMark />
            <div>
              <div className="brand-name">GoPulse</div>
              <div className="brand-sub">COMMUNITY SIGNAL</div>
            </div>
          </Link>
          <nav className="rail-nav" aria-label="社区导航">
            <NavLink className="rail-link" to="/feed">
              <Icon name="home" />
              <span>关注流</span>
            </NavLink>
            <NavLink className="rail-link" to="/discover">
              <Icon name="compass" />
              <span>发现</span>
            </NavLink>
            <NavLink className="rail-link" to="/hot">
              <Icon name="flame" />
              <span>热榜</span>
            </NavLink>
            <NavLink
              className="rail-link"
              to="/notifications"
              aria-label={`通知${auth.user ? `，${unreadCount} 条未读` : ''}`}
            >
              <Icon name="bell" />
              <span>通知</span>
              {badge}
            </NavLink>
            <NavLink className="rail-link" to="/relations">
              <Icon name="users" />
              <span>好友</span>
            </NavLink>
          </nav>
          <button
            type="button"
            className="rail-compose"
            onClick={openCompose}
          >
            <Icon name="plus" />
            写一条
          </button>
          <div className="rail-spacer" />
          {auth.checking ? (
            <div className="rail-user">
              <span className="rail-user-meta">正在确认登录状态…</span>
            </div>
          ) : auth.user ? (
            <Link className="rail-user" to="/settings/profile">
              <Avatar user={auth.user} me />
              <span className="rail-user-copy">
                <span className="rail-user-name">{auth.user.nickname}</span>
                <span className="rail-user-meta">@{auth.user.username}</span>
              </span>
              <Icon name="chevron-right" />
            </Link>
          ) : (
            <Link
              className="rail-user"
              to={`/login?next=${encodeURIComponent(location.pathname + location.search)}`}
            >
              <Icon name="user" />
              <span className="rail-user-copy">
                <span className="rail-user-name">登录 / 注册</span>
                <span className="rail-user-meta">加入 GoPulse</span>
              </span>
              <Icon name="chevron-right" />
            </Link>
          )}
        </aside>

        <div className="viewport">
          <header className="mobile-top">
            <div className="mobile-top-default">
              <Link className="mobile-brand" to="/hot">
                <BrandMark className="brand-mark" />
                <span className="mobile-brand-name">GoPulse</span>
                <span className="mobile-screen-label">轻社区</span>
              </Link>
            </div>
            <div className="mobile-top-detail">
              <button
                type="button"
                className="mobile-top-btn"
                aria-label="返回上一页"
                onClick={() => navigate(-1)}
              >
                <Icon name="arrow-left" />
              </button>
              <span className="mobile-detail-title">帖子</span>
              <button
                type="button"
                className="mobile-top-btn"
                aria-label="复制帖子链接"
                onClick={() => void copyLink()}
              >
                <Icon name="link" />
              </button>
            </div>
          </header>

          <div className="main-scroll" id="mainScroll" ref={scrollRef}>
            <main id="main" tabIndex={-1} className="screen">
              {auth.error && (
                <div className="page-wrap">
                  <Failure error={auth.error} retry={() => void auth.retry()} />
                </div>
              )}
              <Suspense
                fallback={
                  <div className="page-wrap">
                    <Skeleton />
                  </div>
                }
              >
                <Outlet context={{ inShell: true }} />
              </Suspense>
            </main>
          </div>

          <nav className="mobile-nav" aria-label="手机底部导航">
            <NavLink className="mobile-nav-btn" to="/feed">
              <Icon name="home" />
              <span>关注</span>
            </NavLink>
            <NavLink className="mobile-nav-btn" to="/discover">
              <Icon name="compass" />
              <span>发现</span>
            </NavLink>
            <button
              type="button"
              className="mobile-nav-btn"
              aria-label="发帖"
              onClick={openCompose}
            >
              <span className="mobile-compose-circle">
                <Icon name="plus" />
              </span>
              <span className="mobile-compose-label">发帖</span>
            </button>
            <NavLink
              className="mobile-nav-btn"
              to="/notifications"
              aria-label={`通知${auth.user ? `，${unreadCount} 条未读` : ''}`}
            >
              <Icon name="bell" />
              {badge}
              <span>通知</span>
            </NavLink>
            <NavLink className="mobile-nav-btn" to="/settings/profile">
              <Icon name="user" />
              <span>我的</span>
            </NavLink>
          </nav>
        </div>
      </div>
      <Compose />
    </div>
  )
}
