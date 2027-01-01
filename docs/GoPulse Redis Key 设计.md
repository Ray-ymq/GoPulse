# GoPulse Redis Key 设计（基线功能）

> Redis 8.2，基线使用单实例。

## Key 总览

基线保留 7 类 Key；内容扩展增加媒体上传限流。session 保存登录状态；限流计数限制注册、登录与图片上传频率；Feed 收件箱、其就绪标记和热榜结果保存可从 MySQL 重建的缓存；锁协调重建过程。

| Key | 类型 | 类别 | 内容 | TTL |
|---|---|---|---|---|
| `session:{userId}:{jti}` | String | 状态 | 登录态白名单，值为 `1` | 到 Token 的 `exp`，不续期 |
| `ratelimit:auth:*` | String | 计数 | 注册与登录的窗口计数，见第 2 节 | 窗口长度，首次计数时设置 |
| `ratelimit:media:upload:*` | String | 计数 | 图片上传的 IP 与用户窗口计数，见第 7 节 | `media.upload.window`，首次计数时设置 |
| `feed:{userId}` | ZSet | 缓存 | 最多 500 条候选；member 为 20 位补零帖子 ID，score 为发布时间毫秒 | 最后一次成功扇出或重建发布后 7 天 |
| `feed:ready:{userId}` | String | 标记 | 值为 `1`，表示收件箱已完成一次重建或确认空 | 成功重建发布后固定 7 天；扇出与读取均不续期 |
| `feed:lock:{userId}` | String | 锁 | Feed 重建的随机 owner token | 10 秒 |
| `hot:post:rank` | ZSet | 缓存 | 最近 24 小时帖子的热榜 Top100；member 为 20 位补零帖子 ID，score 为热度 | 成功发布后 30 分钟；读取不续期 |
| `hot:post:rank:ready` | String | 标记 | 值为 `1`，表示热榜快照有效（包括空榜单） | 与榜单同一次发布设置 30 分钟 |

Key 中的花括号表示占位符，实际 Key 不保留花括号。ID 使用十进制字符串，ZSet member 补零到 20 位，使字典序与 ID 数值序一致。

## 1. session — 登录状态

- `userId` 标识用户，`jti` 标识本次 Token；同一用户的不同 Token 对应不同 Key。
- Key 存在表示该 Token 仍在登录白名单内；登出后删除对应 Key。
- TTL 绑定 Token 的绝对过期时间，不因请求访问而延长。
- 该 Key 是不可重建状态，缺失即登录失效；不能凭有效 JWT 恢复白名单。

## 2. ratelimit:auth — 注册与登录限流计数

| Key | 类型 | 内容 | TTL |
|---|---|---|---|
| `ratelimit:auth:register:ip:{ip}` | String | 该来源 IP 在窗口内的注册请求计数 | 窗口长度，首次计数时设置 |
| `ratelimit:auth:login:ip:{ip}` | String | 该来源 IP 在窗口内的登录请求计数 | 同上 |
| `ratelimit:auth:login:username:{username}` | String | 该用户名在窗口内的登录请求计数，不与 IP 组合 | 同上 |

- 值为十进制计数，计数与放行判断由同一个 Lua 脚本原子完成：`INCR` 后仅在结果为 `1` 时执行 `PEXPIRE`，因此窗口从该 Key 首次计数时开始，后续请求不延长 TTL。
- 默认窗口 1 分钟（`auth.rate_limit.window`）。同一 IP 每分钟最多通过 5 次注册、30 次登录；同一用户名每分钟最多通过 10 次登录。不同维度依次检查，后续维度失败不回滚已完成的计数。
- 计数在进入业务处理前完成，包含随后因参数错误或认证失败被拒绝的请求；登录成功不清零计数。
- 超限时返回 `429`，`Retry-After` 取该维度 Key 的剩余 TTL，向上取整到秒。
- `username` 使用处理后（去首尾空白并转小写）的值，因此大小写与空白变体共用同一计数；不存在的用户名采用相同规则。
- 该 Key 是可重建的计数状态，丢失只会在当前窗口内放行更多请求，不影响登录态。
- 多实例共享同一 Redis 计数，并发请求不会突破每个维度的窗口配额。

