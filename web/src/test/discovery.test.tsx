import DiscoverPage from '../pages/DiscoverPage'
import { afterAll, afterEach, beforeAll, expect, it, vi } from 'vitest'
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryRouter,
  RouterProvider,
  useLocation,
} from 'react-router-dom'
import { http as mockHttp, HttpResponse } from 'msw'
import { setupServer } from 'msw/node'
import { http } from '../api/http'
import { queryClient } from '../app/queryClient'
import { acceptLogin, AuthProvider } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { patchPost, removePost } from '../features/posts'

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
  id: '2131807509009141799',
  username: 'bob',
  nickname: 'Bob',
  avatar_url: '',
  bio: '写代码，也写点别的',
}
const makePost = (id: string, content: string, author = me) => ({
  id,
  content,
  author,
  like_count: 3,
  comment_count: 0,
  collect_count: 0,
  created_at: '2026-12-20T10:00:00Z',
  updated_at: '2026-12-20T10:00:00Z',
  images: [],
})

function LocationProbe() {
  const location = useLocation()
  return (
    <output data-testid="location">{location.pathname + location.search}</output>
  )
}

const server = setupServer(
  mockHttp.get('http://localhost/api/v1/users/me', () =>
    HttpResponse.json({ data: me }),
  ),
  mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
    HttpResponse.json({ data: { liked: false, collected: false } }),
  ),
)
beforeAll(() => {
  http.defaults.baseURL = 'http://localhost/api/v1'
  server.listen({ onUnhandledFrame: 'error' })
})
afterEach(() => {
  vi.useRealTimers()
  server.resetHandlers()
  session.replace()
  queryClient.clear()
  sessionStorage.clear()
})
afterAll(() => server.close())

function renderDiscover(path = '/discover', authenticated = true) {
  if (authenticated) {
    session.replace({ accessToken: 'a', expiresAt: Date.now() + 60000 })
    queryClient.setQueryData(sessionKey(session.get().epoch, 'me'), me)
  }
  const router = createMemoryRouter(
    [
      { path: '/hot', element: <><h1>热榜页面</h1><LocationProbe /></> },
      { path: '*', element: <><DiscoverPage /><LocationProbe /></> },
    ],
    { initialEntries: [path] },
  )
  const view = render(
    <QueryClientProvider client={queryClient}>
      <AuthProvider>
        <RouterProvider router={router} />
      </AuthProvider>
    </QueryClientProvider>,
  )
  return { ...view, router }
}

function deferred() {
  let resolve!: () => void
  const promise = new Promise<void>((done) => {
    resolve = done
  })
  return { promise, resolve }
}

it('发现页加载热搜词与推荐流，空状态正常', async () => {
  const seenAuth: (string | null)[] = []
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', ({ request }) => {
      seenAuth.push(request.headers.get('authorization'))
      return HttpResponse.json({
        data: {
          items: [
            { keyword: 'golang', search_count: 42 },
            { keyword: 'gopulse', search_count: 17 },
          ],
        },
      })
    }),
    mockHttp.get('http://localhost/api/v1/discover', ({ request }) => {
      seenAuth.push(request.headers.get('authorization'))
      return HttpResponse.json({
        data: { items: [makePost('p1', '推荐帖子一')], next_cursor: null },
      })
    }),
  )
  renderDiscover('/discover', false)
  expect(await screen.findByText('golang')).toBeInTheDocument()
  expect(await screen.findByText('推荐帖子一')).toBeInTheDocument()
  expect(screen.getByRole('heading', { name: '热搜词' })).toBeInTheDocument()
  expect(screen.getByRole('heading', { name: '推荐' })).toBeInTheDocument()
  expect(seenAuth).toEqual([null, null])
  expect(
    screen.getByText('按近期互动与新鲜度推荐；登录后会排除已关注作者与已互动内容'),
  ).toBeInTheDocument()
})

