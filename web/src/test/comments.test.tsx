import PostPage from '../pages/PostPage'
import NotificationsPage from '../pages/NotificationsPage'
import { afterAll, afterEach, beforeAll, expect, it } from 'vitest'
import { act, render, screen, waitFor, within } from '@testing-library/react'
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
import { http } from '../api/http'
import type { Author, Comment, Notification, Post } from '../api/types'
import { queryClient } from '../app/queryClient'
import { AuthProvider } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { commentsKey, repliesKey } from '../features/comments'

const alice: Author = {
  id: '7',
  username: 'alice',
  nickname: 'Alice',
  avatar_url: '',
}
const bob: Author = {
  id: '8',
  username: 'bob',
  nickname: 'Bob',
  avatar_url: '',
}
const carol: Author = {
  id: '9',
  username: 'carol',
  nickname: 'Carol',
  avatar_url: '',
}
const dave: Author = {
  id: '10',
  username: 'dave',
  nickname: 'Dave',
  avatar_url: '',
}
const me = {
  ...alice,
  bio: '',
  created_at: '2026-12-15T00:00:00Z',
  updated_at: '2026-12-15T00:00:00Z',
}
const post: Post = {
  id: '1000',
  content: '帖子正文',
  author: bob,
  like_count: 0,
  collect_count: 0,
  comment_count: 1,
  created_at: '2026-12-20T10:00:00Z',
  updated_at: '2026-12-20T10:00:00Z',
}
function makeComment(
  id: string,
  author: Author,
  overrides: Partial<Comment> = {},
): Comment {
  return {
    id,
    post_id: post.id,
    content: `评论 ${id}`,
    author,
    root_id: null,
    parent_id: null,
    reply_to_user: null,
    reply_count: 0,
    like_count: 0,
    liked: false,
    preview_replies: [],
    relation: null,
    created_at: '2026-12-20T10:01:00Z',
    ...overrides,
  }
}
function makeReply(
  id: string,
  author: Author,
  rootId: string,
  parentId: string,
  replyTo: Author,
  overrides: Partial<Comment> = {},
): Comment {
  return makeComment(id, author, {
    root_id: rootId,
    parent_id: parentId,
    reply_to_user: replyTo,
    ...overrides,
  })
}
function deferred() {
  let resolve!: () => void
  const promise = new Promise<void>((done) => {
    resolve = done
  })
  return { promise, resolve }
}
const server = setupServer(
  mockHttp.get('http://localhost/api/v1/users/me', () =>
    HttpResponse.json({ data: me }),
  ),
  mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
    HttpResponse.json({ data: { liked: false, collected: false } }),
  ),
  mockHttp.get('http://localhost/api/v1/users/:id/follow', () =>
    HttpResponse.json({
      data: { following: false, followed_by: false, mutual: false },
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
  path: string,
  authenticated = true,
) {
  if (authenticated && !session.get().accessToken) {
    session.replace({ accessToken: 'a', expiresAt: Date.now() + 60000 })
    queryClient.setQueryData(sessionKey(session.get().epoch, 'me'), me)
  }
  return render(
    <QueryClientProvider client={queryClient}>
      <AuthProvider>
        <RouterProvider
          router={createMemoryRouter(
            [
              {
                path: '*',
                element: (
                  <Routes>
                    <Route path="/posts/:postId" element={<PostPage />} />
                    <Route path="*" element={element} />
                  </Routes>
                ),
              },
            ],
            { initialEntries: [path] },
          )}
        />
      </AuthProvider>
    </QueryClientProvider>,
  )
}

function mockPostPage(
  comments: Comment[],
  options: {
    commentsNextCursor?: string | null
    postOverride?: Partial<Post>
  } = {},
) {
  server.use(
    mockHttp.get('http://localhost/api/v1/posts/:id', () =>
      HttpResponse.json({ data: { ...post, ...options.postOverride } }),
    ),
    mockHttp.get('http://localhost/api/v1/posts/:id/comments', () =>
      HttpResponse.json({
        data: {
          items: comments,
          next_cursor: options.commentsNextCursor ?? null,
        },
      }),
    ),
  )
}

it('评论点赞使用响应计数更新缓存并支持失败回滚', async () => {
  const methods: string[] = []
  let fail = false
  const root = makeComment('100', bob, { like_count: 2, liked: false })
  mockPostPage([root])
  server.use(
    mockHttp.put('http://localhost/api/v1/comments/:commentId/like', () => {
      methods.push('PUT')
      if (fail) return HttpResponse.json({}, { status: 503 })
      return HttpResponse.json({ data: { liked: true, like_count: 3 } })
    }),
    mockHttp.delete(
      'http://localhost/api/v1/comments/:commentId/like',
      () => {
        methods.push('DELETE')
        return HttpResponse.json({ data: { liked: false, like_count: 2 } })
      },
    ),
  )
  renderPage(<p>fallback</p>, `/posts/${post.id}`)
  await screen.findByText('评论 100')
  await userEvent.click(
    screen.getByRole('button', { name: '点赞，当前 2 次' }),
  )
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: '取消点赞，当前 3 次' }),
    ).toHaveAttribute('aria-pressed', 'true'),
  )
  expect(methods).toEqual(['PUT'])

  await userEvent.click(
    screen.getByRole('button', { name: '取消点赞，当前 3 次' }),
  )
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: '点赞，当前 2 次' }),
    ).toHaveAttribute('aria-pressed', 'false'),
  )
  expect(methods).toEqual(['PUT', 'DELETE'])

  fail = true
  await userEvent.click(
    screen.getByRole('button', { name: '点赞，当前 2 次' }),
  )
  expect(
    await screen.findByText('服务暂时不可用，请稍后重试。'),
  ).toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: '点赞，当前 2 次' }),
  ).toHaveAttribute('aria-pressed', 'false')
})