## 3. feed — 关注流候选

- member 为补零帖子 ID，score 为 `posts.created_at` 对应的 Unix 毫秒时间戳；同分时按 member 排序。
- 帖子创建时间对应其雪花 ID 中的时间，保证按帖子 ID 取候选与 `(score, member)` 排序一致。
- 每个收件箱最多 500 条，按 `(score, member)` 倒序表示候选顺序。候选不代表最终可见结果，可见性以 MySQL 中的帖子状态和当前关注关系为准。
- `feed` 的 7 天 TTL 是整键空闲过期时间：每次成功扇出或重建发布都会重置；候选读取不续期。它不表示单篇帖子保留 7 天，过滤后可见帖子可能少于 500 条。
- 扇出由 `post_created` 消费者执行：`ZADD` 写入候选、裁剪到 500 条、设置 `feed` 的 7 天 TTL。扇出不创建、不修改、不续期 `feed:ready`。
- 重建由读取路径在 `feed:ready` 不存在时触发（即使 `feed` 仍存在也要重建）。获取锁脚本先确认收件箱未就绪，再原子获取 `feed:lock` 并删除旧 `feed`，避免旧的无效候选挤掉快照中的历史帖子。随后按当前关注关系与正常帖子取最新 500 条，通过校验锁 token 的 Lua 脚本合并快照与获取锁后的并发扇出、裁剪到 500 条、设置 `feed` 与 `feed:ready` 的 7 天 TTL，并删除锁。
- 快照为空且合并后仍为空时删除 `feed`，只设置 `feed:ready`。`feed:ready` 存在而 `feed` 不存在表示空收件箱；在标记有效期内空收件箱不需要重复查 MySQL。
- `feed:ready` 的 7 天 TTL 表示一次重建结果的有效期，只由重建发布设置；扇出不会延长它，因此失效失败后持续发帖也不会推迟重新重建的时间。标记到期后即使 `feed` 仍被扇出续期，也必须按未就绪处理并重建。
- 关注或取关成功后，对关注者执行失效脚本：原子删除 `feed`、`feed:ready`、`feed:lock`。删除锁是为了让正在进行、基于失效前快照的旧重建在发布时因 token 不匹配而失败。失效是提交后的 best-effort 缓存维护，失败不回滚业务事务。
- 读取时按 `(published_at_ms, post_id)` 双键游标扫描候选，再以 MySQL 当前关注关系、`posts.status = 0` 和作者行存在性过滤；读取不修改候选，也不刷新任何 TTL。
- Redis 丢失可重建缓存、就绪标记与锁，不影响 MySQL 中的业务数据，首次读取会重新重建。
- 脚本在单 Redis 实例内对多个 Feed Key 原子执行；未来切到 Redis Cluster 时需要重新设计 key slot。

## 4. feed:lock — 收件箱重建锁

- 锁值是每次重建独有的随机 owner token，用于标识拥有发布资格的构建者。
- 获取锁脚本只在 `feed:ready` 不存在且没有其他构建者持锁时获取锁并删除旧候选；收件箱已就绪或锁被占用时不修改候选。
- TTL 为 10 秒。过期或被撤销后，原构建者失去发布资格；锁本身不保存关注关系或帖子数据。
- 重建发布脚本在写入前比较锁值；不匹配时不写 `feed`、`feed:ready`，也不删除现有锁。发布成功时在同一脚本内删除锁。

## 5. hot:post:rank — 热榜结果

