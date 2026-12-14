# GoPulse

GoPulse 是一个社交社区平台。本仓库是基线工程：可启动、可连接中间件、可完成前后端请求，业务功能按功能清单逐步接入。

## 技术栈

- **后端**：Go 1.26、Gin 1.12、database/sql + go-sql-driver、go-redis v9、amqp091-go、Viper、Zap、雪花 ID
- **数据与中间件**：MySQL 8.4、Redis 8.2、RabbitMQ 4.1，本地由 Compose 编排
- **前端**：React 19、TypeScript 6.0、Vite、React Router 7、Axios
- **迁移**：golang-migrate v4

## 目录结构

```text
GoPulse/
├── cmd/
│   ├── server/          # 后端启动入口
│   └── migrate/         # 数据库迁移命令
├── internal/
│   ├── config/          # 配置加载与校验
│   ├── infra/           # 日志、MySQL、Redis、RabbitMQ、雪花 ID
│   ├── auth/            # JWT、Redis session、登录限流与鉴权身份
│   ├── health/          # 依赖探测
│   ├── router/          # 路由注册
│   ├── middleware/      # 请求 ID、访问日志、异常恢复、请求体限制、限流、鉴权
│   ├── response/        # 统一响应与错误码
│   ├── outbox/          # 事务内事件写入与消息信封（post_created、like_created、comment_created、follow_created）
│   ├── relay/           # outbox relay：轮询待发事件并投递到 RabbitMQ
│   └── modules/         # 业务模块（user：账号；post：帖子；follow：关注；interaction：互动；hot：热榜；notification：通知；feed：关注 Feed）
├── configs/             # 配置示例
├── migrations/          # 数据库迁移
├── api/openapi.yaml     # 接口定义
├── web/                 # React + TypeScript + Vite 前端
├── docs/                # 设计文档与计划
├── compose.yaml         # 本地中间件
├── Makefile             # 常用开发命令
└── README.md
```

## 环境要求

- Go 1.26+
- Node.js 26+（仅前端需要）
- Docker 与 Docker Compose

## 快速开始

```bash
# 1. 启动中间件（首次拉取镜像需要几分钟）
docker compose up -d --wait

# 2. 建表
make migrate-up

# 3. 启动后端（JWT 密钥必填，见下方“账号与鉴权”）
export GOPULSE_AUTH_JWT_SECRET="$(openssl rand -base64 48)"
make run

# 4. 另开终端，安装依赖并启动前端
make web-install   # 仅首次
make web-dev
```

- 后端：<http://localhost:8080/healthz>、<http://localhost:8080/readyz>
- 前端：<http://localhost:3000>

前端通过 Vite 代理访问 `/healthz`、`/readyz` 与 `/api`，本地开发不需要处理跨域。

> 前端默认端口为 3000。Vite 默认的 5173 在部分 Windows + WSL 环境会落在系统保留端口段内，
> 表现为 `Port 5173 is already in use`，因此这里改用 3000。

## 配置

配置优先级：内置默认值 < 配置文件 < 环境变量。

- 默认读取 `configs/config.yaml`；文件不存在时使用与 `compose.yaml` 对齐的内置默认值，开箱即可启动。
- 需要自定义时复制示例：`cp configs/config.example.yaml configs/config.yaml`。
- 环境变量使用 `GOPULSE_` 前缀，`.` 替换为 `_`，例如 `GOPULSE_MYSQL_PASSWORD`、`GOPULSE_APP_PORT`。