it('展开回复列表并提交回复携带 parent_id 修补计数与缓存', async () => {
  const reply1 = makeReply('101', bob, '100', '100', bob, {
    content: '第一条回复',
  })
  const root = makeComment('100', bob, {
    content: '楼层评论',
    reply_count: 1,
    preview_replies: [reply1],
  })
  const newReply = makeReply('102', alice, '100', '100', bob, {
    content: '新回复',
  })
  let sent: unknown
  let postCalls = 0
  mockPostPage([root])
  server.use(
    mockHttp.get(
      'http://localhost/api/v1/posts/:id/comments/:commentId/replies',
      () =>
        HttpResponse.json({
          data: { items: [reply1], next_cursor: null },
        }),
    ),
    mockHttp.post('http://localhost/api/v1/posts/:id/comments', async ({ request }) => {
      postCalls++
      sent = await request.json()
      return HttpResponse.json({
        data: { comment: newReply, comment_count: 2, root: { id: '100', reply_count: 2 } },
      })
    }),
  )
  renderPage(<p>fallback</p>, `/posts/${post.id}`)
  await screen.findByText('楼层评论')
  expect(screen.getAllByText('第一条回复')).toHaveLength(1)

  await userEvent.click(
    screen.getByRole('button', { name: '查看全部 1 条回复' }),
  )
  await screen.findByText('第一条回复')
  expect(screen.getAllByText('第一条回复')).toHaveLength(1)
  expect(
    queryClient.getQueryData(repliesKey(post.id, '100')),
  ).toMatchObject({ pages: [{ items: [reply1] }] })

  const rootEl = document.getElementById('comment-100')!
  await userEvent.click(
    within(rootEl).getAllByRole('button', { name: '回复' })[0],
  )
  const form = screen.getByLabelText('回复 @Bob')
  await userEvent.type(form, '新回复')
  await userEvent.click(screen.getByRole('button', { name: '发表回复' }))
  await waitFor(() => expect(postCalls).toBe(1))
  expect(sent).toEqual({ content: '新回复', parent_id: '100' })
  await screen.findByText('新回复')
  expect(screen.getAllByText('新回复')).toHaveLength(1)
  expect(queryClient.getQueryData<Post>(['post', post.id])?.comment_count).toBe(2)
  const comments = queryClient.getQueryData<{
    pages: { items: Comment[] }[]
  }>(commentsKey(post.id))
  expect(comments?.pages[0].items[0].reply_count).toBe(2)
  expect(comments?.pages[0].items[0].preview_replies.map((item) => item.id)).toEqual([
    '101',
    '102',
  ])
  const replies = queryClient.getQueryData<{
    pages: { items: Comment[] }[]
  }>(repliesKey(post.id, '100'))
  expect(replies?.pages[0].items.map((item) => item.id)).toEqual([
    '101',
    '102',
  ])
})

