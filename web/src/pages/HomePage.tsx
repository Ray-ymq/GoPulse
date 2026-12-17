import { Link } from 'react-router-dom'
import type { DependencyCheck } from '../api/client'
import { useHealth } from '../hooks/useHealth'
import { Icon } from '../components/Icon'

type Tone = 'ok' | 'fail' | 'unknown'

const DEPENDENCIES = [
  { key: 'mysql', name: 'MySQL', detail: '用户、帖子与互动数据' },
  { key: 'redis', name: 'Redis', detail: '登录态、Feed 与热榜' },
  { key: 'rabbitmq', name: 'RabbitMQ', detail: 'Outbox 事件投递' },
] as const

const TONE_LABEL: Record<Tone, string> = {
  ok: '正常',
  fail: '异常',
  unknown: '未知',
}

const READY_ITEMS = [
  '配置加载、校验与环境变量覆盖',
  'MySQL / Redis / RabbitMQ 连接与释放',
  '8 张表的迁移文件与迁移命令',
  '统一响应、错误码与请求日志',
  '健康检查、优雅退出与前端代理',
]

const NEXT_ITEMS = ['用户注册', '登录与登录态', '编辑资料']

const CONVENTIONS = [
  '雪花 ID 作为主键',
  '时间统一存 UTC',
  '关联字段不建外键',
  '事件经 Outbox 投递',
]

const timeFormatter = new Intl.DateTimeFormat('zh-CN', {
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hour12: false,
})

function toneOf(status?: string): Tone {
  if (status === 'ok') return 'ok'
  if (status === 'fail') return 'fail'
  return 'unknown'
}

function StatusTile({
  name,
  detail,
  check,
}: {
  name: string
  detail: string
  check?: DependencyCheck | null
}) {
  const tone = toneOf(check?.status)
  return (
    <div className={`dev-tile is-${tone}`}>
      <div className="dev-tile-head">
        <span className="dev-tile-name">{name}</span>
        <span
          className={`status-dot is-${tone}`}
          aria-hidden="true"
        />
      </div>
      <p className="dev-tile-state">{TONE_LABEL[tone]}</p>
      <p className="dev-tile-detail">{check?.error ?? detail}</p>
      {typeof check?.latency_ms === 'number' && (
        <span className="dev-tile-latency">{check.latency_ms} ms</span>
      )}
    </div>
  )
}

export function HomePage() {
  const { liveness, readiness, error, loading, checkedAt, refresh } = useHealth()
  const checks = readiness?.data?.checks
  const overallTone: Tone = error ? 'fail' : toneOf(readiness?.data?.status)
  const overallLabel = error
    ? '后端不可达'
    : readiness?.data
      ? overallTone === 'ok'
        ? '全部正常'
        : '存在异常'
      : '检查中'
  const livenessCheck: DependencyCheck | null = liveness?.data
    ? { status: liveness.data.status }
    : null

  return (
    <div className="page-wrap page-wrap--medium">
      <header className="page-head">
        <div>
          <p className="kicker">DEVELOPMENT · STATUS</p>
          <h1 tabIndex={-1}>服务状态</h1>
          <p className="page-desc">
            GoPulse 基线工程的后端连通性与依赖检查。
          </p>
        </div>
        <div className="page-head-actions">
          <span className="updated-note">
            最近检查：{checkedAt ? timeFormatter.format(checkedAt) : '—'}
          </span>
          <button
            type="button"
            className="btn btn--quiet"
            onClick={refresh}
            disabled={loading}
          >
            <Icon name="refresh" />
            {loading ? '检查中…' : '刷新状态'}
          </button>
          <Link className="btn btn--quiet" to="/about">
            查看技术栈
          </Link>
        </div>
      </header>

      {error && (
        <div className="failure" role="alert">
          <p>
            <strong>{error}</strong>
          </p>
          <p>
            请确认中间件与后端已启动：<code>docker compose up -d</code> 与{' '}
            <code>go run ./cmd/server</code>。
          </p>
        </div>
      )}

      <section className="dev-card" aria-labelledby="status-title">
        <div className="dev-card-head">
          <div>
            <h2 id="status-title">后端连通性</h2>
            <p>
              经 Vite 代理请求 <code>/healthz</code> 与{' '}
              <code>/readyz</code>
            </p>
          </div>
          <span className={`dev-badge is-${overallTone}`}>
            {overallLabel}
          </span>
        </div>
        <div className="dev-grid" role="status" aria-live="polite">
          <StatusTile
            name="HTTP 服务"
            detail="进程存活，可处理请求"
            check={livenessCheck}
          />
          {DEPENDENCIES.map((dependency) => (
            <StatusTile
              key={dependency.key}
              name={dependency.name}
              detail={dependency.detail}
              check={checks?.[dependency.key]}
            />
          ))}
        </div>
        <div className="dev-foot">
          <span>
            最近检查：{checkedAt ? timeFormatter.format(checkedAt) : '—'}
          </span>
          <span>每 15 秒自动刷新</span>
        </div>
      </section>

      <section className="dev-info-grid" aria-label="工程状态">
        <article className="dev-info-card">
          <h3>骨架已就绪</h3>
          <ul>
            {READY_ITEMS.map((item) => (
              <li key={item}>{item}</li>
            ))}
          </ul>
        </article>
        <article className="dev-info-card">
          <h3>下一步：用户模块</h3>
          <ul>
            {NEXT_ITEMS.map((item) => (
              <li key={item}>{item}</li>
            ))}
          </ul>
        </article>
        <article className="dev-info-card">
          <h3>贯穿全局的约定</h3>
          <ul>
            {CONVENTIONS.map((item) => (
              <li key={item}>{item}</li>
            ))}
          </ul>
        </article>
      </section>
    </div>
  )
}
