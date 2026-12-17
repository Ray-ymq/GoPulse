import UserPage from '../pages/UserPage'
import LikesPage from '../pages/LikesPage'
import CollectsPage from '../pages/CollectsPage'
import NotificationsPage from '../pages/NotificationsPage'
import ProfilePage from '../pages/ProfilePage'
import FeedPage from '../pages/FeedPage'
import { afterAll, afterEach, beforeAll, expect, it } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClientProvider } from '@tanstack/react-query'
import { createMemoryRouter, RouterProvider } from 'react-router-dom'
import { http as mockHttp, HttpResponse } from 'msw'
import { setupServer } from 'msw/node'
import { http } from '../api/http'
import { queryClient } from '../app/queryClient'
import { AuthProvider } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { PostCard } from '../components/PostCard'
const currentUser = {
  id: '2131807509009141760',
  username: 'alice',
  nickname: 'Alice',
  avatar_url: '',
  bio: '',
  created_at: '2026-12-15T00:00:00Z',
  updated_at: '2026-12-15T00:00:00Z',
}
const other = {
  ...currentUser,
  id: '2131807509009141799',
  username: 'bob',
  nickname: 'Bob',
}
const otherProfile = {
  ...other,
  post_count: 1,
  following_count: 2,
  follower_count: 2,
}
const otherPost = {
  id: '2131807509009141801',
  content: '用户主页帖子',
  author: other,
  like_count: 1,
  collect_count: 0,
  comment_count: 0,
  created_at: other.created_at,
  updated_at: other.updated_at,
}
const server = setupServer(
  mockHttp.get('http://localhost/api/v1/users/me', () =>
    HttpResponse.json({ data: currentUser }),
  ),
)
beforeAll(() => {
  http.defaults.baseURL = 'http://localhost/api/v1'
  server.listen({ onUnhandledFrame: 'error' })
})
afterEach(() => {
  server.resetHandlers()
  session.replace()
  queryClient.clear()
  sessionStorage.clear()
})
afterAll(() => server.close())
function renderRoutes(
  routes: Parameters<typeof createMemoryRouter>[0],
  path: string,
  authenticated = true,
) {
  if (authenticated) {
    session.replace({ accessToken: 'a', expiresAt: Date.now() + 60000 })
    queryClient.setQueryData(sessionKey(session.get().epoch, 'me'), currentUser)
  }
  return render(
    <QueryClientProvider client={queryClient}>
      <AuthProvider>
        <RouterProvider
          router={createMemoryRouter(routes, { initialEntries: [path] })}
        />
      </AuthProvider>
    </QueryClientProvider>,
  )
}
it('用户主页展示资料并支持关注与取关', async () => {
  let following = false
  const calls: string[] = []
  server.use(
    mockHttp.get(`http://localhost/api/v1/users/${other.id}`, () =>
      HttpResponse.json({
        data: { ...otherProfile, follower_count: following ? 3 : 2 },
      }),
    ),
    mockHttp.get(`http://localhost/api/v1/users/${other.id}/posts`, () =>
      HttpResponse.json({
        data: { items: [otherPost], next_cursor: null },
      }),
    ),
    mockHttp.get(`http://localhost/api/v1/users/${other.id}/follow`, () =>
      HttpResponse.json({ data: { following } }),
    ),
    mockHttp.put(`http://localhost/api/v1/users/${other.id}/follow`, () => {
      calls.push('PUT')
      following = true
      return HttpResponse.json({ data: { following: true } })
    }),
    mockHttp.delete(
      `http://localhost/api/v1/users/${other.id}/follow`,
      () => {
        calls.push('DELETE')
        following = false
        return HttpResponse.json({ data: { following: false } })
      },
    ),
    mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
      HttpResponse.json({ data: { liked: false, collected: false } }),
    ),
  )
  renderRoutes(
    [{ path: '/users/:userId', element: <UserPage /> }],
    `/users/${other.id}`,
  )
  await screen.findByRole('heading', { name: 'Bob' })
  expect(screen.getByText('帖子 1')).toBeInTheDocument()
  expect(screen.getByText('关注 2')).toBeInTheDocument()
  expect(screen.getByText('粉丝 2')).toBeInTheDocument()
  expect(await screen.findByText('用户主页帖子')).toBeInTheDocument()

  await userEvent.click(await screen.findByRole('button', { name: '关注' }))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: '已关注' })).toHaveAttribute(
      'aria-pressed',
      'true',
    ),
  )
  expect(calls).toEqual(['PUT'])
  await waitFor(() =>
    expect(screen.getByText('粉丝 3')).toBeInTheDocument(),
  )

  await userEvent.click(screen.getByRole('button', { name: '已关注' }))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: '关注' })).toHaveAttribute(
      'aria-pressed',
      'false',
    ),
  )
  expect(calls).toEqual(['PUT', 'DELETE'])
  await waitFor(() =>
    expect(screen.getByText('粉丝 2')).toBeInTheDocument(),
  )
})
it('游客访问用户主页只看到登录入口', async () => {
  server.use(
    mockHttp.get(`http://localhost/api/v1/users/${other.id}`, () =>
      HttpResponse.json({ data: otherProfile }),
    ),
    mockHttp.get(`http://localhost/api/v1/users/${other.id}/posts`, () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
  )
  renderRoutes(
    [{ path: '/users/:userId', element: <UserPage /> }],
    `/users/${other.id}`,
    false,
  )
  await screen.findByRole('heading', { name: 'Bob' })
  expect(
    screen.getByRole('link', { name: '登录后关注' }),
  ).toHaveAttribute(
    'href',
    `/login?next=${encodeURIComponent(`/users/${other.id}`)}`,
  )
  expect(screen.queryByRole('button', { name: '关注' })).toBeNull()
  expect(await screen.findByText('还没有发布帖子。')).toBeInTheDocument()
})
it('帖子作者链接进入用户主页', async () => {
  server.use(
    mockHttp.get(`http://localhost/api/v1/users/${other.id}`, () =>
      HttpResponse.json({ data: otherProfile }),
    ),
    mockHttp.get(`http://localhost/api/v1/users/${other.id}/posts`, () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
  )
  renderRoutes(
    [
      { path: '/hot', element: <PostCard post={otherPost} /> },
      { path: '/users/:userId', element: <UserPage /> },
    ],
    '/hot',
    false,
  )
  const link = screen.getByRole('link', { name: /Bob/ })
  expect(link).toHaveAttribute('href', `/users/${other.id}`)
  await userEvent.click(link)
  expect(await screen.findByRole('heading', { name: 'Bob' })).toBeInTheDocument()
})
it('关注通知链接到关注者主页', async () => {
  const notice = {
    id: '10',
    type: 3,
    actor: other,
    is_read: false,
    created_at: other.created_at,
  }
  server.use(
    mockHttp.get('http://localhost/api/v1/notifications', () =>
      HttpResponse.json({ data: { items: [notice], next_cursor: null } }),
    ),
    mockHttp.get('http://localhost/api/v1/notifications/unread-count', () =>
      HttpResponse.json({ data: { unread_count: 1 } }),
    ),
  )
  renderRoutes(
    [{ path: '/notifications', element: <NotificationsPage /> }],
    '/notifications',
  )
  const link = await screen.findByRole('link', { name: '查看主页 →' })
  expect(link).toHaveAttribute('href', `/users/${other.id}`)
})
it('我赞过页面按关系列表展示帖子', async () => {
  server.use(
    mockHttp.get('http://localhost/api/v1/users/me/likes', () =>
      HttpResponse.json({
        data: { items: [otherPost], next_cursor: null },
      }),
    ),
    mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
      HttpResponse.json({ data: { liked: true, collected: false } }),
    ),
  )
  renderRoutes([{ path: '/me/likes', element: <LikesPage /> }], '/me/likes')
  expect(
    await screen.findByRole('heading', { name: '我赞过' }),
  ).toBeInTheDocument()
  expect(await screen.findByText('用户主页帖子')).toBeInTheDocument()
  await waitFor(() =>
    expect(screen.getByRole('button', { name: /已赞/ })).toHaveAttribute(
      'aria-pressed',
      'true',
    ),
  )
})
it('我收藏页面展示空状态', async () => {
  server.use(
    mockHttp.get('http://localhost/api/v1/users/me/collects', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
  )
  renderRoutes(
    [{ path: '/me/collects', element: <CollectsPage /> }],
    '/me/collects',
  )
  expect(
    await screen.findByRole('heading', { name: '我收藏' }),
  ).toBeInTheDocument()
  expect(await screen.findByText('还没有收藏的帖子。')).toBeInTheDocument()
})
it('资料页提供我的主页、我赞过和我收藏入口', async () => {
  server.use(
    mockHttp.get(
      `http://localhost/api/v1/users/${currentUser.id}/posts`,
      () => HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
  )
  renderRoutes(
    [{ path: '/settings/profile', element: <ProfilePage /> }],
    '/settings/profile',
  )
  expect(
    screen.getByRole('link', { name: '我的主页 →' }),
  ).toHaveAttribute('href', `/users/${currentUser.id}`)
  expect(screen.getByRole('link', { name: '我赞过 →' })).toHaveAttribute(
    'href',
    '/me/likes',
  )
  expect(screen.getByRole('link', { name: '我收藏 →' })).toHaveAttribute(
    'href',
    '/me/collects',
  )
  await screen.findByText('还没有可见帖子。')
})
it('关注流为空时引导去热榜发现作者', async () => {
  server.use(
    mockHttp.get('http://localhost/api/v1/feed', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
  )
  renderRoutes([{ path: '/feed', element: <FeedPage /> }], '/feed')
  expect(
    await screen.findByText(/去热榜找到想关注的作者/),
  ).toBeInTheDocument()
  expect(screen.getByRole('link', { name: '去热榜看看' })).toHaveAttribute(
    'href',
    '/hot',
  )
})
