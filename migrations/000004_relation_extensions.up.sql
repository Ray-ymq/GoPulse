-- 关系扩展：拉黑、屏蔽、好友分组与好友申请。
-- 互关（好友）继续由 follows 双向关系推导，不新增冗余好友表。

CREATE TABLE user_blocks (
  id         BIGINT UNSIGNED NOT NULL COMMENT '拉黑关系ID（雪花ID）',
  blocker_id BIGINT UNSIGNED NOT NULL COMMENT '拉黑发起人',
  blocked_id BIGINT UNSIGNED NOT NULL COMMENT '被拉黑人',
  created_at DATETIME(3)     NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_pair (blocker_id, blocked_id) COMMENT '防重复拉黑 / 存在性判断',
  KEY idx_blocker (blocker_id, id) COMMENT '我的拉黑列表，按关系ID倒序分页',
  KEY idx_blocked (blocked_id, blocker_id) COMMENT '被拉黑方向的存在性判断'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='用户拉黑关系';

CREATE TABLE user_mutes (
  id         BIGINT UNSIGNED NOT NULL COMMENT '屏蔽关系ID（雪花ID）',
  muter_id   BIGINT UNSIGNED NOT NULL COMMENT '屏蔽发起人',
  muted_id   BIGINT UNSIGNED NOT NULL COMMENT '被屏蔽人',
  created_at DATETIME(3)     NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_pair (muter_id, muted_id) COMMENT '防重复屏蔽 / 存在性判断',
  KEY idx_muter (muter_id, id) COMMENT '我的屏蔽列表，按关系ID倒序分页',
  KEY idx_muted (muted_id, muter_id) COMMENT '被屏蔽方向的存在性判断'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='用户屏蔽关系（单向隐藏内容）';

CREATE TABLE friend_groups (
  id         BIGINT UNSIGNED NOT NULL COMMENT '好友分组ID（雪花ID）',
  user_id    BIGINT UNSIGNED NOT NULL COMMENT '分组所有者',
  name       VARCHAR(32)     NOT NULL COMMENT '分组名称，同一用户内唯一',
  created_at DATETIME(3)     NOT NULL,
  updated_at DATETIME(3)     NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_user_name (user_id, name),
  KEY idx_user (user_id, id) COMMENT '所有者的分组列表'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='好友分组';

CREATE TABLE friend_group_members (
  user_id    BIGINT UNSIGNED NOT NULL COMMENT '分组所有者',
  friend_id  BIGINT UNSIGNED NOT NULL COMMENT '互关好友',
  group_id   BIGINT UNSIGNED NOT NULL COMMENT '所属分组',
  created_at DATETIME(3)     NOT NULL,
  PRIMARY KEY (user_id, friend_id),
  KEY idx_group (group_id, friend_id) COMMENT '分组内好友列表',
  KEY idx_owner_group (user_id, group_id) COMMENT '按分组筛选好友'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='好友分组归属；一个好友最多属于一个分组';

CREATE TABLE friend_requests (
  id           BIGINT UNSIGNED NOT NULL COMMENT '好友申请ID（雪花ID）',
  from_user_id BIGINT UNSIGNED NOT NULL COMMENT '申请人',
  to_user_id   BIGINT UNSIGNED NOT NULL COMMENT '接收人',
  status       TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0 待处理 1 已接受 2 已拒绝 3 已取消',
  user_low     BIGINT UNSIGNED NOT NULL COMMENT '无序用户对中的较小 ID',
  user_high    BIGINT UNSIGNED NOT NULL COMMENT '无序用户对中的较大 ID',
  pending_flag TINYINT UNSIGNED GENERATED ALWAYS AS (IF(status = 0, 1, NULL)) STORED
               COMMENT '待处理为 1，已处理为 NULL，用于唯一约束同一对用户的待处理申请',
  created_at   DATETIME(3)     NOT NULL,
  updated_at   DATETIME(3)     NOT NULL,
  handled_at   DATETIME(3)     NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_pending_pair (user_low, user_high, pending_flag) COMMENT '同一对用户最多一条待处理申请',
  KEY idx_to_status (to_user_id, status, id) COMMENT '收到的申请，按申请ID倒序分页',
  KEY idx_from_status (from_user_id, status, id) COMMENT '发出的申请，按申请ID倒序分页'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='好友申请；接受后建立双向关注';
