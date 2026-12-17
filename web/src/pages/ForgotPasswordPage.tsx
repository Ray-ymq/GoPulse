import { useEffect, useState, type FormEvent } from 'react'
import { Link } from 'react-router-dom'
import { ApiError, request, StaleSessionError } from '../api/http'
import { Failure } from '../components/ui/UI'
import { session } from '../auth/session'
import { passwordBytes } from '../lib/utils'

export default function ForgotPasswordPage() {
  const [email, setEmail] = useState('')
  const [code, setCode] = useState('')
  const [password, setPassword] = useState('')
  const [message, setMessage] = useState('')
  const [error, setError] = useState<unknown>()
  const [done, setDone] = useState(false)
  const [busy, setBusy] = useState(false)
  const [sending, setSending] = useState(false)
  const [until, setUntil] = useState(0)
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (until <= Date.now()) return
    const timer = setInterval(() => setNow(Date.now()), 250)
    return () => clearInterval(timer)
  }, [until])
  const seconds = Math.max(0, Math.ceil((until - now) / 1000))
  async function sendCode() {
    if (sending || seconds || !email.trim()) return
    setSending(true)
    setError(undefined)
    setMessage('')
    try {
      await request('/auth/password-reset/code', {
        method: 'POST',
        guard: true,
        body: { email: email.trim() },
      })
      setMessage('如果该邮箱已绑定账号，验证码将发送到该邮箱。')
      setUntil(Date.now() + 60000)
    } catch (failure) {
      if (failure instanceof ApiError && failure.status === 429) {
        setNow(Date.now())
        setUntil(Date.now() + Math.max(1, failure.retryAfter) * 1000)
      } else if (!(failure instanceof StaleSessionError)) setError(failure)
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
    if (passwordBytes(password) < 8 || passwordBytes(password) > 72) {
      setError(new Error('新密码需为 8～72 个 UTF-8 字节。'))
      return
    }
    setBusy(true)
    setError(undefined)
    const captured = session.get()
    try {
      await request('/auth/password-reset', {
        method: 'POST',
        guard: true,
        body: { email: email.trim(), code, new_password: password },
      })
      if (captured.accessToken && session.owns(captured))
        session.replace(undefined, true, 'password-reset')
      setDone(true)
    } catch (failure) {
      if (!(failure instanceof StaleSessionError)) setError(failure)
    } finally {
      setBusy(false)
    }
  }
  if (done)
    return (
      <div className="ui-root device-frame auth-simple">
        <section className="auth-panel" aria-label="密码已重置">
          <p className="kicker">PASSWORD UPDATED</p>
          <h1 className="auth-title">密码已重置</h1>
          <p className="auth-sub">
            所有旧登录态已失效，请使用新密码重新登录。
          </p>
          <Link className="auth-submit" to="/login" style={{ display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
            去登录
          </Link>
        </section>
      </div>
    )
  return (
    <div className="ui-root device-frame auth-simple">
      <section className="auth-panel" aria-label="找回密码">
        <p className="kicker">RESET PASSWORD</p>
        <h1 className="auth-title">找回密码</h1>
        <p className="auth-sub">
          需要账号已验证邮箱。重置成功后所有设备需要重新登录。
        </p>
        <form className="auth-form" onSubmit={submit} noValidate>
          <div className="field">
            <label className="field-label" htmlFor="reset-email">
              邮箱
            </label>
            <input
              className="input"
              id="reset-email"
              type="email"
              autoComplete="email"
              value={email}
              onChange={(event) => setEmail(event.target.value)}
            />
          </div>
          <div className="field">
            <div className="field-label-line">
              <label className="field-label" htmlFor="reset-code">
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
              id="reset-code"
              inputMode="numeric"
              autoComplete="one-time-code"
              maxLength={6}
              value={code}
              onChange={(event) => setCode(event.target.value.replace(/\D/g, ''))}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="reset-password">
              新密码
            </label>
            <input
              className="input"
              id="reset-password"
              type="password"
              autoComplete="new-password"
              value={password}
              onChange={(event) => setPassword(event.target.value)}
            />
            <span className="field-help">
              {passwordBytes(password)} / 72 字节，至少 8 字节。
            </span>
          </div>
          {!!message && <p role="status">{message}</p>}
          {!!error && <Failure error={error} />}
          <button className="auth-submit" type="submit" disabled={busy}>
            {busy ? '正在重置…' : '重置密码'}
          </button>
        </form>
        <div className="auth-alt-links" style={{ marginTop: 18 }}>
          <Link to="/login">返回登录</Link>
        </div>
      </section>
    </div>
  )
}