- member 为 20 位补零帖子 ID；score 为互动计数和帖龄计算出的热度。
- `score = (like_weight*like_count + comment_weight*comment_count + collect_weight*collect_count) / (帖龄小时 + smoothing_hours)^exponent`，默认权重 1/3/2、平滑项 2 小时、指数 1.2，权重、平滑项和指数可配置。
- 榜单包含计算时最近 24 小时内正常帖子（`posts.status = 0` 且作者行存在，不按作者禁用状态过滤）的 Top100，每 5 分钟刷新；成功发布后 TTL 为 30 分钟，读取不续期。
- 互动计数取自 `posts`，包含取消互动后的净效果；不需要互动事件历史或小时桶。读取时按 MySQL 当前可见性过滤候选，不返回已删除或作者行缺失的帖子。
- 空 ZSet 无法在 Redis 中保存，因此增加 `hot:post:rank:ready`：快照为空时删除正式榜单、仅设置就绪标记；就绪标记存在且正式榜单不存在表示有效空榜单，读取返回空列表且不重复回源。
- 定时 worker（默认每 5 分钟）与读取 miss 共用 `hot:post:rank:lock`。定时任务无条件获取锁后构建并发布；读取在就绪标记缺失时尝试获取锁，若就绪标记存在则直接读取快照，若锁被占用或构建失败则按读取预算直接查询 MySQL 返回当前 Top 结果，不写缓存。
- 构建先写入仅属于本次构建的 `hot:post:rank:tmp:{ownerToken}`（最多 100 条，TTL 30 分钟），再由发布脚本校验锁 token 和本次快照的预期条目数。校验通过后，脚本整体替换正式榜单，设置 `hot:post:rank` 与 `hot:post:rank:ready` 的 30 分钟 TTL，并删除锁。token 不匹配或临时榜单条目数不符时，脚本不修改正式榜单、就绪标记或锁，临时 Key 由构建者清理或 TTL 回收。只有预期条目数为零时才发布空快照；非空快照的临时榜单缺失或过期时不发布。
- 读取在本次请求总期限内使用 Lua 脚本原子判断就绪标记并读取榜单，随后按候选 ID 批量回查 MySQL 可见性并拼装响应；读取命中不修改榜单、不刷新 TTL。Redis 错误直接返回 `503`，不直接回源 MySQL；仅就绪标记缺失的 miss 会触发回源构建。
- Redis 丢失榜单、就绪标记与锁不影响 MySQL 业务数据，下一次读取或 worker 立即尝试重建。脚本在单 Redis 实例内对多个热榜 Key 原子执行；未来切到 Redis Cluster 时需要重新设计 key slot。

热榜类包含以下辅助 Key：

| Key | 类型 | 内容 | TTL |
|---|---|---|---|
| `hot:post:rank:lock` | String | 计算锁的随机 owner token，定时任务和读取 miss 回源共用 | 10 秒 |
| `hot:post:rank:tmp:{ownerToken}` | ZSet | 一次构建独占的临时榜单；发布时 RENAME 替换正式榜单，或失败后清理/过期 | 30 分钟 |
| `hot:post:rank:ready` | String | 值为 `1`，表示当前榜单快照有效（可为空榜单） | 与榜单同一次发布设置 30 分钟；读取不续期 |


## 6. 账号扩展 Key（迁移后的验证码、OAuth 与扫码）

| Key | 类型 | 内容 | TTL |
|---|---|---|---|
| `email:code:{scene}:{emailDigest}` | Hash | `code_hmac`、`attempts`、`user_id`、`auth_version`、`task_id` | 验证码有效期，默认 10 分钟 |
| `email:issued:{taskId}` | String | `pending:{snapshotHash}` 表示待签发；`issued` 表示已签发，消费后仍保留 | 待签发时使用验证码有效期；首次签发时对齐验证码过期时间，重试不续期 |
| `email:cooldown:{scene}:{emailDigest}` | String | 值为 `1`，同场景邮箱重发冷却 | `resend_interval`，默认 60 秒 |
| `oauth:state:{stateHash}` | String | AES-GCM 加密的 OAuth 状态：提供方、模式、PKCE verifier、nonce、Cookie 摘要、绑定用户/版本 | `state_ttl`，默认 10 分钟；回调单次消费 |
| `oauth:exchange:{codeHash}` | String | 一次性兑换凭证对应的用户 ID、版本、提供方与浏览器 Cookie 摘要 JSON | `exchange_ttl`，默认 60 秒；校验 Cookie 后兑换即删 |
| `qr:login:{qrId}` | Hash | `status`、扫描/轮询凭证摘要、扫码用户 ID/版本、发起设备摘要 | `qr.ttl`，默认 2 分钟；确认消费或取消即删 |

