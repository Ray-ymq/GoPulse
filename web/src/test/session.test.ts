import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest'
import { http as mockHttp, HttpResponse } from 'msw'
import { setupServer } from 'msw/node'
import { ApiError, http, request, StaleSessionError } from '../api/http'
import {
  readCredentials,
  session,
  sessionKey,
  storageKey,
  synchronizeSession,
} from '../auth/session'
const server = setupServer()
beforeAll(() => {
  http.defaults.baseURL = 'http://localhost/api/v1'
  server.listen({ onUnhandledFrame: 'error' })
})
afterEach(() => {
  server.resetHandlers()
  session.replace()
  localStorage.clear()
})
afterAll(() => server.close())
function login(token: string) {
  session.replace({ accessToken: token, expiresAt: Date.now() + 60000 })
}
describe('会话归属', () => {
  it('同一用户重新登录也更换会话键', () => {
    login('a')
    const first = session.get()
    login('b')
    expect(session.owns(first)).toBe(false)
    expect(sessionKey(first.epoch, 'me')).not.toEqual(
      sessionKey(session.get().epoch, 'me'),
    )
  })
  it('重复同步同一个 Token 不更换版本', () => {
    login('a')
    const first = session.get()
    synchronizeSession()
    expect(session.get()).toBe(first)
  })
  it('跨标签退出', () => {
    login('a')
    localStorage.removeItem(storageKey)
    synchronizeSession()
    expect(session.get().accessToken).toBeUndefined()
  })
  it('丢弃过期和损坏的存储', () => {
    localStorage.setItem(
      storageKey,
      JSON.stringify({ accessToken: 'a', expiresAt: 1 }),
    )
    expect(readCredentials()).toBeUndefined()
    localStorage.setItem(storageKey, '{')
    expect(readCredentials()).toBeUndefined()
  })
  it.each([200, 401, 503])('A 的旧 %i 响应不能影响 B', async (status) => {
    login('a')
    let release!: () => void, started!: () => void
    const ready = new Promise<void>((resolve) => {
        started = resolve
      }),
      gate = new Promise<void>((resolve) => {
        release = resolve
      })
    server.use(
      mockHttp.get('http://localhost/api/v1/users/me', async () => {
        started()
        await gate
        return HttpResponse.json({ data: { id: 'a' } }, { status })
      }),
    )
    const pending = request('/users/me', { auth: true }).catch((error) => error)
    await ready
    login('b')
    release()
    expect(await pending).toBeInstanceOf(StaleSessionError)
    expect(session.get().accessToken).toBe('b')
  })
  it('当前会话并发 401 只清理一次', async () => {
    login('a')
    const epoch = session.get().epoch
    server.use(
      mockHttp.get('http://localhost/api/v1/users/me', () =>
        HttpResponse.json({}, { status: 401 }),
      ),
    )
    await Promise.allSettled([
      request('/users/me', { auth: true }),
      request('/users/me', { auth: true }),
    ])
    expect(session.get().epoch).toBe(epoch + 1)
    expect(session.get().accessToken).toBeUndefined()
  })
  it('网络失败保留 Token', async () => {
    login('a')
    server.use(
      mockHttp.get('http://localhost/api/v1/users/me', () =>
        HttpResponse.error(),
      ),
    )
    await expect(request('/users/me', { auth: true })).rejects.toBeInstanceOf(
      ApiError,
    )
    expect(session.get().accessToken).toBe('a')
  })
})
