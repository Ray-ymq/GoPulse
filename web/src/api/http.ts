import axios from 'axios'
import { session } from '../auth/session'
import type { UploadedImage } from './types'
export class StaleSessionError extends Error {}
export class ApiError extends Error {
  status: number
  requestId?: string
  retryAfter: number
  constructor(
    status: number,
    requestId?: string,
    retryAfter = 0,
    serverMessage?: string,
  ) {
    super(
      typeof serverMessage === 'string' && serverMessage.trim()
        ? serverMessage
        : status === 401
        ? '登录已失效，请重新登录。'
        : status === 403
          ? '账号不可用或没有操作权限，请退出后重试。'
          : status === 404
            ? '内容不存在或已被删除。'
            : status === 409
              ? '用户名已被占用。'
              : status === 413
                ? '内容超出服务端限制，请缩短后提交。'
                : status === 429
                  ? '操作频繁，请稍后再试。'
                  : status >= 500
                    ? '服务暂时不可用，请稍后重试。'
                    : status === 400
                      ? '输入不符合要求，请检查字段格式与长度。'
                      : '网络连接失败或请求超时，请检查网络后重试。',
    )
    this.status = status
    this.requestId = requestId
    this.retryAfter = retryAfter
  }
}
export const unknownResult = (error: unknown) =>
  error instanceof ApiError && (error.status === 0 || error.status >= 500)
export const http = axios.create({
  baseURL: '/api/v1',
  timeout: 15000,
  headers: { Accept: 'application/json' },
})
export async function request<T>(
  path: string,
  options: {
    method?: string
    body?: unknown
    signal?: AbortSignal
    // true 要求登录；'optional' 仅在已登录时附带 Token，不因 401 清除登录态。
    auth?: boolean | 'optional'
    guard?: boolean
  } = {},
): Promise<T> {
  const snapshot = session.get()
  const sendsAuth = options.auth === true || options.auth === 'optional'
  try {
    const response = await http.request<{ data: T }>({
      url: path,
      method: options.method ?? 'GET',
      data: options.body,
      signal: options.signal,
      headers:
        sendsAuth && snapshot.accessToken
          ? { Authorization: `Bearer ${snapshot.accessToken}` }
          : undefined,
    })
    if ((sendsAuth || options.guard) && !session.owns(snapshot))
      throw new StaleSessionError()
    return response.data.data
  } catch (error) {
    if ((sendsAuth || options.guard) && !session.owns(snapshot))
      throw new StaleSessionError()
    if (!axios.isAxiosError(error) || axios.isCancel(error)) throw error
    const status = error.response?.status ?? 0
    if (status === 401 && options.auth === true && snapshot.accessToken)
      session.replace(undefined, true, 'unauthorized')
    const seconds = Number(error.response?.headers['retry-after'])
    throw new ApiError(
      status,
      error.response?.headers['x-request-id'] ??
        error.response?.data?.request_id,
      Number.isFinite(seconds) && seconds > 0 ? Math.ceil(seconds) : 0,
      error.response?.data?.message,
    )
  }
}

// uploadImage 使用 multipart 上传单张图片，独立于普通 JSON 请求的 15 秒超时。
export async function uploadImage(
  file: File,
  signal?: AbortSignal,
): Promise<UploadedImage> {
  const snapshot = session.get()
  const data = new FormData()
  data.append('image', file)
  try {
    const response = await http.request<{ data: UploadedImage }>({
      url: '/images',
      method: 'POST',
      data,
      signal,
      timeout: 60000,
      headers: snapshot.accessToken
        ? { Authorization: `Bearer ${snapshot.accessToken}` }
        : undefined,
    })
    if (!session.owns(snapshot)) throw new StaleSessionError()
    return response.data.data
  } catch (error) {
    if (!session.owns(snapshot)) throw new StaleSessionError()
    if (!axios.isAxiosError(error) || axios.isCancel(error)) throw error
    const status = error.response?.status ?? 0
    if (status === 401 && snapshot.accessToken)
      session.replace(undefined, true, 'unauthorized')
    const seconds = Number(error.response?.headers['retry-after'])
    throw new ApiError(
      status,
      error.response?.headers['x-request-id'] ??
        error.response?.data?.request_id,
      Number.isFinite(seconds) && seconds > 0 ? Math.ceil(seconds) : 0,
      error.response?.data?.message,
    )
  }
}
