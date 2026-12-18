import { QueryClientProvider, type InfiniteData } from '@tanstack/react-query'
import {
  createMemoryRouter,
  Route,
  RouterProvider,
  Routes,
} from 'react-router-dom'
import { setupServer } from 'msw/node'
import { http as mockHttp, HttpResponse } from 'msw'
import { afterAll, afterEach, beforeAll, expect, it } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from '../api/http'
import type { Page, Post } from '../api/types'
import { queryClient } from '../app/queryClient'
import { AuthProvider } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { Compose } from '../features/Compose'
import PostPage from '../pages/PostPage'

const user = {
  id: '2131807509009141760',
  username: 'alice',
  nickname: 'Alice',
  avatar_url: '',
  bio: '',
  created_at: '2026-12-15T00:00:00Z',
  updated_at: '2026-12-15T00:00:00Z',
}
const image = {
  id: '2131807509009141762',
  url: '/api/v1/images/2131807509009141762',
  width: 800,
  height: 600,
}
const post = {
  id: '2131807509009141761',
  content: '旧正文',
  author: user,
  like_count: 1,
  collect_count: 2,
  comment_count: 3,
  created_at: user.created_at,
  updated_at: user.updated_at,
  edited_at: null,
  images: [image],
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

function authenticate() {
  session.replace({ accessToken: 'a', expiresAt: Date.now() + 60000 })
  queryClient.setQueryData(sessionKey(session.get().epoch, 'me'), user)
}

function renderCompose() {
  authenticate()
  return render(
    <QueryClientProvider client={queryClient}>
      <AuthProvider>
        <RouterProvider
          router={createMemoryRouter(
            [{ path: '*', element: <Compose /> }],
            { initialEntries: ['/hot?compose=1'] },
          )}
        />
      </AuthProvider>
    </QueryClientProvider>,
  )
}

function renderPost(routes: React.ReactNode) {
  authenticate()
  return render(
    <QueryClientProvider client={queryClient}>
      <AuthProvider>
        <RouterProvider
          router={createMemoryRouter(
            [
              {
                path: '*',
                element: routes,
              },
            ],
            { initialEntries: [`/posts/${post.id}`] },
          )}
        />
      </AuthProvider>
    </QueryClientProvider>,
  )
}

it('发帖先上传图片，再以有序图片 ID 创建纯图片帖', async () => {
  let sent: unknown
  server.use(
    mockHttp.post('http://localhost/api/v1/images', () => {
      return HttpResponse.json({
        data: { id: '9001', width: 640, height: 480, size: 1024 },
      })
    }),
    mockHttp.post('http://localhost/api/v1/posts', async ({ request }) => {
      sent = await request.json()
      return HttpResponse.json({
        data: { ...post, id: '2131807509009141770', content: '' },
      })
    }),
  )
  renderCompose()
  const file = new File(['image'], 'photo.png', { type: 'image/png' })
  await userEvent.upload(screen.getByLabelText('添加图片'), file)
  await waitFor(() =>
    expect(screen.getByRole('button', { name: '发帖' })).toBeEnabled(),
  )
  expect(screen.getByText(/1 \/ 9 张/)).toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: '发帖' }))
  await waitFor(() =>
    expect(sent).toEqual({ content: '', image_ids: ['9001'] }),
  )
})

it('作者编辑并删除带图片帖子', async () => {
  let patched: unknown
  let deleted = false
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
    mockHttp.patch('http://localhost/api/v1/posts/:id', async ({ request }) => {
      patched = await request.json()
      return HttpResponse.json({
        data: { ...post, content: '新正文', edited_at: user.updated_at },
      })
    }),
    mockHttp.delete('http://localhost/api/v1/posts/:id', () => {
      deleted = true
      return HttpResponse.json({ data: { deleted: true } })
    }),
  )
  renderPost(
    <Routes>
      <Route path="/posts/:postId" element={<PostPage />} />
      <Route path="/users/:userId" element={<h1>作者主页</h1>} />
    </Routes>,
  )
  expect(await screen.findByText('旧正文')).toBeInTheDocument()
  expect(screen.getByAltText('帖子图片 1')).toHaveAttribute(
    'src',
    '/api/v1/images/2131807509009141762',
  )

  await userEvent.click(screen.getByRole('button', { name: '编辑' }))
  const editor = await screen.findByLabelText('帖子正文')
  await userEvent.clear(editor)
  await userEvent.type(editor, '新正文')
  await userEvent.click(screen.getByRole('button', { name: '保存修改' }))
  await waitFor(() => expect(patched).toEqual({ content: '新正文' }))
  expect(await screen.findByText('新正文')).toBeInTheDocument()
  expect(screen.getByText('已编辑')).toBeInTheDocument()

  await userEvent.click(screen.getByRole('button', { name: '删除' }))
  await userEvent.click(
    await screen.findByRole('button', { name: '确认删除' }),
  )
  await waitFor(() => expect(deleted).toBe(true))
  expect(
    await screen.findByRole('heading', { name: '作者主页' }),
  ).toBeInTheDocument()
})