| 配置项 | 默认值 | 说明 |
|---|---|---|
| `app.env` | `development` | `development` / `test` / `production` |
| `app.port` | `8080` | HTTP 监听端口 |
| `app.shutdown_timeout` | `10s` | 优雅退出等待上限 |
| `app.trusted_proxies` | `[]` | 可信代理 IP/CIDR，空表示禁用可信代理 |
| `log.level` | `info` | `debug` / `info` / `warn` / `error` |
| `log.format` | `console` | `console` / `json` |
| `health.timeout` | `2s` | `/readyz` 探测总超时 |
| `mysql.*` | 见示例 | 连接池、连接生命周期与探测超时 |
| `redis.*` | 见示例 | 地址、库号与超时 |
| `rabbitmq.url` | 见示例 | AMQP 连接串 |
| `snowflake.node_id` | `1` | 多实例部署时必须互不相同，范围 0-1023 |
| `auth.jwt_secret` | 无 | **必填**，至少 32 字节；仅由配置或环境变量提供 |
| `auth.jwt_issuer` | `gopulse` | JWT 签发方，不能为空 |
| `auth.token_ttl` | `24h` | 登录态有效期，至少 `1s`，不自动续期 |
| `auth.max_body_bytes` | `16384` | 注册、登录、编辑资料的请求体上限（16 KiB） |
| `auth.rate_limit.window` | `1m` | 限流计数窗口，至少 `1s` |
| `auth.rate_limit.register_ip_limit` | `5` | 每个 IP 每个窗口可通过的注册请求数 |
| `auth.rate_limit.login_ip_limit` | `30` | 每个 IP 每个窗口可通过的登录请求数 |
| `auth.rate_limit.login_username_limit` | `10` | 每个用户名每个窗口可通过的登录请求数 |
| `post.max_body_bytes` | `32768` | 发帖请求体上限（32 KiB），只用于 `POST /posts` |
| `post.page.default_limit` | `20` | 帖子列表省略 `limit` 时的条数，至少为 `1` |
| `post.page.max_limit` | `50` | 帖子列表单页条数上限，不小于默认值且不超过 `100` |
| `interaction.max_body_bytes` | `16384` | 发表评论请求体上限（16 KiB），只用于 `POST /posts/{postId}/comments` |
| `interaction.page.default_limit` | `20` | 评论列表、我赞过与我收藏省略 `limit` 时的条数，至少为 `1` |
| `interaction.page.max_limit` | `50` | 互动列表单页条数上限，不小于默认值且不超过 `100` |
| `hot.page.default_limit` | `20` | 热榜省略 `limit` 时的条数，至少为 `1` |
| `hot.page.max_limit` | `50` | 热榜单页条数上限，不小于默认值且不超过 `100` |
| `hot.read.timeout` | `10s` | 热榜读取总期限，覆盖缓存读取、构建、补全与回源；必须大于 `hot.materialize.timeout` |
| `hot.materialize.interval` | `5m` | 热榜定时物化刷新周期，至少 `1s` 且小于 `hot.rank_ttl` |
| `hot.materialize.timeout` | `5s` | 一次热榜构建（快照查询、临时写入、发布）的超时，必须大于 `0` |
| `hot.materialize.lock_ttl` | `10s` | 热榜构建锁 TTL，不能小于 `hot.materialize.timeout` |
| `hot.rank_ttl` | `30m` | 热榜榜单与就绪标记发布后的 TTL，必须大于 `hot.materialize.interval` |
| `hot.score.like_weight` | `1` | 点赞权重，`[0, 1e6]` 内的有限数 |
| `hot.score.comment_weight` | `3` | 评论权重，`[0, 1e6]` 内的有限数 |
| `hot.score.collect_weight` | `2` | 收藏权重，`[0, 1e6]` 内的有限数，三个权重至少一个大于 `0` |
| `hot.score.smoothing_hours` | `2` | 帖龄平滑项（小时），`[1e-6, 1e6]` 内的有限数 |
| `hot.score.exponent` | `1.2` | 帖龄指数，`(0, 10]` 内的有限数 |
| `relay.poll_interval` | `1s` | relay 空闲轮询间隔，也是失败退避起点，至少 `100ms` |
| `relay.max_backoff` | `30s` | relay 连续失败的退避上限，不小于 `poll_interval` |
| `relay.batch_size` | `100` | 单批事件数，1～1000 |
| `relay.publish_timeout` | `5s` | 单批投递（从建连到关闭会话）的总超时 |
| `relay.db_timeout` | `5s` | 每次 outbox 查询或批量标记的超时 |
| `notification.page.default_limit` | `20` | 通知列表省略 `limit` 时的条数，至少为 `1` |
| `notification.page.max_limit` | `50` | 通知列表单页上限，不小于默认值且不超过 `100` |
| `notification.consumer.prefetch` | `10` | 消费者未确认消息上限，1～100 |
| `notification.consumer.amqp_timeout` | `5s` | 每次订阅建立、确认或关闭操作的超时 |
| `notification.consumer.db_timeout` | `5s` | 每条通知写入的超时 |
| `notification.consumer.retry_backoff` | `1s` | 暂时错误的退避起点，至少 `100ms` |
| `notification.consumer.max_retry_backoff` | `30s` | 暂时错误的退避上限，不小于起点 |
| `feed.page.default_limit` | `20` | Feed 列表省略 `limit` 时的条数，至少为 `1` |
| `feed.page.max_limit` | `50` | Feed 单页上限，不小于默认值且不超过 `100` |
| `feed.read.timeout` | `10s` | Feed 读取总期限，覆盖就绪检查、重建、扫描、补全与降级；必须大于 `feed.rebuild.timeout` |
| `feed.consumer.prefetch` | `10` | Feed 扇出消费者未确认消息上限，1～100 |
| `feed.consumer.amqp_timeout` | `5s` | Feed 消费者订阅、确认、拒绝、nack 与关闭操作的超时 |
| `feed.consumer.db_timeout` | `5s` | Feed 消费者每页粉丝查询的超时 |
| `feed.consumer.redis_timeout` | `5s` | Feed 消费者每批 Redis 扇出脚本的超时 |
| `feed.consumer.retry_backoff` | `1s` | Feed 消费者暂时错误的退避起点，至少 `100ms` |
| `feed.consumer.max_retry_backoff` | `30s` | Feed 消费者暂时错误的退避上限，不小于起点 |
| `feed.rebuild.lock_ttl` | `10s` | Feed 收件箱重建锁 TTL，不能小于 `feed.rebuild.timeout` |
| `feed.rebuild.timeout` | `5s` | 一次 Feed 重建（快照查询与发布）的超时，必须大于 0 且小于 `feed.read.timeout` |

## 账号与鉴权

启动 HTTP 服务必须提供 JWT 密钥，否则在连接依赖与监听端口之前报错退出：

```bash
export GOPULSE_AUTH_JWT_SECRET="$(openssl rand -base64 48)"
```

- 密钥不得写入仓库或日志；`cmd/migrate` 不校验认证配置，执行迁移不需要密钥。
- 登录成功返回 `access_token`（HS256 签名的 JWT），请求头 `Authorization: Bearer <access_token>` 访问受保护接口。
- 登录态同时写入 Redis（`session:{userId}:{jti}`，TTL 等于 JWT 的 `exp`），JWT 有效但 session 缺失同样返回 `401`，不会自动恢复。
- 注册与登录按 IP、登录另按用户名在 Redis 中原子计数限流，超限返回 `429` 并在 `Retry-After` 给出窗口剩余秒数。
- 注册、登录和编辑资料在读取请求体前限制字节数，超限返回 `413`；字段长度校验不能代替请求体上限。
- 默认不信任任何反向代理，`X-Forwarded-For` 与 `X-Real-IP` 被忽略；经反向代理部署时用 `app.trusted_proxies` 显式配置代理 IP 或 CIDR。

