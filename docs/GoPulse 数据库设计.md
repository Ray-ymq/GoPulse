# GoPulse 数据库设计（基线功能）

> MySQL 8.4，存储引擎 InnoDB，字符集 utf8mb4。

## 表总览

当前迁移共 18 张表：业务表、1 张事务发件箱表以及扩展表。账号扩展新增 `user_oauth_identities` 与 `email_tasks`，并为 `users` 增加邮箱、登录态版本和注销字段；内容扩展新增 `post_images`，并为 `posts` 增加编辑时间；关系扩展新增 `user_blocks`、`user_mutes`、`friend_groups`、`friend_group_members` 与 `friend_requests`；互动扩展新增 `comment_likes`，并为 `comments` 增加楼层、回复与点赞计数字段，为 `notifications` 增加 `root_id`；发现扩展新增 `search_term_buckets`。各表 `id` 均为业务生成的 `BIGINT UNSIGNED` 雪花 ID，不使用自增；时间字段统一保存 UTC 时间。关联字段不建立外键。

| 表名 | 作用 |
|---|---|
| `users` | 用户账号与资料 |
| `posts` | 帖子与互动计数 |
| `follows` | 有效关注关系 |
| `post_likes` | 有效点赞关系 |
| `post_collects` | 有效收藏关系 |
| `comments` | 一级评论与楼中楼回复，含回复数与点赞计数 |
| `comment_likes` | 有效评论点赞关系 |
| `notifications` | 通知明细与已读状态（含楼层定位 `root_id`） |
| `outbox_events` | 待投递和已投递的业务事件 |
| `user_oauth_identities` | 第三方登录身份，不保存提供方令牌 |
| `email_tasks` | 邮箱验证码投递任务 |
| `post_images` | 帖子图片关联、待关联草稿与待清理文件 |
| `user_blocks` | 拉黑关系（单向记录，效果双向） |
| `user_mutes` | 屏蔽关系（单向隐藏内容与通知） |
| `friend_groups` | 好友分组 |
| `friend_group_members` | 好友与分组归属，每个好友最多属于一个分组 |
| `friend_requests` | 好友申请及处理状态 |
| `search_term_buckets` | 搜索词小时桶计数 |

## 1. users — 用户

```sql
CREATE TABLE users (
  id            BIGINT UNSIGNED NOT NULL COMMENT '用户ID（雪花ID）',
  username      VARCHAR(32)     NOT NULL COMMENT '登录名，唯一',
  password_hash VARCHAR(100)    NOT NULL COMMENT 'bcrypt 哈希，永不存明文',
  nickname      VARCHAR(32)     NOT NULL COMMENT '昵称，展示用',
  avatar_url    VARCHAR(255)    NOT NULL DEFAULT '' COMMENT '头像地址',
  bio           VARCHAR(255)    NOT NULL DEFAULT '' COMMENT '个人简介',
  status        TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0 正常 1 禁用',
  created_at    DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at    DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3)
                                ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_username (username)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='用户表';
```

- `username` 是唯一登录名，`uk_username` 防止重名；`nickname` 是可重复的展示昵称。
- `password_hash` 保存 bcrypt 哈希；`avatar_url` 和 `bio` 保存展示资料。
- `status`：0 正常，1 禁用；该字段不是删除标记，基线没有注销状态。

## 2. posts — 帖子

```sql
CREATE TABLE posts (
  id            BIGINT UNSIGNED NOT NULL COMMENT '帖子ID',
  user_id       BIGINT UNSIGNED NOT NULL COMMENT '作者ID',
  content       VARCHAR(2000)   NOT NULL DEFAULT '' COMMENT '正文',
  like_count    INT UNSIGNED    NOT NULL DEFAULT 0 COMMENT '点赞数（冗余）',
  comment_count INT UNSIGNED    NOT NULL DEFAULT 0 COMMENT '评论数（冗余）',
  collect_count INT UNSIGNED    NOT NULL DEFAULT 0 COMMENT '收藏数（冗余）',
  status        TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0 正常 1 已删除',
  created_at    DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at    DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3)
                                ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_user (user_id, id) COMMENT '某人的帖子列表',
  KEY idx_created (created_at) COMMENT '热榜按时间窗口取数'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='帖子表';
```

- `user_id` 关联作者 `users.id`；`content` 保存纯文本正文。
- `like_count`、`comment_count`、`collect_count` 是当前有效互动的冗余计数，也是互动计数的权威来源。
- `status`：0 正常，1 已删除；帖子保留原记录，读取列表只展示正常帖子。
- `created_at` 保存帖子雪花 ID 对应的 UTC 毫秒时间；`updated_at` 随行更新，计数变化也会更新它，不能将其解释为仅有正文编辑时变化。迁移 000003 增加的 `edited_at` 只在正文或图片实际变化时更新，从未编辑为 `NULL`。
- `idx_user(user_id, id)` 支撑作者帖子列表；`idx_created(created_at)` 支撑热榜时间窗口筛选。

## 3. follows — 关注关系

```sql
CREATE TABLE follows (
  id          BIGINT UNSIGNED NOT NULL,
  follower_id BIGINT UNSIGNED NOT NULL COMMENT '关注者（粉丝）ID',
  followee_id BIGINT UNSIGNED NOT NULL COMMENT '被关注者ID',
  created_at  DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_pair (follower_id, followee_id) COMMENT '防重复关注 / 存在性判断',
  KEY idx_follower (follower_id, id) COMMENT '关注列表，按关系ID倒序分页',
  KEY idx_followee (followee_id, id) COMMENT '粉丝列表 / 发帖扇出分页'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='关注关系表';
```

- `follower_id` 关联关注者，`followee_id` 关联被关注者，均对应 `users.id`。
- 一行表示一条有效关注；取消关注物理删除，重新关注建立新记录。
- `uk_pair` 保证同一关注关系唯一，并支撑关系存在性判断和当前关注集合查询。
- `idx_follower(follower_id, id)` 支撑关注列表；`idx_followee(followee_id, id)` 支撑粉丝列表和扇出分页。两种列表均可按关系 ID 倒序翻页。