it('点击热搜词进入搜索、加载更多并切换用户标签', async () => {
  const postRequests: (string | null)[] = []
  const userRequests: string[] = []
  const authHeaders: (string | null)[] = []
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', () =>
      HttpResponse.json({
        data: { items: [{ keyword: 'golang', search_count: 42 }] },
      }),
    ),
    mockHttp.get('http://localhost/api/v1/discover', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
    mockHttp.get('http://localhost/api/v1/search/posts', ({ request }) => {
      const cursor = new URL(request.url).searchParams.get('cursor')
      postRequests.push(cursor)
      authHeaders.push(request.headers.get('authorization'))
      return HttpResponse.json({
        data: cursor
          ? { items: [makePost('p2', '第二页帖子')], next_cursor: null }
          : { items: [makePost('p1', '第一页帖子')], next_cursor: '2131807509009141761' },
      })
    }),
    mockHttp.get('http://localhost/api/v1/search/users', ({ request }) => {
      userRequests.push(request.url)
      authHeaders.push(request.headers.get('authorization'))
      return HttpResponse.json({
        data: { items: [bob], next_cursor: null },
      })
    }),
  )
  renderDiscover()
  await screen.findByText('golang')
  await userEvent.click(screen.getByRole('button', { name: /golang/ }))
  expect(await screen.findByText('第一页帖子')).toBeInTheDocument()
  await waitFor(() =>
    expect(screen.getByTestId('location')).toHaveTextContent(
      '/discover?q=golang',
    ),
  )
  await userEvent.click(screen.getByRole('button', { name: '加载更多' }))
  expect(await screen.findByText('第二页帖子')).toBeInTheDocument()
  expect(postRequests).toEqual([null, '2131807509009141761'])
  expect(authHeaders[0]).toBe('Bearer a')

  await userEvent.click(screen.getByRole('tab', { name: '用户' }))
  expect(await screen.findByText('Bob')).toBeInTheDocument()
  expect(screen.getByText('@bob')).toBeInTheDocument()
  expect(screen.getByText('写代码，也写点别的')).toBeInTheDocument()
  expect(screen.getByRole('link', { name: /Bob/ })).toHaveAttribute(
    'href',
    `/users/${bob.id}`,
  )
  await waitFor(() =>
    expect(screen.getByTestId('location')).toHaveTextContent(
      '/discover?q=golang&type=users',
    ),
  )
  expect(userRequests).toEqual([
    'http://localhost/api/v1/search/users?q=golang',
  ])
  expect(authHeaders.at(-1)).toBe('Bearer a')
})

it('空结果后重复提交同一关键词重新请求第一页', async () => {
  let empty = true
  let calls = 0
  const cursors: (string | null)[] = []
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', () =>
      HttpResponse.json({ data: { items: [] } }),
    ),
    mockHttp.get('http://localhost/api/v1/discover', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
    mockHttp.get('http://localhost/api/v1/search/posts', ({ request }) => {
      calls++
      cursors.push(new URL(request.url).searchParams.get('cursor'))
      return HttpResponse.json({
        data: empty
          ? { items: [], next_cursor: null }
          : { items: [makePost('p9', '新出现的帖子')], next_cursor: null },
      })
    }),
  )
  renderDiscover()
  await screen.findByText('暂时没有热搜词。')
  const input = screen.getByLabelText('搜索帖子或用户')
  await userEvent.type(input, 'go')
  await userEvent.click(screen.getByRole('button', { name: '搜索' }))
  expect(await screen.findByText('没有找到相关帖子')).toBeInTheDocument()
  expect(calls).toBe(1)
  empty = false
  await userEvent.click(screen.getByRole('button', { name: '搜索' }))
  expect(await screen.findByText('新出现的帖子')).toBeInTheDocument()
  expect(calls).toBe(2)
  expect(cursors).toEqual([null, null])
})