it('回复结果未知时刷新确认读取收起楼层的全部分页', async () => {
  const reply1 = makeReply('101', bob, '100', '100', bob, {
    content: '已有回复',
  })
  const newReply = makeReply('102', alice, '100', '100', bob, {
    content: '未确认的回复',
  })
  const root = makeComment('100', bob, {
    content: '楼层评论',
    reply_count: 1,
    preview_replies: [reply1],
  })
  const replyCursors: (string | null)[] = []
  let postCalls = 0
  let commentListCalls = 0
  mockPostPage([root])
  server.use(
    mockHttp.get('http://localhost/api/v1/posts/:id', () =>
      HttpResponse.json({ data: post }),
    ),
    mockHttp.get('http://localhost/api/v1/posts/:id/comments', () => {
      commentListCalls++
      return HttpResponse.json({
        data: { items: [root], next_cursor: null },
      })
    }),
    mockHttp.get(
      'http://localhost/api/v1/posts/:id/comments/:commentId/replies',
      ({ request }) => {
        const cursor = new URL(request.url).searchParams.get('cursor')
        replyCursors.push(cursor)
        return cursor === 'r2'
          ? HttpResponse.json({
              data: { items: [newReply], next_cursor: null },
            })
          : HttpResponse.json({
              data: { items: [reply1], next_cursor: 'r2' },
            })
      },
    ),
    mockHttp.post('http://localhost/api/v1/posts/:id/comments', () => {
      postCalls++
      return HttpResponse.json({}, { status: 503 })
    }),
  )
  renderPage(<p>fallback</p>, `/posts/${post.id}`)
  await screen.findByText('楼层评论')
  const rootEl = document.getElementById('comment-100')!
  await userEvent.click(
    within(rootEl).getAllByRole('button', { name: '回复' })[0],
  )
  const input = screen.getByLabelText('回复 @Bob')
  await userEvent.type(input, '未确认的回复')
  await userEvent.click(screen.getByRole('button', { name: '发表回复' }))
  expect(
    await screen.findByText('回复可能已经发布，请先确认再重试。'),
  ).toBeInTheDocument()
  expect(input).toHaveValue('未确认的回复')
  expect(postCalls).toBe(1)
  expect(replyCursors).toEqual([])

  await userEvent.click(
    screen.getByRole('button', { name: '刷新帖子与评论确认' }),
  )
  await screen.findByText('已找到刚发布的回复，请核对后再操作。')
  expect(replyCursors).toEqual([null, 'r2'])
  expect(postCalls).toBe(1)
  expect(input).toHaveValue('未确认的回复')
  expect(commentListCalls).toBeGreaterThanOrEqual(2)
  expect(screen.getByRole('button', { name: '收起回复' })).toBeInTheDocument()
  expect(
    screen.getAllByText('未确认的回复', { selector: '.comment-text' }),
  ).toHaveLength(1)
})

it('回复缓存完整时收起后发布回复并重新进入仍保留新回复', async () => {
  const reply1 = makeReply('101', bob, '100', '100', bob, {
    content: '回复一',
  })
  const reply2 = makeReply('102', bob, '100', '100', bob, {
    content: '回复二',
  })
  const newReply = makeReply('103', alice, '100', '100', bob, {
    content: '新回复',
  })
  const root = makeComment('100', bob, {
    content: '楼层评论',
    reply_count: 2,
    preview_replies: [reply1, reply2],
  })
  let replyCalls = 0
  mockPostPage([root])
  server.use(
    mockHttp.get(
      'http://localhost/api/v1/posts/:id/comments/:commentId/replies',
      () => {
        replyCalls++
        return HttpResponse.json({
          data: { items: [reply1, reply2], next_cursor: null },
        })
      },
    ),
    mockHttp.post('http://localhost/api/v1/posts/:id/comments', () =>
      HttpResponse.json({
        data: {
          comment: newReply,
          comment_count: 2,
          root: { id: '100', reply_count: 3 },
        },
      }),
    ),
  )
  const view = renderPage(<p>fallback</p>, `/posts/${post.id}`)
  await screen.findByText('楼层评论')
  await userEvent.click(
    screen.getByRole('button', { name: '查看全部 2 条回复' }),
  )
  await screen.findByText('回复二')
  expect(replyCalls).toBe(1)
  await userEvent.click(screen.getByRole('button', { name: '收起回复' }))

  const rootEl = document.getElementById('comment-100')!
  await userEvent.click(
    within(rootEl).getAllByRole('button', { name: '回复' })[0],
  )
  await userEvent.type(screen.getByLabelText('回复 @Bob'), '新回复')
  await userEvent.click(screen.getByRole('button', { name: '发表回复' }))
  await screen.findByText('新回复')
  expect(screen.getByText('刚刚回复')).toBeInTheDocument()
  const cached = queryClient.getQueryData<{
    pages: { items: Comment[]; next_cursor: string | null }[]
  }>(repliesKey(post.id, '100'))
  expect(cached?.pages[0].items.map((item) => item.id)).toEqual([
    '101',
    '102',
    '103',
  ])
  expect(cached?.pages[0].next_cursor).toBeNull()

  view.unmount()
  renderPage(<p>fallback</p>, `/posts/${post.id}`)
  await screen.findByText('楼层评论')
  await userEvent.click(
    screen.getByRole('button', { name: '查看全部 3 条回复' }),
  )
  await screen.findByText('新回复')
  expect(screen.getAllByText('新回复')).toHaveLength(1)
  expect(screen.queryByText('刚刚回复')).toBeNull()
  expect(replyCalls).toBe(1)
})