接口列表：

| 方法 | 路径 | 鉴权 | 说明 |
|---|---|---|---|
| `POST` | `/api/v1/auth/register` | 无 | 注册，返回用户资料 |
| `POST` | `/api/v1/auth/login` | 无 | 登录，返回 JWT 与用户资料 |
| `POST` | `/api/v1/auth/logout` | JWT | 撤销当前 Token 的登录态 |
| `GET` | `/api/v1/users/me` | JWT + session + 账号状态 | 获取当前用户资料 |
| `PATCH` | `/api/v1/users/me` | JWT + session + 账号状态 | 修改昵称、头像与简介 |
| `POST` | `/api/v1/posts` | JWT + session + 账号状态 | 发帖，返回帖子对象 |
| `GET` | `/api/v1/posts` | 无 | 最新帖子列表，游标分页 |
| `GET` | `/api/v1/posts/{postId}` | 无 | 帖子详情 |
| `GET` | `/api/v1/users/{userId}/posts` | 无 | 某人的帖子列表 |
| `PUT` | `/api/v1/users/{userId}/follow` | JWT + session + 账号状态 | 关注，幂等 |
| `DELETE` | `/api/v1/users/{userId}/follow` | JWT + session + 账号状态 | 取关，幂等 |
| `PUT` | `/api/v1/posts/{postId}/like` | JWT + session + 账号状态 | 点赞，幂等 |
| `DELETE` | `/api/v1/posts/{postId}/like` | JWT + session + 账号状态 | 取消点赞，幂等 |
| `PUT` | `/api/v1/posts/{postId}/collect` | JWT + session + 账号状态 | 收藏，幂等 |
| `DELETE` | `/api/v1/posts/{postId}/collect` | JWT + session + 账号状态 | 取消收藏，幂等 |
| `POST` | `/api/v1/posts/{postId}/comments` | JWT + session + 账号状态 | 发表评论，不幂等 |
| `GET` | `/api/v1/posts/{postId}/comments` | 无 | 评论列表，正序游标分页 |
| `GET` | `/api/v1/posts/{postId}/interaction` | JWT + session + 账号状态 | 当前用户对该帖的点赞与收藏状态 |
| `GET` | `/api/v1/users/me/likes` | JWT + session + 账号状态 | 我赞过的帖子，倒序游标分页 |
| `GET` | `/api/v1/users/me/collects` | JWT + session + 账号状态 | 我收藏的帖子，倒序游标分页 |
| `GET` | `/api/v1/notifications` | JWT + session + 账号状态 | 通知列表，游标分页 |
| `GET` | `/api/v1/notifications/unread-count` | JWT + session + 账号状态 | 未读通知数 |
| `POST` | `/api/v1/notifications/{notificationId}/read` | JWT + session + 账号状态 | 单条标记已读，幂等 |
| `POST` | `/api/v1/notifications/read-all` | JWT + session + 账号状态 | 全部标记已读，幂等 |
| `GET` | `/api/v1/feed` | JWT + session + 账号状态 | 当前用户的关注 Feed，双键游标分页 |
| `GET` | `/api/v1/hot` | 无 | 全站热榜 Top `limit`，按热度倒序 |

```bash
# 注册
curl -s -X POST http://localhost:8080/api/v1/auth/register \
  -H 'Content-Type: application/json' \
  -d '{"username":"alice_01","password":"pass word 123"}'

# 登录并取出 Token
TOKEN=$(curl -s -X POST http://localhost:8080/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"alice_01","password":"pass word 123"}' | jq -r '.data.access_token')

# 读取与编辑资料
curl -s http://localhost:8080/api/v1/users/me -H "Authorization: Bearer $TOKEN"
curl -s -X PATCH http://localhost:8080/api/v1/users/me -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"bio":"你好，GoPulse"}'

# 登出
curl -s -X POST http://localhost:8080/api/v1/auth/logout -H "Authorization: Bearer $TOKEN"
```

## 帖子与关注

```bash
# 发帖：正文去除首尾空白后 1～2000 个 Unicode 码点，请求体上限 32 KiB
POST_ID=$(curl -s -X POST http://localhost:8080/api/v1/posts \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"content":"第一条 GoPulse"}' | jq -r '.data.id')

# 详情、最新列表、某人列表
curl -s http://localhost:8080/api/v1/posts/$POST_ID
curl -s 'http://localhost:8080/api/v1/posts?limit=2'
curl -s "http://localhost:8080/api/v1/posts?limit=2&cursor=$NEXT_CURSOR"
curl -s http://localhost:8080/api/v1/users/$USER_ID/posts

# 关注与取关：都幂等，重复调用返回 200
curl -s -X PUT http://localhost:8080/api/v1/users/$OTHER_ID/follow -H "Authorization: Bearer $TOKEN"
curl -s -X DELETE http://localhost:8080/api/v1/users/$OTHER_ID/follow -H "Authorization: Bearer $TOKEN"
```

- 发帖在单个事务内写 `posts` 与 `outbox_events`（`post_created`），关注同理写入 `follow_created`；
  取关只删除关系，不写事件。