- 场景为 `login`、`password_reset`、`email_bind`、`account_delete`；验证码为 6 位随机数字，只存 HMAC 摘要，失败达到 5 次删除，校验成功原子删除。新验证码替换同场景同邮箱旧值并重置失败次数。
- 同一邮件任务的重试不重新签发验证码，也不重置失败次数、账号版本或过期时间。签发标记与验证码密文摘要绑定；验证码已消费、被替换、失败次数超限或签发标记丢失时，旧任务不能恢复验证码。
- `emailDigest` 与验证码 HMAC 使用 `auth.email.secret` 经 HKDF 域分离派生的密钥；OAuth 状态加密和状态/Cookie 摘要使用 `auth.jwt_secret` 派生密钥。原文邮箱、原文验证码、PKCE verifier 不以明文出现在 Key 或值中。
- OAuth state 使用 Lua 原子 GETDEL，回调同时校验 state 与 HttpOnly Cookie。一次性兑换码绑定同一 Cookie，兑换时在 Lua 内校验摘要并删除凭证。Cookie 保留至兑换成功，其有效期覆盖 state 与兑换凭证的有效期。扫码票据只保存 `scan_token`/`poll_token` 的 SHA-256 摘要，二维码 fragment 携带扫描凭证，轮询凭证只返回创建者。
- 新增固定窗口限流 Key 复用 `auth.rate_limit.window` 的 Lua 计数规则（首次 `PEXPIRE`、不续期、超限读取剩余 TTL 写 `Retry-After`）：
  - `ratelimit:auth:email-code:{scene}:ip:{ip}` 与 `...:email:{emailDigest}`（默认 10 / 3 次每分钟）
  - `ratelimit:auth:email-code-verify:{scene}:ip:{ip}` 与 `...:email:{emailDigest}`（默认 30 / 10 次每分钟）
  - `ratelimit:auth:oauth:start:ip:{ip}`、`oauth:callback:ip:{ip}`、`oauth:exchange:ip:{ip}`（默认 30 / 60 / 60）
  - `ratelimit:auth:qr:create:ip:{ip}`、`qr:poll:ip:{ip}`、`qr:confirm:ip:{ip}`（默认 10 / 120 / 60）
- `session:{userId}:{jti}` 结构不变；密码重置、邮箱绑定/变更与注销通过 `users.auth_version` 与 JWT `ver` 使旧 session 失效，不依赖删除所有 session Key。旧 Key 可保留到自然过期但无法通过鉴权。
- Redis 丢失验证码、OAuth/扫码票据只会让对应请求失效并需要重新发起；任务与账号注销事实保存在 MySQL 中，不能由 Redis 恢复或否定。

## 7. 媒体上传限流

图片字节、元数据、关联状态与清理进度都保存在本地文件和 MySQL 中，Redis 不保存图片状态，只承担上传固定窗口限流。

| Key | 类型 | 内容 | TTL |
|---|---|---|---|
| `ratelimit:media:upload:ip:{ip}` | String | 来源 IP 在窗口内的图片上传计数 | `media.upload.window`，首次计数时设置 |
| `ratelimit:media:upload:user:{userId}` | String | 已鉴权用户在窗口内的图片上传计数 | 同上 |

