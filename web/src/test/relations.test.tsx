import UserPage from '../pages/UserPage'
import RelationsPage from '../pages/RelationsPage'
import HotPage from '../pages/HotPage'
import { RelationActions } from '../components/RelationActions'
import { afterAll, afterEach, beforeAll, expect, it } from 'vitest'
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClientProvider } from '@tanstack/react-query'
import { createMemoryRouter, Link, Route, RouterProvider, Routes } from 'react-router-dom'
import { http as mockHttp, HttpResponse } from 'msw'
import { setupServer } from 'msw/node'
import { http } from '../api/http'
import { queryClient } from '../app/queryClient'
import { commentsKey, repliesKey } from '../features/comments'
import { Feedback } from '../app/Feedback'
import { acceptLogin, AuthProvider } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'

const me = {
  id: '2131807509009141760',
  username: 'alice',
  nickname: 'Alice',
  avatar_url: '',
  bio: '',
  created_at: '2026-12-15T00:00:00Z',
  updated_at: '2026-12-15T00:00:00Z',
}
const bob = {
  ...me,
  id: '2131807509009141799',
  username: 'bob',
  nickname: 'Bob',
}
const bobProfile = {
  ...bob,
  post_count: 0,
  following_count: 2,
  follower_count: 2,
}
const now = '2026-12-20T10:00:00Z'
const relationSummary = {
  user: bob,
  following: true,
  followed_by: true,
  mutual: true,
  muted: false,
  friend_status: 'friends',
  friend_request_id: null,
  group: null,
}