it('回复缓存不存在时不创建伪完整列表', async () => {
  const reply1 = makeReply('101', bob, '100', '100', bob, {
    content: '回复一',
  })
  const newReply = makeReply('102', alice, '100', '100', bob, {
    content: '新回复',
  })
  const root = makeComment('100', bob, {
    content: '楼层评论',
    reply_count: 1,
    preview_replies: [reply1],
  })
  let replyCalls = 0
  mockPostPage([root])
  server.use(
    mockHttp.get(
      'http://localhost/api/v1/posts/:id/comments/:commentId/replies',
      () => {
        replyCalls++
        return HttpResponse.json({
          data: { items: [reply1, newReply], next_cursor: null },
        })
      },
    ),
    mockHttp.post('http://localhost/api/v1/posts/:id/comments', () =>
      HttpResponse.json({
        data: {
          comment: newReply,
          comment_count: 2,
          root: { id: '100', reply_count: 2 },
        },
      }),
    ),
  )
  renderPage(<p>fallback</p>, `/posts/${post.id}`)
  await screen.findByText('楼层评论')
  const rootEl = document.getElementById('comment-100')!
  await userEvent.click(
    within(rootEl).getAllByRole('button', { name: '回复' })[0],
  )
  await userEvent.type(screen.getByLabelText('回复 @Bob'), '新回复')
  await userEvent.click(screen.getByRole('button', { name: '发表回复' }))
  await screen.findByText('新回复')
  expect(
    queryClient.getQueryData(repliesKey(post.id, '100')),
  ).toBeUndefined()
  expect(replyCalls).toBe(0)

  await userEvent.click(
    screen.getByRole('button', { name: '查看全部 2 条回复' }),
  )
  await screen.findByText('回复一')
  await screen.findByText('新回复')
  expect(screen.getAllByText('新回复')).toHaveLength(1)
  expect(replyCalls).toBe(1)
})

it('回复缓存分页未完成或已有失效标记时保留失效标记', async () => {
  const reply1 = makeReply('101', bob, '100', '100', bob, {
    content: '回复一',
  })
  const reply2 = makeReply('102', bob, '100', '100', bob, {
    content: '回复二',
  })
  const newReply = makeReply('103', alice, '100', '100', bob, {
    content: '新回复',
  })
  const root = makeComment('100', bob, {
    content: '楼层评论',
    reply_count: 2,
    preview_replies: [reply1],
  })
  mockPostPage([root])
  server.use(
    mockHttp.get(
      'http://localhost/api/v1/posts/:id/comments/:commentId/replies',
      () =>
        HttpResponse.json({
          data: { items: [reply1], next_cursor: 'c2' },
        }),
    ),
    mockHttp.post('http://localhost/api/v1/posts/:id/comments', () =>
      HttpResponse.json({
        data: {
          comment: newReply,
          comment_count: 2,
          root: { id: '100', reply_count: 3 },
        },
      }),
    ),
  )
  renderPage(<p>fallback</p>, `/posts/${post.id}`)
  await screen.findByText('楼层评论')
  await userEvent.click(
    screen.getByRole('button', { name: '查看全部 2 条回复' }),
  )
  await screen.findByText('回复一')
  await userEvent.click(screen.getByRole('button', { name: '收起回复' }))
  const key = repliesKey(post.id, '100')
  const rootEl = document.getElementById('comment-100')!
  await userEvent.click(
    within(rootEl).getAllByRole('button', { name: '回复' })[0],
  )
  await userEvent.type(screen.getByLabelText('回复 @Bob'), '新回复')
  await userEvent.click(screen.getByRole('button', { name: '发表回复' }))
  await screen.findByText('新回复')
  await waitFor(() =>
    expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true),
  )
  const incomplete = queryClient.getQueryData<{
    pages: { items: Comment[]; next_cursor: string | null }[]
  }>(key)
  expect(incomplete?.pages[0].next_cursor).toBe('c2')
  expect(incomplete?.pages[0].items.map((item) => item.id)).toEqual(['101'])

  // 完整但已失效的缓存：发布回复后仍保持失效标记。
  queryClient.setQueryData(key, {
    pages: [{ items: [reply1, reply2], next_cursor: null }],
    pageParams: [undefined],
  })
  await act(async () => {
    await queryClient.invalidateQueries({
      queryKey: key,
      exact: true,
      refetchType: 'none',
    })
  })
  const rootEl2 = document.getElementById('comment-100')!
  await userEvent.click(
    within(rootEl2).getAllByRole('button', { name: '回复' })[0],
  )
  await userEvent.type(screen.getByLabelText('回复 @Bob'), '再次回复')
  await userEvent.click(screen.getByRole('button', { name: '发表回复' }))
  await waitFor(() =>
    expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true),
  )
  const invalidated = queryClient.getQueryData<{
    pages: { items: Comment[] }[]
  }>(key)
  expect(invalidated?.pages[0].items.map((item) => item.id)).toEqual([
    '101',
    '102',
  ])
})