- 两个维度都复用现有固定窗口 Lua 计数规则；IP 维度在读取请求体与鉴权前检查，随后建立上传超时上下文与连接读写截止时间；用户维度在鉴权后、图片处理前检查。
- 超限返回 `429` 与 `Retry-After`；Redis 不可用返回 `503`，不得跳过限流。
- 限流计数可从零重建；Redis 丢失不会改变已上传图片、帖子关联或待清理文件，也不保存上传截止时间或图片可见性状态。

## 8. 关系扩展

拉黑、屏蔽、好友分组与好友申请全部以 MySQL 为准，不新增 Redis Key，也不缓存关系状态：

- 拉黑与屏蔽过滤在每次读取时查询 MySQL（或通过读取 SQL 中的 `NOT EXISTS` 条件），因此拉黑/解除拉黑、屏蔽/解除屏蔽立即生效，不依赖缓存失效。
- 拉黑会解除双方关注，提交成功后复用关注关系的 Feed 失效逻辑清理双方 `feed:{userId}`、`feed:ready:{userId}`、`feed:lock:{userId}`；接受好友申请补齐双向关注时同样失效双方 Feed。
- 屏蔽不改变关注关系，也不失效 Feed 候选；Feed 补全、全局帖子列表、热榜补全、评论列表与通知查询在读取时过滤被屏蔽作者，旧候选无需清理。
- 账号注销清理沿用原有 Feed 失效规则，不新增关系扩展缓存 Key。

## 9. 互动扩展

评论点赞、楼中楼回复与评论区关系标识全部以 MySQL 为准，不新增 Redis Key，也不缓存评论计数或关系状态：

- `comments.like_count`、`comments.reply_count`、`posts.comment_count` 直接读取 MySQL 维护的冗余计数，不引入计数缓存或异步回写。
- 评论区 `relation`（互关、好友状态与分组）在读取时按当前页作者 ID 批量查询 MySQL；关系变更继续通过 `invalidateRelationQueries` 失效前端评论与回复查询缓存。
- 通知新增 `comment_reply_created` 与 `comment_like_created` 两类事件只扩展现有通知队列绑定，不新建 Redis Key 或 RabbitMQ 队列。

## 10. 发现扩展

搜索限流、搜索词去重、热搜词快照与推荐 Feed 快照均使用 Redis；热搜词与推荐快照都是可重建缓存，MySQL 中的 `search_term_buckets`、帖子/用户/关系/互动表是权威数据。两类快照沿用热榜的“MySQL 快照 + ZSet + 就绪标记 + 构建锁 + 临时 Key + 原子发布 + 读 miss 回源/降级”模式，不新增 RabbitMQ 拓扑。

| Key | 类型 | 内容 | TTL |
|---|---|---|---|
| `ratelimit:search:ip:{ip}` | String | 来源 IP 在窗口内的搜索请求计数 | `search.rate_limit.window`，默认 1 分钟，首次计数时设置 |
| `search:term:dedupe:{scope}:{keywordHash}` | String | 值为 `1`，同一主体+关键词在去重窗口内已计数的标记 | `search.term_dedupe_ttl`，默认 10 分钟 |
| `hot:search:rank` | ZSet | 最近 24 小时热搜词 Top100；member 为规范化小写关键词，score 为窗口内搜索次数 | 成功发布后 `search.hot.rank_ttl`，默认 30 分钟；读取不续期 |
| `hot:search:rank:ready` | String | 值为 `1`，表示热搜词快照有效（包括空榜单） | 与榜单同一次发布设置 30 分钟 |
| `hot:search:rank:lock` | String | 热搜词构建锁随机 owner token | `search.hot.materialize.lock_ttl`，默认 10 秒 |
| `hot:search:rank:tmp:{token}` | ZSet | 一次热搜词构建独占的临时榜单；发布时 RENAME 替换正式榜单 | 30 分钟 |
| `discover:post:rank` | ZSet | 推荐候选 Top500；member 为 20 位补零帖子 ID，score 为整数推荐分 | 成功发布后 `discover.rank_ttl`，默认 30 分钟；读取不续期 |
| `discover:post:rank:ready` | String | 值为 `1`，表示推荐快照有效（包括空榜单） | 与榜单同一次发布设置 30 分钟 |
| `discover:post:rank:lock` | String | 推荐构建锁随机 owner token | `discover.materialize.lock_ttl`，默认 10 秒 |
| `discover:post:rank:tmp:{token}` | ZSet | 一次推荐构建独占的临时榜单；发布时 RENAME 替换正式榜单 | 30 分钟 |

