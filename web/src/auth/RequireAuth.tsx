import { Navigate, Outlet, useLocation, useOutletContext } from 'react-router-dom'
import { useAuth } from './AuthProvider'
import { Failure, Skeleton } from '../components/ui/UI'
import { session } from './session'
export function RequireAuth() {
  const auth = useAuth(),
    location = useLocation(),
    outletContext = useOutletContext<unknown>()
  if (auth.checking)
    return (
      <div className="page-wrap">
        <Skeleton />
      </div>
    )
  if (auth.error)
    return (
      <div className="page-wrap">
        <Failure error={auth.error} retry={() => void auth.retry()} />
        <button
          type="button"
          className="btn btn--quiet"
          onClick={() => session.replace()}
        >
          清除本地登录状态
        </button>
      </div>
    )
  if (!auth.user)
    return (
      <Navigate
        to={`/login?next=${encodeURIComponent(location.pathname + location.search + location.hash)}`}
        replace
      />
    )
  return <Outlet key={auth.snapshot.epoch} context={outletContext} />
}
