# GoPulse

GoPulse 是一个使用 Go 和 React 构建的社交社区应用。用户可以发布文字或图片帖子、编辑和删除自己的帖子，并点赞、收藏、评论，通过关注流和热榜浏览内容。仓库包含后端 API、Web 前端、数据库迁移和本地开发环境。

## 功能

| 功能 | 当前支持 |
|---|---|
| 账号与资料 | 注册、密码登录、邮箱验证码登录、GitHub / Google OAuth、网页扫码登录、退出，修改昵称、头像地址和简介 |
| 账号安全 | 绑定/更换已验证邮箱、第三方身份绑定与解绑、通过邮箱找回密码、注销账号 |
| 帖子 | 发布纯文本或图片帖子（每帖最多 9 张 JPEG/PNG），编辑正文和图片列表、删除本人帖子，查看详情、最新帖子和指定用户的帖子 |
| 用户主页 | 查看公开资料、帖子数、关注数和粉丝数，浏览指定用户的帖子 |
| 关系 | 关注、取关，查询关注状态与互关标识；拉黑、屏蔽；互关好友分组；好友申请（发送、接受、拒绝、撤回） |
| 好友与关系 | 用户主页展示互关标识与关系操作；`/relations` 管理好友分组、好友申请、拉黑与屏蔽列表 |
| 互动 | 点赞、收藏、一级评论、评论点赞与两级楼中楼回复（楼层预览回复与独立回复分页），通过“我赞过”“我收藏”查询帖子 |
| 评论区关系 | 评论与回复按当前浏览者展示互关徽章、仅自己可见的好友分组标签，以及待处理好友申请提示 |
| 关注流（Feed） | 按发布时间浏览当前关注用户的帖子 |
| 热榜 | 根据点赞、评论、收藏和帖龄计算最近 24 小时的热门帖子 |
| 搜索 | 按关键词字面子串搜索帖子正文与用户（用户名/昵称），游标分页，登录后按拉黑/屏蔽过滤 |
| 发现 | `/discover` 推荐 Feed：最近 72 小时按互动热度与新鲜度生成 Top500 候选（每作者最多 2 条），登录后排除本人、已关注作者、已互动内容与拉黑/屏蔽作者 |
| 热搜词 | 记录成功搜索的第一页关键词小时桶计数（按主体+关键词去重），后台物化最近 24 小时 Top100 快照并提供公开热搜词接口 |
| 通知 | 接收帖子点赞、帖子评论、关注、回复评论和评论点赞通知，查看未读数，标记单条或全部已读；回复与评论点赞通知支持定位楼层与回复 |

Web 前端提供注册登录、验证码登录、扫码登录、第三方登录、找回密码、账号安全设置、发帖配图、帖子编辑与删除、热榜、关注流、帖子详情与互动、通知、用户主页、资料编辑以及“我赞过”“我收藏”页面。游客可以浏览热榜、帖子详情、评论、图片和用户主页；发帖、互动、关注与资料编辑需要登录。新账号可以在热榜、帖子作者或通知中进入用户主页并关注，随后关注流会展示所关注用户的帖子。

## 本地运行

需要 Go 1.26.7+、Node.js 26+（版本记录在 [`.nvmrc`](.nvmrc)）、npm、Make、Docker 和 Docker Compose。下列命令在仓库根目录执行，密钥生成命令需要 OpenSSL。

### 1. 启动中间件并建表

```bash
make infra-up
make migrate-up
```

Compose 启动 MySQL、Redis 和 RabbitMQ，并等待健康检查通过。迁移命令创建业务表，不需要 JWT 密钥。Compose 仅运行中间件，后端和前端分别在本机启动。

### 2. 启动后端

JWT 密钥必须至少为 32 字节，不得写入仓库或日志。下面的命令生成随机密钥并启动服务：

```bash
export GOPULSE_AUTH_JWT_SECRET="$(openssl rand -base64 48)"
make run
```

缺少密钥时，服务会在连接依赖和监听端口之前退出。本地默认连接参数与 Compose 一致，无需先创建配置文件。

### 3. 启动前端

另开一个终端，执行：

```bash
make web-install
make web-dev
```

| 地址 | 用途 |
|---|---|
| <http://localhost:3000> | 社区前端 |
| <http://localhost:3000/status> | 服务状态页 |
| <http://localhost:8080/healthz> | 后端存活检查 |
| <http://localhost:8080/readyz> | MySQL、Redis、RabbitMQ 就绪检查 |
| <http://localhost:15672> | RabbitMQ 管理台，本地账号和密码见 `compose.yaml` |

`/healthz` 在进程能处理请求时返回 `200`。`/readyz` 在全部依赖可用时返回 `200`，任一依赖不可用时返回 `503`。

开发服务器将 `/api`、`/healthz` 和 `/readyz` 代理到 `http://127.0.0.1:8080`。更换后端地址时，可以执行 `GOPULSE_BACKEND=http://127.0.0.1:8081 make web-dev`。

