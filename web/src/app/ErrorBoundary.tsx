import { cx } from '../styles/classes'
import { Link, useRouteError } from 'react-router-dom'
export function RouteError() {
  useRouteError()
  return (
    <div className={cx('gp-card gp-empty')} role="alert">
      <h1>页面暂时无法显示</h1>
      <p>请重新加载页面，或返回热榜。</p>
      <button onClick={() => window.location.reload()}>重新加载</button>
      <Link to="/hot">返回热榜</Link>
    </div>
  )
}
