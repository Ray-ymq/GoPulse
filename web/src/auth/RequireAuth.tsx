import { Navigate, Outlet, useLocation } from 'react-router-dom'
import { useAuth } from './AuthProvider'
import { Failure, Skeleton } from '../components/ui/UI'
import { session } from './session'
export function RequireAuth() {
  const auth = useAuth(),
    location = useLocation()
  if (auth.checking) return <Skeleton />
  if (auth.error)
    return (
      <>
        <Failure error={auth.error} retry={() => void auth.retry()} />
        <button onClick={() => session.replace()}>清除本地登录状态</button>
      </>
    )
  if (!auth.user)
    return (
      <Navigate
        to={`/login?next=${encodeURIComponent(location.pathname + location.search + location.hash)}`}
        replace
      />
    )
  return <Outlet key={auth.snapshot.epoch} />
}