停止前后端时，在各自终端按 `Ctrl+C`。执行 `make infra-down` 停止并移除中间件容器；命名数据卷会保留。

## API 使用

业务接口统一使用 `/api/v1` 前缀。完整路径、请求字段、响应和错误码见 [OpenAPI 定义](api/openapi.yaml)。

| 模块 | 主要接口（省略 `/api/v1`） |
|---|---|
| 账号与资料 | `POST /auth/register`、`POST /auth/login`、`POST /auth/logout`、`GET /users/me`、`PATCH /users/me`、`GET /users/{userId}` |
| 账号扩展 | `GET /auth/methods`、`POST /auth/login/code`、`POST /auth/login/code/verify`、`POST /auth/password-reset/code`、`POST /auth/password-reset`、`POST /auth/oauth/{provider}/start`、`GET /auth/oauth/{provider}/callback`、`POST /auth/oauth/exchange`、`POST /auth/oauth/{provider}/bind`、`POST /auth/qr`、`POST /auth/qr/{qrId}/scan`、`POST /auth/qr/{qrId}/confirm`、`POST /auth/qr/{qrId}/poll`、`POST /auth/qr/{qrId}/cancel`、`GET /users/me/security`、`POST /users/me/email/code`、`PUT /users/me/email`、`DELETE /users/me/identities/{provider}`、`POST /users/me/deletion/code`、`POST /users/me/deletion` |
| 帖子 | `POST /posts`、`GET /posts`、`GET /posts/{postId}`、`PATCH /posts/{postId}`、`DELETE /posts/{postId}`、`GET /users/{userId}/posts` |
| 帖子图片 | `POST /images`、`GET /images/{imageId}` |
| 关系 | `GET /users/{userId}/follow`、`PUT /users/{userId}/follow`、`DELETE /users/{userId}/follow`、`GET /users/{userId}/relation` |
| 关系扩展 | `PUT/DELETE /users/{userId}/block`、`PUT/DELETE /users/{userId}/mute`、`GET /users/me/blocks`、`GET /users/me/mutes`、`POST /users/{userId}/friend-requests`、`GET /users/me/friend-requests`、`POST /users/me/friend-requests/{requestId}/accept`、`POST /users/me/friend-requests/{requestId}/reject`、`DELETE /users/me/friend-requests/{requestId}`、`GET /users/me/friends`、`GET/POST /users/me/friend-groups`、`PATCH/DELETE /users/me/friend-groups/{groupId}`、`PUT/DELETE /users/me/friend-groups/{groupId}/members/{userId}` |
| 点赞与收藏 | `PUT /posts/{postId}/like`、`DELETE /posts/{postId}/like`、`PUT /posts/{postId}/collect`、`DELETE /posts/{postId}/collect` |
| 评论 | `POST /posts/{postId}/comments`（可选 `parent_id` 发表回复）、`GET /posts/{postId}/comments`、`GET /posts/{postId}/comments/{commentId}/replies`、`PUT/DELETE /comments/{commentId}/like` |
| 互动查询 | `GET /posts/{postId}/interaction`、`GET /users/me/likes`、`GET /users/me/collects` |
| 内容流 | `GET /feed`、`GET /hot`、`GET /discover` |
| 搜索与热搜 | `GET /search/posts`、`GET /search/users`、`GET /search/hot` |
| 通知 | `GET /notifications`、`GET /notifications/unread-count`、`POST /notifications/{notificationId}/read`、`POST /notifications/read-all` |

注册、登录、验证码登录申请/校验、找回密码、OAuth 发起/回调/兑换、扫码创建/轮询、公开用户主页与用户帖子列表、帖子详情与列表、评论列表、回复列表、热榜、搜索、热搜词与推荐 Feed 允许匿名访问。其他业务接口需要 `Authorization: Bearer <access_token>`。除登出只校验 JWT 外，受保护接口还会校验 Redis 登录态和账号状态。搜索与推荐 Feed 使用可选鉴权：携带有效 Token 时按当前浏览者过滤，凭据无效时静默按匿名处理，不返回 `401`。

### 注册、登录与发帖

下面的示例需要 `curl` 和 `jq`，后端应已启动。重复注册同一用户名会返回冲突错误。

