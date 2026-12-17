/* eslint-disable react/only-export-components -- Context 模块同时导出配套接口。 */
import { session } from '../auth/session'
import {
  createContext,
  useContext,
  useEffect,
  useState,
  type ReactNode,
} from 'react'
const Context = createContext<(message: string) => void>(() => {})
export function Feedback({ children }: { children: ReactNode }) {
  const [message, setMessage] = useState('')
  useEffect(
    () =>
      session.subscribe(() => {
        const reason = session.get().reason
        if (reason === 'expired' || reason === 'unauthorized')
          setMessage('登录已失效，请重新登录。')
      }),
    [],
  )
  useEffect(() => {
    if (!message) return
    const timer = setTimeout(() => setMessage(''), 5000)
    return () => clearTimeout(timer)
  }, [message])
  return (
    <Context.Provider value={setMessage}>
      {children}
      <div
        role="status"
        aria-live="polite"
        className={`app-toast${message ? ' is-visible' : ''}`}
      >
        {message}
      </div>
    </Context.Provider>
  )
}
export const useFeedback = () => useContext(Context)
