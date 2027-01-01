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
import { session, sessionKey, storageKey } from '../auth/session'
import AuthPage from '../pages/AuthPage'
import CodeLoginPage from '../pages/CodeLoginPage'
import SecurityPage from '../pages/SecurityPage'
import ForgotPasswordPage from '../pages/ForgotPasswordPage'

const server = setupServer(
  mockHttp.get('http://localhost/api/v1/auth/methods', () =>
    HttpResponse.json({
      data: {
        password: true,
        email_code: true,
        qr: true,
        oauth_providers: [{ id: 'github', name: 'GitHub' }],
      },
    }),
  ),
  mockHttp.post('http://localhost/api/v1/auth/login/code', () =>
    HttpResponse.json({ data: undefined }),
  ),
  mockHttp.post('http://localhost/api/v1/auth/login/code/verify', () =>
    HttpResponse.json({
      data: {
        access_token: 'token',
        token_type: 'Bearer',
        expires_in: 3600,
        user: {
          id: '1',
          username: 'alice',
          nickname: 'Alice',
          avatar_url: '',
          bio: '',
          created_at: '2026-12-15T00:00:00Z',
          updated_at: '2026-12-15T00:00:00Z',
        },
      },
    }),
  ),
  mockHttp.get('http://localhost/api/v1/users/me', () =>
    HttpResponse.json({
      data: {
        id: '1',
        username: 'alice',
        nickname: 'Alice',
        avatar_url: '',
        bio: '',
        created_at: '2026-12-15T00:00:00Z',
        updated_at: '2026-12-15T00:00:00Z',
      },
    }),
  ),
  mockHttp.get('http://localhost/api/v1/users/me/security', () =>
    HttpResponse.json({
      data: {
        email: 'alice@example.com',
        email_verified_at: '2026-12-15T00:00:00Z',
        has_password: true,
        identities: [],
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
})
afterAll(() => server.close())

function renderRoute(path: string) {
  return render(
    <QueryClientProvider client={queryClient}>
      <AuthProvider>
        <RouterProvider
          router={createMemoryRouter(
            [
              { path: '/login', element: <AuthPage /> },
              { path: '/login/code', element: <CodeLoginPage /> },
              { path: '/feed', element: <div>已进入关注流</div> },
              { path: '/settings/security', element: <SecurityPage /> },
              { path: '/forgot-password', element: <ForgotPasswordPage /> },
            ],
            { initialEntries: [path] },
          )}
        />
      </AuthProvider>
    </QueryClientProvider>,
  )
}

it('登录页展示已启用的验证码、扫码与 OAuth 入口', async () => {
  renderRoute('/login')
  await waitFor(() => {
    expect(screen.getByRole('link', { name: '验证码登录' })).toBeInTheDocument()
  })
  expect(screen.getByRole('link', { name: '扫码登录' })).toBeInTheDocument()
  expect(screen.getByRole('link', { name: '忘记密码' })).toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: '使用 GitHub 继续' }),
  ).toBeInTheDocument()
})

it('验证码登录先申请验证码再提交并进入关注流', async () => {
  const user = userEvent.setup()
  renderRoute('/login/code')
  await user.type(screen.getByLabelText('邮箱'), 'alice@example.com')
  await user.click(screen.getByRole('button', { name: '获取验证码' }))
  await waitFor(() => {
    expect(screen.getByRole('status')).toHaveTextContent('验证码将发送')
  })
  await user.type(screen.getByLabelText('验证码'), '123456')
  await user.click(screen.getByRole('button', { name: '登录' }))
  await waitFor(() => {
    expect(screen.getByText('已进入关注流')).toBeInTheDocument()
  })
  expect(session.get().accessToken).toBe('token')
})

it('安全设置页展示邮箱、密码状态和第三方入口', async () => {
  session.replace({ accessToken: 'token', expiresAt: Date.now() + 60000 })
  renderRoute('/settings/security')
  await waitFor(() => {
    expect(screen.getByText(/alice@example.com/)).toBeInTheDocument()
  })
  expect(screen.getByRole('heading', { name: '账号安全' })).toBeInTheDocument()
  expect(screen.getByRole('link', { name: '重置密码' })).toBeInTheDocument()
  expect(screen.getByText('GitHub（未绑定）')).toBeInTheDocument()
})

it('重置密码后清除旧登录态和缓存，去登录链接保留在登录页', async () => {
  server.use(
    mockHttp.post('http://localhost/api/v1/auth/password-reset', () =>
      HttpResponse.json({ data: undefined }),
    ),
  )
  session.replace({ accessToken: 'old-token', expiresAt: Date.now() + 60000 })
  const previous = session.get()
  const user = userEvent.setup()
  renderRoute('/forgot-password')
  await waitFor(() => {
    expect(queryClient.getQueryData(sessionKey(previous.epoch, 'me'))).toBeDefined()
  })
  await user.type(screen.getByLabelText('邮箱'), 'alice@example.com')
  await user.type(screen.getByLabelText('验证码'), '123456')
  await user.type(screen.getByLabelText('新密码'), 'new-password')
  await user.click(screen.getByRole('button', { name: '重置密码' }))
  expect(await screen.findByRole('heading', { name: '密码已重置' })).toBeInTheDocument()
  expect(session.get().accessToken).toBeUndefined()
  expect(localStorage.getItem(storageKey)).toBeNull()
  expect(queryClient.getQueryData(sessionKey(previous.epoch, 'me'))).toBeUndefined()
  await user.click(screen.getByRole('link', { name: '去登录' }))
  expect(await screen.findByRole('button', { name: '登录' })).toBeInTheDocument()
  expect(screen.queryByText('已进入关注流')).not.toBeInTheDocument()
})

it('重置密码的旧响应不能清除请求期间创建的新登录态', async () => {
  let finishReset: (() => void) | undefined
  let markStarted: (() => void) | undefined
  const started = new Promise<void>((resolve) => { markStarted = resolve })
  server.use(
    mockHttp.post('http://localhost/api/v1/auth/password-reset', async () => {
      markStarted?.()
      await new Promise<void>((resolve) => { finishReset = resolve })
      return HttpResponse.json({ data: undefined })
    }),
  )
  session.replace({ accessToken: 'old-token', expiresAt: Date.now() + 60000 })
  const user = userEvent.setup()
  renderRoute('/forgot-password')
  await user.type(screen.getByLabelText('邮箱'), 'alice@example.com')
  await user.type(screen.getByLabelText('验证码'), '123456')
  await user.type(screen.getByLabelText('新密码'), 'new-password')
  await user.click(screen.getByRole('button', { name: '重置密码' }))
  await started
  session.replace({ accessToken: 'new-token', expiresAt: Date.now() + 60000 })
  finishReset?.()
  await waitFor(() => {
    expect(screen.getByRole('button', { name: '重置密码' })).toBeEnabled()
  })
  expect(session.get().accessToken).toBe('new-token')
})