## 4. post_likes — 点赞记录

```sql
CREATE TABLE post_likes (
  id         BIGINT UNSIGNED NOT NULL,
  user_id    BIGINT UNSIGNED NOT NULL COMMENT '点赞人',
  post_id    BIGINT UNSIGNED NOT NULL COMMENT '帖子ID',
  created_at DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_user_post (user_id, post_id) COMMENT '同一人只能赞一次',
  KEY idx_user (user_id, id) COMMENT '我赞过的帖子，按时间倒序分页',
  KEY idx_post (post_id) COMMENT '帖子的点赞列表'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='帖子点赞表';
```

- `user_id` 关联点赞者，`post_id` 关联帖子；一行表示一条有效点赞。
- 取消点赞物理删除，重新点赞建立新记录；`uk_user_post` 保证同一用户最多保留一条有效点赞关系。
- `idx_user(user_id, id)` 支撑用户点赞列表；`idx_post(post_id)` 支撑帖子的点赞人列表。

## 5. post_collects — 收藏记录

```sql
CREATE TABLE post_collects (
  id         BIGINT UNSIGNED NOT NULL,
  user_id    BIGINT UNSIGNED NOT NULL COMMENT '收藏人',
  post_id    BIGINT UNSIGNED NOT NULL COMMENT '帖子ID',
  created_at DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uk_user_post (user_id, post_id) COMMENT '同一人只能收藏一次',
  KEY idx_user (user_id, id) COMMENT '我的收藏，按时间倒序分页',
  KEY idx_post (post_id) COMMENT '帖子的收藏列表'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='帖子收藏表';
```

- `user_id` 关联收藏者，`post_id` 关联帖子；一行表示一条有效收藏。
- 取消收藏物理删除，重新收藏建立新记录；`uk_user_post` 保证同一用户最多保留一条有效收藏关系。
- `idx_user(user_id, id)` 支撑用户收藏列表；`idx_post(post_id)` 支撑帖子的收藏人列表。

## 6. comments — 评论

```sql
CREATE TABLE comments (
  id         BIGINT UNSIGNED NOT NULL,
  post_id    BIGINT UNSIGNED NOT NULL COMMENT '所属帖子',
  user_id    BIGINT UNSIGNED NOT NULL COMMENT '评论人',
  content    VARCHAR(1000)   NOT NULL COMMENT '评论内容',
  status     TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0 正常 1 已删除',
  created_at DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_post (post_id, id) COMMENT '帖子的评论列表',
  KEY idx_user (user_id, id) COMMENT '某人的评论列表'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='评论表';
```

- 基线 `post_id` 关联帖子，`user_id` 关联评论者；迁移 000005 增加 `root_id`、`parent_id`、`reply_to_user_id`、`like_count`、`reply_count` 与 `idx_post_root(post_id, root_id, id)`、`idx_root(root_id, id)`。一级评论 `root_id = 0`、`parent_id = 0`、`reply_to_user_id = 0`；回复的 `root_id` 指向所属一级评论，`parent_id` 指向直接父评论，`reply_to_user_id` 为直接父评论作者。`reply_count` 只在 `root_id = 0` 的一级评论上统计正常回复数，回复恒为 0；`like_count` 是评论点赞数的冗余计数。
- `status`：0 正常，1 已删除；删除后保留原记录，只有正常评论计入 `posts.comment_count`。评论/回复 ID 的毫秒时间写入 `created_at`，与按 ID 正序一致。
- `idx_post(post_id, id)` 支撑帖子评论列表；`idx_post_root` 支撑帖子一级评论列表；`idx_root` 支撑楼层回复列表；`idx_user(user_id, id)` 支撑用户评论列表。详见第 15 节。

## 7. notifications — 通知

```sql
CREATE TABLE notifications (
  id          BIGINT UNSIGNED NOT NULL COMMENT '复用通知类outbox事件ID，重投不变',
  receiver_id BIGINT UNSIGNED NOT NULL COMMENT '接收者ID（被赞/被评论/被关注的人）',
  actor_id    BIGINT UNSIGNED NOT NULL COMMENT '触发者ID',
  type        TINYINT UNSIGNED NOT NULL COMMENT '1 点赞 2 评论 3 关注 4 回复评论 5 点赞评论',
  post_id     BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '相关帖子，可为 0',
  comment_id  BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '相关评论，可为 0',
  root_id     BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '相关评论所属一级评论ID，0 表示无或本身为一级评论',
  is_read     TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0 未读 1 已读',
  created_at  DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_receiver_read (receiver_id, is_read, id) COMMENT '未读列表 / 未读数',
  KEY idx_receiver (receiver_id, id) COMMENT '全部通知，按时间倒序'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='通知表';
```

- `id` 复用通知类 outbox 事件 ID，同一事件重投沿用同一主键。基线每个通知事件只有一个接收者，主键即可作为去重约束。
- `receiver_id`、`actor_id` 分别关联接收者和触发者；`type`：1 帖子点赞，2 帖子评论，3 关注，4 回复评论，5 点赞评论。迁移 000005 增加 `root_id`：类型 4 为所属一级评论 ID，类型 5 在评论为回复时为所属一级评论 ID，一级评论点赞、帖子点赞与关注通知为 0。
- `post_id = 0` 表示没有关联帖子，`comment_id = 0` 表示没有关联评论，`root_id = 0` 表示无或本身为一级评论；0 是无关联的占位值。
- `is_read`：0 未读，1 已读；通知保留明细，不因取消点赞、取消关注或删除评论而撤回。
- 写入使用 `INSERT ... ON DUPLICATE KEY UPDATE id = id`：重复投递命中主键时不做任何修改，因此既不会产生重复行，也不会把已读改回未读、不会改写 `created_at`。
- `created_at` 保存事件创建时间；通知 ID 排序表示事件顺序，不表示异步通知实际入库顺序。
- `idx_receiver_read(receiver_id, is_read, id)` 支撑接收者未读筛选和计数；`idx_receiver(receiver_id, id)` 支撑全部通知倒序分页。