```bash
API=http://localhost:8080/api/v1

# 注册
curl -fsS "$API/auth/register" \
  -H 'Content-Type: application/json' \
  -d '{"username":"alice_01","password":"pass word 123"}'

# 登录并保存 Token
TOKEN=$(curl -fsS "$API/auth/login" \
  -H 'Content-Type: application/json' \
  -d '{"username":"alice_01","password":"pass word 123"}' \
  | jq -r '.data.access_token')

# 发帖并保存帖子 ID
POST_ID=$(curl -fsS "$API/posts" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"content":"第一条 GoPulse"}' \
  | jq -r '.data.id')

# 公开读取帖子详情
curl -fsS "$API/posts/$POST_ID"

# 上传图片（返回待关联图片 ID），再发布图片帖
IMAGE_ID=$(curl -fsS "$API/images" \
  -H "Authorization: Bearer $TOKEN" \
  -F "image=@/path/to/photo.jpg" \
  | jq -r '.data.id')
POST_ID=$(curl -fsS "$API/posts" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"content\":\"带图片的帖子\",\"image_ids\":[\"$IMAGE_ID\"]}" \
  | jq -r '.data.id')

# 作者编辑与删除
curl -fsS -X PATCH "$API/posts/$POST_ID" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"content":"编辑后的正文"}'
curl -fsS -X DELETE "$API/posts/$POST_ID" \
  -H "Authorization: Bearer $TOKEN"
```

要在关注流中查看另一位用户的帖子，先注册另一个账号，并由该账号发帖。将其注册响应中的 `data.id` 填入下面的变量，再使用上例登录的账号执行：

```bash
OTHER_USER_ID='<另一位用户的 ID>'
curl -fsS "$API/users/$OTHER_USER_ID" | jq '.data | {nickname, post_count, following_count, follower_count}'
curl -fsS -X PUT "$API/users/$OTHER_USER_ID/follow" \
  -H "Authorization: Bearer $TOKEN"
curl -fsS "$API/users/$OTHER_USER_ID/follow" \
  -H "Authorization: Bearer $TOKEN"
curl -fsS "$API/feed" -H "Authorization: Bearer $TOKEN"
```

### 响应与调用约定

接口使用统一的响应结构：

```json
{
  "code": 0,
  "message": "ok",
  "data": {},
  "request_id": "d57b409ad37e250c802142cd9f699f08"
}
```

