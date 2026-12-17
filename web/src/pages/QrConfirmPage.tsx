import { useEffect, useRef, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { ApiError, request, StaleSessionError } from '../api/http'
import type { QRScanResult } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { Failure, Skeleton } from '../components/ui/UI'

export default function QrConfirmPage() {
  const auth = useAuth()
  const location = useLocation()
  const navigate = useNavigate()
  const hash = location.hash.replace(/^#/, '')
  const dot = hash.indexOf('.')
  const qrId = dot > 0 ? hash.slice(0, dot) : ''
  const scanToken = dot > 0 ? hash.slice(dot + 1) : ''
  const scanned = useRef(false)
  const [requester, setRequester] = useState<QRScanResult['requester']>()
  const [status, setStatus] = useState('loading')
  const [error, setError] = useState<unknown>()

  useEffect(() => {
    if (!auth.user || scanned.current || !qrId || !scanToken) return
    scanned.current = true
    request<QRScanResult>(`/auth/qr/${qrId}/scan`, {
      method: 'POST',
      auth: true,
      body: { scan_token: scanToken },
    })
      .then((data) => {
        setRequester(data.requester)
        setStatus('scanned')
      })
      .catch((failure) => {
        if (!(failure instanceof StaleSessionError)) {
          setError(failure)
          setStatus('error')
        }
      })
  }, [auth.user, qrId, scanToken])

  async function decide(action: 'confirm' | 'deny') {
    if (!qrId || !scanToken) return
    setStatus('submitting')
    setError(undefined)
    try {
      await request(`/auth/qr/${qrId}/confirm`, {
        method: 'POST',
        auth: true,
        body: { scan_token: scanToken, action },
      })
      setStatus(action === 'confirm' ? 'confirmed' : 'denied')
    } catch (failure) {
      if (!(failure instanceof StaleSessionError)) {
        if (failure instanceof ApiError && failure.status === 409)
          setError(new Error('二维码状态已变化，请重新扫码。'))
        else setError(failure)
        setStatus('error')
      }
    }
  }

  if (auth.checking)
    return (
      <div className="ui-root device-frame auth-simple">
        <Skeleton />
      </div>
    )
  if (!auth.user)
    return (
      <div className="ui-root device-frame auth-simple">
        <section className="auth-panel">
          <p className="kicker">SCAN CONFIRM</p>
          <h1 className="auth-title">请先登录</h1>
          <p className="auth-sub">
            确认扫码登录前需要登录 GoPulse，确认后原设备才会获得登录态。
          </p>
          <Link
            className="auth-submit"
            style={{ display: 'flex', alignItems: 'center', justifyContent: 'center' }}
            to={`/login?next=${encodeURIComponent(location.pathname + location.hash)}`}
          >
            去登录
          </Link>
        </section>
      </div>
    )
  if (!qrId || !scanToken)
    return (
      <div className="ui-root device-frame auth-simple">
        <section className="auth-panel">
          <h1 className="auth-title">二维码无效</h1>
          <p className="auth-sub">缺少有效的扫码凭证，请重新扫描二维码。</p>
          <Link to="/hot">返回热榜</Link>
        </section>
      </div>
    )
  return (
    <div className="ui-root device-frame auth-simple">
      <section className="auth-panel" aria-label="确认扫码登录">
        <p className="kicker">SCAN CONFIRM</p>
        <h1 className="auth-title">确认登录到另一台设备</h1>
        <p className="auth-sub">
          当前账号 @{auth.user.username}。确认后，发起扫码的浏览器将登录此账号。
        </p>
        {status === 'loading' && <Skeleton />}
        {requester && (
          <p className="qr-requester">
            发起设备：{requester.ip || '未知地址'}
            {requester.user_agent ? ` · ${requester.user_agent}` : ''}
          </p>
        )}
        {!!error && <Failure error={error} />}
        {status === 'scanned' && (
          <div className="security-row">
            <button
              type="button"
              className="btn btn--primary"
              onClick={() => void decide('confirm')}
            >
              确认登录
            </button>
            <button
              type="button"
              className="btn btn--quiet"
              onClick={() => void decide('deny')}
            >
              拒绝
            </button>
          </div>
        )}
        {status === 'submitting' && <p role="status">正在提交…</p>}
        {status === 'confirmed' && (
          <p role="status">已确认，请回到发起登录的设备完成登录。</p>
        )}
        {status === 'denied' && <p role="status">已拒绝本次登录。</p>}
        <div className="auth-alt-links" style={{ marginTop: 18 }}>
          <button type="button" className="link-btn" onClick={() => navigate('/hot')}>
            返回热榜
          </button>
        </div>
      </section>
    </div>
  )
}
