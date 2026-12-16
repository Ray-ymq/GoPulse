import { NavLink, Outlet } from "react-router-dom";

function PulseMark() {
  return (
    <svg
      className="brand-mark"
      viewBox="0 0 36 36"
      role="img"
      aria-label="GoPulse"
    >
      <defs>
        <linearGradient
          id="brand-gradient"
          x1="0"
          y1="0"
          x2="36"
          y2="36"
          gradientUnits="userSpaceOnUse"
        >
          <stop stopColor="#6366F1" />
          <stop offset="1" stopColor="#8B5CF6" />
        </linearGradient>
      </defs>
      <rect width="36" height="36" rx="11" fill="url(#brand-gradient)" />
      <path
        d="M7.5 20h4.8l3-7.5 4.2 12 2.9-8h6.1"
        fill="none"
        stroke="#fff"
        strokeWidth="2.4"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

const navClass = ({ isActive }: { isActive: boolean }) =>
  isActive ? "nav-link is-active" : "nav-link";

export function AppLayout() {
  return (
    <div className="app-shell">
      <header className="site-header">
        <div className="container header-inner">
          <NavLink to="/" className="brand" end>
            <PulseMark />
            <span className="brand-text">
              <span className="brand-name">GoPulse</span>
              <span className="brand-tagline">社交社区平台</span>
            </span>
          </NavLink>
          <nav className="site-nav" aria-label="主导航">
            <NavLink to="/status" className={navClass} end>
              服务状态
            </NavLink>
            <NavLink to="/about" className={navClass}>
              技术栈
            </NavLink>
          </nav>
        </div>
      </header>

      <main className="site-main">
        <Outlet />
      </main>

      <footer className="site-footer">
        <div className="container footer-inner">
          <span>GoPulse · 本地开发基线</span>
          <span className="footer-muted">
            Go 1.26 · Gin · MySQL 8.4 · Redis 8.2 · RabbitMQ 4.1
          </span>
        </div>
      </footer>
    </div>
  );
}
