import { Link } from 'react-router-dom'

export function NotFoundPage() {
  return (
    <div className="page-wrap page-wrap--narrow not-found">
      <div className="empty-state">
        <p className="kicker">404 · NOT FOUND</p>
        <h1>页面不存在</h1>
        <p className="page-desc">链接可能已失效，请返回热榜继续浏览。</p>
        <Link className="btn btn--primary" to="/hot">
          返回热榜
        </Link>
      </div>
    </div>
  )
}