it('取消前旧回复响应延迟返回时不覆盖新回复', async () => {
  const reply1 = makeReply('101', bob, '100', '100', bob, {
    content: '旧回复',
  })
  const newReply = makeReply('102', alice, '100', '100', bob, {
    content: '新回复',
  })
  const root = makeComment('100', bob, {
    content: '楼层评论',
    reply_count: 1,
    preview_replies: [],
  })
  const gate = deferred(),
    started = deferred()
  let calls = 0
  mockPostPage([root])
  server.use(
    mockHttp.get(
      'http://localhost/api/v1/posts/:id/comments/:commentId/replies',
      async () => {
        calls++
        if (calls === 1) {
          started.resolve()
          await gate.promise
          return HttpResponse.json({
            data: { items: [reply1], next_cursor: null },
          })
        }
        return HttpResponse.json({
          data: { items: [reply1, newReply], next_cursor: null },
        })
      },
    ),
    mockHttp.post('http://localhost/api/v1/posts/:id/comments', () =>
      HttpResponse.json({
        data: {
          comment: newReply,
          comment_count: 2,
          root: { id: '100', reply_count: 2 },
        },
      }),
    ),
  )
  renderPage(<p>fallback</p>, `/posts/${post.id}`)
  await screen.findByText('楼层评论')
  await userEvent.click(
    screen.getByRole('button', { name: '查看全部 1 条回复' }),
  )
  await started.promise
  const rootEl = document.getElementById('comment-100')!
  await userEvent.click(
    within(rootEl).getAllByRole('button', { name: '回复' })[0],
  )
  await userEvent.type(screen.getByLabelText('回复 @Bob'), '新回复')
  await userEvent.click(screen.getByRole('button', { name: '发表回复' }))
  await screen.findByText('新回复')
  await waitFor(() => expect(calls).toBeGreaterThanOrEqual(2))
  gate.resolve()
  await waitFor(() => {
    const cached = queryClient.getQueryData<{
      pages: { items: Comment[] }[]
    }>(repliesKey(post.id, '100'))
    expect(cached?.pages[0].items.map((item) => item.id)).toContain('102')
  })
  expect(screen.getAllByText('新回复')).toHaveLength(1)
})

it('评论区展示互关徽章、分组标签与好友申请提示', async () => {
  const friend = makeComment('100', bob, {
    content: '好友评论',
    relation: {
      mutual: true,
      friend_status: 'friends',
      group: { id: 'g1', name: '同事' },
    },
  })
  const incoming = makeComment('101', carol, {
    content: '来信评论',
    relation: { mutual: false, friend_status: 'incoming', group: null },
  })
  const outgoing = makeComment('102', dave, {
    content: '去信评论',
    relation: { mutual: false, friend_status: 'outgoing', group: null },
  })
  mockPostPage([friend, incoming, outgoing])
  renderPage(<p>fallback</p>, `/posts/${post.id}`)
  await screen.findByText('好友评论')
  expect(screen.getByText('互关')).toBeInTheDocument()
  const group = screen.getByText('同事')
  expect(group).toHaveAttribute('title', '仅自己可见')
  expect(
    screen.getByRole('link', { name: '对方已申请加你为好友' }),
  ).toHaveAttribute('href', `/users/${carol.id}`)
  expect(
    screen.getByRole('link', { name: '已发送好友申请' }),
  ).toHaveAttribute('href', `/users/${dave.id}`)
})