- `created_at` 取帖子 ID 的毫秒时间，`updated_at` 与之相同；响应时间按 RFC 3339 输出，不带毫秒。
- 只返回 `status = 0` 的帖子：已删除与不存在都返回 `404`，响应不含 `status`。
- 列表按帖子 ID 倒序、游标分页（`id < cursor`），默认 20 条、上限 50，`next_cursor` 末页为 `null`。
- 发帖先做请求体大小检查再鉴权：未登录且请求体超限同样返回 `413`。
- `tx.Commit()` 报错返回 `503`，此时结果可能未知：帖子与事件可能已落库，
  未收到成功响应时重试可能创建重复帖子。
- 关注自己返回 `400`；关注不存在或已禁用的用户返回 `404`；取关不校验目标状态。

## 点赞、收藏与评论

```bash
# 点赞与取消点赞：都幂等，重复调用返回 200
curl -s -X PUT http://localhost:8080/api/v1/posts/$POST_ID/like -H "Authorization: Bearer $TOKEN"
curl -s -X DELETE http://localhost:8080/api/v1/posts/$POST_ID/like -H "Authorization: Bearer $TOKEN"

# 收藏与取消收藏：同样幂等，但不产生通知
curl -s -X PUT http://localhost:8080/api/v1/posts/$POST_ID/collect -H "Authorization: Bearer $TOKEN"
curl -s -X DELETE http://localhost:8080/api/v1/posts/$POST_ID/collect -H "Authorization: Bearer $TOKEN"

# 发表评论：正文去除首尾空白后 1～1000 码点，请求体上限 16 KiB
curl -s -X POST http://localhost:8080/api/v1/posts/$POST_ID/comments \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"content":"写得很清楚，学到了"}'

# 评论列表（公开，按评论 ID 正序）、当前用户的互动状态
curl -s "http://localhost:8080/api/v1/posts/$POST_ID/comments?limit=20"
curl -s http://localhost:8080/api/v1/posts/$POST_ID/interaction -H "Authorization: Bearer $TOKEN"

# 我赞过、我收藏（按关系 ID 倒序，元素结构与 GET /posts 一致）
curl -s 'http://localhost:8080/api/v1/users/me/likes?limit=20' -H "Authorization: Bearer $TOKEN"
curl -s 'http://localhost:8080/api/v1/users/me/collects?limit=20' -H "Authorization: Bearer $TOKEN"
```

- `posts` 的三个计数列是互动计数的唯一权威来源。关系行/评论行、计数与事件在同一事务内提交，
  不会出现「关系已写入但计数未变」或相反；返回的计数取事务内 `FOR SHARE` 当前读的值。
- 目标帖子必须存在、`status = 0` 且作者行存在，否则 `404`，不区分「不存在」「已删除」「作者缺失」；
  作者被禁用不影响其帖子的可互动性。取消点赞与取消收藏只要求 `posts` 行存在，
  帖子被软删除后仍可取消，避免关系残留。
- 点赞与收藏幂等：重复请求一律 `200`，不返回 `409`，计数不变；并发重复点赞由
  `uk_user_post` 裁决，只有一个事务写入关系与事件。减少计数附带 `> 0` 守卫，不会因 `INT UNSIGNED` 下溢。
- 点赞与评论自己的帖子允许，但不写事件、不产生通知。收藏没有对应事件类型，任何分支都不写 outbox。
- 计数变化会刷新 `posts.updated_at`，客户端不能把 `updated_at` 解释为「正文被编辑」。
- 发表评论不幂等：重复提交会创建两条评论与两条通知；提交报错返回 `503` 时结果可能未知，
  请先确认再重试。
- 评论列表按评论 ID 正序（`c.id > cursor`），我赞过/我收藏按关系 ID 倒序（`l.id < cursor`），
  默认 20 条、上限 50，`next_cursor` 末页为 `null`，空列表返回 `[]`。
- 雪花 ID 在事务提交前生成，因此并发提交下按 ID 翻页可能漏读晚提交的较小 ID。
  **刷新评论列表时必须省略 `cursor`，从第一页沿 `next_cursor` 重新遍历至 `null`，
  按评论 `id` 合并结果**；只刷新第一页或继续使用旧游标都不能保证补齐。
  `next_cursor = null` 只表示本次查询未发现更多评论，不表示此后没有新提交。
- 评论接口先做请求体大小检查再鉴权：未登录且请求体超限同样返回 `413`。


## 通知与异步链路

通知不走同步写库，而是「事务内写 outbox → relay 投递 → 消费者落库」：

```text
PUT /api/v1/users/{userId}/follow          ─ 单事务：INSERT follows + outbox_events(follow_created)
PUT /api/v1/posts/{postId}/like            ─ 单事务：INSERT post_likes + like_count+1 + outbox_events(like_created)
POST /api/v1/posts/{postId}/comments       ─ 单事务：INSERT comments + comment_count+1 + outbox_events(comment_created)
        ↓ relay 按 id 升序轮询 status = 0
     gopulse.events (topic, durable) ──follow_created / like_created / comment_created──▶ gopulse.notifications
                                                                                              ↓ 消费者幂等写入
                                                                                        notifications
                                                                                              ↓ 永久错误
                                                                                        gopulse.notifications.dlq
```

