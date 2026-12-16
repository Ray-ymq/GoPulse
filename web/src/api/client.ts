import axios from 'axios'

export type HealthStatus = 'ok' | 'fail'

export interface Envelope<T> {
  code: number
  message: string
  data?: T
  request_id?: string
}

export interface LivenessData {
  status: HealthStatus
  service: string
}

export interface DependencyCheck {
  status: HealthStatus
  latency_ms?: number
  error?: string
}

export interface ReadinessData {
  status: HealthStatus
  checks: Record<string, DependencyCheck>
}

const http = axios.create({
  baseURL: '/',
  timeout: 15000,
  headers: { Accept: 'application/json' },
})

export async function fetchLiveness(signal?: AbortSignal): Promise<Envelope<LivenessData>> {
  const { data } = await http.get<Envelope<LivenessData>>('/healthz', { signal })
  return data
}

export async function fetchReadiness(signal?: AbortSignal): Promise<Envelope<ReadinessData>> {
  // 依赖异常时后端返回 503，但响应体仍带有各依赖的探测结果，需要照常读取。
  const { data } = await http.get<Envelope<ReadinessData>>('/readyz', {
    signal,
    validateStatus: () => true,
  })
  return data
}

export function describeError(error: unknown): string {
  if (axios.isAxiosError(error)) {
    if (error.code === 'ECONNABORTED') {
      return '请求超时，后端可能未启动或响应过慢。'
    }
    if (error.response) {
      // Vite 代理在后端未启动时返回 502/504。
      if (error.response.status === 502 || error.response.status === 504) {
        return '无法连接后端，请确认服务已在 8080 端口启动。'
      }
      return `后端返回 ${error.response.status}，请查看服务端日志。`
    }
    return '无法连接后端，请确认服务已在 8080 端口启动。'
  }
  if (error instanceof Error) {
    return error.message
  }
  return '未知错误'
}
