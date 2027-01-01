import { useEffect, useRef, useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import { request, StaleSessionError } from '../api/http'
import type { Login } from '../api/types'
import { acceptLogin } from '../auth/AuthProvider'
import { session } from '../auth/session'
import { Failure, Skeleton } from '../components/ui/UI'
import { safeNext } from '../lib/utils'

const errorText: Record<string, string> = {
  invalid_state: '登录状态已失效，请重新发起第三方登录。',
  provider_error: '第三方登录失败，请稍后重试。',
  provider_unavailable: '第三方登录服务暂时不可用，请稍后重试。',
  email_conflict: '该邮箱已绑定其他账号，请先使用原方式登录后再绑定。',
  identity_conflict: '该第三方身份已绑定其他账号。',
  account_disabled: '账号已被禁用。',
}

export default function OAuthCallbackPage() {
  const [params] = useSearchParams()
  const navigate = useNavigate()
  const started = useRef(false)
  const [error, setError] = useState<unknown>()
  const [linked, setLinked] = useState('')
  const [loading, setLoading] = useState(true)
  const errorCode = params.get('error')
  const code = params.get('code')
  const linkedProvider = params.get('linked')
  const bindMode = params.get('mode') === 'bind'

  useEffect(() => {
    if (started.current) return
    started.current = true
    if (errorCode || linkedProvider) {
      if (linkedProvider) setLinked(linkedProvider)
      else setError(new Error(errorText[errorCode ?? ''] ?? '第三方登录失败。'))
      setLoading(false)
      return
    }
    if (!code) {
      setError(new Error('缺少第三方登录凭证。'))
      setLoading(false)
      return
    }
    const captured = session.get()
    let next = '/feed'
    try {
      next = safeNext(sessionStorage.getItem('gopulse.oauth.next'))
      sessionStorage.removeItem('gopulse.oauth.next')
    } catch {
      /* 无法读取存储时使用默认页。 */
    }
    request<Login>('/auth/oauth/exchange', {
      method: 'POST',
      guard: true,
      body: { code },
    })
      .then((data) => {
        if (!session.owns(captured)) return
        acceptLogin(data)
        navigate(next, { replace: true })
      })
      .catch((failure) => {
        if (!(failure instanceof StaleSessionError)) setError(failure)
      })
      .finally(() => setLoading(false))
  }, [code, errorCode, linkedProvider, navigate])

  return (
    <div className="ui-root device-frame auth-simple">
      <section className="auth-panel" aria-label="第三方登录">
        <p className="kicker">OAUTH</p>
        <h1 className="auth-title">
          {linked ? '第三方账号已绑定' : '正在完成登录'}
        </h1>
        {loading && <Skeleton />}
        {!!linked && (
          <p className="auth-sub">
            已绑定 {linked}。可以返回账号安全设置继续管理。
          </p>
        )}
        {!!error && <Failure error={error} />}
        <div className="auth-alt-links" style={{ marginTop: 18 }}>
          {linked || bindMode ? (
            <Link to="/settings/security">返回账号安全</Link>
          ) : (
            <>
              <Link to="/login">返回登录</Link>
              <Link to="/login/code">使用验证码登录</Link>
            </>
          )}
        </div>
      </section>
    </div>
  )
}
