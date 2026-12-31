import PostPage from '../pages/PostPage'
import NotificationsPage from '../pages/NotificationsPage'
import { afterAll, afterEach, beforeAll, expect, it } from 'vitest'
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryRouter,
  RouterProvider,
  Routes,
  Route,
} from 'react-router-dom'
import { http as mockHttp, HttpResponse } from 'msw'
import { setupServer } from 'msw/node'
import { http, request } from '../api/http'
import { queryClient } from '../app/queryClient'
import { commentsKey } from '../features/comments'
import { AuthProvider, acceptLogin } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { PostCard } from '../components/PostCard'
import { Compose } from '../features/Compose'
import AuthPage from '../pages/AuthPage'
import FeedPage from '../pages/FeedPage'
import { usePages } from '../features/posts'
const user = {
  id: '2131807509009141760',
  username: 'alice',
  nickname: 'Alice',
  avatar_url: '',
  bio: '',
  created_at: '2026-12-15T00:00:00Z',
  updated_at: '2026-12-15T00:00:00Z',
}
const post = {
  id: '2131807509009141761',
  content: '<script>hello</script>',
  author: user,
  like_count: 3,
  collect_count: 0,
  comment_count: 0,
  created_at: user.created_at,
  updated_at: user.updated_at,
}
const server = setupServer(
  mockHttp.get('http://localhost/api/v1/users/me', () =>
    HttpResponse.json({ data: user }),
  ),
  mockHttp.get('http://localhost/api/v1/auth/methods', () =>
    HttpResponse.json({
      data: {
        password: true,
        email_code: false,
        qr: false,
        oauth_providers: [],
      },
    }),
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
function renderPage(
  element: React.ReactNode,
  path = '/hot',
  authenticated = true,
) {
  if (authenticated) {
    session.replace({ accessToken: 'a', expiresAt: Date.now() + 60000 })
    queryClient.setQueryData(sessionKey(session.get().epoch, 'me'), user)
  }
  return render(
    <QueryClientProvider client={queryClient}>
      <AuthProvider>
        <RouterProvider
          router={createMemoryRouter([{ path: '*', element }], {
            initialEntries: [path],
          })}
        />
      </AuthProvider>
    </QueryClientProvider>,
  )
}
function deferred() {
  let resolve!: () => void
  const promise = new Promise<void>((done) => {
    resolve = done
  })
  return { promise, resolve }
}
function renderSubmission(kind: 'post' | 'comment') {
  if (kind === 'post') return renderPage(<Compose />, '/hot?compose=1')
  server.use(
    mockHttp.get('http://localhost/api/v1/posts/:id', () =>
      HttpResponse.json({ data: post }),
    ),
    mockHttp.get('http://localhost/api/v1/posts/:id/comments', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
    mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
      HttpResponse.json({ data: { liked: false, collected: false } }),
    ),
  )
  return renderPage(
    <Routes>
      <Route path="/posts/:postId" element={<PostPage />} />
    </Routes>,
    `/posts/${post.id}`,
  )
}
const submissionCases = [
  {
    kind: 'post' as const,
    label: '分享此刻的想法',
    button: '发帖',
    path: '/posts',
    draftName: 'post',
    warning: '帖子可能已经发布，请先确认再重试。',
    result: post,
  },
  {
    kind: 'comment' as const,
    label: '发表评论',
    button: '发表评论',
    path: `/posts/${post.id}/comments`,
    draftName: `comment:${post.id}`,
    warning: '评论可能已经发布，请先确认再重试。',
    result: {
      comment: {
        ...post,
        id: '2131807509009141762',
        content: '提交正文',
        root_id: null,
        parent_id: null,
        reply_to_user: null,
        reply_count: 0,
        like_count: 0,
        liked: false,
        preview_replies: [],
        relation: null,
      },
      comment_count: 1,
      root: null,
    },
  },
]
it.each(submissionCases)('$kind 提交期间禁止编辑正文', async (test) => {
  const gate = deferred()
  let sent: unknown
  server.use(
    mockHttp.post(`http://localhost/api/v1${test.path}`, async ({ request }) => {
      sent = await request.json()
      await gate.promise
      return HttpResponse.json({ data: test.result })
    }),
  )
  renderSubmission(test.kind)
  const input = await screen.findByLabelText(test.label)
  await userEvent.type(input, '提交正文')
  await userEvent.click(screen.getByRole('button', { name: test.button }))
  expect(input).toBeDisabled()
  await userEvent.type(input, '等待时新增的文字')
  expect(input).toHaveValue('提交正文')
  await waitFor(() => expect(sent).toEqual({ content: '提交正文' }))
  gate.resolve()
  if (test.kind === 'post') {
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  } else {
    await screen.findByText('提交正文')
    expect(input).toBeEnabled()
    expect(input).toHaveValue('')
  }
})
it.each(
  submissionCases.flatMap((test) =>
    ['expired', 'unauthorized'].map((reason) => ({ ...test, reason })),
  ),
)('$kind 提交中发生 $reason，恢复后先核对结果', async (test) => {
  const gate = deferred(),
    started = deferred(),
    responded = deferred()
  const interceptor = http.interceptors.response.use((response) => {
    if (response.config.method === 'post') responded.resolve()
    return response
  })
  try {
    let calls = 0
    server.use(
      mockHttp.post(`http://localhost/api/v1${test.path}`, async () => {
        calls++
        started.resolve()
        await gate.promise
        return HttpResponse.json({ data: test.result })
      }),
    )
    renderSubmission(test.kind)
    await userEvent.type(await screen.findByLabelText(test.label), '提交正文')
    await userEvent.click(screen.getByRole('button', { name: test.button }))
    await started.promise
    if (test.reason === 'unauthorized') {
      server.use(
        mockHttp.get('http://localhost/api/v1/users/me', () =>
          HttpResponse.json({}, { status: 401 }),
        ),
      )
      await act(async () => {
        await request('/users/me', { auth: true }).catch(() => {})
      })
      server.use(
        mockHttp.get('http://localhost/api/v1/users/me', () =>
          HttpResponse.json({ data: user }),
        ),
      )
    } else {
      act(() => session.replace(undefined, true, 'expired'))
    }
    expect(
      JSON.parse(sessionStorage.getItem('gopulse.drafts.v1')!)[test.draftName],
    ).toMatchObject({ content: '提交正文', uncertain: true })
    act(() => acceptLogin({ access_token: 'new-token', expires_in: 60, user }))
    const restored = await screen.findByLabelText(test.label)
    expect(restored).toHaveValue('提交正文')
    expect(restored).toBeEnabled()
    expect(screen.getByText(test.warning)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: test.button })).toBeNull()
    await act(async () => {
      gate.resolve()
      await responded.promise
    })
    expect(restored).toHaveValue('提交正文')
    expect(screen.getByText(test.warning)).toBeInTheDocument()
    expect(calls).toBe(1)
  } finally {
    http.interceptors.response.eject(interceptor)
  }
})
it('评论发布成功后，迟到的旧列表不能覆盖新评论', async () => {
  const gate = deferred(),
    started = deferred()
  const comment = {
    ...post,
    id: '2131807509009141762',
    content: '新评论',
    root_id: null,
    parent_id: null,
    reply_to_user: null,
    reply_count: 0,
    like_count: 0,
    liked: false,
    preview_replies: [],
    relation: null,
  }
  renderSubmission('comment')
  await screen.findByText('还没有评论。')
  server.use(
    mockHttp.get('http://localhost/api/v1/posts/:id/comments', async () => {
      started.resolve()
      await gate.promise
      return HttpResponse.json({ data: { items: [], next_cursor: null } })
    }),
    mockHttp.post('http://localhost/api/v1/posts/:id/comments', () =>
      HttpResponse.json({
        data: { comment, comment_count: 1, root: null },
      }),
    ),
  )
  await userEvent.click(
    screen.getByRole('button', { name: '重新从第一页加载评论' }),
  )
  await started.promise
  await userEvent.type(screen.getByLabelText('发表评论'), '新评论')
  await userEvent.click(screen.getByRole('button', { name: '发表评论' }))
  await screen.findByText('新评论')
  expect(queryClient.getQueryState(commentsKey(post.id))?.fetchStatus).toBe(
    'idle',
  )
  gate.resolve()
  await waitFor(() =>
    expect(queryClient.getQueryState(commentsKey(post.id))?.fetchStatus).toBe(
      'idle',
    ),
  )
  expect(screen.getByRole('heading', { name: '评论 1' })).toBeInTheDocument()
  expect(screen.getByText('新评论')).toBeInTheDocument()
  expect(screen.queryByText('还没有评论。')).toBeNull()
  expect(queryClient.getQueryData(commentsKey(post.id))).toMatchObject({
    pages: [{ items: [comment] }],
  })
})
function ListProbe({ path }: { path: string }) {
  const query = usePages(['retry-test', path], path)
  return <p>{query.isError ? '列表加载失败' : '正在加载列表'}</p>
}
it.each([
  { path: '/posts/1/comments', status: 404, calls: 1 },
  { path: '/users/1/posts', status: 403, calls: 1 },
  { path: '/posts/1/comments', status: 503, calls: 2 },
  { path: '/feed', status: 503, calls: 1 },
])('$path 的 $status 按错误分类重试', async (test) => {
  let calls = 0
  server.use(
    mockHttp.get(`http://localhost/api/v1${test.path}`, () => {
      calls++
      return HttpResponse.json({}, { status: test.status })
    }),
  )
  renderPage(<ListProbe path={test.path} />)
  await screen.findByText('列表加载失败', {}, { timeout: 2500 })
  expect(calls).toBe(test.calls)
})
it('互动未知时只发送 PUT，晚到 GET 不覆盖写入', async () => {
  let release!: () => void
  const gate = new Promise<void>((resolve) => {
      release = resolve
    }),
    methods: string[] = []
  server.use(
    mockHttp.get('http://localhost/api/v1/posts/:id/interaction', async () => {
      await gate
      return HttpResponse.json({ data: { liked: false, collected: false } })
    }),
    mockHttp.put('http://localhost/api/v1/posts/:id/like', ({ request }) => {
      methods.push(request.method)
      return HttpResponse.json({ data: { liked: true, like_count: 4 } })
    }),
  )
  renderPage(<PostCard post={post} />)
  expect(screen.getByText('<script>hello</script>')).toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: /点赞，当前 3 次/ }))
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: /取消点赞/ }),
    ).toHaveAttribute('aria-pressed', 'true'),
  )
  release()
  expect(methods).toEqual(['PUT'])
  await waitFor(() =>
    expect(
      queryClient.getQueryData(
        sessionKey(session.get().epoch, 'interaction', post.id),
      ),
    ).toMatchObject({ liked: true }),
  )
})
it.each([0, 500, 502, 503, 504])(
  '发帖 %i 保留正文且不自动重发',
  async (status) => {
    let calls = 0
    server.use(
      mockHttp.post('http://localhost/api/v1/posts', () => {
        calls++
        return status === 0
          ? HttpResponse.error()
          : HttpResponse.json({}, { status })
      }),
    )
    renderPage(<Compose />, '/hot?compose=1')
    await userEvent.type(screen.getByLabelText('分享此刻的想法'), '测试正文')
    await userEvent.click(screen.getByRole('button', { name: '发帖' }))
    expect(
      await screen.findByText('帖子可能已经发布，请先确认再重试。'),
    ).toBeInTheDocument()
    expect(screen.getByLabelText('分享此刻的想法')).toHaveValue('测试正文')
    expect(
      screen.getByRole('link', { name: '先到我的帖子确认' }),
    ).toBeInTheDocument()
    expect(calls).toBe(1)
  },
)
it('Feed 原样回传游标并按 ID 去重', async () => {
  const cursor = '1790000000000:2131807509009141761',
    received: (string | null)[] = []
  server.use(
    mockHttp.get('http://localhost/api/v1/feed', ({ request }) => {
      const value = new URL(request.url).searchParams.get('cursor')
      received.push(value)
      return HttpResponse.json({
        data: { items: [post], next_cursor: value ? null : cursor },
      })
    }),
    mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
      HttpResponse.json({ data: { liked: false, collected: false } }),
    ),
  )
  renderPage(<FeedPage />)
  await screen.findByText('<script>hello</script>')
  await userEvent.click(screen.getByRole('button', { name: '加载更多' }))
  await screen.findByText('没有更多了')
  expect(received).toEqual([null, cursor])
  expect(screen.getAllByText('<script>hello</script>')).toHaveLength(1)
})
it('登录 401 使用统一文案', async () => {
  server.use(
    mockHttp.post('http://localhost/api/v1/auth/login', () =>
      HttpResponse.json({}, { status: 401 }),
    ),
  )
  renderPage(<AuthPage />, '/login', false)
  await userEvent.type(screen.getByLabelText('用户名'), 'alice')
  await userEvent.type(screen.getByLabelText('密码'), 'password')
  await userEvent.click(screen.getByRole('button', { name: '登录' }))
  expect(await screen.findByText('用户名或密码不正确。')).toBeInTheDocument()
})
it('点赞失败回滚选中状态并保留计数', async () => {
  server.use(
    mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
      HttpResponse.json({ data: { liked: false, collected: false } }),
    ),
    mockHttp.put('http://localhost/api/v1/posts/:id/like', () =>
      HttpResponse.json({}, { status: 503 }),
    ),
  )
  renderPage(<PostCard post={post} />)
  await userEvent.click(screen.getByRole('button', { name: /点赞，当前 3 次/ }))
  await screen.findByText('服务暂时不可用，请稍后重试。')
  expect(
    screen.getByRole('button', { name: /点赞，当前 3 次/ }),
  ).toHaveAttribute('aria-pressed', 'false')
})
it('登录 429 倒计时期间禁止重复提交', async () => {
  let calls = 0
  server.use(
    mockHttp.post('http://localhost/api/v1/auth/login', () => {
      calls++
      return HttpResponse.json(
        {},
        { status: 429, headers: { 'Retry-After': '1' } },
      )
    }),
  )
  renderPage(<AuthPage />, '/login', false)
  await userEvent.type(screen.getByLabelText('用户名'), 'alice')
  await userEvent.type(screen.getByLabelText('密码'), 'password')
  await userEvent.click(screen.getByRole('button', { name: '登录' }))
  expect(
    await screen.findByRole('button', { name: '请 1 秒后再试' }),
  ).toBeDisabled()
  expect(calls).toBe(1)
  await waitFor(
    () => expect(screen.getByRole('button', { name: '登录' })).toBeEnabled(),
    { timeout: 2000 },
  )
})