function seedFilteredCaches() {
  const epoch = session.get().epoch
  const keys = [
    ['hot'],
    commentsKey('p1'),
    repliesKey('p1', 'c1'),
    ['post', 'p1'],
    ['user', bob.id],
    ['user-posts', bob.id],
    ...['feed', 'likes', 'collects', 'notifications', 'unread-count', 'follow', 'user-relation'].map(
      (kind) => sessionKey(epoch, kind),
    ),
  ]
  for (const key of keys) queryClient.setQueryData(key, { items: [] })
  return keys
}
const server = setupServer(
  mockHttp.get('http://localhost/api/v1/users/me', () =>
    HttpResponse.json({ data: me }),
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

function renderPage(element: React.ReactNode, path: string, routePath = '*') {
  session.replace({ accessToken: 'a', expiresAt: Date.now() + 60000 })
  queryClient.setQueryData(sessionKey(session.get().epoch, 'me'), me)
  return render(
    <QueryClientProvider client={queryClient}>
      <AuthProvider>
        <Feedback>
          <RouterProvider
            router={createMemoryRouter([{ path: routePath, element }], {
              initialEntries: [path],
            })}
          />
        </Feedback>
      </AuthProvider>
    </QueryClientProvider>,
  )
}

it('用户主页展示互关标识和关系操作', async () => {
  server.use(
    mockHttp.get(`http://localhost/api/v1/users/${bob.id}`, () =>
      HttpResponse.json({ data: bobProfile }),
    ),
    mockHttp.get(`http://localhost/api/v1/users/${bob.id}/posts`, () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
    mockHttp.get(`http://localhost/api/v1/users/${bob.id}/follow`, () =>
      HttpResponse.json({
        data: { following: true, followed_by: true, mutual: true },
      }),
    ),
    mockHttp.get(`http://localhost/api/v1/users/${bob.id}/relation`, () =>
      HttpResponse.json({
        data: {
          user: bob,
          following: true,
          followed_by: true,
          mutual: true,
          muted: false,
          friend_status: 'friends',
          friend_request_id: null,
          group: null,
        },
      }),
    ),
  )
  renderPage(<UserPage />, `/users/${bob.id}`, '/users/:userId')
  expect(await screen.findByRole('heading', { name: 'Bob' })).toBeInTheDocument()
  expect(
    await screen.findByRole('button', { name: '互相关注' }),
  ).toHaveAttribute('aria-pressed', 'true')
  expect(await screen.findByText('互关好友')).toBeInTheDocument()
  expect(screen.getByRole('button', { name: '已是好友' })).toBeDisabled()
  expect(screen.getByRole('button', { name: '屏蔽' })).toBeInTheDocument()
  expect(screen.getByRole('button', { name: '拉黑' })).toBeInTheDocument()
})

it('关系管理页调整好友分组、创建分组并接受好友申请', async () => {
  const calls: string[] = []
  let friends = [{ user: bob, group: null as { id: string; name: string } | null }]
  let groups = [
    {
      id: 'g1',
      name: '同学',
      member_count: 0,
      created_at: now,
      updated_at: now,
    },
  ]
  let pending = [
    {
      id: 'r1',
      user: bob,
      direction: 'incoming',
      status: 'pending',
      created_at: now,
    },
  ]
  server.use(
    mockHttp.get('http://localhost/api/v1/users/me/friend-groups', () =>
      HttpResponse.json({
        data: {
          items: groups,
          ungrouped_count: friends.filter((item) => !item.group).length,
        },
      }),
    ),
    mockHttp.post('http://localhost/api/v1/users/me/friend-groups', async ({ request }) => {
      const body = (await request.json()) as { name: string }
      calls.push(`create:${body.name}`)
      const group = {
        id: 'g2',
        name: body.name,
        member_count: 0,
        created_at: now,
        updated_at: now,
      }
      groups = [...groups, group]
      return HttpResponse.json({ data: group })
    }),
    mockHttp.get('http://localhost/api/v1/users/me/friends', ({ request }) => {
      const url = new URL(request.url)
      const groupId = url.searchParams.get('group_id')
      const items = groupId
        ? friends.filter((item) => item.group?.id === groupId)
        : friends
      return HttpResponse.json({ data: { items, next_cursor: null } })
    }),
    mockHttp.put(
      'http://localhost/api/v1/users/me/friend-groups/:groupId/members/:userId',
      ({ params }) => {
        calls.push(`assign:${params.groupId}:${params.userId}`)
        friends = [
          { user: bob, group: { id: String(params.groupId), name: '同学' } },
        ]
        return HttpResponse.json({
          data: { assigned: true, group: { id: params.groupId, name: '同学' } },
        })
      },
    ),
    mockHttp.get('http://localhost/api/v1/users/me/friend-requests', ({ request }) => {
      const direction = new URL(request.url).searchParams.get('direction')
      return HttpResponse.json({
        data: {
          items: direction === 'outgoing' ? [] : pending,
          next_cursor: null,
        },
      })
    }),
    mockHttp.post(
      'http://localhost/api/v1/users/me/friend-requests/:requestId/accept',
      ({ params }) => {
        calls.push(`accept:${params.requestId}`)
        pending = []
        return HttpResponse.json({ data: { status: 'accepted' } })
      },
    ),
  )
  renderPage(<RelationsPage />, '/relations')
  expect(
    await screen.findByRole('heading', { name: '好友与关系' }),
  ).toBeInTheDocument()
  expect(await screen.findByText('Bob')).toBeInTheDocument()
  expect(await screen.findByRole('button', { name: /同学 0/ })).toBeInTheDocument()

  await userEvent.selectOptions(
    screen.getByLabelText('设置 Bob 的分组'),
    'g1',
  )
  await waitFor(() => expect(calls).toContain(`assign:g1:${bob.id}`))

  await userEvent.type(screen.getByLabelText('新分组名称'), '家人')
  await userEvent.click(screen.getByRole('button', { name: '新建分组' }))
  await waitFor(() => expect(calls).toContain('create:家人'))

  await userEvent.click(screen.getByRole('tab', { name: '好友申请' }))
  expect(await screen.findByText('待处理好友申请')).toBeInTheDocument()
  await userEvent.click(await screen.findByRole('button', { name: '接受' }))
  await waitFor(() => expect(calls).toContain('accept:r1'))
  expect(
    await screen.findByText('已接受 Bob 的好友申请'),
  ).toBeInTheDocument()
})

it('关系管理页可解除拉黑与取消屏蔽', async () => {
  const calls: string[] = []
  let blocks = [{ user: bob, created_at: now }]
  let mutes = [{ user: bob, created_at: now }]
  server.use(
    mockHttp.get('http://localhost/api/v1/users/me/blocks', () =>
      HttpResponse.json({ data: { items: blocks, next_cursor: null } }),
    ),
    mockHttp.get('http://localhost/api/v1/users/me/mutes', () =>
      HttpResponse.json({ data: { items: mutes, next_cursor: null } }),
    ),
    mockHttp.delete(`http://localhost/api/v1/users/${bob.id}/block`, () => {
      calls.push('unblock')
      blocks = []
      return HttpResponse.json({ data: { blocked: false } })
    }),
    mockHttp.delete(`http://localhost/api/v1/users/${bob.id}/mute`, () => {
      calls.push('unmute')
      mutes = []
      return HttpResponse.json({ data: { muted: false } })
    }),
  )
  const view = renderPage(<RelationsPage />, '/relations?tab=blocks')
  expect(await screen.findByText('我拉黑的人')).toBeInTheDocument()
  expect(await screen.findByText('Bob')).toBeInTheDocument()
  let affectedKeys = seedFilteredCaches()
  await userEvent.click(screen.getByRole('button', { name: '解除拉黑' }))
  await waitFor(() => expect(calls).toEqual(['unblock']))
  expect(await screen.findByText('你还没有拉黑任何人。')).toBeInTheDocument()
  for (const key of affectedKeys)
    expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true)

  view.unmount()
  renderPage(<RelationsPage />, '/relations?tab=mutes')
  expect(await screen.findByText('我屏蔽的人')).toBeInTheDocument()
  affectedKeys = seedFilteredCaches()
  await userEvent.click(await screen.findByRole('button', { name: '取消屏蔽' }))
  await waitFor(() => expect(calls).toEqual(['unblock', 'unmute']))
  expect(await screen.findByText('你还没有屏蔽任何人。')).toBeInTheDocument()
  for (const key of affectedKeys)
    expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true)
})

it.each(['friends', 'requests', 'blocks', 'mutes'])(
  '切换账号后，%s 页在新请求等待及失败时不显示旧账号数据',
  async (tab) => {
    let release!: () => void, started!: () => void
    const gate = new Promise<void>((resolve) => { release = resolve })
    const ready = new Promise<void>((resolve) => { started = resolve })
    const data = {
      'friend-groups': {
        items: [{ id: 'g1', name: 'A 的私有分组', member_count: 1, created_at: now, updated_at: now }],
        ungrouped_count: 0,
      },
      friends: { items: [{ user: bob, group: null }], next_cursor: null },
      'friend-requests': {
        items: [{ id: 'r1', user: bob, direction: 'incoming', status: 'pending', created_at: now }],
        next_cursor: null,
      },
      blocks: { items: [{ user: bob, created_at: now }], next_cursor: null },
      mutes: { items: [{ user: bob, created_at: now }], next_cursor: null },
    }
    server.use(
      ...Object.entries(data).map(([path, body]) =>
        mockHttp.get(`http://localhost/api/v1/users/me/${path}`, async ({ request }) => {
          if (request.headers.get('authorization') === 'Bearer a')
            return HttpResponse.json({ data: body })
          started()
          await gate
          return HttpResponse.json({ message: '关系服务不可用' }, { status: 503 })
        }),
      ),
    )
    renderPage(<RelationsPage />, `/relations?tab=${tab}`)
    expect(await screen.findByText('Bob')).toBeInTheDocument()
    if (tab === 'friends')
      expect(await screen.findByRole('button', { name: /A 的私有分组/ })).toBeInTheDocument()
    const oldEpoch = session.get().epoch
    act(() => acceptLogin({ access_token: 'b', expires_in: 60, user: { ...me, id: 'new-user' } }))
    await ready
    expect(screen.queryByText('Bob')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /A 的私有分组/ })).not.toBeInTheDocument()
    expect(queryClient.getQueriesData({ queryKey: sessionKey(oldEpoch, 'relations') })).toEqual([])
    release()
    expect(await screen.findAllByText('关系服务不可用', {}, { timeout: 3000 })).not.toHaveLength(0)
    expect(screen.queryByText('Bob')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /A 的私有分组/ })).not.toBeInTheDocument()
  },
)

