import { useCallback, useEffect, useState } from 'react'

import {
  describeError,
  fetchLiveness,
  fetchReadiness,
  type Envelope,
  type LivenessData,
  type ReadinessData,
} from '../api/client'

const REFRESH_INTERVAL_MS = 15_000

export interface HealthSnapshot {
  liveness: Envelope<LivenessData> | null
  readiness: Envelope<ReadinessData> | null
  error: string | null
  loading: boolean
  checkedAt: Date | null
  refresh: () => void
}

/** 周期性拉取后端存活与依赖检查结果，并在组件卸载时取消在途请求。 */
export function useHealth(): HealthSnapshot {
  const [liveness, setLiveness] = useState<Envelope<LivenessData> | null>(null)
  const [readiness, setReadiness] = useState<Envelope<ReadinessData> | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(true)
  const [checkedAt, setCheckedAt] = useState<Date | null>(null)
  const [refreshKey, setRefreshKey] = useState(0)

  const refresh = useCallback(() => setRefreshKey((key) => key + 1), [])

  useEffect(() => {
    const timer = window.setInterval(refresh, REFRESH_INTERVAL_MS)
    return () => window.clearInterval(timer)
  }, [refresh])

  useEffect(() => {
    const controller = new AbortController()
    let active = true

    async function load() {
      setLoading(true)
      try {
        const [live, ready] = await Promise.all([
          fetchLiveness(controller.signal),
          fetchReadiness(controller.signal),
        ])
        if (!active) return
        setLiveness(live)
        setReadiness(ready)
        setError(null)
        setCheckedAt(new Date())
      } catch (err) {
        if (!active || controller.signal.aborted) return
        setLiveness(null)
        setReadiness(null)
        setError(describeError(err))
      } finally {
        if (active) setLoading(false)
      }
    }

    void load()
    return () => {
      active = false
      controller.abort()
    }
  }, [refreshKey])

  return { liveness, readiness, error, loading, checkedAt, refresh }
}