it.each(['clear', 'search', 'type', 'leave', 'back'] as const)(
  '重复搜索等待期间，后续操作 %s 不被旧搜索覆盖',
  async (action) => {
    const started = deferred()
    const gate = deferred()
    let goCalls = 0
    server.use(
      mockHttp.get('http://localhost/api/v1/search/hot', () =>
        HttpResponse.json({ data: { items: [] } }),
      ),
      mockHttp.get('http://localhost/api/v1/discover', () =>
        HttpResponse.json({ data: { items: [], next_cursor: null } }),
      ),
      mockHttp.get('http://localhost/api/v1/search/posts', async ({ request }) => {
        const keyword = new URL(request.url).searchParams.get('q')
        if (keyword === 'go' && ++goCalls === 2) {
          started.resolve()
          await gate.promise
        }
        return HttpResponse.json({ data: { items: [], next_cursor: null } })
      }),
      mockHttp.get('http://localhost/api/v1/search/users', () =>
        HttpResponse.json({ data: { items: [], next_cursor: null } }),
      ),
    )
    const { router } = renderDiscover('/discover', false)
    await screen.findByText('暂时没有热搜词。')
    await userEvent.type(screen.getByLabelText('搜索帖子或用户'), 'go')
    await userEvent.click(screen.getByRole('button', { name: '搜索' }))
    await screen.findByText('没有找到相关帖子')
    await userEvent.click(screen.getByRole('button', { name: '搜索' }))
    await started.promise
    try {
      let expected: string
      if (action === 'clear') {
        await userEvent.click(screen.getByRole('button', { name: '清除' }))
        expected = '/discover'
      } else if (action === 'search') {
        const input = screen.getByLabelText('搜索帖子或用户')
        await userEvent.clear(input)
        await userEvent.type(input, 'react')
        await userEvent.click(screen.getByRole('button', { name: '搜索' }))
        expected = '/discover?q=react'
      } else if (action === 'type') {
        await userEvent.click(screen.getByRole('tab', { name: '用户' }))
        expected = '/discover?q=go&type=users'
      } else if (action === 'leave') {
        await userEvent.click(screen.getByRole('link', { name: /热榜/ }))
        expected = '/hot'
      } else {
        await act(() => router.navigate(-1))
        expected = '/discover'
      }
      await act(async () => gate.resolve())
      await waitFor(() => expect(queryClient.isFetching()).toBe(0))
      expect(screen.getByTestId('location').textContent).toBe(expected)
    } finally {
      gate.resolve()
    }
  },
)

it.each([
  { raw: '😀'.repeat(30), normalized: '😀'.repeat(30) },
  { raw: '𠮷'.repeat(50), normalized: '𠮷'.repeat(50) },
  {
    raw: `\u0085 ${'😀'.repeat(25)}${' '.repeat(60)}\u0085${'𠮷'.repeat(24)} \u0085`,
    normalized: `${'😀'.repeat(25)} ${'𠮷'.repeat(24)}`,
  },
])('合法 Unicode 关键词完整提交：$normalized', async ({ raw, normalized }) => {
  const keywords: (string | null)[] = []
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', () =>
      HttpResponse.json({ data: { items: [] } }),
    ),
    mockHttp.get('http://localhost/api/v1/discover', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
    mockHttp.get('http://localhost/api/v1/search/posts', ({ request }) => {
      keywords.push(new URL(request.url).searchParams.get('q'))
      return HttpResponse.json({ data: { items: [], next_cursor: null } })
    }),
  )
  renderDiscover('/discover', false)
  await screen.findByText('暂时没有热搜词。')
  const user = userEvent.setup()
  const input = screen.getByLabelText('搜索帖子或用户')
  await user.click(input)
  await user.paste(raw)
  expect(input).toHaveValue(raw)
  await user.click(screen.getByRole('button', { name: '搜索' }))
  await screen.findByText('没有找到相关帖子')
  expect(keywords).toEqual([normalized])
})