it('切换账号后，关系摘要不会沿用旧账号的屏蔽状态', async () => {
  let release!: () => void, started!: () => void
  const gate = new Promise<void>((resolve) => { release = resolve })
  const ready = new Promise<void>((resolve) => { started = resolve })
  server.use(
    mockHttp.get(`http://localhost/api/v1/users/${bob.id}/relation`, async ({ request }) => {
      if (request.headers.get('authorization') === 'Bearer a')
        return HttpResponse.json({ data: { ...relationSummary, muted: true } })
      started()
      await gate
      return HttpResponse.json({}, { status: 503 })
    }),
  )
  renderPage(<RelationActions userId={bob.id} />, '/author')
  expect(await screen.findByRole('button', { name: '已屏蔽' })).toBeInTheDocument()
  const oldEpoch = session.get().epoch
  act(() => acceptLogin({ access_token: 'b', expires_in: 60, user: { ...me, id: 'new-user' } }))
  await ready
  expect(screen.queryByRole('button', { name: '已屏蔽' })).not.toBeInTheDocument()
  expect(queryClient.getQueryState(sessionKey(oldEpoch, 'user-relation', bob.id))).toBeUndefined()
  release()
  await waitFor(() => expect(
    queryClient.getQueryState(sessionKey(session.get().epoch, 'user-relation', bob.id))?.status,
  ).toBe('error'))
  expect(screen.queryByRole('button', { name: '已屏蔽' })).not.toBeInTheDocument()
})