it.each(['logout', 'login', 'expired', 'sync'])(
  '%s 后不显示上一会话的评论与回复分组，即使重新读取失败',
  async (reason) => {
    const preview = makeReply('101', carol, '100', '100', bob, {
      relation: {
        mutual: true,
        friend_status: 'friends',
        group: { id: 'g2', name: '私有预览分组' },
      },
    })
    const reply = makeReply('102', dave, '100', '100', bob, {
      relation: {
        mutual: true,
        friend_status: 'friends',
        group: { id: 'g3', name: '私有回复分组' },
      },
    })
    const root = makeComment('100', bob, {
      reply_count: 2,
      preview_replies: [preview],
      relation: {
        mutual: true,
        friend_status: 'friends',
        group: { id: 'g1', name: '私有楼层分组' },
      },
    })
    mockPostPage([root])
    server.use(
      mockHttp.get(
        'http://localhost/api/v1/posts/:id/comments/:commentId/replies',
        () => HttpResponse.json({ data: { items: [preview, reply], next_cursor: null } }),
      ),
    )
    renderPage(<p>fallback</p>, `/posts/${post.id}`)
    await screen.findByText('私有楼层分组')
    expect(screen.getByText('私有预览分组')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: '查看全部 2 条回复' }))
    await screen.findByText('私有回复分组')
    const oldCommentsKey = commentsKey(post.id)
    const oldRepliesKey = repliesKey(post.id, '100')
    let calls = 0
    server.use(
      mockHttp.get('http://localhost/api/v1/posts/:id/comments', () => {
        calls++
        return HttpResponse.json({}, { status: 503 })
      }),
      mockHttp.get(
        'http://localhost/api/v1/posts/:id/comments/:commentId/replies',
        () => HttpResponse.json({}, { status: 503 }),
      ),
    )
    act(() => {
      session.replace(
        reason === 'login' ? { accessToken: 'b', expiresAt: Date.now() + 60000 } : undefined,
        true,
        reason,
      )
      if (reason === 'login')
        queryClient.setQueryData(sessionKey(session.get().epoch, 'me'), { ...me, ...carol })
    })
    await waitFor(() => expect(calls).toBeGreaterThan(0))
    await waitFor(
      () => expect(queryClient.getQueryState(commentsKey(post.id))?.status).toBe('error'),
      { timeout: 3000 },
    )
    expect(screen.queryByText('私有楼层分组')).not.toBeInTheDocument()
    expect(screen.queryByText('私有预览分组')).not.toBeInTheDocument()
    expect(screen.queryByText('私有回复分组')).not.toBeInTheDocument()
    expect(queryClient.getQueryData(oldCommentsKey)).toBeUndefined()
    expect(queryClient.getQueryData(oldRepliesKey)).toBeUndefined()
  },
)

it.each([false, true])('预览回复核对后保留草稿和结果未知警告，找到回复：%s', async (found) => {
  const preview = makeReply('101', carol, '100', '100', bob)
  const root = makeComment('100', bob, { reply_count: 1, preview_replies: [preview] })
  const newReply = makeReply('102', alice, '100', '101', carol, { content: '需要保留的回复' })
  const bodies: unknown[] = []
  let published = found
  mockPostPage([root])
  server.use(
    mockHttp.get(
      'http://localhost/api/v1/posts/:id/comments/:commentId/replies',
      () => HttpResponse.json({ data: { items: published ? [preview, newReply] : [preview], next_cursor: null } }),
    ),
    mockHttp.post('http://localhost/api/v1/posts/:id/comments', async ({ request }) => {
      bodies.push(await request.json())
      if (bodies.length === 1) return HttpResponse.json({}, { status: 503 })
      published = true
      return HttpResponse.json({ data: { comment: newReply, comment_count: 3, root: { id: '100', reply_count: 2 } } })
    }),
  )
  renderPage(<p>fallback</p>, `/posts/${post.id}`)
  await screen.findByText(preview.content)
  await userEvent.click(within(document.getElementById('comment-101')!).getByRole('button', { name: '回复' }))
  await userEvent.type(screen.getByLabelText('回复 @Carol'), newReply.content)
  await userEvent.click(screen.getByRole('button', { name: '发表回复' }))
  await screen.findByText('回复可能已经发布，请先确认再重试。')
  await userEvent.click(screen.getByRole('button', { name: '刷新帖子与评论确认' }))
  await screen.findByRole('button', { name: '收起回复' })
  expect(screen.getByLabelText('回复 @Carol')).toHaveValue(newReply.content)
  expect(screen.getByText('回复可能已经发布，请先确认再重试。')).toBeInTheDocument()
  expect(await screen.findByText(found
    ? '已找到刚发布的回复，请核对后再操作。'
    : '已重新读取该楼层全部回复，仍未找到刚发布的回复，可确认后重新提交。',
  )).toBeInTheDocument()
  expect(bodies).toEqual([{ content: newReply.content, parent_id: '101' }])
  if (!found) {
    await userEvent.click(screen.getByRole('button', { name: '未发布，重新提交' }))
    await screen.findByText(newReply.content, { selector: '.comment-text' })
    expect(bodies).toEqual(Array(2).fill({ content: newReply.content, parent_id: '101' }))
    expect(screen.queryByText('回复可能已经发布，请先确认再重试。')).not.toBeInTheDocument()
    expect(JSON.parse(sessionStorage.getItem('gopulse.drafts.v1') ?? '{}')[`reply:${post.id}:101`]).toBeUndefined()
  }
})