- relay 每个 `relay.poll_interval` 取一批待发事件，只有**收到正向 publisher confirm 且消息未被退回**时才把事件标记为 `status = 1` 并写入 `sent_at`；否则保持 `status = 0` 等下一轮重试。
- 四类事件当前的 `Mandatory()` 都为 `true`：无路由或队列缺失时消息被退回、事件保持待发送，恢复拓扑后补投。`post_created` 绑定独立的 Feed 队列，其余三类绑定通知队列；因此**删除通知队列的三类绑定不会丢失关注、点赞与评论事件**，删除 Feed 绑定也不会丢失 `post_created`，但会阻塞 relay 队头直到恢复。
- 通知队列同时绑定三类事件，事件类型决定通知类型：`follow_created` → `type = 3`，`like_created` → `type = 1`（写 `post_id`），`comment_created` → `type = 2`（写 `post_id` 与 `comment_id`）。
- 投递是至少一次语义，消费端按通知 ID 幂等写入（`ON DUPLICATE KEY UPDATE id = id`）：重复投递不产生重复通知，也不会把已读改回未读。
- 通知 ID 等于触发它的事件 ID，`created_at` 取事件时间，客户端可按 ID 稳定排序与去重。
- 暂时错误（数据库超时等）nack 后重新入队并指数退避；消息无法解析或 payload 非法时直接拒绝进入死信队列，不阻塞后续消息。
- 消费端兜底：`actor_id == receiver_id` 的事件直接 ack，不写通知；正常链路不会产生这类事件。
- 取消点赞不撤回通知，重新点赞会产生新事件与新通知；同一用户反复点赞会产生多条通知。
- RabbitMQ 不可用时互动请求仍然成功（事件留在 outbox），relay 在连接恢复后自动补投，**不需要重启服务**；此时 `unread-count` 会暂时偏低。
- relay 与消费者在 HTTP 端口监听成功后启动，退出时先停 worker 再释放 MySQL/Redis/RabbitMQ，全部步骤共用 `app.shutdown_timeout`。

```bash
# 关注某人后读取自己的通知
curl -s -X PUT http://localhost:8080/api/v1/users/$OTHER_ID/follow -H "Authorization: Bearer $TOKEN"
curl -s http://localhost:8080/api/v1/notifications -H "Authorization: Bearer $TOKEN"
curl -s 'http://localhost:8080/api/v1/notifications?limit=10&cursor='$NEXT_CURSOR -H "Authorization: Bearer $TOKEN"

# 点赞、评论别人的帖子后，作者会收到 type = 1 / 2 的通知
curl -s -X PUT http://localhost:8080/api/v1/posts/$OTHER_POST_ID/like -H "Authorization: Bearer $TOKEN"
curl -s -X POST http://localhost:8080/api/v1/posts/$OTHER_POST_ID/comments \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{"content":"学到了"}'

# 未读数、单条已读、全部已读（都幂等）
curl -s http://localhost:8080/api/v1/notifications/unread-count -H "Authorization: Bearer $TOKEN"
curl -s -X POST http://localhost:8080/api/v1/notifications/$NOTIFICATION_ID/read -H "Authorization: Bearer $TOKEN"
curl -s -X POST http://localhost:8080/api/v1/notifications/read-all -H "Authorization: Bearer $TOKEN"
```

- 接收者 ID 只来自鉴权上下文：只能读取和标记自己的通知，别人的通知返回 `404`，不区分「不存在」与「无权访问」。
- 通知列表与帖子列表一致：按 ID 倒序、`id < cursor` 游标分页、默认 20 条上限 50、末页 `next_cursor` 为 `null`、空列表返回 `[]`。
- 通知由异步链路投递，互动或关注成功后通常一秒内可见，但不与写请求同时完成；集成测试与验收脚本需要轮询等待。
- 三类事件都会产生通知：`type = 1` 点赞、`type = 2` 评论、`type = 3` 关注；点赞与评论自己的帖子不产生通知。
- 端到端验收脚本：`scripts/e2e_notification.sh`（完整链路与四个接口）、`scripts/e2e_interaction.sh`（点赞、收藏、评论与两类通知）、`scripts/e2e_feed.sh`（Feed 扇出、懒重建、双键分页、关注失效与 post_created 绑定）、`scripts/e2e_hot.sh`（热榜定时物化、读 miss 回源、空榜单与锁竞争）、`scripts/e2e_resilience.sh`（运行中删除绑定、RabbitMQ 停机后恢复），需要运行中的后端与 Docker 中间件。

### 发布与回滚顺序

互动功能引入了 `like_created`、`comment_created` 两类新事件。旧消费者会把它们视为未知类型并送入 DLQ，
旧 relay 也不会为这两类事件启用 `Mandatory`，因此**不能新旧版本并存滚动发布**，采用停机替换：

1. 暂停入口流量，向全部旧实例发送停止信号，等待它们完成请求处理并退出；确认所有旧消费者与 relay 已停止，
   保留原有队列、绑定、DLQ 与 outbox 数据。
2. 启动新实例。启动顺序不变：先同步声明拓扑（新增两条 `QueueBind`），再启动 worker 与 HTTP 服务。
   已有队列可增量绑定新事件类型，不需要删除重建。
3. 恢复入口流量，分别对别人的帖子执行一次点赞与评论，确认事件经 relay 生成对应通知，
   并检查 DLQ 是否出现新增事件类型的消息。

产生新事件后，回滚版本也必须保留这两类事件的解码、消费、队列绑定与 `Mandatory` 规则；
**不得直接恢复只支持 `follow_created` 的旧消费者与 relay**。兼容版本恢复前，保留待处理事件与队列数据。

## Feed 流

Feed 是当前用户的关注页：只返回当前关注的人发布的正常帖子，按 `(published_at_ms, post_id)` 倒序，
使用双键游标分页。接口必须携带 `Authorization`，用户 ID 只来自鉴权上下文。