## 8. outbox_events — 事务发件箱

```sql
CREATE TABLE outbox_events (
  id         BIGINT UNSIGNED NOT NULL COMMENT '事件ID；作为MQ消息ID，通知类事件复用为通知ID',
  type       VARCHAR(32)     NOT NULL COMMENT 'post_created/like_created/comment_created/follow_created',
  payload    JSON            NOT NULL COMMENT '事件数据；所有ID以十进制字符串保存',
  status     TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0 待发送 1 已发送',
  created_at DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  sent_at    DATETIME(3)     NULL,
  PRIMARY KEY (id),
  KEY idx_status (status, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='事务发件箱';
```

- `id` 是稳定事件 ID，同时作为 MQ `message_id`；通知类事件还复用为 `notifications.id`。
- `type` 标识事件类型；`payload` 保存消费所需的稳定业务数据，ID 使用十进制字符串，`published_at_ms` 使用毫秒时间戳。
- `status`：0 待发送，1 已发送。已发送表示 RabbitMQ 已确认接收，不表示消费者已完成处理。
- `created_at` 是事件创建时间；`sent_at` 是收到投递确认后的发送完成时间，待发送记录为 NULL。
- `idx_status(status, id)` 支撑按事件 ID 获取待发送记录。已发送记录保留 7 天后物理清理，待发送记录不按时间清理。

| type | 含义 | payload 必需字段 |
|---|---|---|
| `post_created` | 帖子创建 | `post_id`、`actor_id`、`published_at_ms` |
| `like_created` | 对另一位用户的帖子新增点赞 | `post_id`、`actor_id`、`receiver_id` |
| `comment_created` | 对另一位用户的帖子新增一级评论 | `post_id`、`comment_id`、`actor_id`、`receiver_id` |
| `follow_created` | 新增关注 | `actor_id`（关注者）、`receiver_id`（被关注者） |
| `comment_reply_created` | 回复另一位用户的评论 | `post_id`、`comment_id`（新回复）、`root_id`、`parent_id`、`actor_id`、`receiver_id`（直接父评论作者） |
| `comment_like_created` | 对另一位用户的评论新增点赞 | `post_id`、`comment_id`、`root_id`（一级评论为 `"0"`）、`actor_id`、`receiver_id`（被点赞评论作者） |

### 事件写入时机与事务边界

业务行与事件行必须在同一个 `*sql.Tx` 内提交，任一语句失败都回滚；不能出现“业务行已写入但没有事件”或“事件已写入但业务行不存在”。事务内固定顺序为“业务行 → 计数行 → outbox 行 → 计数回读”，各模块保持同一顺序，避免交叉持锁。

| 操作 | 同一事务内的写入 | 事件 |
|---|---|---|
| 发帖 | `INSERT posts` → `INSERT outbox_events` | `post_created` |
| 首次关注 | 校验 `users` → `INSERT follows` → `INSERT outbox_events` | `follow_created` |
| 重复关注 | `INSERT follows` 触发 1062，确认目标关系存在后回滚 | 无 |
| 取关 | 单条 `DELETE follows`，不需要显式事务 | 无 |
| 首次点赞 | `INSERT post_likes` → `UPDATE posts.like_count+1` → `INSERT outbox_events` → `SELECT like_count ... FOR SHARE` | `like_created`（作者不是自己时） |
| 重复点赞 | `INSERT` 触发 1062 → `FOR SHARE` 确认关系存在 → 当前读校验目标可见性并读取 `like_count` → 回滚 | 无 |
| 取消点赞 | `DELETE post_likes` → 影响 1 行时 `UPDATE like_count-1` → `SELECT like_count ... FOR SHARE` | 无 |
| 首次收藏 | `INSERT post_collects` → `UPDATE posts.collect_count+1` → `SELECT collect_count ... FOR SHARE` | 无 |
| 重复收藏 | `INSERT` 触发 1062 → `FOR SHARE` 确认关系存在 → 当前读校验目标可见性并读取 `collect_count` → 回滚 | 无 |
| 取消收藏 | `DELETE post_collects` → 影响 1 行时 `UPDATE collect_count-1` → `SELECT collect_count ... FOR SHARE` | 无 |
| 发表评论 | `INSERT comments` → `UPDATE posts.comment_count+1` → `INSERT outbox_events` → `SELECT comment_count ... FOR SHARE` | `comment_created`（作者不是自己时） |

- 事件 ID 单独生成雪花 ID，不复用帖子 ID、关系 ID 或评论 ID；该 ID 之后作为 MQ `message_id` 与 `notifications.id`，必须唯一且重投不变。
- `payload` 中所有 ID 使用十进制字符串，不带前导零、不做 20 位补零；`published_at_ms` 是 JSON 数字，等于 `posts.created_at.UnixMilli()`，即帖子 ID 的毫秒时间；`like_created` 与 `comment_created` 不需要 `published_at_ms`。
- 写入时 `status = 0`、`sent_at = NULL`，`created_at` 与对应业务行的时间一致。
- 事件由 `internal/outbox` 统一序列化与写入，业务模块只构造类型与 payload，不手写 outbox SQL。
- `tx.Commit()` 返回错误时结果可能未知：数据库可能已提交，`Rollback()` 也无法撤销已提交的事务，不能据此认定业务行与事件未落库；接口对此返回 `503`。
- 重复关注依赖 `uk_pair`：捕获 1062 后，在原事务中使用当前读确认目标关系存在，再回滚事务并返回成功，不产生重复事件。目标关系不存在时保留写入错误（例如主键冲突），接口返回 `503`。
- 取关物理删除关系，基线没有 `follow_deleted` 事件类型，因此取关不写 outbox，已产生的通知也不撤回。

