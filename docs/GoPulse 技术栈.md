# **前端**

| 技术 | 版本 | 用途 |
|---|---|---|
| TypeScript | 6.0.3 | 前端开发语言 |
| React | 19.x | UI 框架 |
| Vite | 最新稳定版 | 构建工具 |
| React Router | 7.x | 前端路由 |
| Axios | 1.x | HTTP 请求 |
| TanStack Query | 5.x | 服务端缓存、会话隔离与游标分页 |
| CSS | CSS Modules、语义变量 | 社区界面与响应式布局 |
| Vitest / Testing Library / MSW / Playwright | 见 web/package-lock.json | 纯函数与组件接口测试 |
| Node.js | 26 LTS | 前端构建运行时 |

# **后端**

| 技术 | 版本 | 用途 |
|---|---|---|
| Go | 1.26 | 后端开发语言 |
| Gin | 1.12.0 | HTTP Web 框架 |
| OpenAPI | 3.1.0 | API 接口规范（手写 yaml） |

# **Go 依赖库**

| 库 | 版本 | 用途 |
|---|---|---|
| go-sql-driver/mysql | v1.x | MySQL 驱动 |
| database/sql | 标准库 | 连接池与 SQL 执行 |
| go-redis | v9 | Redis 客户端 |
| amqp091-go | v1.x | RabbitMQ 客户端 |
| golang-jwt/jwt | v5 | JWT 签发与校验 |
| viper | v1.x | 配置加载 |
| zap | v1.x | 结构化日志 |
| golang.org/x/crypto | 最新 | bcrypt 密码哈希 |
| bwmarrin/snowflake | 最新 | 分布式 ID 生成 |
| golang-migrate | v4.x | 表结构版本管理 |
| testify | v1.x | 测试断言 |

# **数据库与存储**

| 技术 | 版本 | 用途 |
|---|---|---|
| MySQL | 8.4.x LTS | 核心业务数据存储 |

# **中间件**

| 技术 | 版本 | 用途 |
|---|---|---|
| Redis | 8.2.x | 登录状态、Feed 收件箱、重建锁、热榜结果 |
| RabbitMQ | 4.1.x（management 镜像） | outbox 事件可靠投递、通知和 Feed 异步处理 |
| Nginx | 1.29 | 反向代理、静态资源托管 |

# **部署与工具**

| 技术 | 版本 | 用途 |
|---|---|---|
| Docker + Compose | 最新稳定 | 本地环境编排 |
| Swagger UI | 5.x | OpenAPI 文档渲染 |