it.each([0, 500, 502, 503, 504])(
  '评论 %i 保留正文并要求明确确认',
  async (status) => {
    let calls = 0
    server.use(
      mockHttp.get('http://localhost/api/v1/posts/:id', () =>
        HttpResponse.json({ data: post }),
      ),
      mockHttp.get('http://localhost/api/v1/posts/:id/comments', () =>
        HttpResponse.json({ data: { items: [], next_cursor: null } }),
      ),
      mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
        HttpResponse.json({ data: { liked: false, collected: false } }),
      ),
      mockHttp.post('http://localhost/api/v1/posts/:id/comments', () => {
        calls++
        return status === 0
          ? HttpResponse.error()
          : HttpResponse.json({}, { status })
      }),
    )
    renderPage(
      <Routes>
        <Route path="/posts/:postId" element={<PostPage />} />
      </Routes>,
      `/posts/${post.id}`,
    )
    await userEvent.type(await screen.findByLabelText('发表评论'), '测试评论')
    await userEvent.click(screen.getByRole('button', { name: '发表评论' }))
    expect(
      await screen.findByText('评论可能已经发布，请先确认再重试。'),
    ).toBeInTheDocument()
    expect(screen.getByLabelText('发表评论')).toHaveValue('测试评论')
    expect(
      screen.getByRole('button', { name: '未发布，重新提交' }),
    ).toBeInTheDocument()
    expect(calls).toBe(1)
  },
)
it('全部已读不预先改写缓存，刷新保留执行后新通知的未读状态', async () => {
  let complete = false,
    release!: () => void
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  const original = {
    id: '10',
    actor: user,
    type: 1,
    post_id: post.id,
    is_read: false,
    created_at: user.created_at,
  }
  server.use(
    mockHttp.get('http://localhost/api/v1/notifications/unread-count', () =>
      HttpResponse.json({ data: { unread_count: complete ? 1 : 2 } }),
    ),
    mockHttp.get('http://localhost/api/v1/notifications', () =>
      HttpResponse.json({
        data: {
          items: complete
            ? [
                { ...original, id: '11' },
                { ...original, is_read: true },
              ]
            : [original],
          next_cursor: null,
        },
      }),
    ),
    mockHttp.post(
      'http://localhost/api/v1/notifications/read-all',
      async () => {
        await gate
        complete = true
        return HttpResponse.json({ data: { updated_count: 99 } })
      },
    ),
  )
  renderPage(<NotificationsPage />)
  await screen.findByText('2 条未读')
  await userEvent.click(screen.getByRole('button', { name: '全部标为已读' }))
  expect(
    screen.getByText(/服务端执行前新到的通知也可能被标为已读/),
  ).toBeInTheDocument()
  await userEvent.click(
    screen.getByRole('button', { name: '确认全部标为已读' }),
  )
  expect(screen.getAllByText('未读')).toHaveLength(1)
  release()
  await screen.findByText('1 条未读')
  expect(screen.getAllByText('未读')).toHaveLength(1)
  expect(screen.getAllByText('赞了你的帖子')).toHaveLength(2)
})