#### 互动计数维护

- `posts.like_count`、`comment_count`、`collect_count` 是互动计数的唯一权威来源：不引入 Redis 计数、分桶表或异步回写，关系行/评论行与计数在同一事务内修改。
- 增加方向附带 `status = 0` 条件：目标帖子在事务内被软删除时影响 0 行，整个事务回滚并返回 `404`，不产生“已点赞但帖子已删除”的关系行。
- 减少方向（取消点赞、取消收藏）只要求 `posts` 行存在，不校验 `status`：帖子被软删除后仍可取消，避免关系残留；语句附带 `like_count > 0` / `collect_count > 0` 守卫，避免 `INT UNSIGNED` 下溢报错。
- 重复点赞、重复收藏与删除未命中关系的分支没有计数更新，必须用 `FOR SHARE` 当前读读取计数（重复 `PUT` 还须 `JOIN users` 与 `p.status = 0` 再次校验目标可见性），不能依赖普通 `SELECT` 的一致性快照。
- 计数变化会触发 `posts.updated_at` 的 `ON UPDATE CURRENT_TIMESTAMP(3)`，因此点赞也会刷新 `updated_at`；客户端不能把 `updated_at` 解释为“正文被编辑”。
- 人工改库导致计数与关系不一致时不做校正任务；守卫使下溢不写入，残留偏差接受，后续由数据修复脚本处理。

#### 互动事件约定

| type | 触发时机 | payload |
|---|---|---|
| `like_created` | 对**另一位用户**的帖子新增点赞 | `post_id`、`actor_id`、`receiver_id` |
| `comment_created` | 对**另一位用户**的帖子新增评论 | `post_id`、`comment_id`、`actor_id`、`receiver_id` |

- `receiver_id` 是帖子作者，`actor_id` 是互动发起人；两者相等时不写事件，因为通知没有接收对象。
- 点赞自己的帖子、评论自己的帖子允许，但不写事件；收藏没有对应事件类型，收藏与取消收藏都不写 outbox。
- 取消点赞不写事件（基线没有 `like_deleted`），已产生的通知不撤回；重新点赞视为新关系，写新事件与新通知。

## 9. 事件投递与通知消费

```text
outbox_events (status = 0)
   ↓ relay：SELECT ... WHERE status = 0 ORDER BY id LIMIT relay.batch_size
exchange gopulse.events (topic, durable)
   ↓ routing key = follow_created / like_created / comment_created
queue gopulse.notifications (durable, 带死信参数)
   ↓ 正向 confirm 且未被退回 → UPDATE outbox_events SET status = 1, sent_at = ?
consumer：INSERT notifications ... ON DUPLICATE KEY UPDATE id = id
   ↓ 无法解析 / payload 非法
queue gopulse.notifications.dlq
```

| 环节 | 关键行为 |
|---|---|
| relay 取数 | 只取 `status = 0`，按 `id` 升序，走 `idx_status(status, id)`；每批最多 `relay.batch_size` 条 |
| relay 标记 | 仅当本批消息收到正向 publisher confirm 且未被 `basic.return` 退回时，才把对应 ID 更新为 `status = 1` 并写入 `sent_at` |
| 退回处理 | 被退回的事件保持 `status = 0`，下一轮重新投递；无法与批次对应时整批不标记 |
| 消费写入 | 以事件 ID 为主键幂等插入，重复投递不改变已有行 |
| 失败处理 | 暂时错误 nack 后重新入队并指数退避；不可重试的错误 reject 进死信队列 |

- 通知队列绑定五类通知事件：`follow_created` → `notifications.type = 3`，`like_created` → `1`（写 `post_id`），`comment_created` → `2`（写 `post_id` 与 `comment_id`，`root_id = 0`），`comment_reply_created` → `4`（写 `post_id`、`comment_id`、`root_id`），`comment_like_created` → `5`（写 `post_id`、`comment_id`、`root_id`）。绑定可增量声明，已有队列不需要删除重建。
- 四类事件的 `mandatory` 均为 `true`（无绑定或队列缺失时消息被退回，不标记已发送）；`post_created` 绑定 Feed 队列，其余三类绑定通知队列。因此运行中删除对应队列绑定不会丢失事件，恢复绑定后会自动补投；缺失绑定期间待发送事件会占用 relay 队头。
- 消费端兜底：`actor_id == receiver_id` 的事件直接 ack，不写通知；正常链路不会产生这类事件。
- 投递是**至少一次**语义：标记前进程崩溃会导致重发，`status = 1` 只表示 RabbitMQ 已确认接收，不表示消费者已处理完成。幂等由 `notifications` 的主键保证。
- 消费端在一次订阅内按 `notification.consumer.prefetch` 限制未确认消息数；订阅因连接或 channel 关闭而失效时不确认旧投递，由 broker 重新投递。
- RabbitMQ 不可用时互动与关注接口仍返回成功，事件留在 `outbox_events` 等待投递，恢复后自动补投，不需要重启服务。
- 发布顺序：新增事件类型不能与旧消费者并存。必须暂停入口流量、停止全部旧实例（HTTP、消费者与 relay）后再启动新实例；回滚版本也必须保留两类新事件的解码、消费、绑定与 `mandatory` 规则。
- 已发送记录的保留与清理仍不在本次范围：`status = 1` 的行会持续累积，后续按 `sent_at` 定期物理清理，待发送记录不按时间清理。

## 10. Feed 候选与读取

本次不为 Feed 建表或新增迁移。Feed 业务数据的权威来源仍是 `follows`、`posts` 与 `users`；Redis 中只有最多 500 条候选 ID 与就绪标记，可从 MySQL 重建。

- `post_created` 不再在 exchange 处丢弃：relay 以 `mandatory = true` 投递到独立队列 `gopulse.feed`，Feed 消费者按 `follows.idx_followee(followee_id, id)` 分页取粉丝并扇出到各粉丝的 Redis 收件箱。消费者不读帖子正文。
- 收件箱懒重建查询当前用户关注关系内、`posts.status = 0` 且作者行存在的最新 500 条帖子：