it('规范化后超过 50 个码点时保留输入并阻止搜索', async () => {
  const keywords: string[] = []
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', () =>
      HttpResponse.json({ data: { items: [] } }),
    ),
    mockHttp.get('http://localhost/api/v1/discover', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
    mockHttp.get('http://localhost/api/v1/search/posts', ({ request }) => {
      keywords.push(request.url)
      return HttpResponse.json({ data: { items: [], next_cursor: null } })
    }),
  )
  renderDiscover('/discover', false)
  await screen.findByText('暂时没有热搜词。')
  const user = userEvent.setup()
  const input = screen.getByLabelText('搜索帖子或用户')
  const raw = '😀'.repeat(51)
  await user.click(input)
  await user.paste(raw)
  await user.click(screen.getByRole('button', { name: '搜索' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('搜索关键词不能超过 50 个字符')
  expect(input).toHaveValue(raw)
  expect(keywords).toEqual([])
  expect(screen.getByTestId('location').textContent).toBe('/discover')
})

it.each([false, true])('热搜缓存过期后清除搜索会刷新榜单，初始为空：%s', async (empty) => {
  let calls = 0
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', () => {
      calls++
      return HttpResponse.json({
        data: { items: calls > 1
          ? [{ keyword: '新热搜', search_count: 2 }]
          : empty ? [] : [{ keyword: '旧热搜', search_count: 1 }] },
      })
    }),
    mockHttp.get('http://localhost/api/v1/discover', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
    mockHttp.get('http://localhost/api/v1/search/posts', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
  )
  renderDiscover('/discover', false)
  await screen.findByText(empty ? '暂时没有热搜词。' : '旧热搜')
  await userEvent.type(screen.getByLabelText('搜索帖子或用户'), 'go')
  await userEvent.click(screen.getByRole('button', { name: '搜索' }))
  await screen.findByText('没有找到相关帖子')
  vi.spyOn(Date, 'now').mockReturnValue(Date.now() + 60_001)
  await userEvent.click(screen.getByRole('button', { name: '清除' }))
  expect(await screen.findByText('新热搜')).toBeInTheDocument()
  expect(screen.queryByText('旧热搜')).not.toBeInTheDocument()
  expect(calls).toBe(2)
})

it('热搜在发现页停留期间每分钟刷新', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  let calls = 0
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', () => {
      calls++
      return HttpResponse.json({
        data: { items: [{ keyword: `热搜第${calls}版`, search_count: calls }] },
      })
    }),
    mockHttp.get('http://localhost/api/v1/discover', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
  )
  renderDiscover('/discover', false)
  await screen.findByText('热搜第1版')
  await act(() => vi.advanceTimersByTimeAsync(60_000))
  expect(await screen.findByText('热搜第2版')).toBeInTheDocument()
  expect(calls).toBe(2)
})

it('切换标签时重置目标查询，从第一页重新请求且不保留旧后续页', async () => {
  session.replace({ accessToken: 'a', expiresAt: Date.now() + 60000 })
  const epoch = session.get().epoch
  queryClient.setQueryData(sessionKey(epoch, 'me'), me)
  queryClient.setQueryData(sessionKey(epoch, 'search', 'users', 'go'), {
    pages: [
      { items: [{ ...bob, id: 'old-1', nickname: '旧用户一' }], next_cursor: 'c1' },
      { items: [{ ...bob, id: 'old-2', nickname: '旧用户二' }], next_cursor: null },
    ],
    pageParams: [undefined, 'c1'],
  })
  const userCursors: (string | null)[] = []
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', () =>
      HttpResponse.json({ data: { items: [] } }),
    ),
    mockHttp.get('http://localhost/api/v1/discover', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
    mockHttp.get('http://localhost/api/v1/search/posts', () =>
      HttpResponse.json({
        data: { items: [makePost('p1', '搜索到的帖子')], next_cursor: null },
      }),
    ),
    mockHttp.get('http://localhost/api/v1/search/users', ({ request }) => {
      userCursors.push(new URL(request.url).searchParams.get('cursor'))
      return HttpResponse.json({
        data: {
          items: [{ ...bob, id: 'new-1', nickname: '新用户' }],
          next_cursor: null,
        },
      })
    }),
  )
  renderDiscover('/discover?q=go', false)
  expect(await screen.findByText('搜索到的帖子')).toBeInTheDocument()
  await userEvent.click(screen.getByRole('tab', { name: '用户' }))
  expect(await screen.findByText('新用户')).toBeInTheDocument()
  expect(screen.queryByText('旧用户一')).not.toBeInTheDocument()
  expect(screen.queryByText('旧用户二')).not.toBeInTheDocument()
  expect(userCursors).toEqual([null])
  const cached = queryClient.getQueryData<{
    pages: { items: { id: string }[] }[]
  }>(sessionKey(epoch, 'search', 'users', 'go'))
  expect(cached?.pages).toHaveLength(1)
  expect(cached?.pages[0].items[0].id).toBe('new-1')
})