```text
发帖事务 ──> outbox_events(post_created) ──> relay（mandatory = true）
                                                    ▼
                                            gopulse.feed（独立队列）──> 扇出消费者
                                                                              │
                                                                              ▼
                                                                    feed:{userId} ZSet（最多 500）

GET /api/v1/feed ──> feed:ready 存在？ ──否──> feed:lock + MySQL 重建 ──> feed 与 feed:ready
                          │
                          └──是──> 双键扫描候选 ──> MySQL 当前关注关系/帖子状态过滤 ──> items + next_cursor
```

```bash
# 读取关注 Feed；limit 默认 20、上限 50；next_cursor 原样回传
curl -s http://localhost:8080/api/v1/feed -H "Authorization: Bearer $TOKEN"
curl -s "http://localhost:8080/api/v1/feed?limit=2&cursor=$NEXT_CURSOR" -H "Authorization: Bearer $TOKEN"
```

- `post_created` 由独立队列 `gopulse.feed`（死信队列 `gopulse.feed.dlq`）消费，不进入通知队列、不产生通知；消费者按 `follows.idx_followee` 分批读取粉丝，对每个粉丝执行 Lua 脚本写入收件箱。重复投递按相同 score/member 幂等覆盖，裁剪到最多 500 条。
- `feed:{userId}` 的 member 是 20 位补零帖子 ID，score 是 `published_at_ms`；候选按 `(score, member)` 降序排列，同一毫秒的多篇帖子按 ID 倒序。候选不等于可见结果，读取时仍以 MySQL 当前 `follows`、`posts.status = 0` 与作者行存在性为准，不按作者禁用状态过滤。
- **两种 TTL**：`feed:{userId}` 在每次成功扇出或重建后重置为 7 天（整键空闲过期，读取不续期）；`feed:ready:{userId}` 只在重建发布时设置为固定 7 天，扇出与读取都不续期。因此失效后即使持续发帖，也不会无限推迟重新重建。
- 读取只检查 `feed:ready`：标记不存在时，即使 `feed` 仍存在也视为未就绪。获取锁脚本确认收件箱未就绪后，原子获取锁并删除旧候选；随后按 MySQL 当前数据取最新 500 条候选重建，并合并获取锁后的并发扇出。旧的无效候选不会再挤掉重建快照中的历史帖子。空收件箱只保留 `feed:ready` 标记，在标记有效期内不会反复查库。
- 关注与取关成功后会对关注者执行 best-effort 缓存失效（删除 `feed`、`feed:ready`、`feed:lock`，使旧重建无法发布）；取关即使失效失败也由读取时 MySQL 过滤立即生效。失效失败最迟在 `feed:ready` 到期后的首次成功读取恢复。
- 读取总期限由 `feed.read.timeout`（默认 10 秒）控制，覆盖就绪检查、锁操作、重建、全部候选扫描/补全与降级分页，轮次或降级不会重置预算；重建另受 `feed.rebuild.timeout` 限制。共享 Redis 客户端已开启 `ContextTimeoutEnabled`，普通命令、Lua 与 pipeline 的 context 期限可以真正限制网络读写。
- 双键 cursor 格式为 `<published_at_ms>:<post_id>`，两段都是不带符号/前导零的正十进制整数；它表示 `(published_at_ms, post_id)` 降序的排他上界。`next_cursor` 只基于本页最后一条可见帖子生成，且仅当候选窗口内还有可见候选时非空。响应里的 `created_at` 是不带毫秒的 RFC 3339，不能据此自行拼 cursor，必须原样回传 `next_cursor`。
- 每个收件箱最多 500 条候选；过滤后可见数量可能少于 500，`next_cursor = null` 表示本候选窗口耗尽。翻页不是快照，关注变化、缓存过期或重建可能改变后续候选；客户端需要一致的一轮浏览时应从第一页重新读取。
- 历史 `post_created` 事件不补投（旧 relay 已在无绑定时丢弃），首次读取、TTL 到期、Redis 重启或关注变化后的读取会通过 MySQL 懒重建补齐最近 500 条候选。
- 旧版本回滚时 relay 会把 `post_created` 当作可丢弃；Feed 可重建，但期间的新帖事件不再有可靠路由保证，必须保留 `gopulse.feed` 队列与绑定，或将消费者一并回滚到兼容版本。

## 热榜

热榜是公开接口，返回后台按互动计数与帖龄计算出的最近 24 小时 Top100 快照；
定时 worker 默认每 5 分钟从 MySQL 物化一次，读取未命中时回源重建。

```text
MySQL posts/users
      │ 定时 worker（默认每 5 分钟）+ 读取 miss 回源
      │ 获取 hot:post:rank:lock → 计算最近 24h Top100
      │ 写 hot:post:rank:tmp:{token} → 校验 token 原子替换
      ▼
hot:post:rank ZSet（Top100，score = 热度） + hot:post:rank:ready

GET /api/v1/hot ──> ready 存在？ ──否──> 尝试构建锁
                      │                     ├─ 取得：回源 MySQL 构建并发布，使用本次快照
                      │                     ├─ 对方构建中：直接 MySQL 查询当前 Top limit
                      │                     └─ 构建失败/锁失效：按剩余预算直接 MySQL 查询
                      └──是──> ZREVRANGE 榜单 → MySQL 批量补全可见帖子 → items
```

```bash
# 读取热榜；公开接口不需要 Token；limit 默认 20、上限 50
curl -s http://localhost:8080/api/v1/hot
curl -s 'http://localhost:8080/api/v1/hot?limit=10'
```