```sql
SELECT p.id, p.created_at
FROM follows f
JOIN posts p ON p.user_id = f.followee_id AND p.status = 0
JOIN users u ON u.id = p.user_id
WHERE f.follower_id = ?
ORDER BY p.created_at DESC, p.id DESC
LIMIT 500
```

- 读取页面时按候选 ID 批量补全帖子与作者，并通过 `JOIN follows` 再校验当前关注关系，`JOIN users` 要求作者行存在，`posts.status = 0` 要求帖子未删除；不按 `users.status` 过滤，与帖子详情/列表保持一致。
- 双键游标使用 `(posts.created_at 毫秒时间, posts.id)` 降序的排他上界；`created_at` 等于帖子雪花 ID 的毫秒时间，因此与 Redis member 的补零帖子 ID 排序一致。MySQL 降级分页先按当前关注关系与正常帖子确定最新 500 条候选窗口，再应用游标与 limit。
- 历史 `post_created` 事件不回放；仍处于待发送状态的事件在 Feed 拓扑存在后会投递，已发送事件覆盖的帖子由首次读取或失效后的懒重建补齐。

## 11. 热榜

本次不为热榜建表或新增索引，也不修改 `000001_init`。热榜的权威数据是 `posts` 与 `users`；Redis 中只有最近 24 小时 Top100 的候选 ID、热度 score 与就绪标记，可从 MySQL 重建。

- 热度取 `posts.like_count`、`comment_count`、`collect_count` 当前值，按 `(like_weight*like_count + comment_weight*comment_count + collect_weight*collect_count) / (帖龄小时 + smoothing_hours)^exponent` 计算；默认权重 1/3/2、平滑项 2 小时、指数 1.2。取消互动后的净计数直接反映在下一次物化结果中，不需要事件历史或小时桶。
- 物化候选查询按 `posts.idx_created(created_at)` 筛选最近 24 小时，再 `JOIN users` 要求作者行存在，并过滤 `posts.status = 0`；不按 `users.status` 过滤，与帖子详情、列表和 Feed 的可见性约定一致。窗口按 `reference_time - 24h` 确定，`created_at` 晚于参考时间（时钟偏差）的帖子按帖龄 0 处理并保留。
- 查询按 `score DESC, posts.id DESC` 取 Top100；同分按帖子 ID 倒序，对应 Redis ZSet member 的 20 位补零字典序倒序。本计划不新增预聚合表、小时桶或物化视图，窗口扫描与计算排序是每 5 分钟一次的低频成本。
- 读取时按快照候选 ID 批量 `JOIN users` 并过滤 `posts.status = 0` 补全帖子与作者；候选被过滤后继续取后续候选补足 `limit`，读取不修改 MySQL 数据。
- 读 miss 或不等待锁时直接使用同一候选范围与公式查询 MySQL 当前 Top `limit`，不写数据库；定时 worker 与读取回源仅在 Redis 中重建榜单快照，不改变帖子与互动计数。


## 12. 账号扩展（迁移 000002）

`users` 表在账号扩展迁移中增加以下字段；`000001_init` 保持不变。

- `password_hash`：默认改为空字符串。空字符串表示 OAuth 首次建号后尚未设置本地密码，不是合法 bcrypt 哈希；密码登录按凭据错误处理。
- `auth_version`：`BIGINT UNSIGNED NOT NULL DEFAULT 0`。密码重置、已验证邮箱绑定/变更和注销成功时在同一事务中递增；JWT 的 `ver` Claim 必须与当前值一致，用于使所有旧登录态失效。
- `email` / `email_verified_at`：只有验证成功后才写入非空邮箱；唯一索引 `uk_email` 允许多个 `NULL`。邮箱规范化后统一小写，只通过当前用户安全接口返回。
- `status`：扩展为 0 正常、1 禁用、2 已注销。注销为不可恢复软删除，不物理删除行；原用户名改为 `deleted:{id}`。
- `deleted_at` / `purged_at`：注销时间与后台内容和关系清理完成时间。

