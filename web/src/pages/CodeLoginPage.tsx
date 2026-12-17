import { useEffect, useState, type FormEvent } from 'react'
import { Link, Navigate, useNavigate, useSearchParams } from 'react-router-dom'
import { ApiError, request, StaleSessionError } from '../api/http'
import type { Login } from '../api/types'
import { acceptLogin, useAuth } from '../auth/AuthProvider'
import { session } from '../auth/session'
import { Failure, Skeleton } from '../components/ui/UI'
import { safeNext } from '../lib/utils'

export default function CodeLoginPage() {
  const auth = useAuth()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const next = safeNext(params.get('next'))
  const [email, setEmail] = useState('')
  const [code, setCode] = useState('')
  const [message, setMessage] = useState('')
  const [error, setError] = useState<unknown>()
  const [busy, setBusy] = useState(false)
  const [sending, setSending] = useState(false)
  const [until, setUntil] = useState(0)
  const [now, setNow] = useState(() => Date.now())

  useEffect(() => {
    if (until <= Date.now()) return
    const timer = setInterval(() => setNow(Date.now()), 250)
    return () => clearInterval(timer)
  }, [until])
  if (auth.checking)
    return (
      <div className="ui-root device-frame auth-simple">
        <Skeleton />
      </div>
    )
  if (auth.user) return <Navigate to={next} replace />

  const seconds = Math.max(0, Math.ceil((until - now) / 1000))
  async function sendCode() {
    if (sending || seconds || !email.trim()) return
    setSending(true)
    setError(undefined)
    setMessage('')
    try {
      await request('/auth/login/code', {
        method: 'POST',
        guard: true,
        body: { email: email.trim() },
      })
      setMessage('如果该邮箱已绑定账号，验证码将发送到该邮箱，有效期 10 分钟。')
      setUntil(Date.now() + 60000)
    } catch (failure) {
      if (failure instanceof ApiError && failure.status === 429) {
        setNow(Date.now())
        setUntil(Date.now() + Math.max(1, failure.retryAfter) * 1000)
      } else if (!(failure instanceof StaleSessionError)) {
        setError(failure)
      }
    } finally {
      setSending(false)
    }
  }
  async function submit(event: FormEvent) {
    event.preventDefault()
    if (busy) return
    if (!email.trim() || !/^\d{6}$/.test(code)) {
      setError(new Error('请输入邮箱和 6 位验证码。'))
      return
    }
    const captured = session.get()
    setBusy(true)
    setError(undefined)
    try {
      const data = await request<Login>('/auth/login/code/verify', {
        method: 'POST',
        guard: true,
        body: { email: email.trim(), code },
      })
      if (session.owns(captured)) {
        acceptLogin(data)
        navigate(next, { replace: true })
      }
    } catch (failure) {
      if (failure instanceof StaleSessionError || !session.owns(captured)) return
      setError(failure)
    } finally {
      if (session.owns(captured)) setBusy(false)
    }
  }
  return (
    <div className="ui-root device-frame auth-simple">
      <section className="auth-panel" aria-label="验证码登录">
        <p className="kicker">EMAIL CODE</p>
        <h1 className="auth-title">验证码登录</h1>
        <p className="auth-sub">使用已验证邮箱接收一次性验证码登录。</p>
        <form className="auth-form" onSubmit={submit} noValidate>
          <div className="field">
            <label className="field-label" htmlFor="code-email">
              邮箱
            </label>
            <input
              className="input"
              id="code-email"
              type="email"
              autoComplete="email"
              value={email}
              onChange={(event) => setEmail(event.target.value)}
            />
          </div>
          <div className="field">
            <div className="field-label-line">
              <label className="field-label" htmlFor="code-value">
                验证码
              </label>
              <button
                type="button"
                className="link-btn"
                disabled={sending || seconds > 0 || !email.trim()}
                onClick={() => void sendCode()}
              >
                {seconds ? `${seconds} 秒后可重发` : sending ? '正在发送…' : '获取验证码'}
              </button>
            </div>
            <input
              className="input"
              id="code-value"
              inputMode="numeric"
              autoComplete="one-time-code"
              maxLength={6}
              value={code}
              onChange={(event) => setCode(event.target.value.replace(/\D/g, ''))}
            />
          </div>
          {!!message && <p role="status">{message}</p>}
          {!!error && <Failure error={error} />}
          <button className="auth-submit" type="submit" disabled={busy}>
            {busy ? '正在验证…' : '登录'}
          </button>
        </form>
        <div className="auth-alt-links" style={{ marginTop: 18 }}>
          <Link to={`/login?next=${encodeURIComponent(next)}`}>密码登录</Link>
          <Link to="/register">注册账号</Link>
          <Link to="/forgot-password">忘记密码</Link>
        </div>
      </section>
    </div>
  )
}
