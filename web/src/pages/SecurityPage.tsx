import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { ApiError, request, StaleSessionError } from '../api/http'
import type { LoginMethods, SecurityInfo } from '../api/types'
import { session } from '../auth/session'
import { Failure, Skeleton } from '../components/ui/UI'

const providerNames: Record<string, string> = {
  github: 'GitHub',
  google: 'Google',
}

export default function SecurityPage() {
  const navigate = useNavigate()
  const [security, setSecurity] = useState<SecurityInfo>()
  const [methods, setMethods] = useState<LoginMethods>()
  const [error, setError] = useState<unknown>()
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)

  const [email, setEmail] = useState('')
  const [bindCode, setBindCode] = useState('')
  const [bindCooldown, setBindCooldown] = useState(0)

  const [deleteCode, setDeleteCode] = useState('')
  const [deletePassword, setDeletePassword] = useState('')
  const [deleteConfirm, setDeleteConfirm] = useState(false)
  const [deleteCooldown, setDeleteCooldown] = useState(0)

  const load = useCallback(async () => {
    try {
      const [info, methodData] = await Promise.all([
        request<SecurityInfo>('/users/me/security', { auth: true }),
        request<LoginMethods>('/auth/methods', { guard: true }),
      ])
      setSecurity(info)
      setMethods(methodData)
      setError(undefined)
    } catch (failure) {
      if (!(failure instanceof StaleSessionError)) setError(failure)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  useEffect(() => {
    if (!bindCooldown && !deleteCooldown) return
    const timer = window.setInterval(() => {
      setBindCooldown((value) => Math.max(0, value - 1))
      setDeleteCooldown((value) => Math.max(0, value - 1))
    }, 1000)
    return () => window.clearInterval(timer)
  }, [bindCooldown, deleteCooldown])

  function handleCooldown(failure: unknown, kind: 'bind' | 'delete') {
    if (failure instanceof ApiError && failure.status === 429) {
      const seconds = Math.max(1, failure.retryAfter)
      if (kind === 'bind') setBindCooldown(seconds)
      else setDeleteCooldown(seconds)
      return true
    }
    return false
  }

  async function requestBindCode() {
    if (busy || bindCooldown || !email.trim()) return
    setBusy(true)
    setError(undefined)
    setNotice('')
    try {
      await request('/users/me/email/code', {
        method: 'POST',
        auth: true,
        body: { email: email.trim() },
      })
      setNotice('验证码已发送，请检查邮箱。')
      setBindCooldown(60)
    } catch (failure) {
      if (!handleCooldown(failure, 'bind') && !(failure instanceof StaleSessionError)) {
        setError(failure)
      }
    } finally {
      setBusy(false)
    }
  }

  async function confirmBindEmail(event: FormEvent) {
    event.preventDefault()
    if (busy || !email.trim() || !/^\d{6}$/.test(bindCode)) return
    setBusy(true)
    setError(undefined)
    try {
      await request('/users/me/email', {
        method: 'PUT',
        auth: true,
        body: { email: email.trim(), code: bindCode },
      })
      session.replace(undefined, true, 'email-changed')
      navigate('/login', {
        replace: true,
        state: { message: '邮箱已绑定，所有设备需要重新登录。' },
      })
    } catch (failure) {
      if (!(failure instanceof StaleSessionError)) setError(failure)
    } finally {
      setBusy(false)
    }
  }

  async function bindOAuth(provider: string) {
    if (busy) return
    setBusy(true)
    setError(undefined)
    try {
      const data = await request<{ authorize_url: string }>(
        `/auth/oauth/${provider}/bind`,
        { method: 'POST', auth: true },
      )
      window.location.assign(data.authorize_url)
    } catch (failure) {
      if (!(failure instanceof StaleSessionError)) setError(failure)
    } finally {
      setBusy(false)
    }
  }

  async function unbindOAuth(provider: string) {
    if (busy) return
    setBusy(true)
    setError(undefined)
    setNotice('')
    try {
      await request(`/users/me/identities/${provider}`, {
        method: 'DELETE',
        auth: true,
      })
      setNotice('已解绑第三方身份。')
      await load()
    } catch (failure) {
      if (!(failure instanceof StaleSessionError)) setError(failure)
    } finally {
      setBusy(false)
    }
  }

  async function requestDeleteCode() {
    if (busy || deleteCooldown) return
    setBusy(true)
    setError(undefined)
    setNotice('')
    try {
      await request('/users/me/deletion/code', {
        method: 'POST',
        auth: true,
      })
      setNotice('注销验证码已发送到当前已验证邮箱。')
      setDeleteCooldown(60)
    } catch (failure) {
      if (!handleCooldown(failure, 'delete') && !(failure instanceof StaleSessionError)) {
        setError(failure)
      }
    } finally {
      setBusy(false)
    }
  }

  async function deleteAccount(event: FormEvent) {
    event.preventDefault()
    if (!security || busy || !deleteConfirm) return
    setBusy(true)
    setError(undefined)
    try {
      const body = security.has_password
        ? { password: deletePassword }
        : { code: deleteCode }
      await request('/users/me/deletion', {
        method: 'POST',
        auth: true,
        body,
      })
      session.replace(undefined, true, 'deleted')
      navigate('/hot', { replace: true })
    } catch (failure) {
      if (!(failure instanceof StaleSessionError)) setError(failure)
    } finally {
      setBusy(false)
    }
  }

  if (error && !security)
    return (
      <div className="page-wrap">
        <Failure error={error} retry={() => void load()} />
      </div>
    )
  if (!security)
    return (
      <div className="page-wrap">
        <Skeleton />
      </div>
    )

  const providers = Array.from(
    new Set([
      ...(methods?.oauth_providers.map((item) => item.id) ?? []),
      ...security.identities.map((item) => item.provider),
    ]),
  )
  const canBindEmail = !!methods?.email_code

  return (
    <div className="page-wrap">
      <header className="page-head">
        <div>
          <p className="kicker">ACCOUNT SECURITY</p>
          <h1 tabIndex={-1}>账号安全</h1>
          <p className="page-desc">管理登录邮箱、第三方绑定与注销。</p>
        </div>
        <div className="page-head-actions">
          <Link className="btn btn--quiet" to="/settings/profile">
            返回资料
          </Link>
        </div>
      </header>
      {!!notice && <p role="status">{notice}</p>}
      {!!error && <Failure error={error} />}
      <div className="security-grid">
        <section className="security-card" aria-labelledby="securityEmail">
          <h2 id="securityEmail">登录邮箱</h2>
          {security.email ? (
            <p>
              当前已验证邮箱：{security.email}
              {security.email_verified_at
                ? `（${new Date(security.email_verified_at).toLocaleString('zh-CN')}）`
                : ''}
            </p>
          ) : (
            <p>尚未绑定已验证邮箱。绑定后可使用验证码登录和找回密码。</p>
          )}
          {canBindEmail ? (
            <form onSubmit={confirmBindEmail} noValidate>
              <div className="field">
                <label className="field-label" htmlFor="security-email">
                  {security.email ? '更换邮箱' : '绑定邮箱'}
                </label>
                <input
                  className="input"
                  id="security-email"
                  type="email"
                  value={email}
                  onChange={(event) => setEmail(event.target.value)}
                />
              </div>
              <div className="security-row">
                <button
                  type="button"
                  className="btn btn--quiet btn--small"
                  disabled={busy || !!bindCooldown || !email.trim()}
                  onClick={() => void requestBindCode()}
                >
                  {bindCooldown ? `${bindCooldown} 秒后可重发` : '获取验证码'}
                </button>
              </div>
              <div className="field">
                <label className="field-label" htmlFor="security-email-code">
                  验证码
                </label>
                <input
                  className="input"
                  id="security-email-code"
                  inputMode="numeric"
                  maxLength={6}
                  value={bindCode}
                  onChange={(event) =>
                    setBindCode(event.target.value.replace(/\D/g, ''))
                  }
                />
              </div>
              <div className="security-row">
                <button
                  type="submit"
                  className="btn btn--primary"
                  disabled={busy || !/^\d{6}$/.test(bindCode)}
                >
                  验证并保存
                </button>
              </div>
            </form>
          ) : (
            <p>当前部署未启用邮箱验证码功能。</p>
          )}
        </section>

        <section className="security-card" aria-labelledby="securityPassword">
          <h2 id="securityPassword">本地密码</h2>
          <p>
            {security.has_password
              ? '已设置本地密码；重置后所有设备需要重新登录。'
              : '尚未设置本地密码；可通过已验证邮箱设置密码。'}
          </p>
          {security.email ? (
            <Link to="/forgot-password">
              {security.has_password ? '重置密码' : '设置密码'}
            </Link>
          ) : (
            <p>请先绑定已验证邮箱后使用找回密码。</p>
          )}
        </section>

        <section className="security-card" aria-labelledby="securityOAuth">
          <h2 id="securityOAuth">第三方登录</h2>
          {providers.length === 0 ? (
            <p>当前没有启用的第三方登录方式。</p>
          ) : (
            providers.map((provider) => {
              const linked = security.identities.find(
                (item) => item.provider === provider,
              )
              return (
                <div className="security-row" key={provider}>
                  <span>
                    {providerNames[provider] ?? provider}
                    {linked ? '（已绑定）' : '（未绑定）'}
                  </span>
                  {linked ? (
                    <button
                      type="button"
                      className="btn btn--quiet btn--small"
                      disabled={busy}
                      onClick={() => void unbindOAuth(provider)}
                    >
                      解绑
                    </button>
                  ) : (
                    <button
                      type="button"
                      className="btn btn--small"
                      disabled={busy}
                      onClick={() => void bindOAuth(provider)}
                    >
                      绑定
                    </button>
                  )}
                </div>
              )
            })
          )}
        </section>

        <section className="security-card" aria-labelledby="securityDelete">
          <h2 id="securityDelete">注销账号</h2>
          <p>
            注销不可恢复。成功后所有登录方式立即失效，个人资料、邮箱与第三方身份会被清除，内容和关系由后台任务清理；原用户名和邮箱可被新账号使用。
          </p>
          {security.has_password || (security.email && canBindEmail) ? (
            <form onSubmit={deleteAccount} noValidate>
              {security.has_password ? (
                <div className="field">
                  <label className="field-label" htmlFor="delete-password">
                    当前密码
                  </label>
                  <input
                    className="input"
                    id="delete-password"
                    type="password"
                    autoComplete="current-password"
                    value={deletePassword}
                    onChange={(event) => setDeletePassword(event.target.value)}
                  />
                </div>
              ) : (
                <>
                  <div className="security-row">
                    <button
                      type="button"
                      className="btn btn--quiet btn--small"
                      disabled={busy || !!deleteCooldown}
                      onClick={() => void requestDeleteCode()}
                    >
                      {deleteCooldown
                        ? `${deleteCooldown} 秒后可重发`
                        : '获取注销验证码'}
                    </button>
                  </div>
                  <div className="field">
                    <label className="field-label" htmlFor="delete-code">
                      注销验证码
                    </label>
                    <input
                      className="input"
                      id="delete-code"
                      inputMode="numeric"
                      maxLength={6}
                      value={deleteCode}
                      onChange={(event) =>
                        setDeleteCode(event.target.value.replace(/\D/g, ''))
                      }
                    />
                  </div>
                </>
              )}
              <label className="security-row" htmlFor="delete-confirm">
                <input
                  id="delete-confirm"
                  type="checkbox"
                  checked={deleteConfirm}
                  onChange={(event) => setDeleteConfirm(event.target.checked)}
                />
                我已了解注销不可恢复
              </label>
              <div className="security-row">
                <button
                  type="submit"
                  className="btn btn--primary"
                  disabled={
                    busy ||
                    !deleteConfirm ||
                    (!security.has_password && !/^\d{6}$/.test(deleteCode))
                  }
                >
                  确认注销账号
                </button>
              </div>
            </form>
          ) : (
            <p>
              {security.email && !canBindEmail
                ? '当前部署未启用邮箱验证码，无法完成该账号的注销二次验证。'
                : '当前账号既没有本地密码也没有已验证邮箱，请先绑定并验证邮箱后再注销。'}
            </p>
          )}
        </section>
      </div>
    </div>
  )
}