it('再次点击热搜词时重置已缓存的多页帖子搜索', async () => {
  session.replace({ accessToken: 'a', expiresAt: Date.now() + 60000 })
  const epoch = session.get().epoch
  queryClient.setQueryData(sessionKey(epoch, 'me'), me)
  queryClient.setQueryData(sessionKey(epoch, 'search', 'posts', 'golang'), {
    pages: [
      { items: [makePost('old-1', '旧帖子一')], next_cursor: 'c1' },
      { items: [makePost('old-2', '旧帖子二')], next_cursor: null },
    ],
    pageParams: [undefined, 'c1'],
  })
  const cursors: (string | null)[] = []
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', () =>
      HttpResponse.json({
        data: { items: [{ keyword: 'golang', search_count: 5 }] },
      }),
    ),
    mockHttp.get('http://localhost/api/v1/discover', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
    mockHttp.get('http://localhost/api/v1/search/posts', ({ request }) => {
      cursors.push(new URL(request.url).searchParams.get('cursor'))
      return HttpResponse.json({
        data: { items: [makePost('fresh', '重新加载的帖子')], next_cursor: null },
      })
    }),
  )
  renderDiscover('/discover', false)
  await screen.findByText('golang')
  await userEvent.click(screen.getByRole('button', { name: /golang/ }))
  expect(await screen.findByText('重新加载的帖子')).toBeInTheDocument()
  expect(screen.queryByText('旧帖子一')).not.toBeInTheDocument()
  expect(screen.queryByText('旧帖子二')).not.toBeInTheDocument()
  expect(cursors).toEqual([null])
})

it('空值提交不请求并给出提示，清除搜索返回发现模式', async () => {
  let searchCalls = 0
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', () =>
      HttpResponse.json({
        data: { items: [{ keyword: 'golang', search_count: 2 }] },
      }),
    ),
    mockHttp.get('http://localhost/api/v1/discover', () =>
      HttpResponse.json({
        data: { items: [makePost('d1', '发现推荐帖')], next_cursor: null },
      }),
    ),
    mockHttp.get('http://localhost/api/v1/search/posts', () => {
      searchCalls++
      return HttpResponse.json({
        data: { items: [makePost('p1', '搜索结果帖')], next_cursor: null },
      })
    }),
  )
  renderDiscover('/discover?q=go')
  expect(await screen.findByText('搜索结果帖')).toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: '清除' }))
  expect(await screen.findByText('发现推荐帖')).toBeInTheDocument()
  expect(await screen.findByText('golang')).toBeInTheDocument()
  const input = screen.getByLabelText('搜索帖子或用户')
  await userEvent.clear(input)
  await userEvent.type(input, '   ')
  await userEvent.click(screen.getByRole('button', { name: '搜索' }))
  expect(await screen.findByText('请输入搜索关键词')).toBeInTheDocument()
  expect(searchCalls).toBe(1)
})