it('临时一级评论同步点赞响应、取消点赞和失败回滚', async () => {
  const root = makeComment('200', alice, { content: '临时一级评论' })
  const methods: string[] = []
  let fail = false
  mockPostPage([makeComment('100', bob)], { commentsNextCursor: 'c2' })
  server.use(
    mockHttp.post('http://localhost/api/v1/posts/:id/comments', () =>
      HttpResponse.json({ data: { comment: root, comment_count: 2, root: null } }),
    ),
    mockHttp.put('http://localhost/api/v1/comments/:commentId/like', () => {
      methods.push('PUT')
      return fail
        ? HttpResponse.json({}, { status: 503 })
        : HttpResponse.json({ data: { liked: true, like_count: 4 } })
    }),
    mockHttp.delete('http://localhost/api/v1/comments/:commentId/like', () => {
      methods.push('DELETE')
      return HttpResponse.json({ data: { liked: false, like_count: 3 } })
    }),
  )
  renderPage(<p>fallback</p>, `/posts/${post.id}`)
  await screen.findByText('评论 100')
  await userEvent.type(screen.getByLabelText('发表评论'), root.content)
  await userEvent.click(screen.getByRole('button', { name: '发表评论' }))
  await screen.findByText(root.content)
  const row = within(document.getElementById('comment-200')!)
  await userEvent.click(row.getByRole('button', { name: '点赞，当前 0 次' }))
  expect(await row.findByRole('button', { name: '取消点赞，当前 4 次' })).toHaveAttribute('aria-pressed', 'true')
  await userEvent.click(row.getByRole('button', { name: '取消点赞，当前 4 次' }))
  expect(await row.findByRole('button', { name: '点赞，当前 3 次' })).toHaveAttribute('aria-pressed', 'false')
  fail = true
  await userEvent.click(row.getByRole('button', { name: '点赞，当前 3 次' }))
  await row.findByText('服务暂时不可用，请稍后重试。')
  expect(row.getByRole('button', { name: '点赞，当前 3 次' })).toHaveAttribute('aria-pressed', 'false')
  expect(methods).toEqual(['PUT', 'DELETE', 'PUT'])
  act(() => session.replace())
  await waitFor(() => expect(screen.queryByText(root.content)).not.toBeInTheDocument())
})

it('临时楼层发布回复后立即显示回复并可展开，加载正式列表后不重复', async () => {
  const firstRoot = makeComment('100', bob)
  const root = makeComment('200', alice, { content: '临时楼层' })
  const reply = makeReply('201', alice, '200', '200', alice, { content: '临时楼层的新回复' })
  let replyCalls = 0
  mockPostPage([firstRoot], { commentsNextCursor: 'c2' })
  server.use(
    mockHttp.post('http://localhost/api/v1/posts/:id/comments', async ({ request }) => {
      const body = await request.json() as { parent_id?: string }
      return HttpResponse.json({ data: body.parent_id
        ? { comment: reply, comment_count: 3, root: { id: '200', reply_count: 1 } }
        : { comment: root, comment_count: 2, root: null },
      })
    }),
    mockHttp.get('http://localhost/api/v1/posts/:id/comments', ({ request }) =>
      HttpResponse.json({ data: new URL(request.url).searchParams.has('cursor')
        ? { items: [{ ...root, reply_count: 1, preview_replies: [reply] }], next_cursor: null }
        : { items: [firstRoot], next_cursor: 'c2' },
      }),
    ),
    mockHttp.get('http://localhost/api/v1/posts/:id/comments/:commentId/replies', () => {
      replyCalls++
      return HttpResponse.json({ data: { items: [reply], next_cursor: null } })
    }),
  )
  renderPage(<p>fallback</p>, `/posts/${post.id}`)
  await screen.findByText(firstRoot.content)
  await userEvent.type(screen.getByLabelText('发表评论'), root.content)
  await userEvent.click(screen.getByRole('button', { name: '发表评论' }))
  await screen.findByText(root.content)
  await userEvent.click(within(document.getElementById('comment-200')!).getByRole('button', { name: '回复' }))
  await userEvent.type(screen.getByLabelText('回复 @Alice'), reply.content)
  await userEvent.click(screen.getByRole('button', { name: '发表回复' }))
  await screen.findByText(reply.content, { selector: '.comment-text' })
  expect(screen.getAllByText(reply.content, { selector: '.comment-text' })).toHaveLength(1)
  expect(screen.queryByLabelText('回复 @Alice')).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: '查看全部 1 条回复' }))
  await waitFor(() => expect(replyCalls).toBe(1))
  expect(await screen.findByRole('button', { name: '收起回复' })).toBeInTheDocument()
  expect(screen.getAllByText(reply.content, { selector: '.comment-text' })).toHaveLength(1)
  await userEvent.click(screen.getByRole('button', { name: '加载更多评论' }))
  await waitFor(() => expect(screen.queryByText('刚刚发表')).not.toBeInTheDocument())
  expect(screen.getAllByText(root.content)).toHaveLength(1)
  expect(screen.getAllByText(reply.content, { selector: '.comment-text' })).toHaveLength(1)
})

