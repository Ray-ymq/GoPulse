import { useLocation, useNavigate, useSearchParams } from 'react-router-dom'
import { useAuth } from '../auth/AuthProvider'

export function useComposeOpen() {
  const auth = useAuth(),
    [params, setParams] = useSearchParams(),
    location = useLocation(),
    navigate = useNavigate()
  return () => {
    const next = new URLSearchParams(params)
    next.set('compose', '1')
    if (!auth.user)
      navigate(
        `/login?next=${encodeURIComponent(location.pathname + '?' + next.toString())}`,
      )
    else setParams(next)
  }
}
