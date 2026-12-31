-- 评论扩展：楼中楼、评论点赞与通知楼层定位。
ALTER TABLE comments
  ADD COLUMN root_id          BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '所属一级评论ID，0 表示本身为一级评论' AFTER post_id,
  ADD COLUMN parent_id        BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '直接父评论ID，0 表示一级评论' AFTER root_id,
  ADD COLUMN reply_to_user_id BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '被回复用户ID，0 表示一级评论' AFTER parent_id,
  ADD COLUMN like_count       INT UNSIGNED    NOT NULL DEFAULT 0
    COMMENT '评论点赞数（冗余）' AFTER content,
  ADD COLUMN reply_count      INT UNSIGNED    NOT NULL DEFAULT 0
    COMMENT '一级评论下的正常回复数（冗余），回复恒为 0' AFTER like_count,
  ADD KEY idx_post_root (post_id, root_id, id) COMMENT '帖子一级评论列表',
  ADD KEY idx_root (root_id, id) COMMENT '楼层的回复列表';

CREATE TABLE comment_likes (
  id         BIGINT UNSIGNED NOT NULL COMMENT '评论点赞关系ID（雪花ID）',
  user_id    BIGINT UNSIGNED NOT NULL COMMENT '点赞人',
  comment_id BIGINT UNSIGNED NOT NULL COMMENT '被点赞评论ID',
  created_at DATETIME(3)     NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_user_comment (user_id, comment_id) COMMENT '同一用户对同一评论只能赞一次 / 存在性判断',
  KEY idx_comment (comment_id, user_id) COMMENT '评论维度的点赞关系检查'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='评论点赞表';

ALTER TABLE notifications
  ADD COLUMN root_id BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '相关评论所属一级评论ID，0 表示无或本身为一级评论' AFTER comment_id;
