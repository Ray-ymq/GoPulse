import { useEffect, useState, type FormEvent } from 'react'
import {
  Link,
  Navigate,
  useLocation,
  useNavigate,
  useSearchParams,
} from 'react-router-dom'
import { ApiError, request, StaleSessionError } from '../api/http'
import type { Login, LoginMethods } from '../api/types'
import { acceptLogin, useAuth } from '../auth/AuthProvider'
import { session } from '../auth/session'
import { Failure, Skeleton } from '../components/ui/UI'
import { BrandMark, Icon, IconSprite } from '../components/Icon'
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
    [now, setNow] = useState(() => Date.now()),
    [methods, setMethods] = useState<LoginMethods>()
  useEffect(() => {
    if (until <= Date.now()) return
    const timer = setInterval(() => setNow(Date.now()), 250)
    return () => clearInterval(timer)
  }, [until])
  useEffect(() => {
    const controller = new AbortController()
    request<LoginMethods>('/auth/methods', { guard: true, signal: controller.signal })
      .then((data) => setMethods(data))
      .catch(() => undefined)
    return () => controller.abort()
  }, [])
  async function startOAuth(provider: string) {
    if (busy) return
    const captured = session.get()
    setBusy(true)
    setError(undefined)
    try {
      try {
        sessionStorage.setItem('gopulse.oauth.next', next)
      } catch {
        /* next 仅用于回跳，可缺失。 */
      }
      const data = await request<{ authorize_url: string }>(
        `/auth/oauth/${provider}/start`,
        { method: 'POST', guard: true },
      )
      if (session.owns(captured)) window.location.assign(data.authorize_url)
    } catch (failure) {
      if (session.owns(captured) && !(failure instanceof StaleSessionError))
        setError(failure)
    } finally {
      if (session.owns(captured)) setBusy(false)
    }
  }
  if (auth.checking)
    return (
      <div className="ui-root device-frame">
        <div className="auth-loading">
          <Skeleton />
        </div>
      </div>
    )
  if (auth.error)
    return (
      <div className="ui-root device-frame">
        <div className="auth-loading">
          <Failure error={auth.error} retry={() => void auth.retry()} />
        </div>
      </div>
    )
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
    <div className="ui-root device-frame">
      <IconSprite />
      <div className="auth-view">
        <section className="auth-art" aria-label="GoPulse 介绍">
          <div className="auth-art-top">
            <Link className="auth-brand" to="/hot">
              <BrandMark />
              <div>
                <div className="auth-brand-name">GoPulse</div>
                <div className="auth-brand-sub">COMMUNITY SIGNAL</div>
              </div>
            </Link>
            <div className="auth-issue">
              PRODUCT NOTES
              <br />
              VOL. 01 / 轻社区
            </div>
          </div>
          <div className="auth-quote-wrap">
            <p className="auth-quote-kicker">A PLACE FOR SMALL VOICES</p>
            <h1 className="auth-quote">
              把想说的话，
              <br />
              交给<span className="auth-accent">此刻</span>。
            </h1>
            <p className="auth-quote-sub">
              每一个微小的表达，都值得被认真读到。
            </p>
          </div>
          <svg
            className="auth-pulse"
            viewBox="0 0 760 210"
            preserveAspectRatio="none"
            aria-hidden="true"
          >
            <path
              className="pulse-guide"
              d="M0 110H760"
              vectorEffect="non-scaling-stroke"
            />
            <path
              className="pulse-faint"
              d="M0 142 H148 L170 142 L186 100 L206 176 L228 70 L248 142 H398 L420 142 L440 108 L462 162 L482 116 L500 142 H640 L662 142 L682 52 L704 184 L726 110 L744 142 H760"
              vectorEffect="non-scaling-stroke"
            />
            <path
              className="pulse-main"
              d="M0 146 H160 L184 146 L204 96 L226 188 L250 44 L274 146 H430 L452 146 L474 108 L496 170 L516 120 L536 146 H668 L692 146 L714 72 L736 176 L760 132"
              vectorEffect="non-scaling-stroke"
            />
          </svg>
          <div className="auth-art-foot">
            <span>GoPulse · 社交社区</span>
            <span>关注 · 热榜 · 通知</span>
          </div>
        </section>

        <section className="auth-form-panel" aria-label="账号表单">
          <div className="auth-panel">
            <p className="kicker">WELCOME TO GOPULSE</p>
            <h2 className="auth-title" tabIndex={-1}>
              {register ? '创建账号' : '欢迎回来'}
            </h2>
            <p className="auth-sub">
              {register
                ? '注册完成后，需要用新账号登录一次。'
                : '登录后，你关注的动态、收藏和通知都会在这里继续。'}
            </p>
            <nav className="auth-tabs" aria-label="登录或注册">
              <Link
                className="auth-tab"
                to={`/login?next=${encodeURIComponent(next)}`}
                aria-selected={!register}
                role="tab"
              >
                登录
              </Link>
              <Link
                className="auth-tab"
                to={`/register?next=${encodeURIComponent(next)}`}
                aria-selected={register}
                role="tab"
              >
                注册
              </Link>
            </nav>
            <form className="auth-form" onSubmit={submit} noValidate>
              {location.state?.registered && (
                <p role="status">注册成功，请登录。</p>
              )}
              {location.state?.message && (
                <p role="status">{location.state.message}</p>
              )}
              <div className="field">
                <label className="field-label" htmlFor="username">
                  用户名
                </label>
                <input
                  className="input"
                  id="username"
                  autoComplete="username"
                  placeholder={
                    register ? '字母、数字、下划线' : 'linshen'
                  }
                  value={username}
                  onChange={(event) => setUsername(event.target.value)}
                  aria-describedby="username-hint username-error"
                  aria-invalid={!!errors.username}
                />
                <small id="username-hint" className="field-help">
                  {register
                    ? '3～32 位，只能使用小写字母、数字与下划线。'
                    : '小写字母、数字与下划线；登录名会自动转为小写。'}
                </small>
                <p
                  id="username-error"
                  className="field-error"
                  role={errors.username ? 'alert' : undefined}
                >
                  {errors.username}
                </p>
              </div>
              <div className="field">
                <div className="field-label-line">
                  <label className="field-label" htmlFor="password">
                    密码
                  </label>
                  {register && (
                    <span className="field-counter">
                      {passwordBytes(password)} / 72 字节
                    </span>
                  )}
                </div>
                <div className="input-wrap">
                  <input
                    className="input"
                    id="password"
                    type={show ? 'text' : 'password'}
                    autoComplete={
                      register ? 'new-password' : 'current-password'
                    }
                    placeholder={
                      register
                        ? '8～72 个 UTF-8 字节'
                        : '至少 8 个字节'
                    }
                    value={password}
                    onChange={(event) => setPassword(event.target.value)}
                    aria-describedby="password-hint password-error"
                    aria-invalid={!!errors.password}
                  />
                  <button
                    type="button"
                    className="field-toggle"
                    aria-label={show ? '隐藏密码' : '显示密码'}
                    aria-pressed={show}
                    onClick={() => setShow(!show)}
                  >
                    <Icon name={show ? 'eye-off' : 'eye'} />
                  </button>
                </div>
                <small id="password-hint" className="sr-only">
                  为 8～72 个 UTF-8 字节。
                </small>
                <p
                  id="password-error"
                  className="field-error"
                  role={errors.password ? 'alert' : undefined}
                >
                  {errors.password}
                </p>
              </div>
              {register && (
                <div className="field">
                  <label className="field-label" htmlFor="nickname">
                    昵称（可选）
                  </label>
                  <input
                    className="input"
                    id="nickname"
                    autoComplete="nickname"
                    placeholder="以后还可以再改"
                    value={nickname}
                    onChange={(event) => setNickname(event.target.value)}
                    aria-describedby="nickname-error"
                  />
                  <p id="nickname-error" className="field-error">
                    {errors.nickname}
                  </p>
                </div>
              )}
              {!!error && <Failure error={error} />}
              <button
                className="auth-submit"
                type="submit"
                disabled={busy || seconds > 0}
              >
                {seconds
                  ? `请 ${seconds} 秒后再试`
                  : busy
                    ? '正在提交…'
                    : register
                      ? '创建账号'
                      : '登录'}
                {!busy && !seconds && <Icon name="arrow-right" />}
              </button>
              {register && (
                <p className="auth-hint">注册完成后需要使用新账号登录一次。</p>
              )}
            </form>
            {!register && (
              <div className="auth-alt">
                <div className="auth-alt-links">
                  {methods?.email_code && (
                    <Link to={`/login/code?next=${encodeURIComponent(next)}`}>
                      验证码登录
                    </Link>
                  )}
                  {methods?.qr && (
                    <Link to={`/login/qr?next=${encodeURIComponent(next)}`}>
                      扫码登录
                    </Link>
                  )}
                  <Link to="/forgot-password">忘记密码</Link>
                </div>
              </div>
            )}
            {!!methods?.oauth_providers?.length && (
              <div className="auth-alt" aria-label="第三方登录">
                {methods.oauth_providers.map((provider) => (
                  <button
                    key={provider.id}
                    type="button"
                    className="auth-alt-btn"
                    disabled={busy}
                    onClick={() => void startOAuth(provider.id)}
                  >
                    使用 {provider.name} 继续
                  </button>
                ))}
              </div>
            )}
            {register && (
              <div className="auth-alt-links" style={{ marginTop: 18 }}>
                <Link to={`/login?next=${encodeURIComponent(next)}`}>
                  已有账号，去登录
                </Link>
              </div>
            )}
            <div className="auth-skip">
              <span>只想先看看？</span>
              <Link className="link-btn" to="/hot">
                逛逛热榜 <Icon name="arrow-right" />
              </Link>
            </div>
          </div>
        </section>
      </div>
    </div>
  )
}
