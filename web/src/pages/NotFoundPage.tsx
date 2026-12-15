import { Link } from 'react-router-dom'

export function NotFoundPage() {
  return (
    <div className="container notfound">
      <p className="notfound-code">404 NOT FOUND</p>
      <h1>页面不存在</h1>
      <p className="page-lede">链接可能已失效，请返回热榜继续浏览。</p>
      <Link className="button primary" to="/hot">
        返回热榜
      </Link>
    </div>
  )
}
