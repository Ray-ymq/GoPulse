/* eslint-disable react/only-export-components -- 路由或 Context 模块同时导出配套接口。 */
import { lazy, Suspense, useEffect } from 'react'
import {
  createBrowserRouter,
  Navigate,
  Outlet,
  useLocation,
} from 'react-router-dom'
import { AppLayout } from './layouts/AppLayout'
import CommunityLayout from './components/layout/CommunityLayout'
import { RequireAuth } from './auth/RequireAuth'
import { useAuth } from './auth/AuthProvider'
import { Skeleton } from './components/ui/UI'
import { RouteError } from './app/ErrorBoundary'
const AuthPage = lazy(() => import('./pages/AuthPage'))
const FeedPage = lazy(() => import('./pages/FeedPage'))
const DiscoverPage = lazy(() => import('./pages/DiscoverPage'))
const HotPage = lazy(() => import('./pages/HotPage'))
const PostPage = lazy(() => import('./pages/PostPage'))
const ProfilePage = lazy(() => import('./pages/ProfilePage'))
const UserPage = lazy(() => import('./pages/UserPage'))
const LikesPage = lazy(() => import('./pages/LikesPage'))
const CollectsPage = lazy(() => import('./pages/CollectsPage'))
const NotificationsPage = lazy(() => import('./pages/NotificationsPage'))
const RelationsPage = lazy(() => import('./pages/RelationsPage'))
const CodeLoginPage = lazy(() => import('./pages/CodeLoginPage'))
const ForgotPasswordPage = lazy(() => import('./pages/ForgotPasswordPage'))
const LoginQrPage = lazy(() => import('./pages/LoginQrPage'))
const OAuthCallbackPage = lazy(() => import('./pages/OAuthCallbackPage'))
const QrConfirmPage = lazy(() => import('./pages/QrConfirmPage'))
const SecurityPage = lazy(() => import('./pages/SecurityPage'))
const HomePage = lazy(() =>
  import('./pages/HomePage').then((module) => ({ default: module.HomePage })),
)
const AboutPage = lazy(() =>
  import('./pages/AboutPage').then((module) => ({ default: module.AboutPage })),
)
const NotFoundPage = lazy(() =>
  import('./pages/NotFoundPage').then((module) => ({
    default: module.NotFoundPage,
  })),
)
function Root() {
  const location = useLocation()
  useEffect(() => {
    const titles: Record<string, string> = {
      '/login': '登录',
      '/register': '注册',
      '/login/code': '验证码登录',
      '/login/qr': '扫码登录',
      '/forgot-password': '找回密码',
      '/auth/oauth/callback': '第三方登录',
      '/qr-login': '确认扫码登录',
      '/settings/security': '账号安全',
      '/feed': '关注',
      '/discover': '发现',
      '/hot': '热榜',
      '/notifications': '通知',
      '/relations': '好友与关系',
      '/me/likes': '我赞过',
      '/me/collects': '我收藏',
      '/settings/profile': '资料',
      '/status': '服务状态',
      '/about': '关于',
    }
    document.title = `${titles[location.pathname] ?? (location.pathname.startsWith('/posts/') ? '帖子详情' : location.pathname.startsWith('/users/') ? '用户主页' : '页面不存在')} · GoPulse`
    let focused = false
    const focusHeading = () => {
      const heading = document.querySelector<HTMLElement>(
        'main h1, .auth-panel .auth-title',
      )
      if (heading && !focused) {
        heading.tabIndex = -1
        heading.focus({ preventScroll: true })
        focused = true
        observer.disconnect()
      }
    }
    const observer = new MutationObserver(focusHeading)
    observer.observe(document.body, { childList: true, subtree: true })
    focusHeading()
    return () => observer.disconnect()
  }, [location.pathname])
  return (
    <>
      <Suspense
        fallback={
          <div className="ui-root">
            <div className="page-wrap">
              <Skeleton />
            </div>
          </div>
        }
      >
        <Outlet />
      </Suspense>
    </>
  )
}
function Index() {
  const auth = useAuth()
  return auth.checking ? (
    <Skeleton />
  ) : (
    <Navigate to={auth.snapshot.accessToken ? '/feed' : '/hot'} replace />
  )
}
export const router = createBrowserRouter([
  {
    element: <Root />,
    errorElement: <RouteError />,
    children: [
      { path: 'login', element: <AuthPage /> },
      { path: 'register', element: <AuthPage /> },
      { path: 'login/code', element: <CodeLoginPage /> },
      { path: 'login/qr', element: <LoginQrPage /> },
      { path: 'forgot-password', element: <ForgotPasswordPage /> },
      { path: 'auth/oauth/callback', element: <OAuthCallbackPage /> },
      { path: 'qr-login', element: <QrConfirmPage /> },
      {
        element: <CommunityLayout />,
        errorElement: <RouteError />,
        children: [
          { index: true, element: <Index /> },
          { path: 'hot', element: <HotPage /> },
          { path: 'discover', element: <DiscoverPage /> },
          { path: 'posts/:postId', element: <PostPage /> },
          { path: 'users/:userId', element: <UserPage /> },
          {
            element: <RequireAuth />,
            children: [
              { path: 'feed', element: <FeedPage /> },
              { path: 'me/likes', element: <LikesPage /> },
              { path: 'me/collects', element: <CollectsPage /> },
              { path: 'settings/profile', element: <ProfilePage /> },
              { path: 'settings/security', element: <SecurityPage /> },
              { path: 'notifications', element: <NotificationsPage /> },
              { path: 'relations', element: <RelationsPage /> },
            ],
          },
          { path: '*', element: <NotFoundPage /> },
        ],
      },
      {
        element: <AppLayout />,
        children: [
          { path: 'status', element: <HomePage /> },
          { path: 'about', element: <AboutPage /> },
        ],
      },
    ],
  },
])