- 热度公式为 `(like_weight*like_count + comment_weight*comment_count + collect_weight*collect_count) / (帖龄小时 + smoothing_hours)^exponent`，默认权重 1/3/2、平滑项 2 小时、指数 1.2；计数取自 `posts` 当前冗余列，取消互动后的净效果在下一次物化时体现。
- 候选范围为计算时最近 24 小时、`posts.status = 0` 且作者行存在的帖子，不按作者禁用状态过滤；按 `score DESC, post_id DESC` 取 Top100，同分按帖子 ID 倒序。
- 榜单只保存候选 ID 与 score，不缓存正文和作者；读取按候选 ID 批量回查 MySQL 并再次过滤 `status = 0` 与作者行存在性，过滤掉的候选继续向后取足 `limit`。
- `hot:post:rank` 与 `hot:post:rank:ready` 在成功发布后同时设置为 `hot.rank_ttl`（默认 30 分钟），读取不续期。快照为空时删除正式榜单、仅保留就绪标记；就绪标记存在且榜单不存在表示有效空榜单，返回 `[]` 且不重复回源。
- 定时 worker 与读 miss 共用 `hot:post:rank:lock`（默认 TTL 10 秒）；构建先写独占临时 Key，再用 Lua 脚本校验 token 和预期条目数，校验通过后原子替换正式榜单、设置就绪标记并删除锁。错误 token 或临时榜单条目数不符时，脚本不修改正式榜单、就绪标记或锁；只有预期条目数为零时才发布空快照。读取 miss 的构建受 `hot.materialize.timeout` 限制，整个读取受 `hot.read.timeout` 限制；锁被占用、构建失败或未能发布时，会在剩余预算内直接回源 MySQL，不写缓存。
- Redis 故障时读取返回 `503`，不直接回源 MySQL，避免缓存故障期间放大数据库压力；Redis 重启或 Key 丢失后由下一次读取或 worker 重建。
- 与帖子/Feed 一致，不按 `users.status` 过滤作者；已删除或无作者候选不会返回。接口不返回热度 score、排名位次与帖子 `status`，也不支持游标翻页。
- 多实例都会运行定时 worker，共享锁保证同一时刻只有一个构建者；启动相位不一致时可能出现更频繁但幂等的刷新，本次不做选主。

## 接口

### GET /healthz

存活检查，进程能处理请求即返回 200。

### GET /readyz

并发探测 MySQL、Redis、RabbitMQ。全部可用返回 200；任一依赖不可用返回 503，并在 `data.checks` 中给出每项状态、耗时与错误。

统一响应结构：

```json
{
  "code": 0,
  "message": "ok",
  "data": {},
  "request_id": "d57b409ad37e250c802142cd9f699f08"
}
```

`code` 为 0 表示成功，非 0 为业务错误码；`request_id` 同时通过 `X-Request-ID` 响应头返回，便于串联日志。完整定义见 [`api/openapi.yaml`](api/openapi.yaml)。

## 常用命令

| 命令 | 说明 |
|---|---|
| `make help` | 查看全部命令 |
| `make infra-up` / `make infra-down` | 启动 / 停止本地中间件 |
| `make infra-logs` | 查看中间件日志 |
| `make run` | 启动后端 |
| `make migrate-up` / `make migrate-down` | 执行 / 回滚全部迁移 |
| `make migrate-version` | 查看当前迁移版本 |
| `make test` / `make vet` | 后端测试 / 静态检查 |
| `make build` | 构建后端与迁移二进制到 `bin/` |
| `make web-dev` / `make web-build` | 前端开发 / 构建 |
| `make check` | 提交前检查：`vet` + `test` + 前端构建 |

迁移也支持按步数执行与强制版本，直接调用命令即可：

```bash
go run ./cmd/migrate -action up -steps 1
go run ./cmd/migrate -action version
go run ./cmd/migrate -action force -version 1
```

## 数据库

迁移会在空库中创建 8 张表：

| 表 | 作用 |
|---|---|
| `users` | 用户账号与资料 |
| `posts` | 帖子与互动计数 |
| `follows` | 有效关注关系 |
| `post_likes` | 有效点赞关系 |
| `post_collects` | 有效收藏关系 |
| `comments` | 一级评论 |
| `notifications` | 通知明细与已读状态 |
| `outbox_events` | 待投递和已投递的业务事件 |

设计细节见 [`docs/GoPulse 数据库设计.md`](docs/GoPulse%20数据库设计.md) 与 [`docs/GoPulse Redis Key 设计.md`](docs/GoPulse%20Redis%20Key%20设计.md)。

## 开发约定

- 主键使用业务生成的雪花 ID，不使用自增。
- 时间统一存 UTC：MySQL 时区为 `+00:00`，连接串使用 `parseTime=true&loc=UTC`。
- 关联字段不建外键，一致性由业务保证。
- 表结构通过 `migrations/` 版本化管理，不直接改库。
- 业务事件先写 `outbox_events`，再由 `internal/relay` 投递到 RabbitMQ；消费端按事件 ID 幂等。
- HTTP 响应统一走 `internal/response`，错误码与 HTTP 状态码成对定义。
- 业务模块放在 `internal/modules/`，按 `handler`、`service`、`repository` 分层，并在 `internal/router/v1.go` 注册。
- 鉴权身份统一用 `auth.IdentityFromContext(ctx)` 读取，不接受客户端在请求体或查询参数中指定用户 ID。

## 验收对照