- `code = 0` 表示成功，非零值表示业务错误。`request_id` 同时通过 `X-Request-ID` 响应头返回，可用于查询日志。
- ID 和游标使用字符串。客户端应原样回传 `next_cursor`，不要把 ID 转为 JavaScript `number`，也不要根据响应时间自行拼接游标。
- 分页列表返回 `data.items` 和 `data.next_cursor`；空列表的 `items` 为 `[]`，末页游标为 `null`。默认每页 20 条、最多 50 条，可通过配置调整。热榜只接受 `limit`，不支持游标翻页。
- 帖子按 ID 倒序，评论按 ID 正序，“我赞过”和“我收藏”按关系 ID 倒序，关注流按发布时间与帖子 ID 倒序。分页不是快照；刷新评论时，必须从第一页沿 `next_cursor` 读到 `null`，并按评论 ID 合并，才能补齐晚提交的较小 ID。
- 帖子和评论按纯文本处理，不解析 Markdown 或 HTML。正文去除首尾空白后，帖子和评论分别最多 2000、1000 个 Unicode 码点，均不能包含 NUL；纯文本帖正文至少 1 个码点，有图片时正文可以为空。图片必须先是当前用户上传的待关联图片，每帖最多 9 张。
- 图片由服务端接受 JPEG/PNG 后重新编码：应用 EXIF 方向、去除元数据、最长边缩放到 2048 且不放大，不保留原图或原始文件名。上传单张默认不超过 5 MiB；上传受限流保护，超限返回 `413` / `429`。图片关联前不可公开读取，删除帖子或移除图片后立即停止提供，后台再异步清理文件。
- `images` 在帖子响应中按展示顺序返回 `{id, url, width, height}`，`edited_at` 只在正文或图片实际修改时更新；`updated_at` 仍会随互动计数变化。图片读取成功返回原始字节和 `ETag`，不是统一 JSON；错误仍为 JSON。
- 关注、取关、帖子点赞/取消点赞、收藏/取消收藏、评论点赞/取消点赞均为幂等操作。发帖、评论与回复不幂等；发生网络错误、超时或 `503` 时，提交结果可能未知，应先核对结果再重试。
- 评论采用两级展示模型：`comments.root_id = 0` 为一级评论，回复的 `root_id` 指向所属一级评论、`parent_id` 指向直接父评论、`reply_to_user` 为被回复用户；回复仍平铺在同一楼层下。一级评论列表返回 `reply_count`、最多 2 条 `preview_replies`、`like_count`、`liked` 与 `relation`，回复列表独立按回复 ID 正序游标分页。`posts.comment_count` 统计一级评论与回复总数；`comments.reply_count`/`like_count` 为全局计数，不因浏览者拉黑或屏蔽过滤重算。
- 评论点赞 `PUT/DELETE /comments/{commentId}/like` 返回 `{liked, like_count}`；`DELETE` 只要求评论行存在，评论被软删除后仍可取消点赞。评论与回复写事务会复核操作者账号状态与 `auth_version`，目标不可见（帖子/评论/父评论不存在、已删除、跨帖或被拉黑/屏蔽过滤）统一返回 `404`。
- 评论区 `relation` 仅对有效登录浏览者且作者不是本人、作者账号正常时返回 `{mutual, friend_status, group}`；`friend_status` 为 `friends`（互关）、`incoming`（对方发来待处理申请）、`outgoing`（当前用户已发出待处理申请）或 `none`；`group` 仅在互关且浏览者已把作者放入自己的分组时返回，分组名只对浏览者本人可见。匿名、本人、作者已注销或被禁用时 `relation` 为 `null`。
- Web 评论与回复缓存按会话隔离，退出或切换账号后不复用上一会话的关系信息。一级评论分页未结束时，新评论先在临时楼层显示；临时楼层同步点赞状态、计数和回复，并提供展开入口。回复表单在楼层预览与完整回复列表之间切换时，保留输入和结果未知提示；核对操作不会自动重新提交。
- 关注自己返回 `400`；关注或查询关注状态时目标不存在、已禁用或双方存在拉黑关系返回 `404`；存在拉黑关系时关注返回 `403`。取关不校验目标账号状态。只能读取和标记自己的通知，访问其他用户的通知返回 `404`。关注状态响应同时返回 `followed_by` 与 `mutual`，`mutual = true` 表示互相关注（好友）。
- 拉黑是双向隔离：拉黑会立即解除双方关注、移除双方好友分组归属并取消双方待处理好友申请；拉黑后双方无法查看对方主页、读取对方帖子或互动，也无法发送好友申请。解除拉黑不会恢复关注、分组或好友申请。屏蔽是单向隐藏：只从当前用户的全局帖子列表、Feed、热榜、评论区与通知中隐藏对方，对方主页、帖子详情、关注与好友关系不受影响，对方也不会收到通知。公开读接口在携带有效登录态时按当前用户应用这些过滤，匿名访问不应用个人关系过滤。
- 互关好友来自双向关注，不单独保存好友表；好友分组最多 20 个、名称 1～16 个字符，一个好友最多属于一个分组，只能将互关好友加入分组；取关或拉黑会自动移除相关分组归属，删除分组只把好友移回未分组。好友申请同一对用户最多一条待处理记录，同一方向重复发送幂等；接受申请会补齐双向关注（缺失的关注边写入 `follow_created` 事件并产生关注通知），拒绝与撤回不写事件，已处理后可重新申请。
- 好友申请没有请求体；创建/重命名分组请求体只允许 `name`。关系列表默认每页 20 条、最多 50 条（`relation.page`）。
- 默认登录态有效期为 24 小时，不自动续期。退出会撤销当前 Token；Redis 登录态丢失后，即使 JWT 尚未过期，也需要重新登录。
- 注册和登录受限流保护。默认每个 1 分钟窗口内，同一 IP 最多通过 5 次注册、30 次登录，同一用户名最多通过 10 次登录；超限返回 `429` 和 `Retry-After`。
- 默认发帖/编辑请求体上限为 32 KiB；注册、登录、编辑资料和评论为 16 KiB，单张图片上传为 5 MiB 加 multipart 开销；超限返回 `413`。相关接口先检查请求体大小，再执行鉴权。
- 搜索 `q` 必填：去除首尾空白、内部连续空白折叠为单个空格后，按 Unicode 码点计数必须为 1～50，拒绝 NUL 与控制字符；`\`、`%`、`_` 按字面字符匹配，不做相关度排序，结果按 ID 倒序。`limit` 默认 20、最大 50；`cursor` 为上一页最后一条的帖子/用户 ID。搜索是实时 MySQL 查询，不是跨页快照；帖子搜索过滤已删除帖子与已注销作者，用户搜索只返回正常账号，登录后应用双向拉黑（帖子还应用屏蔽）过滤。搜索接口按 IP 独立限流（默认每 IP 每分钟 60 次，超限 `429` 与 `Retry-After`），单次查询默认 5 秒超时，依赖错误返回 `503`。
- 发现页搜索框按规范化后的 Unicode 码点校验 50 字符上限，不截断 emoji 或补充平面汉字；超长输入会保留并提示修改。清除搜索、提交新搜索、切换标签或导航离开当前地址后，旧搜索操作不能覆盖后续 URL。前端热搜词缓存新鲜时间为 1 分钟，展示期间每分钟刷新；缓存过期后，清除搜索、返回发现页或恢复窗口焦点时会重新获取，包括此前为空的榜单。
- 热搜词记录成功搜索的第一页关键词（规范化小写），同一用户或来源 IP 对同一关键词在 10 分钟窗口内只计一次；按 UTC 小时桶写入 `search_term_buckets`。`GET /search/hot` 返回最近 24 小时聚合的 Top100 快照前 `limit` 条（默认 10、最大 20），按搜索次数倒序、同次数按关键词字典序升序；全局聚合，不按浏览者过滤。热词只做 IP 限流与去重，没有账号风控或人工审核。
- 推荐 Feed `GET /discover` 的候选来自最近 72 小时内正常帖子的 Top500 快照，复用热榜互动权重与新鲜度公式并缩放为整数分，每作者最多保留 2 条；默认每 5 分钟物化，快照与就绪标记 TTL 30 分钟。登录用户读取时排除本人、已关注作者、已点赞/已收藏帖子、双向拉黑作者与已屏蔽作者，个性化只影响过滤不改变候选顺序；被过滤后不足一页时返回实际可见条数且 `next_cursor` 为 `null`，不回填 Top500 之外的帖子。游标格式为 `<score>:<post_id>`，只基于本页最后一条可见帖子生成；`limit` 默认 20、最大 50。读取受 `discover.read.timeout`（默认 10 秒）限制；Redis 不可用返回 `503`，仅在就绪标记缺失且抢锁失败/构建失败时降级直接查询 MySQL。翻页不是跨页快照，快照刷新或关系/互动变化可能使后续页重叠或遗漏。

## 技术与架构

后端采用单体服务，HTTP API、Outbox Relay、通知消费者、Feed 消费者、热榜定时任务、热搜词定时物化、推荐 Feed 定时物化与媒体清理 worker 在同一进程运行。

| 部分 | 技术 |
|---|---|
| 后端 | Go、Gin、`database/sql`、go-sql-driver/mysql、Viper、Zap |
| 鉴权 | JWT（HS256）、Redis 登录态、bcrypt 密码哈希 |
| 存储与消息 | MySQL 8.4、Redis 8.2、RabbitMQ 4.1 |
| 前端 | React 19、TypeScript 6、Vite、React Router、TanStack Query、Axios |
| 数据库迁移 | golang-migrate，迁移文件嵌入迁移二进制 |
| 测试 | Go testing、Vitest、Testing Library、MSW、Playwright |

MySQL 保存账号、帖子、图片元数据与关联、关注、拉黑/屏蔽、好友分组与好友申请、互动、评论点赞、通知和 Outbox 事件；处理后的图片文件默认保存在本地 `data/media`（`media.root`）。业务数据与对应事件在同一事务中提交，再由 Relay 投递到 RabbitMQ。消息采用至少一次投递，消费者幂等处理。帖子事件进入 Feed 队列，关注、帖子点赞/评论、回复评论与评论点赞事件进入通知队列。图片读取必须经过 API 的可见性校验，不能把媒体目录配置成静态目录直接暴露。关系扩展与互动扩展不新增 Redis Key：拉黑与屏蔽在读取时按 MySQL 实时过滤，评论/回复计数直接读 MySQL，关系变更复用现有前端查询失效与 Feed 缓存失效逻辑。

图片上传分阶段提交：先复核账号状态与版本并写入“上传中”记录（记录本次请求的绝对截止时间），再在锁定用户与图片后创建临时路径、在事务外写入文件，最后复核并原子重命名、改为待关联状态；只有确认完成事务提交成功才返回图片 ID。发帖、编辑、删除与图片状态在同一个 MySQL 事务内提交，写事务按“用户行 → 帖子行 → 图片行（按 ID 升序）”加锁并复核账号状态和登录态版本。待关联图片超过 `media.draft_ttl`、上传中记录超过截止时间，或图片被移除/帖子被删除/账号注销后，后台 worker 先在独立事务中把记录提交为待清理，再在另一事务中持有图片行锁删除临时与最终文件并删除记录；单个文件删除失败保留记录按周期重试，同时按分片轮转扫描回收无数据库记录的遗留文件。目录扫描使用同一目录句柄跨批次续读，每轮最多枚举 `media.cleanup.batch_size` 个目录项，无关文件和子目录也计入预算；扫描结束或 worker 停止时关闭句柄。上传需要限流 Redis；媒体目录不可用时上传和读取返回 `503`，上传处理受 `media.upload_timeout` 上下文预算约束。

通知和 Feed 扇出异步完成，写请求成功时，通知或关注流可能尚未更新。收藏不产生通知；帖子点赞或评论自己的帖子、点赞自己的评论、回复自己的评论也不产生通知。回复只通知直接父评论作者，帖子作者不会仅因有人回复别人楼层而收到通知。取消点赞不撤回已有通知，重新点赞会产生新通知；通知类型 `4` 为“回复了你的评论”，类型 `5` 为“赞了你的评论”，回复或点赞回复的通知附带 `root_id` 用于定位楼层。

关注流在 Redis 中保存每位用户最多 500 条候选，读取时按 MySQL 当前关注关系和帖子状态过滤。缓存未就绪时从 MySQL 重建；翻页结束只表示当前候选窗口耗尽。

热榜保存最近 24 小时帖子的 Top100 快照，默认每 5 分钟刷新，缓存有效期为 30 分钟；读取未命中时触发重建。默认热度公式如下，权重、平滑项和指数均可配置：

```text
热度 = (点赞数 + 3 × 评论数 + 2 × 收藏数) / (帖龄小时 + 2)^1.2
```

搜索与发现扩展新增 `internal/modules/search` 与 `internal/modules/discover`，只新增 `search_term_buckets` 小时桶表；推荐候选与热搜词快照只保存在 Redis 并可重建，不新增 RabbitMQ 拓扑或 outbox 事件。新增后台任务 `hot-search-materializer` 与 `discover-materializer`，与现有 worker 共享进程生命周期和退出预算。新增 Redis Key 包括 `ratelimit:search:ip:{ip}`、`search:term:dedupe:{scope}:{keywordHash}`、`hot:search:rank*` 与 `discover:post:rank*`，设计见 [Redis Key 设计](docs/GoPulse%20Redis%20Key%20设计.md)。

服务运行期间 RabbitMQ 中断时，业务事件留在 Outbox，连接恢复后自动补投，无需重启服务。Redis 故障时，热榜、热搜词与推荐 Feed 返回 `503`，不会直接查询 MySQL；仅就绪标记缺失且抢锁失败/构建失败时才降级直接查询 MySQL。

数据库结构、事务边界和缓存规则见 [数据库设计](docs/GoPulse%20数据库设计.md) 与 [Redis Key 设计](docs/GoPulse%20Redis%20Key%20设计.md)。

## 配置与部署

配置优先级为：内置默认值 < 配置文件 < 环境变量。默认读取 `configs/config.yaml`；文件不存在时使用内置默认值，但 HTTP 服务仍必须配置 JWT 密钥。

需要修改配置时，先复制示例：

```bash
cp configs/config.example.yaml configs/config.yaml
```

环境变量使用 `GOPULSE_` 前缀，配置键中的 `.` 替换为 `_`。例如，`app.port` 对应 `GOPULSE_APP_PORT`。

| 常用配置 | 默认值或要求 |
|---|---|
| `GOPULSE_AUTH_JWT_SECRET` | 无默认值，至少 32 字节 |
| `GOPULSE_AUTH_EMAIL_SECRET` | 仅启用邮箱功能时必填，至少 32 字节 |
| `GOPULSE_AUTH_EMAIL_ENABLED` / `GOPULSE_AUTH_EMAIL_SMTP_*` | 默认关闭；启用后配置 SMTP |
| `GOPULSE_AUTH_OAUTH_GITHUB_CLIENT_SECRET` / `GOPULSE_AUTH_OAUTH_GOOGLE_CLIENT_SECRET` | 仅在启用对应 OAuth 提供方时必填 |
| `GOPULSE_AUTH_WEB_BASE_URL` / `GOPULSE_AUTH_PUBLIC_API_BASE_URL` | 扫码与 OAuth 使用的公开前端/API 地址 |
| `GOPULSE_APP_PORT` | `8080` |
| `GOPULSE_MYSQL_HOST` / `GOPULSE_MYSQL_PORT` | `127.0.0.1` / `3306` |
| `GOPULSE_REDIS_ADDR` | `127.0.0.1:6379` |
| `GOPULSE_RABBITMQ_URL` | 本地 AMQP 地址，见配置示例 |
| `GOPULSE_SNOWFLAKE_NODE_ID` | `1`，多实例必须各不相同，范围为 0～1023 |
| `GOPULSE_MEDIA_ROOT` | 本地图片目录，开发默认 `data/media`，生产 compose 使用 `/var/lib/gopulse/media` |
| `GOPULSE_MEDIA_MAX_FILE_BYTES` | 单张图片上限，默认 `5242880`（5 MiB） |
| `GOPULSE_MEDIA_MAX_IMAGES_PER_POST` | 每帖最多图片数，默认 `9`（最大 9） |
| `GOPULSE_MEDIA_MAX_SOURCE_PIXELS` / `GOPULSE_MEDIA_MAX_SOURCE_DIMENSION` | 原图像素与单边上限，默认 `25000000` / `8192` |
| `GOPULSE_MEDIA_MAX_EDGE` / `GOPULSE_MEDIA_JPEG_QUALITY` | 处理后最长边与 JPEG 质量，默认 `2048` / `85` |
| `GOPULSE_MEDIA_DECODE_CONCURRENCY` | 同时解码/编码图片数，默认 `2`（最大 16） |
| `GOPULSE_MEDIA_DRAFT_TTL` / `GOPULSE_MEDIA_UPLOAD_TIMEOUT` | 待关联图片保留时间与上传上下文预算，默认 `24h` / `60s` |
| `GOPULSE_MEDIA_UPLOAD_WINDOW` / `GOPULSE_MEDIA_UPLOAD_IP_LIMIT` / `GOPULSE_MEDIA_UPLOAD_USER_LIMIT` | 上传限流窗口与 IP/用户配额，默认 `1m` / `30` / `30` |
| `GOPULSE_RELATION_PAGE_DEFAULT_LIMIT` / `GOPULSE_RELATION_PAGE_MAX_LIMIT` | 关系列表默认/最大每页条数，默认 `20` / `50`，最大不超过 100 |
| `GOPULSE_SEARCH_READ_TIMEOUT` | 搜索查询单次总期限，默认 `5s` |
| `GOPULSE_SEARCH_RATE_LIMIT_WINDOW` / `GOPULSE_SEARCH_RATE_LIMIT_IP_LIMIT` | 搜索 IP 限流窗口与配额，默认 `1m` / `60` |
| `GOPULSE_SEARCH_TERM_DEDUPE_TTL` | 同一主体+关键词计数去重窗口，默认 `10m` |
| `GOPULSE_SEARCH_HOT_WINDOW` / `GOPULSE_SEARCH_HOT_RETENTION` | 热搜词统计窗口与小时桶保留时间，默认 `24h` / `168h` |
| `GOPULSE_SEARCH_HOT_MATERIALIZE_INTERVAL` / `GOPULSE_SEARCH_HOT_RANK_TTL` | 热搜词物化周期与快照 TTL，默认 `5m` / `30m` |
| `GOPULSE_DISCOVER_WINDOW` / `GOPULSE_DISCOVER_MAX_PER_AUTHOR` | 推荐候选窗口与每作者上限，默认 `72h` / `2`（1～10） |
| `GOPULSE_DISCOVER_MATERIALIZE_INTERVAL` / `GOPULSE_DISCOVER_RANK_TTL` | 推荐快照物化周期与 TTL，默认 `5m` / `30m` |

全部配置及约束见 [配置示例](configs/config.example.yaml)。使用其他配置文件时，可执行 `make run CONFIG=/path/to/config.yaml`；迁移命令同样接受 `CONFIG`。

构建与部署时需注意：

- `make build` 生成 `bin/gopulse-server` 和 `bin/gopulse-migrate`；`make web-build` 生成 `web/dist/`。Go 服务不托管前端静态文件。
- 生产环境需由静态文件服务托管前端，并将页面路由回退到 `index.html`。`/api`、`/healthz` 和 `/readyz` 应转发至后端；Vite 开发代理不包含在生产构建中。
- 多实例部署必须让所有后端实例读写同一份媒体目录/持久卷；只挂载到单个实例时，其他实例上的图片读取会返回 `503`。生产 compose 已为 server 挂载 `gopulse-prod-media` 命名卷；备份和恢复要把 MySQL 与媒体卷作为同一份内容处理，不能只恢复数据库。升级到内容扩展后，需执行 000003 迁移，并为已有部署补充媒体卷。使用分阶段上传流程前，还需执行 000007 迁移，为已有图片表增加上传截止时间列与索引；反向代理请求体上限和超时需不低于 `media.max_file_bytes` 与 `media.upload_timeout`，仓库的 Nginx 配置默认允许 6 MiB 与 90 秒代理超时（高于默认 60 秒上传上下文预算），前端上传请求使用独立的 60 秒超时。
- 经反向代理部署时，需在 `app.trusted_proxies` 中配置可信代理 IP 或 CIDR。默认不信任代理转发头，限流使用直接连接的对端 IP。
- 升级到账号扩展迁移后，旧 JWT 缺少 `ver` Claim 会失效，用户需要重新登录。启用邮箱验证码/找回密码时需配置 `GOPULSE_AUTH_EMAIL_ENABLED=true`、`GOPULSE_AUTH_EMAIL_SECRET` 和 SMTP；启用 OAuth 时同时配置对应提供方客户端凭据，并在提供方登记 `{GOPULSE_AUTH_PUBLIC_API_BASE_URL}/api/v1/auth/oauth/{provider}/callback`。二维码与 OAuth 均使用 `GOPULSE_AUTH_WEB_BASE_URL`、`GOPULSE_AUTH_PUBLIC_API_BASE_URL`，不会从请求 Host 推导。
- 升级到关系扩展需执行 000004 迁移（新增 5 张表，不回填历史数据）；已有双向关注自动视为互关好友。旧前端仍可正常调用关注接口，新字段为向后兼容的附加字段。详细规则与设计见 [关系扩展功能实现计划](plan/GoPulse-关系扩展功能实现.md)。
- 升级到互动扩展需执行 000005 迁移（`comments` 扩列、新增 `comment_likes` 表与 `notifications.root_id`）；既有评论自动视为一级评论，无需回填。新增 `comment_reply_created`/`comment_like_created` 事件与通知类型 `4/5`，需要新消费者支持并完成通知队列绑定；旧消费者遇到未知事件类型会转入死信队列，因此升级时需先暂停入口流量、停止全部旧实例，再启动新版本并确认迁移与绑定后恢复流量，保留队列、DLQ 与 Outbox 数据。前端与后端需同步升级，旧前端不认识通知类型 `4/5`。
- 升级到发现扩展需执行 000006 迁移（只新增 `search_term_buckets`，不回填历史搜索数据，不修改现有表）。旧客户端不受影响；新增接口为新增路径，新增 Redis Key 均为可重建缓存或短周期计数/去重 Key，清空 Redis 后热搜词从小时桶重建、推荐快照重新物化。不新增 RabbitMQ 队列或绑定，无需停流量或重建拓扑；前端与后端可同步升级以启用 `/discover` 发现页。
- 从只支持关注事件的旧版本升级时，不能与新增点赞、评论事件的版本混合滚动发布。必须先暂停入口流量、停止全部旧实例，再启动新实例；保留队列、绑定、死信和 Outbox 数据。回滚版本也必须支持这些事件的解码、消费、绑定和可靠投递规则。Feed 队列与绑定同样需要保留。

## 开发与检查

| 命令 | 用途 |
|---|---|
| `make help` | 查看可用命令 |
| `make infra-up` / `make infra-down` | 启动 / 停止本地中间件 |
| `make infra-logs` | 查看中间件日志 |
| `make run` | 启动后端 |
| `make migrate-up` / `make migrate-version` | 执行全部迁移 / 查看迁移版本 |
| `make fmt-check` / `make vet` | Go 代码格式检查 / 静态检查 |
| `make test` / `make test-race` | 后端测试 / 后端竞态检测测试 |
| `make build` | 构建后端和迁移工具 |
| `make ci-backend` | CI 使用的后端检查：格式、静态检查、竞态测试与构建 |
| `make web-install` / `make web-dev` | 安装前端依赖 / 启动前端 |
| `make web-check` | 前端静态检查、组件测试和生产构建 |
| `make check` | Go 格式检查、静态检查、Go 测试和 `web-check` |

`make migrate-down` 会回滚全部迁移并删除业务表和数据。仅回滚一步时，使用 `go run ./cmd/migrate -action down -steps 1`；执行前先确认目标数据库。

端到端脚本位于 [scripts/](scripts/)，覆盖通知、互动、关注流、热榜和消息恢复。脚本需要运行中的后端、已完成迁移的 Docker 中间件，以及 `curl` 和 Python 3。脚本会写入测试数据，部分脚本还会修改缓存、消息绑定或停止 RabbitMQ，应在本地测试环境执行。前端开发、组件测试和浏览器检查说明见 [web/README.md](web/README.md)。

### 持续集成

PR 以及 `main`、`main-refactor`、`develop/**` 分支的推送会运行 [`.github/workflows/ci.yml`](.github/workflows/ci.yml)。手动触发时除提交信息检查外都会运行：

| 任务 | 内容 |
|---|---|
| Commit messages | 仅 PR 运行，校验 PR 新增提交的 commitlint 规范 |
| Backend | `make ci-backend`：Go 格式检查、`go vet`、竞态测试和构建 |
| Frontend | `npm ci` 后执行 `make web-check`：lint、组件测试和生产构建 |
| Web browser | 启动开发服务器并运行 Playwright 浏览器冒烟 |
| CI result | 汇总以上任务，作为分支保护需要配置的唯一必需检查 |

工作流只申请 `contents: read` 权限，不使用 Secret。维护者需要在 GitHub 分支保护中将 `CI result` 设为必需状态检查。CI 不启动 MySQL、RabbitMQ，依赖中间件的 Go 测试会跳过；端到端脚本仍需在本地或独立测试环境执行。

## 目录与文档

```text
.github/workflows/   CI 工作流
cmd/server/          后端入口与后台任务生命周期
cmd/migrate/         数据库迁移命令
internal/modules/    user、account、post、media、follow、interaction、notification、feed、hot、search、discover
internal/auth/       JWT、登录态和登录限流
internal/outbox/     事务内事件写入
internal/relay/      事件投递
internal/infra/      MySQL、Redis、RabbitMQ、日志和雪花 ID
internal/router/     路由与依赖组装
internal/middleware/ 鉴权、请求体限制、限流和日志
configs/             配置示例
migrations/          数据库迁移文件
api/openapi.yaml     接口定义
web/                 React 前端
scripts/             端到端脚本
docs/                数据库、缓存和功能设计文档
```

业务模块按 `handler`、`service`、`repository` 分层。主键使用雪花 ID，时间统一存储为 UTC；表结构通过迁移管理。

- [接口定义](api/openapi.yaml)
- [前端说明](web/README.md)
- [数据库设计](docs/GoPulse%20数据库设计.md)
- [Redis Key 设计](docs/GoPulse%20Redis%20Key%20设计.md)
- [提交约定](COMMIT_CONVENTION.md)
