import { Link } from 'react-router-dom'

export function NotFoundPage() {
  return (
    <div className="container notfound">
      <p className="notfound-code">404 NOT FOUND</p>
      <h1>这个页面还没有被创建。</h1>
      <p className="page-lede">链接可能已失效，或者功能仍在规划中。</p>
      <Link className="button primary" to="/">
        返回概览
      </Link>
    </div>
  )
}
