const STACK_GROUPS = [
  {
    title: '后端',
    subtitle: 'HTTP 与接口契约',
    items: [
      { name: 'Go', version: '1.26' },
      { name: 'Gin', version: '1.12.0' },
      { name: 'OpenAPI', version: '3.1.0' },
      { name: 'golang-migrate', version: 'v4' },
    ],
  },
  {
    title: '前端',
    subtitle: '构建与页面',
    items: [
      { name: 'React', version: '19.x' },
      { name: 'TypeScript', version: '6.0.3' },
      { name: 'Vite', version: '最新稳定版' },
      { name: 'React Router', version: '7.x' },
      { name: 'Axios', version: '1.x' },
      { name: 'TanStack Query', version: '5.x' },
    ],
  },
  {
    title: '数据与中间件',
    subtitle: '本地由 Compose 编排',
    items: [
      { name: 'MySQL', version: '8.4 LTS' },
      { name: 'Redis', version: '8.2' },
      { name: 'RabbitMQ', version: '4.1' },
      { name: 'Nginx', version: '1.29' },
    ],
  },
] as const

const DEVELOPMENT_ORDER = [
  '注册',
  '登录',
  '编辑资料',
  '发布帖子',
  '关注用户',
  '点赞',
  '收藏',
  '评论',
  '热榜',
  '通知 + 未读数',
  'Feed 流',
]

export function AboutPage() {
  return (
    <div className="page-wrap page-wrap--medium">
      <header className="page-head">
        <div>
          <p className="kicker">DEVELOPMENT · STACK</p>
          <h1 tabIndex={-1}>技术栈</h1>
          <p className="page-desc">
            后端使用 Go 与 Gin，数据落在 MySQL，登录态、Feed 与热榜放在
            Redis，事件通过 RabbitMQ 异步投递。前端独立管理依赖，经 Vite
            代理访问后端。
          </p>
        </div>
      </header>

      <section className="dev-stack-grid" aria-label="技术栈">
        {STACK_GROUPS.map((group) => (
          <article className="dev-card" key={group.title}>
            <h2>{group.title}</h2>
            <p className="dev-card-sub">{group.subtitle}</p>
            <ul className="dev-stack-list">
              {group.items.map((item) => (
                <li className="dev-stack-row" key={item.name}>
                  <span>{item.name}</span>
                  <span className="dev-stack-version">{item.version}</span>
                </li>
              ))}
            </ul>
          </article>
        ))}
      </section>

      <section
        className="dev-card"
        aria-labelledby="dev-order-title"
      >
        <div className="dev-card-head">
          <div>
            <h2 id="dev-order-title">基线功能的开发顺序</h2>
            <p>
              每一步都为后一步准备数据与链路：先有用户，再有内容与关系，最后用事件流串起通知与
              Feed。
            </p>
          </div>
        </div>
        <ol className="dev-order-list">
          {DEVELOPMENT_ORDER.map((step, index) => (
            <li className="dev-order-item" key={step}>
              <span className="dev-order-index">
                {String(index + 1).padStart(2, '0')}
              </span>
              <span>{step}</span>
            </li>
          ))}
        </ol>
      </section>
    </div>
  )
}
