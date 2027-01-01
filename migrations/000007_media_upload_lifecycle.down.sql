-- 旧版本不识别上传中状态，回滚时将这些记录交给待清理流程。
UPDATE post_images SET status = 2 WHERE status = 3;

ALTER TABLE post_images
  DROP KEY idx_status_upload_deadline,
  DROP COLUMN upload_expires_at,
  MODIFY COLUMN status TINYINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '0 待关联 1 已关联 2 待清理',
  MODIFY COLUMN post_id BIGINT UNSIGNED NULL
    COMMENT '所属帖子；待关联和待清理为 NULL';
