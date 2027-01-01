CREATE TABLE search_term_buckets (
  keyword      VARCHAR(100) NOT NULL COMMENT '规范化小写搜索词',
  bucket_start DATETIME(3)  NOT NULL COMMENT 'UTC 小时桶起点',
  search_count INT UNSIGNED NOT NULL DEFAULT 0 COMMENT '该小时桶内搜索次数',
  updated_at   DATETIME(3)  NOT NULL COMMENT '最后更新时间（UTC 毫秒）',
  PRIMARY KEY (keyword, bucket_start),
  KEY idx_bucket (bucket_start)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin COMMENT='搜索词小时桶计数';