- 搜索限流复用 `auth.RateLimiter` 的固定窗口 Lua 脚本：`INCR` 后仅首次 `PEXPIRE`，不续期；超限返回 `429` 与 `Retry-After`，Redis 不可用返回 `503`，不得跳过限流。计数包含随后因参数错误被拒绝的请求。
- 搜索词去重：已登录且可选鉴权成功的请求 scope 为 `user:{userId}`，匿名或凭据无效的请求 scope 为 `ip:{clientIP}`（与限流相同方式规范化 IP）；`keywordHash` 为规范化小写关键词的 SHA-256 十六进制摘要，Key 不保存关键词原文。通过 `SET NX PX` 原子抢占，成功后才会把计数 upsert 到 MySQL `search_term_buckets`。去重或计数失败只记日志，不影响搜索响应；Key 丢失最多导致同一窗口内多计一次。
- 热搜词快照：构建器在窗口 `[H-(window-1h), H]`（`H` 为当前 UTC 小时桶）查询 Top100，校验后写临时 Key 并发布。读取脚本原子判断 `ready` 并 `ZREVRANGE`；就绪标记存在但榜单不存在表示有效空榜单。读取命中后在内存中按 `(search_count DESC, keyword ASC)` 排序并截取前 `limit` 条，弥补 ZSet 同分按 member 字典序排列的差异；非法 member/score 跳过并记日志。
- 推荐快照：候选为最近 72 小时内正常帖子按热榜公式缩放为整数分（`min(round(原始分×1000), 2^53-1)`），按作者保留最多 2 条后取全局 Top500。读取时按 `(score DESC, post_id DESC)` 扫描快照，分批从 MySQL 补全并应用本人、已关注作者、已点赞/收藏、拉黑/屏蔽过滤；被过滤候选不产生游标。快照只保存 ID 与整数分数，正文、计数与图片始终读取 MySQL 当前行。
- 读 miss 状态机（两类快照一致）：`ReadSnapshot` 命中直接返回；未命中时 `AcquireMissLock`，返回“已就绪”则复查读取，锁被占用或取得锁后构建失败/未发布时释放锁并直接查询 MySQL 返回当前结果（不写缓存）；构建成功直接使用本次候选。Redis 读取或脚本错误直接返回 `503`，不直接回源 MySQL。整个读取受 `search.hot.read.timeout` / `discover.read.timeout`（默认 10 秒）限制，单次构建受 `materialize.timeout`（默认 5 秒）限制。
- 发布脚本校验锁 token 与临时榜单 `ZCARD` 等于预期条目数：非空时 `RENAME` 临时榜单并设置榜单与就绪标记 TTL；空快照删除正式榜单、仅设置就绪标记；token 不匹配或条目数不符时不修改正式榜单、就绪标记或锁，临时 Key 由构建者清理或等待 TTL。定时 worker（`hot-search-materializer`、`discover-materializer`）默认每 5 分钟无条件 `SET NX PX` 抢刷新锁，失败时按 token 校验脚本释放锁。热搜词 worker 在同一轮中还会按批删除 `bucket_start < 当前小时 - search.hot.retention` 的过期小时桶，单批最多 1000 行。
- Redis 丢失以上 Key 不影响 MySQL 业务数据：热搜词由小时桶重建，推荐候选由帖子与互动计数重建，限流与去重窗口重置；首次读取或 worker 下一轮会重新物化。脚本假设单 Redis 实例，未来切到 Redis Cluster 前需要重新设计多 Key 脚本的 key slot。