it('热搜词失败不阻塞推荐流，推荐失败可重试', async () => {
  let ready = false
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', () =>
      HttpResponse.json({}, { status: 503 }),
    ),
    mockHttp.get('http://localhost/api/v1/discover', () =>
      ready
        ? HttpResponse.json({
            data: { items: [makePost('p1', '重试后的推荐')], next_cursor: null },
          })
        : HttpResponse.json({}, { status: 503 }),
    ),
  )
  renderDiscover('/discover', false)
  expect(await screen.findByText('热搜暂时不可用')).toBeInTheDocument()
  const failure = await screen.findByRole(
    'alert',
    {},
    { timeout: 3000 },
  )
  expect(failure).toBeInTheDocument()
  ready = true
  await userEvent.click(screen.getByRole('button', { name: '重试' }))
  expect(await screen.findByText('重试后的推荐')).toBeInTheDocument()
})

it('patchPost 与 removePost 只修补当前 epoch 的发现与帖子搜索分页', () => {
  session.replace({ accessToken: 'a', expiresAt: Date.now() + 60000 })
  const epoch = session.get().epoch
  const post = makePost('p1', '旧内容')
  const discoverKey = sessionKey(epoch, 'discover')
  const postSearchKey = sessionKey(epoch, 'search', 'posts', 'go')
  const userSearchKey = sessionKey(epoch, 'search', 'users', 'go')
  const otherDiscoverKey = sessionKey(epoch + 5, 'discover')
  const page = (items: unknown[]) => ({
    pages: [{ items, next_cursor: null }],
    pageParams: [undefined],
  })
  queryClient.setQueryData(discoverKey, page([post]))
  queryClient.setQueryData(postSearchKey, page([post]))
  queryClient.setQueryData(userSearchKey, page([{ ...bob, id: 'p1' }]))
  queryClient.setQueryData(otherDiscoverKey, page([post]))
  void queryClient.invalidateQueries({ queryKey: postSearchKey, exact: true })

  patchPost('p1', { like_count: 9, content: '新内容' })
  const patchedDiscover = queryClient.getQueryData<{
    pages: { items: typeof post[] }[]
  }>(discoverKey)
  expect(patchedDiscover?.pages[0].items[0]).toMatchObject({
    like_count: 9,
    content: '新内容',
  })
  const patchedSearch = queryClient.getQueryData<{
    pages: { items: typeof post[] }[]
  }>(postSearchKey)
  expect(patchedSearch?.pages[0].items[0]).toMatchObject({
    like_count: 9,
    content: '新内容',
  })
  expect(queryClient.getQueryState(postSearchKey)?.isInvalidated).toBe(true)
  expect(
    queryClient.getQueryData<{ pages: { items: unknown[] }[] }>(userSearchKey)
      ?.pages[0].items[0],
  ).toMatchObject({ username: 'bob' })
  expect(
    queryClient.getQueryData<{ pages: { items: typeof post[] }[] }>(
      otherDiscoverKey,
    )?.pages[0].items[0],
  ).toMatchObject({ like_count: 3, content: '旧内容' })

  removePost('p1')
  expect(
    queryClient.getQueryData<{ pages: { items: unknown[] }[] }>(discoverKey)
      ?.pages[0].items,
  ).toHaveLength(0)
  expect(
    queryClient.getQueryData<{ pages: { items: unknown[] }[] }>(postSearchKey)
      ?.pages[0].items,
  ).toHaveLength(0)
  expect(queryClient.getQueryState(postSearchKey)?.isInvalidated).toBe(true)
  expect(
    queryClient.getQueryData<{ pages: { items: unknown[] }[] }>(userSearchKey)
      ?.pages[0].items,
  ).toHaveLength(1)
  expect(
    queryClient.getQueryData<{ pages: { items: unknown[] }[] }>(otherDiscoverKey)
      ?.pages[0].items,
  ).toHaveLength(1)
})

