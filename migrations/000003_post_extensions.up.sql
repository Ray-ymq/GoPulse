-- 内容扩展：帖子编辑时间与图片附件。
ALTER TABLE posts
  ADD COLUMN edited_at DATETIME(3) NULL
    COMMENT '最后一次修改正文或图片的时间，从未编辑为 NULL' AFTER updated_at;

CREATE TABLE post_images (
  id          BIGINT UNSIGNED  NOT NULL COMMENT '图片ID（雪花ID）',
  user_id     BIGINT UNSIGNED  NOT NULL COMMENT '上传者，也是所属帖子作者',
  post_id     BIGINT UNSIGNED  NULL COMMENT '所属帖子；待关联和待清理为 NULL',
  position    TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '帖子内顺序，从 0 开始',
  media_type  TINYINT UNSIGNED NOT NULL COMMENT '1 JPEG 2 PNG',
  width       INT UNSIGNED     NOT NULL COMMENT '处理后的宽',
  height      INT UNSIGNED     NOT NULL COMMENT '处理后的高',
  byte_size   INT UNSIGNED     NOT NULL COMMENT '处理后的文件字节数',
  status      TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0 待关联 1 已关联 2 待清理',
  created_at  DATETIME(3)      NOT NULL,
  updated_at  DATETIME(3)      NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_post_position (post_id, position),
  KEY idx_owner_status (user_id, status),
  KEY idx_status_updated (status, updated_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='帖子图片及待清理文件';