it.each([503, 404])('编辑结果未知且重读返回 %i 时保留正文、图片选择和未知状态', async (status) => {
  const secondImage = { ...image, id: '9002', url: '/api/v1/images/9002' }
  let patchAttempted = false
  let reloadFails = true
  server.use(
    mockHttp.get('http://localhost/api/v1/posts/:id', () => {
      if (patchAttempted && reloadFails) {
        return HttpResponse.json(
          { message: '重新读取失败，请稍后重试。' },
          { status },
        )
      }
      return HttpResponse.json({ data: { ...post, images: [image, secondImage] } })
    }),
    mockHttp.get('http://localhost/api/v1/posts/:id/comments', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
    mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
      HttpResponse.json({ data: { liked: false, collected: false } }),
    ),
    mockHttp.patch('http://localhost/api/v1/posts/:id', () => {
      patchAttempted = true
      return HttpResponse.error()
    }),
  )
  renderPost(
    <Routes>
      <Route path="/posts/:postId" element={<PostPage />} />
    </Routes>,
  )
  await userEvent.click(await screen.findByRole('button', { name: '编辑' }))
  const dialog = screen.getByRole('dialog', { name: '编辑帖子' })
  const editor = within(dialog).getByLabelText('帖子正文')
  await userEvent.clear(editor)
  await userEvent.type(editor, '尚未确认的正文')
  await userEvent.click(
    within(dialog).getByRole('button', { name: '移除图片 1' }),
  )
  await userEvent.click(
    within(dialog).getByRole('button', { name: '保存修改' }),
  )
  await userEvent.click(
    await within(dialog).findByRole('button', { name: '重新读取帖子' }),
  )
  expect(
    await within(dialog).findByText('重新读取失败，请稍后重试。', {}, { timeout: 3000 }),
  ).toBeInTheDocument()
  expect(dialog).toBeInTheDocument()
  expect(editor).toHaveValue('尚未确认的正文')
  expect(within(dialog).getByAltText('已选图片 1')).toHaveAttribute(
    'src',
    secondImage.url,
  )
  expect(within(dialog).queryByAltText('已选图片 2')).not.toBeInTheDocument()
  expect(within(dialog).getByText(/编辑结果可能已经生效/)).toBeInTheDocument()
  expect(
    within(dialog).getByRole('button', { name: '重新读取帖子' }),
  ).toBeEnabled()
  expect(
    within(dialog).queryByRole('button', { name: '保存修改' }),
  ).not.toBeInTheDocument()
  reloadFails = false
  await userEvent.click(
    within(dialog).getByRole('button', { name: '重新读取帖子' }),
  )
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
})

it('编辑响应丢失后成功重读会同步详情及所有帖子列表缓存', async () => {
  const updated = {
    ...post,
    content: '服务端已保存的正文',
    images: [],
    edited_at: user.updated_at,
  }
  const other = { ...post, id: '9003', content: '其他帖子' }
  let patchAttempted = false
  server.use(
    mockHttp.get('http://localhost/api/v1/posts/:id', () =>
      HttpResponse.json({ data: patchAttempted ? updated : post }),
    ),
    mockHttp.get('http://localhost/api/v1/posts/:id/comments', () =>
      HttpResponse.json({ data: { items: [], next_cursor: null } }),
    ),
    mockHttp.get('http://localhost/api/v1/posts/:id/interaction', () =>
      HttpResponse.json({ data: { liked: false, collected: false } }),
    ),
    mockHttp.patch('http://localhost/api/v1/posts/:id', () => {
      patchAttempted = true
      return HttpResponse.error()
    }),
  )
  renderPost(
    <Routes>
      <Route path="/posts/:postId" element={<PostPage />} />
    </Routes>,
  )
  const listKeys = [
    ['user-posts', user.id],
    ...['feed', 'likes', 'collects'].map((kind) =>
      sessionKey(session.get().epoch, kind),
    ),
  ]
  for (const key of listKeys) {
    queryClient.setQueryData<InfiniteData<Page<Post>>>(key, {
      pages: [{ items: [post, other], next_cursor: 'next' }],
      pageParams: [undefined],
    })
  }
  queryClient.setQueryData(['hot'], { items: [post, other] })
  await userEvent.click(await screen.findByRole('button', { name: '编辑' }))
  const editor = screen.getByLabelText('帖子正文')
  await userEvent.clear(editor)
  await userEvent.type(editor, updated.content)
  await userEvent.click(screen.getByRole('button', { name: '移除图片 1' }))
  await userEvent.click(screen.getByRole('button', { name: '保存修改' }))
  await userEvent.click(await screen.findByRole('button', { name: '重新读取帖子' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: '编辑帖子' }),
    ).not.toBeInTheDocument(),
  )
  expect(screen.getByText(updated.content)).toBeInTheDocument()
  expect(queryClient.getQueryData(['post', post.id])).toEqual(updated)
  expect(queryClient.getQueryData(['hot'])).toEqual({ items: [updated, other] })
  for (const key of listKeys) {
    expect(queryClient.getQueryData(key)).toEqual({
      pages: [{ items: [updated, other], next_cursor: 'next' }],
      pageParams: [undefined],
    })
  }
})