it('401 前保存草稿，同一用户重新登录后恢复', async () => {
  renderPage(<Compose />, '/hot?compose=1')
  await userEvent.type(screen.getByLabelText('分享此刻的想法'), '保留这段草稿')
  act(() => session.replace(undefined, true, 'unauthorized'))
  expect(
    JSON.parse(sessionStorage.getItem('gopulse.drafts.v1')!).post.content,
  ).toBe('保留这段草稿')
  act(() => acceptLogin({ access_token: 'new-token', expires_in: 60, user }))
  expect(await screen.findByLabelText('分享此刻的想法')).toHaveValue(
    '保留这段草稿',
  )
})
it('更换用户后清除上一用户的草稿', () => {
  sessionStorage.setItem(
    'gopulse.drafts.v1',
    JSON.stringify({
      post: { userId: user.id, content: '旧用户草稿', uncertain: true },
    }),
  )
  acceptLogin({
    access_token: 'b',
    expires_in: 60,
    user: { ...user, id: '2131807509009141762' },
  })
  expect(sessionStorage.getItem('gopulse.drafts.v1')).toBeNull()
})

it('切换会话后旧互动请求不阻塞新会话按钮', async () => {
  let release!: () => void, started!: () => void
  const gate = new Promise<void>((resolve) => {
      release = resolve
    }),
    ready = new Promise<void>((resolve) => {
      started = resolve
    })
  server.use(
    mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
      HttpResponse.json({ data: { liked: false, collected: false } }),
    ),
    mockHttp.put('http://localhost/api/v1/posts/:id/like', async () => {
      started()
      await gate
      return HttpResponse.json({ data: { liked: true, like_count: 4 } })
    }),
  )
  renderPage(<PostCard post={post} />)
  await userEvent.click(screen.getByRole('button', { name: /点赞，当前 3 次/ }))
  await ready
  act(() =>
    acceptLogin({
      access_token: 'b',
      expires_in: 60,
      user: { ...user, id: '2131807509009141762' },
    }),
  )
  expect(
    await screen.findByRole('button', { name: /点赞，当前 3 次/ }),
  ).toBeEnabled()
  release()
  await waitFor(() =>
    expect(
      queryClient.getQueryData(
        sessionKey(session.get().epoch, 'interaction', post.id),
      ),
    ).toMatchObject({ liked: false }),
  )
  expect(session.get().accessToken).toBe('b')
})