it('切换账号后等待与失败期间不展示旧会话结果，旧 epoch 查询被移除', async () => {
  const started = deferred()
  const gate = deferred()
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', () =>
      HttpResponse.json({ data: { items: [] } }),
    ),
    mockHttp.get('http://localhost/api/v1/discover', async ({ request }) => {
      if (request.headers.get('authorization') === 'Bearer a')
        return HttpResponse.json({
          data: { items: [makePost('old', 'A 的推荐')], next_cursor: null },
        })
      started.resolve()
      await gate.promise
      return HttpResponse.json({}, { status: 503 })
    }),
  )
  renderDiscover()
  expect(await screen.findByText('A 的推荐')).toBeInTheDocument()
  const oldEpoch = session.get().epoch
  act(() =>
    acceptLogin({
      access_token: 'b',
      expires_in: 60,
      user: { ...me, id: 'new-user' },
    }),
  )
  await started.promise
  expect(screen.queryByText('A 的推荐')).not.toBeInTheDocument()
  expect(
    queryClient.getQueryData(sessionKey(oldEpoch, 'discover')),
  ).toBeUndefined()
  gate.resolve()
  expect(
    await screen.findByRole('alert', {}, { timeout: 3000 }),
  ).toBeInTheDocument()
  expect(screen.queryByText('A 的推荐')).not.toBeInTheDocument()
  expect(
    queryClient.getQueryState(sessionKey(session.get().epoch, 'discover'))
      ?.status,
  ).toBe('error')
})

it('旧会话延迟响应不写入新会话查询', async () => {
  const started = deferred()
  const gate = deferred()
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', () =>
      HttpResponse.json({ data: { items: [] } }),
    ),
    mockHttp.get('http://localhost/api/v1/discover', async ({ request }) => {
      if (request.headers.get('authorization') === 'Bearer a') {
        started.resolve()
        await gate.promise
        return HttpResponse.json({
          data: { items: [makePost('old', '旧会话延迟帖子')], next_cursor: null },
        })
      }
      return HttpResponse.json({
        data: { items: [makePost('new', '新会话帖子')], next_cursor: null },
      })
    }),
  )
  renderDiscover()
  await started.promise
  act(() =>
    acceptLogin({
      access_token: 'b',
      expires_in: 60,
      user: { ...me, id: 'new-user' },
    }),
  )
  expect(await screen.findByText('新会话帖子')).toBeInTheDocument()
  gate.resolve()
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(screen.queryByText('旧会话延迟帖子')).not.toBeInTheDocument()
  expect(screen.getByText('新会话帖子')).toBeInTheDocument()
  const epoch = session.get().epoch
  const cached = queryClient.getQueryData<{
    pages: { items: { content: string }[] }[]
  }>(sessionKey(epoch, 'discover'))
  expect(cached?.pages[0].items[0].content).toBe('新会话帖子')
})

it('退出登录后使用新 epoch 匿名读取，不展示旧会话缓存', async () => {
  server.use(
    mockHttp.get('http://localhost/api/v1/search/hot', () =>
      HttpResponse.json({ data: { items: [] } }),
    ),
    mockHttp.get('http://localhost/api/v1/discover', ({ request }) => {
      const authed = request.headers.get('authorization') === 'Bearer a'
      return HttpResponse.json({
        data: {
          items: [
            authed
              ? makePost('old', '登录态推荐')
              : makePost('public', '匿名推荐'),
          ],
          next_cursor: null,
        },
      })
    }),
  )
  renderDiscover()
  expect(await screen.findByText('登录态推荐')).toBeInTheDocument()
  const oldEpoch = session.get().epoch
  act(() => session.replace())
  expect(await screen.findByText('匿名推荐')).toBeInTheDocument()
  expect(screen.queryByText('登录态推荐')).not.toBeInTheDocument()
  expect(
    queryClient.getQueryData(sessionKey(oldEpoch, 'discover')),
  ).toBeUndefined()
})