it.each(['mute', 'block'])(
  '在作者页执行 %s 后，返回热榜会重新过滤作者的帖子',
  async (kind) => {
    let hidden = false
    let hotCalls = 0
    const post = {
      id: 'p1', content: 'Bob 的热榜帖子', author: bob,
      like_count: 0, comment_count: 0, collect_count: 0,
      created_at: now, updated_at: now,
    }
    server.use(
      mockHttp.get('http://localhost/api/v1/hot', () => {
        hotCalls++
        return HttpResponse.json({ data: { items: hidden ? [] : [post] } })
      }),
      mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
        HttpResponse.json({ data: { liked: false, collected: false } }),
      ),
      mockHttp.get(`http://localhost/api/v1/users/${bob.id}/relation`, () =>
        HttpResponse.json({ data: { ...relationSummary, muted: hidden && kind === 'mute' } }),
      ),
      mockHttp.put(`http://localhost/api/v1/users/${bob.id}/${kind}`, () => {
        hidden = true
        return HttpResponse.json({ data: {} })
      }),
    )
    renderPage(
      <>
        <Link to="/author">作者主页</Link>
        <Link to="/hot">返回热榜</Link>
        <Routes>
          <Route path="/hot" element={<HotPage />} />
          <Route path="/author" element={<RelationActions userId={bob.id} />} />
          <Route path="/relations" element={<p>关系管理</p>} />
        </Routes>
      </>,
      '/hot',
    )
    expect(await screen.findByText('Bob 的热榜帖子')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('link', { name: '作者主页' }))
    await userEvent.click(await screen.findByRole('button', { name: kind === 'mute' ? '屏蔽' : '拉黑' }))
    if (kind === 'block') {
      await userEvent.click(screen.getByRole('button', { name: '确认拉黑' }))
      await screen.findByText('关系管理')
    } else {
      await screen.findByRole('button', { name: '已屏蔽' })
    }
    await userEvent.click(screen.getByRole('link', { name: '返回热榜' }))
    expect(await screen.findByText('暂时没有上榜的内容，稍后再来看看。')).toBeInTheDocument()
    expect(screen.queryByText('Bob 的热榜帖子')).not.toBeInTheDocument()
    expect(hotCalls).toBe(2)
  },
)
