import { cx } from '../styles/classes'
import { useEffect, useState, type FormEvent } from 'react'
import {
  Link,
  Navigate,
  useLocation,
  useNavigate,
  useSearchParams,
} from 'react-router-dom'
import { ApiError, request, StaleSessionError } from '../api/http'
import type { Login } from '../api/types'
import { acceptLogin, useAuth } from '../auth/AuthProvider'
import { session } from '../auth/session'
import { Failure, Skeleton } from '../components/ui/UI'
import {
  codepoints,
  normalizeUsername,
  passwordBytes,
  safeNext,
} from '../lib/utils'
export default function AuthPage() {
  const auth = useAuth(),
    location = useLocation()
  return <AuthForm key={`${auth.snapshot.epoch}:${location.pathname}`} />
}
function AuthForm() {
  const location = useLocation(),
    navigate = useNavigate(),
    [params] = useSearchParams()
  const register = location.pathname === '/register',
    next = safeNext(params.get('next'))
  const auth = useAuth()
  const [username, setUsername] = useState(location.state?.username ?? '')
  const [password, setPassword] = useState(''),
    [nickname, setNickname] = useState(''),
    [show, setShow] = useState(false)
  const [errors, setErrors] = useState<Record<string, string>>({}),
    [error, setError] = useState<unknown>(),
    [busy, setBusy] = useState(false),
    [until, setUntil] = useState(0),
    [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (until <= Date.now()) return
    const timer = setInterval(() => setNow(Date.now()), 250)
    return () => clearInterval(timer)
  }, [until])
  if (auth.checking) return <Skeleton />
  if (auth.error)
    return <Failure error={auth.error} retry={() => void auth.retry()} />
  if (auth.user) return <Navigate to={next} replace />
  const seconds = Math.max(0, Math.ceil((until - now) / 1000))
  async function submit(event: FormEvent) {
    event.preventDefault()
    if (busy || seconds) return
    const name = normalizeUsername(username),
      issues: Record<string, string> = {}
    if (!/^[a-z0-9_]{3,32}$/.test(name))
      issues.username = '用户名需为 3～32 个小写字母、数字或下划线。'
    if (passwordBytes(password) < 8 || passwordBytes(password) > 72)
      issues.password = '密码需为 8～72 个 UTF-8 字节。'
    if (register && codepoints(nickname.trim()) > 32)
      issues.nickname = '昵称最多 32 个 Unicode 码点。'
    setErrors(issues)
    if (Object.keys(issues).length) {
      document.getElementById(Object.keys(issues)[0])?.focus()
      return
    }
    const captured = session.get()
    setBusy(true)
    setError(undefined)
    try {
      if (register) {
        await request('/auth/register', {
          method: 'POST',
          guard: true,
          body: {
            username: name,
            password,
            ...(nickname.trim() ? { nickname: nickname.trim() } : {}),
          },
        })
        if (session.owns(captured))
          navigate(`/login?next=${encodeURIComponent(next)}`, {
            replace: true,
            state: { username: name, registered: true },
          })
      } else {
        const data = await request<Login>('/auth/login', {
          method: 'POST',
          guard: true,
          body: { username: name, password },
        })
        if (session.owns(captured)) {
          acceptLogin(data)
          navigate(next, { replace: true })
        }
      }
    } catch (failure) {
      if (failure instanceof StaleSessionError || !session.owns(captured))
        return
      if (failure instanceof ApiError && failure.status === 429) {
        setNow(Date.now())
        setUntil(Date.now() + failure.retryAfter * 1000)
      }
      if (failure instanceof ApiError && failure.status === 409)
        setErrors({ username: '用户名已被占用。' })
      else if (failure instanceof ApiError && failure.status === 401)
        setErrors({ password: '用户名或密码不正确。' })
      else setError(failure)
    } finally {
      if (session.owns(captured)) setBusy(false)
    }
  }
  return (
    <div className={cx('gp-auth')}>
      <section className={cx('gp-auth-brand')}>
        <Link to="/hot" className={cx('gp-brand')}>
          <img src="/favicon.svg" alt="" width={36} height={36} /> GoPulse
        </Link>
        <h1>
          让想法相遇。
          <br />
          与关注的人保持连接。
        </h1>
        <p>记录此刻，分享日常。</p>
        <svg viewBox="0 0 500 160" aria-hidden="true">
          <path d="M0 80h120l35-65 60 130 48-95 28 30h209" />
        </svg>
        <Link to="/hot">先逛逛热榜 →</Link>
      </section>
      <section className={cx('gp-auth-form')}>
        <form onSubmit={submit}>
          <p className={cx('gp-eyebrow')}>欢迎来到 GoPulse</p>
          <h1 tabIndex={-1}>{register ? '创建账号' : '登录'}</h1>
          {location.state?.registered && (
            <p role="status">注册成功，请登录。</p>
          )}
          <label htmlFor="username">用户名</label>
          <input
            id="username"
            autoComplete="username"
            value={username}
            onChange={(event) => setUsername(event.target.value)}
            aria-describedby="username-hint username-error"
            aria-invalid={!!errors.username}
          />
          <small id="username-hint">仅支持小写字母、数字和下划线。</small>
          <p id="username-error" className={cx('gp-field-error')}>
            {errors.username}
          </p>
          <label htmlFor="password">密码</label>
          <div className={cx('gp-password')}>
            <input
              id="password"
              type={show ? 'text' : 'password'}
              autoComplete={register ? 'new-password' : 'current-password'}
              value={password}
              onChange={(event) => setPassword(event.target.value)}
              aria-describedby="password-error password-hint"
              aria-invalid={!!errors.password}
            />
            <button type="button" onClick={() => setShow(!show)}>
              {show ? '隐藏密码' : '显示密码'}
            </button>
          </div>
          <small id="password-hint">
            8～72 个 UTF-8 字节
            {register && `，已输入 ${passwordBytes(password)} 字节`}。
          </small>
          <p
            id="password-error"
            role={errors.password ? 'alert' : undefined}
            className={cx('gp-field-error')}
          >
            {errors.password}
          </p>
          {register && (
            <>
              <label htmlFor="nickname">昵称（可选）</label>
              <input
                id="nickname"
                autoComplete="nickname"
                value={nickname}
                onChange={(event) => setNickname(event.target.value)}
                aria-describedby="nickname-error"
              />
              <p id="nickname-error" className={cx('gp-field-error')}>
                {errors.nickname}
              </p>
            </>
          )}
          {!!error && <Failure error={error} />}
          <button
            className={cx('gp-primary gp-wide')}
            disabled={busy || seconds > 0}
          >
            {seconds
              ? `请 ${seconds} 秒后再试`
              : busy
                ? '正在提交…'
                : register
                  ? '注册'
                  : '登录'}
          </button>
          <p>
            {register ? '已有账号？' : '还没有账号？'}
            <Link
              to={`${register ? '/login' : '/register'}?next=${encodeURIComponent(next)}`}
            >
              {register ? '去登录' : '创建账号'}
            </Link>
          </p>
          <Link to="/hot">先逛逛热榜</Link>
        </form>
      </section>
    </div>
  )
}
