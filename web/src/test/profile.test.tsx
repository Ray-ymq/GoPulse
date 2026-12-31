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
import { createMemoryRouter, Link, RouterProvider } from 'react-router-dom'
import { http as mockHttp, HttpResponse } from 'msw'
import { setupServer } from 'msw/node'
import { http } from '../api/http'
import { queryClient } from '../app/queryClient'
import { AuthProvider } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { PostCard } from '../components/PostCard'
import { Compose } from '../features/Compose'
import { patchPost } from '../features/posts'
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
      HttpResponse.json({
        data: { following, followed_by: false, mutual: false },
      }),
    ),
    mockHttp.get(`http://localhost/api/v1/users/${other.id}/relation`, () =>
      HttpResponse.json({
        data: {
          user: other,
          following,
          followed_by: false,
          mutual: false,
          muted: false,
          friend_status: 'none',
          friend_request_id: null,
          group: null,
        },
      }),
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
  const link = await screen.findByRole('link', {
    name: /Bob.*关注了你/,
  })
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
    expect(screen.getByRole('button', { name: /取消点赞/ })).toHaveAttribute(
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
it.each([
  {
    kind: 'likes',
    action: 'like',
    remove: /取消点赞/,
    add: /收藏/,
    empty: '还没有赞过的帖子。',
  },
  {
    kind: 'collects',
    action: 'collect',
    remove: /取消收藏/,
    add: /点赞/,
    empty: '还没有收藏的帖子。',
  },
] as const)('$kind 失效后更新另一项互动仍会重新读取列表', async (test) => {
  let liked = test.kind === 'likes',
    collected = test.kind === 'collects',
    reads = 0
  const result = () => ({
    liked,
    collected,
    like_count: Number(liked),
    collect_count: Number(collected),
  })
  server.use(
    mockHttp.get(`http://localhost/api/v1/users/me/${test.kind}`, () => {
      reads++
      return HttpResponse.json({
        data: {
          items: (test.kind === 'likes' ? liked : collected) ? [otherPost] : [],
          next_cursor: null,
        },
      })
    }),
    mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
      HttpResponse.json({ data: result() }),
    ),
    mockHttp.delete(`http://localhost/api/v1/posts/:id/${test.action}`, () => {
      if (test.action === 'like') liked = false
      else collected = false
      return HttpResponse.json({ data: result() })
    }),
    mockHttp.put(
      `http://localhost/api/v1/posts/:id/${test.action === 'like' ? 'collect' : 'like'}`,
      () => {
        if (test.action === 'like') collected = true
        else liked = true
        return HttpResponse.json({ data: result() })
      },
    ),
  )
  renderRoutes(
    [
      { path: '/me/likes', element: <LikesPage /> },
      { path: '/me/collects', element: <CollectsPage /> },
      {
        path: '/posts/:postId',
        element: (
          <>
            <PostCard post={otherPost} />
            <Link to={`/me/${test.kind}`}>返回列表</Link>
          </>
        ),
      },
    ],
    `/me/${test.kind}`,
  )
  await screen.findByRole('button', { name: test.remove, pressed: true })
  await userEvent.click(screen.getByRole('link', { name: /查看全文/ }))
  await userEvent.click(screen.getByRole('button', { name: test.remove }))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: test.add })).toBeEnabled(),
  )
  await userEvent.click(screen.getByRole('button', { name: test.add }))
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: test.add, pressed: true }),
    ).toBeEnabled(),
  )
  await userEvent.click(screen.getByRole('link', { name: '返回列表' }))
  expect(await screen.findByText(test.empty)).toBeInTheDocument()
  expect(screen.queryByText(otherPost.content)).toBeNull()
  expect(reads).toBe(2)
})
it.each([true, false])(
  '列表失效状态为 %s 时，更新计数后取消读取仍保留该状态',
  async (invalidated) => {
    const key = ['user-posts', other.id]
    queryClient.setQueryData(key, {
      pages: [{ items: [otherPost], next_cursor: null }],
      pageParams: [undefined],
    })
    if (invalidated)
      await queryClient.invalidateQueries({ queryKey: key, exact: true })
    const pending = queryClient
      .fetchQuery({
        queryKey: key,
        staleTime: 0,
        queryFn: ({ signal }) =>
          new Promise<never>((_resolve, reject) => {
            signal.addEventListener('abort', () => reject(signal.reason), {
              once: true,
            })
          }),
      })
      .catch(() => undefined)
    expect(queryClient.getQueryState(key)?.fetchStatus).toBe('fetching')
    patchPost(otherPost.id, { like_count: 2 })
    expect(queryClient.getQueryData(key)).toMatchObject({
      pages: [{ items: [{ id: otherPost.id, like_count: 2 }] }],
    })
    expect(queryClient.getQueryState(key)?.isInvalidated).toBe(invalidated)
    await queryClient.cancelQueries({ queryKey: key, exact: true })
    await pending
    expect(queryClient.getQueryState(key)?.isInvalidated).toBe(invalidated)
    if (!invalidated)
      expect(queryClient.getQueryData(key)).toMatchObject({
        pages: [{ items: [{ id: otherPost.id, like_count: 2 }] }],
      })
  },
)
it('保存资料后返回主页会更新资料和帖子作者', async () => {
  let savedUser = currentUser
  server.use(
    mockHttp.get(`http://localhost/api/v1/users/${currentUser.id}`, () =>
      HttpResponse.json({
        data: {
          ...savedUser,
          post_count: 1,
          following_count: 2,
          follower_count: 3,
        },
      }),
    ),
    mockHttp.get(`http://localhost/api/v1/users/${currentUser.id}/posts`, () =>
      HttpResponse.json({
        data: {
          items: [{ ...otherPost, author: savedUser }],
          next_cursor: null,
        },
      }),
    ),
    mockHttp.patch('http://localhost/api/v1/users/me', () => {
      savedUser = { ...currentUser, nickname: '新昵称', bio: '新简介' }
      return HttpResponse.json({ data: savedUser })
    }),
    mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
      HttpResponse.json({ data: { liked: false, collected: false } }),
    ),
  )
  renderRoutes(
    [
      { path: '/users/:userId', element: <UserPage /> },
      { path: '/settings/profile', element: <ProfilePage /> },
    ],
    `/users/${currentUser.id}`,
  )
  await screen.findByText(otherPost.content)
  await userEvent.click(screen.getByRole('link', { name: '编辑资料' }))
  await userEvent.clear(screen.getByLabelText('昵称'))
  await userEvent.type(screen.getByLabelText('昵称'), '新昵称')
  await userEvent.type(screen.getByLabelText('简介'), '新简介')
  await userEvent.click(screen.getByRole('button', { name: '保存资料' }))
  await waitFor(() =>
    expect(
      queryClient.getQueryData(sessionKey(session.get().epoch, 'me')),
    ).toMatchObject({ nickname: '新昵称' }),
  )
  await userEvent.click(screen.getByRole('link', { name: '我的主页 →' }))
  expect(
    await screen.findByRole('heading', { name: '新昵称' }),
  ).toBeInTheDocument()
  expect(screen.getByText('新简介')).toBeInTheDocument()
  expect(
    await screen.findByRole('link', { name: /新昵称/ }),
  ).toBeInTheDocument()
  expect(screen.getByText('帖子 1')).toBeInTheDocument()
  expect(screen.getByText('关注 2')).toBeInTheDocument()
  expect(screen.getByText('粉丝 3')).toBeInTheDocument()
})
it('发布帖子后返回主页会更新帖子数和列表', async () => {
  let published = false
  const post = { ...otherPost, author: currentUser, content: '刚发布的帖子' }
  server.use(
    mockHttp.get(`http://localhost/api/v1/users/${currentUser.id}`, () =>
      HttpResponse.json({
        data: {
          ...currentUser,
          post_count: Number(published),
          following_count: 0,
          follower_count: 0,
        },
      }),
    ),
    mockHttp.get(`http://localhost/api/v1/users/${currentUser.id}/posts`, () =>
      HttpResponse.json({
        data: { items: published ? [post] : [], next_cursor: null },
      }),
    ),
    mockHttp.post('http://localhost/api/v1/posts', () => {
      published = true
      return HttpResponse.json({ data: post })
    }),
    mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
      HttpResponse.json({ data: { liked: false, collected: false } }),
    ),
  )
  renderRoutes(
    [
      {
        path: '/users/:userId',
        element: (
          <>
            <UserPage />
            <Link to="?compose=1">写帖子</Link>
            <Compose />
          </>
        ),
      },
      {
        path: '/posts/:postId',
        element: <Link to={`/users/${currentUser.id}`}>返回我的主页</Link>,
      },
    ],
    `/users/${currentUser.id}`,
  )
  await screen.findByText('还没有发布帖子。')
  expect(screen.getByText('帖子 0')).toBeInTheDocument()
  await userEvent.click(screen.getByRole('link', { name: '写帖子' }))
  await userEvent.type(screen.getByLabelText('分享此刻的想法'), post.content)
  await userEvent.click(screen.getByRole('button', { name: '发帖' }))
  await userEvent.click(
    await screen.findByRole('link', { name: '返回我的主页' }),
  )
  expect(await screen.findByText(post.content)).toBeInTheDocument()
  expect(await screen.findByText('帖子 1')).toBeInTheDocument()
})
it('关注和取关后返回自己的主页会更新关注数', async () => {
  let following = false
  server.use(
    mockHttp.get(`http://localhost/api/v1/users/${currentUser.id}`, () =>
      HttpResponse.json({
        data: {
          ...currentUser,
          post_count: 0,
          following_count: Number(following),
          follower_count: 0,
        },
      }),
    ),
    mockHttp.get(`http://localhost/api/v1/users/${other.id}`, () =>
      HttpResponse.json({ data: otherProfile }),
    ),
    mockHttp.get('http://localhost/api/v1/users/:id/posts', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
    mockHttp.get(`http://localhost/api/v1/users/${other.id}/follow`, () =>
      HttpResponse.json({
        data: { following, followed_by: false, mutual: false },
      }),
    ),
    mockHttp.get(`http://localhost/api/v1/users/${other.id}/relation`, () =>
      HttpResponse.json({
        data: {
          user: other,
          following,
          followed_by: false,
          mutual: false,
          muted: false,
          friend_status: 'none',
          friend_request_id: null,
          group: null,
        },
      }),
    ),
    mockHttp.put(`http://localhost/api/v1/users/${other.id}/follow`, () => {
      following = true
      return HttpResponse.json({ data: { following } })
    }),
    mockHttp.delete(`http://localhost/api/v1/users/${other.id}/follow`, () => {
      following = false
      return HttpResponse.json({ data: { following } })
    }),
  )
  renderRoutes(
    [
      {
        path: '/users/:userId',
        element: (
          <>
            <UserPage />
            <Link to={`/users/${other.id}`}>查看 Bob</Link>
            <Link to={`/users/${currentUser.id}`}>返回我的主页</Link>
          </>
        ),
      },
    ],
    `/users/${currentUser.id}`,
  )
  await screen.findByText('关注 0')
  for (const count of [1, 0]) {
    await userEvent.click(screen.getByRole('link', { name: '查看 Bob' }))
    await userEvent.click(
      await screen.findByRole('button', { name: count ? '关注' : '已关注' }),
    )
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: count ? '已关注' : '关注' }),
      ).toBeEnabled(),
    )
    await userEvent.click(screen.getByRole('link', { name: '返回我的主页' }))
    expect(await screen.findByText(`关注 ${count}`)).toBeInTheDocument()
  }
})