it('通知页支持类型 4/5 文案、图标与定位跳转', async () => {
  const items: Notification[] = [
    {
      id: '1',
      type: 4,
      actor: bob,
      post_id: post.id,
      comment_id: '400',
      root_id: '300',
      is_read: false,
      created_at: '2026-12-20T10:00:00Z',
    },
    {
      id: '2',
      type: 5,
      actor: bob,
      post_id: post.id,
      comment_id: '500',
      is_read: false,
      created_at: '2026-12-20T10:00:00Z',
    },
    {
      id: '3',
      type: 5,
      actor: bob,
      is_read: true,
      created_at: '2026-12-20T10:00:00Z',
    },
  ]
  server.use(
    mockHttp.get('http://localhost/api/v1/notifications', () =>
      HttpResponse.json({ data: { items, next_cursor: null } }),
    ),
    mockHttp.get(
      'http://localhost/api/v1/notifications/unread-count',
      () => HttpResponse.json({ data: { unread_count: 2 } }),
    ),
  )
  renderPage(<NotificationsPage />, '/notifications')
  await screen.findByText('回复了你的评论')
  expect(screen.getAllByText('赞了你的评论')).toHaveLength(2)
  const links = screen
    .getAllByRole('link')
    .map((link) => link.getAttribute('href'))
  expect(links).toContain(`/posts/${post.id}?root=300#comment-400`)
  expect(links).toContain(`/posts/${post.id}#comment-500`)
  expect(links).toContain(`/users/${bob.id}`)
  expect(document.querySelector('.notice-type--reply use')?.getAttribute('href')).toBe(
    '#i-message',
  )
  expect(
    document.querySelectorAll('.notice-type--comment-like use').length,
  ).toBe(2)
  expect(
    document.querySelector('.notice-type--comment-like use')?.getAttribute('href'),
  ).toBe('#i-heart')
  expect(
    screen.getByRole('button', { name: '将Bob的回复通知标为已读' }),
  ).toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: '将Bob的评论点赞通知标为已读' }),
  ).toBeInTheDocument()
})

it('帖子页按 root 加载楼层并展开回复定位目标评论', async () => {
  const otherRoot = makeComment('200', bob, { content: '其他楼层' })
  const targetRoot = makeComment('300', bob, {
    content: '目标楼层',
    reply_count: 1,
  })
  const targetReply = makeReply('400', bob, '300', '300', bob, {
    content: '目标回复',
  })
  const commentCursors: (string | null)[] = []
  const replyCursors: (string | null)[] = []
  server.use(
    mockHttp.get('http://localhost/api/v1/posts/:id', () =>
      HttpResponse.json({ data: post }),
    ),
    mockHttp.get('http://localhost/api/v1/posts/:id/comments', ({ request }) => {
      const cursor = new URL(request.url).searchParams.get('cursor')
      commentCursors.push(cursor)
      return cursor === 'c2'
        ? HttpResponse.json({
            data: { items: [targetRoot], next_cursor: null },
          })
        : HttpResponse.json({
            data: { items: [otherRoot], next_cursor: 'c2' },
          })
    }),
    mockHttp.get(
      'http://localhost/api/v1/posts/:id/comments/:commentId/replies',
      ({ request }) => {
        const cursor = new URL(request.url).searchParams.get('cursor')
        replyCursors.push(cursor)
        return cursor === 'r2'
          ? HttpResponse.json({
              data: { items: [targetReply], next_cursor: null },
            })
          : HttpResponse.json({
              data: { items: [], next_cursor: 'r2' },
            })
      },
    ),
  )
  renderPage(
    <p>fallback</p>,
    `/posts/${post.id}?root=300#comment-400`,
  )
  await screen.findByText('目标回复')
  expect(commentCursors).toEqual([null, 'c2'])
  expect(replyCursors).toEqual([null, 'r2'])
  expect(screen.getByRole('button', { name: '收起回复' })).toBeInTheDocument()
  expect(document.getElementById('comment-400')).toHaveClass(
    'comment--highlight',
  )
})