- [x] 按 README 可启动中间件、后端和前端
- [x] 空数据库执行全部迁移，生成 8 张表
- [x] 前端显示后端检查结果；依赖不可用时 `/readyz` 返回 503
- [x] 后端可正常退出并释放连接；后端测试与前后端构建通过
- [x] 注册、登录、登出、读取与编辑资料可用；密码只保存 bcrypt 哈希
- [x] JWT + Redis session 鉴权；登出后旧 Token 立即失效
- [x] 注册与登录按 IP、用户名限流，超限返回 429 与 `Retry-After`
- [x] 请求体超限返回 413；缺少 JWT 密钥时服务在监听前失败，迁移不受影响
- [x] 发帖写入 `posts` 与同事务的 `post_created` 事件；`created_at` 等于帖子 ID 的毫秒时间
- [x] 帖子详情与列表只返回正常帖子，游标分页不重复、不遗漏，末页 `next_cursor` 为 `null`
- [x] 正文 1～2000 码点通过，2001 码点、全空白、含 NUL 返回 400；2000 个转义 emoji 的请求体通过
- [x] 关注幂等并写入 `follow_created` 事件，并发关注只产生一条关系与一个事件
- [x] 取关物理删除关系、不写事件，重复取关与目标已禁用时仍返回 200
- [x] 关注事件由 relay 投递到 RabbitMQ，仅在正向确认且消息未被退回时标记已发送
- [x] 运行中删除通知绑定后关注：消息被退回、事件保持 `status = 0`；恢复绑定后重投并生成通知
- [x] 停止 RabbitMQ 后关注：事件保持待发送，恢复后自动投递并生成通知，无需重启服务
- [x] 消费者按事件 ID 幂等写入，重复投递不产生重复通知、不重置已读状态
- [x] 通知列表、未读数、单条已读、全部已读可用；别人的通知返回 404
- [x] 首次点赞写入关系、`like_count + 1` 与同事务的 `like_created` 事件；重复点赞与并发重复点赞只产生一条关系、一次计数增加与一个事件
- [x] 取消点赞删除关系并返回 `liked=false`，重复取消与计数为 0 时不下溢；帖子软删除后仍可取消
- [x] 点赞、收藏、评论的目标帖子不存在、已删除或作者行缺失时返回 404；`DELETE` 在 `posts` 行不存在时返回 404
- [x] 收藏写入关系与计数且从不写事件；重复收藏与取消收藏幂等
- [x] 重复点赞、重复收藏与删除未命中关系的分支都通过 `FOR SHARE` 当前读取得计数，旧快照下也不返回旧值
- [x] 发表评论写入 `comments`（`status=0`、`created_at` 等于评论 ID 的毫秒时间）、`comment_count + 1` 与 `comment_created` 事件；评论自己的帖子不写事件
- [x] 评论正文 1 与 1000 码点通过，1001 码点、全空白、含 NUL 返回 400；默认 16384 字节下 1000 个转义 emoji 通过，超限返回 413 且不访问 MySQL
- [x] 评论列表按 ID 正序、只返回 `status=0`；沿游标续读不重复，晚提交的较小 ID 需从第一页完整重读补齐
- [x] 我赞过与我收藏按关系 ID 倒序返回帖子对象，游标为关系 ID，帖子软删除后消失
- [x] 互动状态接口返回当前用户的 `liked` 与 `collected`，帖子不可见时返回 404
- [x] 点赞与评论事件经 relay 投递后生成 `type = 1` / `2` 的通知，`post_id` 与 `comment_id` 正确；取消点赞不撤回通知
- [x] 绑定缺失时点赞事件保持 `status=0`，恢复绑定后自动补投；重复投递不改变已有通知的 `is_read`
- [x] outbox 写入失败时事务整体回滚，关系行与计数都没有残留；`tx.Commit()` 报错映射为 503
- [x] 未携带 Token 的互动写请求返回 401，账号已禁用返回 403；鉴权或参数校验阶段拒绝的请求不写任何行
- [x] Feed 声明独立队列 `gopulse.feed`、死信队列与 `post_created` 绑定；`post_created` 无绑定被退回且 outbox 保持 `status = 0`，恢复后补投
- [x] `post_created` 扇出到粉丝收件箱，重复投递幂等、最多保留 500 条；只续期 `feed`，不创建或续期 `feed:ready`
- [x] 未就绪收件箱经重建锁从 MySQL 恢复；空收件箱使用就绪标记；重建期间的并发扇出不被覆盖，失效后的旧重建不能发布
- [x] 关注与取关失效关注者缓存；取关过滤立即生效；读取只返回当前关注关系内、`status = 0` 且作者行存在的帖子
- [x] `GET /api/v1/feed` 鉴权、空列表 `[]`、末页 `next_cursor = null`、参数非法 400、依赖错误 503；双键游标同毫秒 tie 排序与跨页不重复
- [x] Feed 读取总期限覆盖重建、扫描、补全与降级；共享 Redis 客户端启用 `ContextTimeoutEnabled` 并通过命令/Lua/pipeline 超时测试
- [x] 热榜 worker 启动后立即物化、默认每 5 分钟刷新；共享锁串行构建、临时 Key 原子替换、空榜单保留就绪标记并设置 30 分钟 TTL
- [x] 热榜候选只取最近 24 小时 `status = 0` 且作者行存在的帖子，按可配置权重/平滑项/指数计算并取 Top100，同分 ID 倒序
- [x] `GET /api/v1/hot` 公开读取、`limit` 校验、空列表 `[]`、只返回当前 MySQL 可见帖子；读取未命中会回源构建并发布，锁占用或构建失败按剩余预算直接回源且不写缓存
- [x] 热榜读取不续期 TTL；Redis 错误不直接回源并返回 `503`；共享 Redis 客户端 context 超时与读总期限覆盖构建/补全/回源
- [x] `make vet`、`make test`、`make build` 通过
