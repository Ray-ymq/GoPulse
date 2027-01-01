# AGENTS.md

本文适用于在本仓库工作的 AI 代理与开发者。修改代码前，先阅读本文及与任务相关的设计文档。

## 项目概览

GoPulse 是一个社交社区应用，包含 Go 后端和 React 前端。后端使用 Gin、MySQL、Redis 和 RabbitMQ，采用单体服务架构。HTTP API、Outbox Relay、通知消费者、Feed 消费者、热榜定时任务和媒体清理 worker 在同一进程内运行。

参考资料：

- `README.md`：功能、运行方式、接口约定与配置说明。
- `docs/`：数据库、Redis Key 等设计文档。
- `plan/`：本地实施计划。该目录已被 Git 忽略，其他工作区可能没有这些文件。

## 本地运行环境

- 中间件运行在 Docker 中，容器名为 `gopulse-mysql`、`gopulse-redis` 和 `gopulse-rabbitmq`。
- 前端开发端口固定为 `3000`。Vite 默认开发端口 `5173` 和预览端口 `4173`。
- 后端启动前，必须通过 `GOPULSE_AUTH_JWT_SECRET` 设置至少 32 字节的密钥。缺少有效密钥时，进程会在连接依赖和监听端口前退出。密钥不得写入仓库或日志。
- `.husky/commit-msg` 容易丢失可执行权限。提交前检查该文件的权限；缺少执行权限时，运行 `chmod +x .husky/commit-msg`。

## 数据库与测试

仓储测试连接真实 MySQL，并会写入、修改和删除测试数据。运行 `make test`、`make test-race`、`make check` 或包含仓储测试的 `go test` 前，必须确认实际连接指向本地测试数据库。

仓储测试通过 `config.Load("")` 加载配置。默认地址为 `127.0.0.1:3306`，默认数据库为 `gopulse`，默认用户名和密码为 `gopulse/gopulse123456`。配置文件、`GOPULSE_CONFIG` 和 `GOPULSE_MYSQL_*` 环境变量都可能改变实际连接目标。

MySQL 无法连接时，仓储测试会通过 `t.Skipf` 跳过。测试全部通过不代表 SQL 逻辑已执行。当前 CI 也不启动中间件，应结合跳过记录判断实际覆盖范围。

执行数据库迁移或回滚前，先确认目标数据库。`make migrate-down` 会回滚全部迁移并删表。只回滚一步时，使用：

```bash
go run ./cmd/migrate -action down -steps 1
```

`scripts/e2e_*.sh` 只能在本地测试环境运行。这些脚本会写入测试数据，部分脚本还会修改缓存、修改 RabbitMQ 绑定或停止 RabbitMQ。

## 常用命令

以下命令均在仓库根目录执行。

| 目的 | 命令 |
|---|---|
| 启动 / 停止中间件 | `make infra-up` / `make infra-down` |
| 执行全部迁移 / 查看迁移版本 | `make migrate-up` / `make migrate-version` |
| 安装前端依赖 | `make web-install` |
| 启动后端 / 前端开发服务器 | `make run` / `make web-dev` |
| Go 格式检查 / 静态检查 | `make fmt-check` / `make vet` |
| Go 测试 / 竞态检测 | `make test` / `make test-race` |
| 前端 lint、组件测试和构建 | `make web-check` |
| 提交前总检查 | `make check` |
| 运行指定包的测试 | `go test ./internal/modules/post/...` |

## 后端结构

