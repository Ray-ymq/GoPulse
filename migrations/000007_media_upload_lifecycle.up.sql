ALTER TABLE post_images
  MODIFY COLUMN post_id BIGINT UNSIGNED NULL
    COMMENT '所属帖子；上传中、待关联和待清理为 NULL',
  MODIFY COLUMN status TINYINT UNSIGNED NOT NULL DEFAULT 3
    COMMENT '0 待关联 1 已关联 2 待清理 3 上传中',
  ADD COLUMN upload_expires_at DATETIME(3) NULL
    COMMENT '上传中请求的绝对截止时间；其他状态为 NULL' AFTER status,
  ADD KEY idx_status_upload_deadline (status, upload_expires_at);
