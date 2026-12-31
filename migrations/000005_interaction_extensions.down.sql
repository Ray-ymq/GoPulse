-- 回滚互动扩展：删除通知楼层定位、评论点赞表与评论扩展列。
ALTER TABLE notifications
  DROP COLUMN root_id;

DROP TABLE IF EXISTS comment_likes;

ALTER TABLE comments
  DROP KEY idx_root,
  DROP KEY idx_post_root,
  DROP COLUMN reply_count,
  DROP COLUMN like_count,
  DROP COLUMN reply_to_user_id,
  DROP COLUMN parent_id,
  DROP COLUMN root_id;
