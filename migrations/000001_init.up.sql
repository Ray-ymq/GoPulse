-- 基线表结构：7 张业务表 + 1 张事务发件箱表。
-- 约定：id 为业务生成的雪花 ID（BIGINT UNSIGNED），时间统一存 UTC，关联字段不建外键。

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

CREATE TABLE notifications (
  id          BIGINT UNSIGNED NOT NULL COMMENT '复用通知类outbox事件ID，重投不变',
  receiver_id BIGINT UNSIGNED NOT NULL COMMENT '接收者ID（被赞/被评论/被关注的人）',
  actor_id    BIGINT UNSIGNED NOT NULL COMMENT '触发者ID',
  type        TINYINT UNSIGNED NOT NULL COMMENT '1 点赞 2 评论 3 关注',
  post_id     BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '相关帖子，可为 0',
  comment_id  BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '相关评论，可为 0',
  is_read     TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0 未读 1 已读',
  created_at  DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  KEY idx_receiver_read (receiver_id, is_read, id) COMMENT '未读列表 / 未读数',
  KEY idx_receiver (receiver_id, id) COMMENT '全部通知，按时间倒序'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='通知表';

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
