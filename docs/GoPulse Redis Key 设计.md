# GoPulse Redis Key 设计（基线功能）

> Redis 8.2，基线使用单实例。

## Key 总览

基线保留 5 类 Key。session 保存登录状态；限流计数限制注册与登录频率；Feed 和热榜保存可从 MySQL 重建的结果；锁协调重建过程。

| Key | 类型 | 类别 | 内容 | TTL |
|---|---|---|---|---|
| `session:{userId}:{jti}` | String | 状态 | 登录态白名单，值为 `1` | 到 Token 的 `exp`，不续期 |
| `ratelimit:auth:*` | String | 计数 | 注册与登录的窗口计数，见第 2 节 | 窗口长度，首次计数时设置 |
| `feed:{userId}` | ZSet | 缓存 | 最多 500 条候选；member 为 20 位补零帖子 ID，score 为发布时间毫秒 | 7 天，成功推送或重建时设置 |
| `feed:lock:{userId}` | String | 锁 | Feed 重建的随机 owner token | 10 秒 |
| `hot:post:rank` | ZSet | 缓存 | 最近 24 小时帖子的热榜 Top100 | 30 分钟 |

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
- 7 天 TTL 是整键空闲过期时间，不表示单篇帖子保留 7 天。过滤后可见帖子可能少于 500 条。

## 4. feed:lock — 收件箱重建锁

- 锁值是每次重建独有的随机 owner token，用于标识拥有发布资格的构建者。
- TTL 为 10 秒。过期或被撤销后，原构建者失去发布资格；锁本身不保存关注关系或帖子数据。

## 5. hot:post:rank — 热榜结果

- member 为 20 位补零帖子 ID；score 为互动计数和帖龄计算出的热度。
- `score = (like_count + 3*comment_count + 2*collect_count) / (帖龄小时 + 2)^1.2`，权重、平滑项和指数可配置。
- 榜单包含计算时最近 24 小时内正常帖子的 Top100，每 5 分钟刷新，TTL 为 30 分钟。
- 互动计数取自 `posts`，包含取消互动后的净效果；不需要互动事件历史或小时桶。

热榜类包含两个辅助 Key：

| Key | 类型 | 内容 | TTL |
|---|---|---|---|
| `hot:post:rank:lock` | String | 计算锁的随机 owner token，定时任务和缓存 miss 重建共用 | 10 秒 |
| `hot:post:rank:tmp:{ownerToken}` | ZSet | 一次构建独占的临时榜单；替换正式榜单后由正式 Key 继承其 TTL | 30 分钟 |
