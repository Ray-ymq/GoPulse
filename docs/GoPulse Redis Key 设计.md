# GoPulse Redis Key 设计（基线功能）

> Redis 8.2，基线使用单实例。

## Key 总览

基线保留 7 类 Key。session 保存登录状态；限流计数限制注册与登录频率；Feed 收件箱、其就绪标记和热榜结果保存可从 MySQL 重建的缓存；锁协调重建过程。

| Key | 类型 | 类别 | 内容 | TTL |
|---|---|---|---|---|
| `session:{userId}:{jti}` | String | 状态 | 登录态白名单，值为 `1` | 到 Token 的 `exp`，不续期 |
| `ratelimit:auth:*` | String | 计数 | 注册与登录的窗口计数，见第 2 节 | 窗口长度，首次计数时设置 |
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
