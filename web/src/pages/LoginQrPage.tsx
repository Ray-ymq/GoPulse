import { useEffect, useState } from 'react'
import { Link, Navigate, useNavigate, useSearchParams } from 'react-router-dom'
import * as QRCode from 'qrcode'
import { ApiError, request, StaleSessionError } from '../api/http'
import type { QRCreate, QRPollResult } from '../api/types'
import { acceptLogin, useAuth } from '../auth/AuthProvider'
import { Failure, Skeleton } from '../components/ui/UI'
import { safeNext } from '../lib/utils'

export default function LoginQrPage() {
  const auth = useAuth()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const next = safeNext(params.get('next'))
  const [attempt, setAttempt] = useState(0)
  const [qr, setQr] = useState<QRCreate>()
  const [image, setImage] = useState('')
  const [status, setStatus] = useState('loading')
  const [error, setError] = useState<unknown>()
  const [expiresAt, setExpiresAt] = useState(0)
  const [now, setNow] = useState(() => Date.now())

  useEffect(() => {
    let cancelled = false
    setQr(undefined)
    setImage('')
    setStatus('loading')
    setError(undefined)
    request<QRCreate>('/auth/qr', { method: 'POST', guard: true })
      .then(async (data) => {
        if (cancelled) return
        setQr(data)
        setExpiresAt(Date.now() + data.expires_in * 1000)
        setNow(Date.now())
        setStatus('pending')
        const url = await QRCode.toDataURL(data.qr_url, {
          width: 220,
          margin: 1,
          errorCorrectionLevel: 'M',
        })
        if (!cancelled) setImage(url)
      })
      .catch((failure) => {
        if (!cancelled && !(failure instanceof StaleSessionError)) {
          setStatus('error')
          setError(failure)
        }
      })
    return () => {
      cancelled = true
    }
  }, [attempt])

  useEffect(() => {
    if (!expiresAt) return
    const timer = window.setInterval(() => setNow(Date.now()), 500)
    return () => window.clearInterval(timer)
  }, [expiresAt])

  useEffect(() => {
    if (!qr || !expiresAt) return
    let cancelled = false
    let timer: number | undefined
    const poll = async () => {
      if (cancelled) return
      if (Date.now() >= expiresAt) {
        setStatus('expired')
        return
      }
      if (document.hidden) {
        timer = window.setTimeout(() => void poll(), 1500)
        return
      }
      try {
        const data = await request<QRPollResult>(
          `/auth/qr/${qr.qr_id}/poll`,
          {
            method: 'POST',
            guard: true,
            body: { poll_token: qr.poll_token },
          },
        )
        if (cancelled) return
        if (data.status === 'confirmed' && data.login) {
          acceptLogin(data.login)
          setStatus('confirmed')
          navigate(next, { replace: true })
          return
        }
        if (data.status === 'denied') {
          setStatus('denied')
          return
        }
        setStatus(data.status)
      } catch (failure) {
        if (cancelled) return
        if (failure instanceof ApiError && failure.status === 404) {
          setStatus('expired')
          return
        }
        if (failure instanceof ApiError && failure.status === 429) {
          timer = window.setTimeout(
            () => void poll(),
            Math.max(1, failure.retryAfter) * 1000,
          )
          return
        }
        if (!(failure instanceof StaleSessionError)) {
          setError(failure)
          setStatus('error')
        }
        return
      }
      timer = window.setTimeout(() => void poll(), 2000)
    }
    timer = window.setTimeout(() => void poll(), 1000)
    return () => {
      cancelled = true
      if (timer) window.clearTimeout(timer)
    }
  }, [qr, expiresAt, navigate, next])

  if (auth.checking)
    return (
      <div className="ui-root device-frame auth-simple">
        <Skeleton />
      </div>
    )
  if (auth.user) return <Navigate to={next} replace />

  const seconds = expiresAt ? Math.max(0, Math.ceil((expiresAt - now) / 1000)) : 0
  const statusText: Record<string, string> = {
    loading: '正在生成二维码…',
    pending: '请使用已登录 GoPulse 的设备扫码',
    scanned: '已扫码，请在扫码设备上确认',
    confirmed: '已确认，正在登录…',
    denied: '扫码设备已拒绝登录',
    expired: '二维码已过期，请刷新',
    error: '无法生成二维码',
  }
  async function cancel() {
    if (!qr) return
    try {
      await request(`/auth/qr/${qr.qr_id}/cancel`, {
        method: 'POST',
        guard: true,
        body: { poll_token: qr.poll_token },
      })
    } catch {
      /* 取消失败时由票据 TTL 清理。 */
    }
    setQr(undefined)
    setImage('')
    setStatus('expired')
  }
  return (
    <div className="ui-root device-frame auth-simple">
      <section className="auth-panel" aria-label="扫码登录">
        <p className="kicker">SCAN TO LOGIN</p>
        <h1 className="auth-title">扫码登录</h1>
        <p className="auth-sub">
          只支持已登录的 GoPulse 浏览器扫码并确认；二维码在 2 分钟内有效。
        </p>
        <div className="qr-box">
          {image ? (
            <img src={image} alt="扫码登录二维码" />
          ) : (
            <Skeleton />
          )}
          <p className="qr-meta" role="status">
            {statusText[status] ?? '等待确认'}
            {status === 'pending' || status === 'scanned'
              ? ` · 剩余 ${seconds} 秒`
              : ''}
          </p>
          {!!error && <Failure error={error} />}
          <div className="security-row">
            {(status === 'expired' || status === 'denied' || status === 'error') && (
              <button
                type="button"
                className="btn btn--primary btn--small"
                onClick={() => setAttempt((value) => value + 1)}
              >
                刷新二维码
              </button>
            )}
            {qr && status !== 'confirmed' && (
              <button
                type="button"
                className="btn btn--quiet btn--small"
                onClick={() => void cancel()}
              >
                取消
              </button>
            )}
          </div>
        </div>
        <div className="auth-alt-links" style={{ marginTop: 18 }}>
          <Link to={`/login?next=${encodeURIComponent(next)}`}>密码登录</Link>
          <Link to="/login/code">验证码登录</Link>
          <Link to="/forgot-password">忘记密码</Link>
        </div>
      </section>
    </div>
  )
}