```text
.
├── cmd/
│   ├── server/          # 服务入口、依赖初始化与生命周期管理
│   └── migrate/         # 数据库迁移命令
├── internal/
│   ├── config/          # Viper 配置加载与校验
│   ├── auth/            # JWT（HS256）、Redis session、Lua 限流
│   ├── middleware/      # RequestID、访问日志、Recovery、鉴权、BodyLimit、限流
│   ├── response/        # 统一 JSON 响应、业务错误码与 HTTP 状态映射
│   ├── outbox/          # 在业务事务内写入 outbox_events
│   ├── relay/           # 将 Outbox 事件投递到 RabbitMQ
│   ├── infra/           # MySQL、Redis、RabbitMQ、日志、雪花 ID
│   ├── router/          # 路由注册与依赖组装
│   ├── viewer/          # 公开读接口的浏览者上下文
│   └── modules/         # 业务模块
│       ├── account/
│       ├── feed/
│       ├── follow/
│       ├── hot/
│       ├── interaction/
│       ├── media/
│       ├── notification/
│       ├── post/
│       ├── relation/
│       └── user/
├── migrations/          # 通过 embed 内嵌的 NNNNNN_name.up.sql / .down.sql
└── api/
    └── openapi.yaml     # 接口定义
```

业务模块按 `handler → service → repository` 分层。新增模块时，在 `cmd/server` 组装服务运行所需的依赖，在 `internal/router` 注册路由并组装请求处理链。

### 分层与身份

- handler 层可以依赖 `*gin.Context`，负责解析 HTTP 请求和生成响应。
- service 和 repository 层不得依赖 `gin.Context` 或 `internal/middleware`。
- 鉴权身份保存在 `context.Context` 中，统一通过 `auth.IdentityFromContext(ctx)` 读取。handler 从 `c.Request.Context()` 获取请求上下文。

### 路由与响应

中间件顺序按接口区分：

| 接口 | 执行顺序 |
|---|---|
| 注册、密码登录 | `IPRateLimit → BodyLimit → handler`；允许匿名调用，不接入登录态鉴权中间件 |
| 发帖、编辑帖子、评论、`PATCH /users/me` | `BodyLimit → Authenticate → handler` |
| 点赞、取消点赞、收藏、取消收藏、关注、取关 | `Authenticate → handler`；这些操作没有请求体，不接入 `BodyLimit` |

其他接口的鉴权、限流和请求体限制见 `internal/router/v1.go`。

JSON 接口使用统一响应结构：

```json
{"code":0,"message":"ok","data":{},"request_id":"..."}
```

新增错误码时，必须同步 `internal/response` 和 `api/openapi.yaml`。需要调整具体错误文案时，使用 `ErrXxx.WithMessage(...)` 返回副本，不得修改共享错误实例。

图片读取成功时返回图片内容；错误仍使用统一 JSON 响应。媒体目录不得作为静态目录暴露，读取图片必须经过 API 可见性校验。

### 数据、事务与事件

- 主键使用雪花 ID，时间使用 UTC，不建立数据库外键。API 中的 ID 和游标一律使用字符串。
- 写入 `outbox_events` 时，只能调用 `outbox.Append(ctx, *sql.Tx, outbox.Event)`，并且必须与业务数据写入处于同一事务。业务模块不得手写 Outbox SQL。
- 事件 payload 使用预定义结构体，其中的 ID 使用 `outbox.FormatID` 格式化。
- 互动模块的事务顺序为：关系行或评论行 → 计数行 → Outbox 行 → 通过 `FOR SHARE` 回读计数。
- 关系模块的写事务按用户 ID 升序使用 `FOR UPDATE` 锁定用户行。通知写入按用户 ID 升序使用 `FOR SHARE` 锁定用户行。

### 配置与依赖生命周期

- 中间件连接默认值必须与 `compose.yaml` 一致。业务连接不开启 `multiStatements`，迁移连接开启该选项。
- `app.trusted_proxies` 为空时，必须调用 `SetTrustedProxies(nil)`。
- HTTP 服务启动时，由 `cmd/server` 调用 `Config.ValidateAuth()` 校验认证与限流配置。`cmd/migrate` 不得依赖 JWT 密钥。
- 新增需要释放的依赖资源时，必须通过 `release.add(...)` 注册关闭函数。关闭函数接受 deadline；所有关闭步骤共享 `app.shutdown_timeout`，并按注册的逆序释放资源。
- `rabbitmq.Open` 返回支持自动重连的 `*Connection`。执行连接级操作前，先确认 `Ready()`。重连窗口内调用 `Channel()` 会破坏恢复流程；关闭连接只使用 `CloseDeadline`。

### 数据库迁移