```sql
CREATE TABLE user_oauth_identities (
  id               BIGINT UNSIGNED NOT NULL,
  user_id          BIGINT UNSIGNED NOT NULL,
  provider         VARCHAR(32)     NOT NULL,
  provider_user_id VARCHAR(191)    CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  created_at       DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  last_login_at    DATETIME(3)     NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_provider_user (provider, provider_user_id),
  UNIQUE KEY uk_user_provider (user_id, provider),
  KEY idx_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

- 每个账号每个提供方最多一条身份；`(provider, provider_user_id)` 唯一索引是并发首次 OAuth 登录的最终约束。不保存 access token、refresh token、ID Token 或提供方邮箱快照。
- 注销事务会同步删除该账号的全部第三方身份，后台清理不再重复处理。

```sql
CREATE TABLE email_tasks (
  id              BIGINT UNSIGNED NOT NULL,
  scene           VARCHAR(32)     NOT NULL,
  email           VARCHAR(254)    NOT NULL,
  user_id         BIGINT UNSIGNED NULL,
  auth_version    BIGINT UNSIGNED NULL,
  code_ciphertext VARBINARY(255)  NULL,
  code_expires_at DATETIME(3)     NULL,
  status          TINYINT UNSIGNED NOT NULL DEFAULT 0,
  attempts        INT UNSIGNED    NOT NULL DEFAULT 0,
  available_at    DATETIME(3)     NOT NULL,
  locked_until    DATETIME(3)     NULL,
  created_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  sent_at         DATETIME(3)     NULL,
  PRIMARY KEY (id),
  KEY idx_pending (status, available_at),
  KEY idx_created (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

- 场景为 `login`、`password_reset`、`email_bind`、`account_delete`；状态 0 待发送、1 处理中、2 已发送、3 失败、4 跳过。
- worker 通过租约领取任务（`FOR UPDATE SKIP LOCKED` 更新 `locked_until`）。首次处理时，worker 先在 Redis 创建与验证码密文摘要绑定的待签发标记，再将密文、过期时间和账号 ID/版本一并保存到任务，随后激活 Redis 验证码并发送 SMTP。已保存的验证码快照不再覆盖。
- SMTP 失败按退避重试；重试使用首次保存的账号版本，不恢复已消费或失效的验证码，也不重置失败次数。验证码过期后标记失败。已完成任务按配置保留期清理。
- 数据库只保存邮箱（投递必要条件）与加密后的验证码，不保存明文验证码。

### 读取可见性与注销清理

- OAuth 绑定和解绑均在事务内锁定账号行，并校验账号状态及预期 `auth_version`。绑定在校验后插入身份；解绑在同一事务内检查剩余登录方式并删除身份。密码重置、邮箱变更和注销对账号行的更新与这些操作互斥。
- 所有公开读取以 `users.status <> 2` 隐藏已注销账号：帖子/评论作者、关注状态、互动列表、Feed、热榜、通知列表与未读数均按该条件过滤。基线中“禁用作者的历史帖子仍可见”的行为保持不变（只排除已注销）。关系扩展后，携带有效登录态的公开读取还会按当前浏览者过滤拉黑/屏蔽内容；匿名读取不应用这些个人关系过滤。
- 通知写入要求触发者与接收者均为正常状态，避免清理后由延迟事件重新生成通知。
- `account.deletion` worker 在事务内按批软删除该用户帖子/评论、删除关注/点赞/收藏/通知，并同步修正 `comment_count`、`like_count`、`collect_count`，完成后写入 `purged_at`；失败可重试且幂等。
- Feed/热榜缓存中的旧候选由读取过滤和后续重建自然淘汰，不要求同步清空全部缓存。

## 13. 内容扩展（迁移 000003、000007）

`000003_post_extensions` 为 `posts` 增加 `edited_at`，并新增 `post_images`。既有纯文本帖子不需要回填：`edited_at` 为 `NULL`，读取响应中的 `images` 为 `[]`。`000007_media_upload_lifecycle` 为既有图片表增加 `upload_expires_at` 和 `idx_status_upload_deadline`，并将默认状态改为 3 上传中；既有记录的状态保持不变，新增列为 `NULL`。以下 SQL 展示执行两项迁移后的结构。

```sql
ALTER TABLE posts
  ADD COLUMN edited_at DATETIME(3) NULL
    COMMENT '最后一次修改正文或图片的时间，从未编辑为 NULL' AFTER updated_at;

CREATE TABLE post_images (
  id          BIGINT UNSIGNED  NOT NULL COMMENT '图片ID（雪花ID）',
  user_id     BIGINT UNSIGNED  NOT NULL COMMENT '上传者，也是所属帖子作者',
  post_id     BIGINT UNSIGNED  NULL COMMENT '所属帖子；上传中、待关联和待清理为 NULL',
  position    TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '帖子内顺序，从 0 开始',
  media_type  TINYINT UNSIGNED NOT NULL COMMENT '1 JPEG 2 PNG',
  width       INT UNSIGNED     NOT NULL COMMENT '处理后的宽',
  height      INT UNSIGNED     NOT NULL COMMENT '处理后的高',
  byte_size   INT UNSIGNED     NOT NULL COMMENT '处理后的文件字节数',
  status      TINYINT UNSIGNED NOT NULL DEFAULT 3 COMMENT '0 待关联 1 已关联 2 待清理 3 上传中',
  upload_expires_at DATETIME(3) NULL COMMENT '上传中请求的绝对截止时间；其他状态为 NULL',
  created_at  DATETIME(3)      NOT NULL,
  updated_at  DATETIME(3)      NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_post_position (post_id, position),
  KEY idx_owner_status (user_id, status),
  KEY idx_status_updated (status, updated_at),
  KEY idx_status_upload_deadline (status, upload_expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='帖子图片及待清理文件';
```

- 图片状态固定为 0 待关联、1 已关联、2 待清理、3 上传中；上传中、待关联和待清理行的 `post_id` 为 `NULL`，因此不受 `uk_post_position` 约束。唯一键保证每帖位置唯一并支撑按帖子读取图片；`status=3` 时 `upload_expires_at` 非空，其他状态该列为 `NULL`。
- 图片文件保存在 `media.root` 本地目录，路径由图片 ID 与格式推导；数据库只保存处理后元数据，不保存原始文件名、EXIF 或原图。服务端重新编码后的内容不可变。
- 上传按三阶段提交：准备事务锁定用户行并复核状态与版本，插入 `status=3` 上传中行并固定 `upload_expires_at`；路径创建事务再次锁定用户与图片、复核状态与截止时间后才会排他创建 `.upload-{id}.tmp`；文件在事务外写入并关闭后，完成事务再次复核并原子重命名为最终文件、改为 `status=0` 并清空 `upload_expires_at`。只有确认完成事务提交成功才返回图片 ID。失败收尾使用独立有限时长上下文把仍为 `status=3` 的行改为 `status=2`，收尾失败由截止时间清理兜底；完成事务提交结果未知时不得直接删除文件或撤销状态。
- 待关联图片达到 `media.draft_ttl`、上传中记录到达 `upload_expires_at`，或移除图片/删除帖子/账号注销在业务事务内标记后，清理 worker 先在独立事务中用 `FOR UPDATE SKIP LOCKED` 锁定条件行并提交为 `status=2`（清空 `upload_expires_at`），再在另一事务中持有 `status=2` 图片行锁删除临时与最终文件并删除数据库行；文件缺失按已删除处理，任一文件删除失败保留记录下轮重试。目录扫描按分片轮转，使用保留读取位置的目录句柄分批回收无数据库记录的遗留文件。每轮最多枚举 `media.cleanup.batch_size` 个目录项，无关文件和子目录也计入预算；查库失败时不删除文件，并关闭句柄以便下轮重扫当前分片。扫描到末尾或 worker 停止时关闭句柄；进程重启后从头轮转。
- 写事务固定顺序为“用户行 → 帖子行 → 图片行（按 ID 升序）”；发帖、编辑、删除、上传准备/路径创建/完成与注销清理均在事务内锁定并复核 `users.status` 与 `auth_version`（普通上传与业务写入用共享锁，注销清理用排他锁）。创建帖子的图片行在插入帖子前取得锁；解码、编码与文件字节写入不持有行锁；发帖、编辑和删除只改数据库状态，不执行文件 I/O。
- `posts` 仍只做软删除；删除帖子不会删除评论、点赞、收藏、计数和通知，也不写新的 outbox 事件。Feed/热榜缓存仍只保存 ID，读取时过滤 `posts.status = 0` 并加载当前图片。
- 图片公开读取必须同时满足 `post_images.status = 1`、`posts.status = 0` 且作者未注销；上传中、待关联、待清理和删除后的图片对公开接口不可见。成功响应使用不可变 ID 的 `ETag` 与 `Cache-Control: private, no-cache`，条件请求也要先完成可见性查询；数据库记录存在但文件缺失返回 `503`。
- 账号注销 worker 在清理事务内把该账号帖子图片、待关联和上传中图片统一置为待清理并清空 `upload_expires_at`，不访问文件系统；已注销账号的图片同样在公开读取时被过滤。回滚 `000007` 时，先将上传中记录改为待清理，再删除上传截止时间列和索引，并恢复默认状态 0；回滚 `000003` 时删除图片表与 `edited_at`。迁移不删除磁盘文件，全部回滚后的文件需手动清理。

## 14. 关系扩展（迁移 000004）

`000004_relation_extensions` 新增 5 张关系表；互关（好友）继续由 `follows` 双向记录推导，不建立冗余好友表。`down` 会删除这 5 张表并丢失拉黑、屏蔽、好友分组与好友申请数据。

```sql
CREATE TABLE user_blocks (
  id         BIGINT UNSIGNED NOT NULL,
  blocker_id BIGINT UNSIGNED NOT NULL,
  blocked_id BIGINT UNSIGNED NOT NULL,
  created_at DATETIME(3)     NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_pair (blocker_id, blocked_id),
  KEY idx_blocker (blocker_id, id),
  KEY idx_blocked (blocked_id, blocker_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='用户拉黑关系';

CREATE TABLE user_mutes (
  id         BIGINT UNSIGNED NOT NULL,
  muter_id   BIGINT UNSIGNED NOT NULL,
  muted_id   BIGINT UNSIGNED NOT NULL,
  created_at DATETIME(3)     NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_pair (muter_id, muted_id),
  KEY idx_muter (muter_id, id),
  KEY idx_muted (muted_id, muter_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='用户屏蔽关系';

CREATE TABLE friend_groups (
  id         BIGINT UNSIGNED NOT NULL,
  user_id    BIGINT UNSIGNED NOT NULL,
  name       VARCHAR(32)     NOT NULL,
  created_at DATETIME(3)     NOT NULL,
  updated_at DATETIME(3)     NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_user_name (user_id, name),
  KEY idx_user (user_id, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='好友分组';

CREATE TABLE friend_group_members (
  user_id    BIGINT UNSIGNED NOT NULL,
  friend_id  BIGINT UNSIGNED NOT NULL,
  group_id   BIGINT UNSIGNED NOT NULL,
  created_at DATETIME(3)     NOT NULL,
  PRIMARY KEY (user_id, friend_id),
  KEY idx_group (group_id, friend_id),
  KEY idx_owner_group (user_id, group_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='好友分组归属';

CREATE TABLE friend_requests (
  id           BIGINT UNSIGNED NOT NULL,
  from_user_id BIGINT UNSIGNED NOT NULL,
  to_user_id   BIGINT UNSIGNED NOT NULL,
  status       TINYINT UNSIGNED NOT NULL DEFAULT 0,
  user_low     BIGINT UNSIGNED NOT NULL,
  user_high    BIGINT UNSIGNED NOT NULL,
  pending_flag TINYINT UNSIGNED GENERATED ALWAYS AS (IF(status = 0, 1, NULL)) STORED,
  created_at   DATETIME(3)     NOT NULL,
  updated_at   DATETIME(3)     NOT NULL,
  handled_at   DATETIME(3)     NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_pending_pair (user_low, user_high, pending_flag),
  KEY idx_to_status (to_user_id, status, id),
  KEY idx_from_status (from_user_id, status, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='好友申请';
```

- `user_blocks` / `user_mutes`：`uk_pair` 防重复并支撑存在性判断；`idx_*` 支撑“我的列表”按关系 ID 倒序分页。拉黑记录是单向的，但读取过滤与写操作校验都检查两个方向；屏蔽只影响屏蔽发起人。
- 拉黑事务按用户 ID 升序锁定双方账号行，写入 `user_blocks` 后删除双方关注关系、双方在彼此好友分组中的归属，并把双方待处理好友申请置为已取消（`status = 3`）。解除拉黑不恢复任何关系。
- `friend_groups`：`uk_user_name(user_id, name)` 保证同一用户分组名唯一；名称去除首尾空白后 1～16 个码点，单个用户最多 20 个分组，由事务内计数与用户行锁保证。
- `friend_group_members`：`(user_id, friend_id)` 为主键，一个好友最多属于一个分组；`user_id` 是分组所有者，`group_id` 必须属于同一所有者。分配时校验双方当前互关；取关、拉黑时同步删除双方分组归属，删除分组时只清除归属，不改变好友关系。
- `friend_requests`：状态 0 待处理、1 已接受、2 已拒绝、3 已取消。`user_low` / `user_high` 保存无序用户对，`pending_flag` 仅在待处理时为 1，`uk_pending_pair` 保证同一对用户最多一条待处理申请（不区分方向），已处理记录不受唯一约束，可再次申请。接受申请在同一事务内补齐双向关注，只为实际新增的关注边写入 `follow_created` 事件；拒绝与撤回不写事件。
- 关系写事务统一按用户 ID 升序锁定相关账号行（`FOR UPDATE`），与账号注销、关注、好友分组设置及通知写入（`FOR SHARE`）串行化。拉黑与接受好友申请提交成功后失效双方 Feed 缓存；屏蔽不失效缓存，读取时实时过滤。
- 注销清理 worker 按批删除该用户的 `friend_group_members`、`friend_groups`、`friend_requests`、`user_blocks` 与 `user_mutes` 行。

## 15. 互动扩展（迁移 000005）

`000005_interaction_extensions` 为 `comments` 增加楼层与计数字段，新增 `comment_likes` 表，并为 `notifications` 增加 `root_id`。`down` 会删除 `comment_likes` 与新增列，丢失评论回复与评论点赞数据。

```sql
ALTER TABLE comments
  ADD COLUMN root_id          BIGINT UNSIGNED NOT NULL DEFAULT 0,
  ADD COLUMN parent_id        BIGINT UNSIGNED NOT NULL DEFAULT 0,
  ADD COLUMN reply_to_user_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
  ADD COLUMN like_count       INT UNSIGNED    NOT NULL DEFAULT 0,
  ADD COLUMN reply_count      INT UNSIGNED    NOT NULL DEFAULT 0,
  ADD KEY idx_post_root (post_id, root_id, id),
  ADD KEY idx_root (root_id, id);

CREATE TABLE comment_likes (
  id         BIGINT UNSIGNED NOT NULL,
  user_id    BIGINT UNSIGNED NOT NULL,
  comment_id BIGINT UNSIGNED NOT NULL,
  created_at DATETIME(3)     NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_user_comment (user_id, comment_id),
  KEY idx_comment (comment_id, user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='评论点赞表';

ALTER TABLE notifications
  ADD COLUMN root_id BIGINT UNSIGNED NOT NULL DEFAULT 0 AFTER comment_id;
```

- `comment_likes`：`uk_user_comment` 保证同一用户对同一评论最多一条有效点赞并支撑存在性判断；`idx_comment` 支撑评论维度的关系检查。取消点赞物理删除关系，重新点赞建立新关系。
- `comments.reply_count` 只在 `root_id = 0` 的一级评论上统计正常回复数；`comments.like_count` 统计评论点赞数；`posts.comment_count` 统计帖子下全部正常评论（含回复）。所有计数仍以 MySQL 为唯一权威来源，不引入 Redis 计数。
- 评论/回复写事务先按用户 ID 升序 `FOR SHARE` 锁定操作者与相关作者账号行并复核操作者状态与 `auth_version`；随后按“一级评论 → 回复 → 帖子”的顺序锁定已有评论与帖子行，再写 outbox 并通过 `FOR SHARE` 回读计数。评论点赞重复分支先确认关系存在，再锁定目标评论与所属帖子复核可见性。
- 账号注销清理事务使用 `READ COMMITTED`：先删除本人发起的评论点赞/帖子点赞/收藏并暂存计数变化，再按 ID 升序锁定相关楼层与回复，完成全部评论软删除、楼层回复数与评论点赞数修正后才锁定帖子修正帖子计数与软删除本人帖子，最后清理其余数据并写入 `purged_at`。
- 评论区 `relation` 字段按当前页作者 ID 批量查询双向关注、分组归属与待处理好友申请，不逐条查询；分组名只返回给当前浏览者本人。

## 16. 发现扩展（迁移 000006）

`000006_discovery_extensions` 只新增 `search_term_buckets` 一张表，不修改既有表；搜索与推荐 Feed 不新增业务表，推荐 Feed 的候选与分数只存在于 Redis 快照，权威数据仍是 `posts`、`users`、`follows`、`post_likes`、`post_collects`、`user_blocks`、`user_mutes`。`down` 会删除该表并丢失热搜词小时桶计数。

```sql
CREATE TABLE search_term_buckets (
  keyword      VARCHAR(100) NOT NULL COMMENT '规范化小写搜索词',
  bucket_start DATETIME(3)  NOT NULL COMMENT 'UTC 小时桶起点',
  search_count INT UNSIGNED NOT NULL DEFAULT 0 COMMENT '该小时桶内搜索次数',
  updated_at   DATETIME(3)  NOT NULL COMMENT '最后更新时间（UTC 毫秒）',
  PRIMARY KEY (keyword, bucket_start),
  KEY idx_bucket (bucket_start)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin COMMENT='搜索词小时桶计数';
```

- `keyword` 保存规范化后的小写搜索词（去除首尾空白、内部连续空白折叠为单空格后转小写）；使用 `utf8mb4_bin` 保证不同字符串不会因排序规则被合并，长度 100 字符容纳 50 码点关键词转小写后的少量长度扩展。
- `bucket_start` 为当前 UTC 小时的整点时间；主键 `(keyword, bucket_start)` 支撑按关键词+小时原子 upsert（`ON DUPLICATE KEY UPDATE search_count = search_count + 1`）与唯一计数，`idx_bucket` 支撑按时间窗口聚合与过期清理。
- 表内不保存用户 ID、IP 或原始大小写，只保存聚合后的关键词小时计数；账号注销清理 worker 无需处理该表。
- 热搜词快照统计最近 24 小时小时桶（含当前小时）并按 `SUM(search_count)` 取 Top100；物化 worker 在持有刷新锁时按批删除 `bucket_start < 当前小时 - 168h` 的过期桶，单批最多 1000 行。
- 搜索为实时 MySQL 查询，不写业务事件；推荐 Feed 读取时从 MySQL 补全当前帖子与作者并应用拉黑、屏蔽、关注、点赞、收藏等过滤，均不新增 RabbitMQ 拓扑或 outbox 事件。
