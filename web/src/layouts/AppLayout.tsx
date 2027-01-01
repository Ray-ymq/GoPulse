import { Link, NavLink, Outlet } from 'react-router-dom'
import { BrandMark, IconSprite } from '../components/Icon'

export function AppLayout() {
  return (
    <div className="ui-root dev-shell">
      <IconSprite />
      <header className="dev-header">
        <div className="dev-header-inner">
          <Link className="dev-brand" to="/hot">
            <BrandMark />
            <span className="dev-brand-copy">
              <span className="brand-name">GoPulse</span>
              <span className="brand-sub">DEVELOPMENT</span>
            </span>
          </Link>
          <nav className="dev-nav" aria-label="主导航">
            <NavLink to="/status">服务状态</NavLink>
            <NavLink to="/about">技术栈</NavLink>
          </nav>
          <Link className="btn btn--quiet dev-back" to="/hot">
            返回社区
          </Link>
        </div>
      </header>
      <main className="dev-main">
        <Outlet />
      </main>
      <footer className="dev-footer">
        <div className="dev-footer-inner">
          <span>GoPulse · 开发基线</span>
          <span>
            Go 1.26 · Gin · MySQL 8.4 · Redis 8.2 · RabbitMQ 4.1
          </span>
        </div>
      </footer>
    </div>
  )
}
