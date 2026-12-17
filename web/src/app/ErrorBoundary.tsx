import { Link, useRouteError } from 'react-router-dom'

export function RouteError() {
  useRouteError()
  return (
    <div className="ui-root device-frame">
      <div className="page-wrap page-wrap--narrow not-found">
        <div className="empty-state" role="alert">
          <h1>页面暂时无法显示</h1>
          <p className="page-desc">请重新加载页面，或返回热榜。</p>
          <div className="error-actions">
            <button
              type="button"
              className="btn btn--quiet"
              onClick={() => window.location.reload()}
            >
              重新加载
            </button>
            <Link className="btn btn--primary" to="/hot">
              返回热榜
            </Link>
          </div>
        </div>
      </div>
    </div>
  )
}