新增迁移时，使用高于现有最大编号的新编号，并同时提供 `.up.sql` 和 `.down.sql`。

新增迁移必须同步更新 `migrations/migrations_test.go`：调整文件数量断言，并补充新迁移的内容断言。当前测试固定要求 8 个 SQL 文件，并逐项检查已有迁移。迁移编号递增和 up/down 配对需要另行检查，当前测试没有通用校验。

表结构变化还必须更新 `docs/GoPulse 数据库设计.md`。

## 前端结构与约定

`web/` 是独立 npm 工程，使用 React 19、TypeScript 6、Vite 8、React Router 7、TanStack Query 和 Axios。Node 版本以根目录 `.nvmrc` 为准，当前为 26。

```text
web/src/
├── api/          # HTTP 客户端、错误分类、接口类型
├── app/          # QueryClient、反馈与错误边界
├── auth/         # 会话存储、校验、路由守卫
├── components/   # 基础组件、帖子卡片、互动操作、布局
├── features/     # 游标查询、缓存修补、草稿、发帖、未读轮询
├── lib/          # 校验、格式化、站内跳转
├── pages/        # 页面与表单
├── styles/       # community.css，使用 .ui-root 作用域
└── test/         # MSW 与组件测试
```

以下 `src/` 路径均相对于 `web/`。

- 开发服务器将 `/api`、`/healthz` 和 `/readyz` 代理到 `http://127.0.0.1:8080`。需要更换后端地址时，设置 `GOPULSE_BACKEND`。
- ID 和游标全程保留为字符串，不得转换为 JavaScript `number`。`next_cursor` 必须原样回传。
- 公开读请求使用 `auth: 'optional'`，由后端按登录态应用拉黑和屏蔽过滤。
- 用户正文只通过 React 文本节点渲染。禁止使用 `dangerouslySetInnerHTML`，不解析 Markdown 或 HTML。
- 业务样式集中在 `src/styles/community.css`，通过 `.ui-root` 隔离。`src/styles.css` 只放全局重置。图标使用 `src/components/Icon.tsx` 的 SVG sprite。
- 发帖、评论等非幂等写操作遇到网络错误或 5xx 时，不得自动重试。保留用户输入，并要求用户核对结果后再重试。
- 组件测试使用 Vitest、Testing Library 和 MSW，不依赖真实后端。Lint 使用 `oxlint`。
- 运行浏览器冒烟测试前，先启动前端开发服务器，再在 `web/` 执行 `npm run test:browser`。

## 提交规范

提交信息遵循 `COMMIT_CONVENTION.md`，由 commitlint 和 Husky 钩子校验。

- 格式为 `<type>(<scope>): <subject>`。`scope` 可省略，省略时一并删除括号。`type` 和 `scope` 使用小写，标题不超过 72 字符，结尾不加句号。
- 填写 `scope` 时，从 `api handler service model store db config middleware cmd deps ci docs` 中选择。
- 一个提交只做一件事。格式化和依赖升级不得与业务改动混在同一提交。
- `feat`、`fix` 和重要重构必须写正文，说明原因、行为变化、验证方式及结果。未验证时说明原因。建议按「原因 / 变化 / 验证」组织正文。
- 不得使用 `--no-verify` 跳过钩子。钩子失败时，修正提交信息或修复钩子权限。

## 改动检查清单

提交前，按改动范围逐项确认：

1. 确认测试连接指向本地测试数据库后，运行 `make check` 并确认通过；必要时额外运行 `make test-race`。检查结果时，确认是否存在仓储测试跳过记录。
2. 新增或修改接口时，同步 `api/openapi.yaml`；新增错误码时，同步 `internal/response`。
3. 修改表结构时，提供 up/down 迁移，更新迁移测试和 `docs/GoPulse 数据库设计.md`。
4. 新增 Redis Key 时，更新 `docs/GoPulse Redis Key 设计.md`。
5. 新增配置项时，更新 `configs/config.example.yaml` 和 `README.md` 配置表。
6. 用户可见行为发生变化时，更新 `README.md` 对应段落。
