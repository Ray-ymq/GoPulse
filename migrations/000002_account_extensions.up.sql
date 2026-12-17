-- 账号扩展：已验证邮箱、登录态版本、注销状态、第三方身份与邮件任务。
ALTER TABLE users
  MODIFY COLUMN password_hash VARCHAR(100) NOT NULL DEFAULT ''
    COMMENT 'bcrypt 哈希；空字符串表示未设置本地密码',
  ADD COLUMN auth_version BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '登录态版本' AFTER password_hash,
  ADD COLUMN email VARCHAR(254) NULL COMMENT '已验证邮箱；未验证不写入' AFTER bio,
  ADD COLUMN email_verified_at DATETIME(3) NULL AFTER email,
  ADD COLUMN deleted_at DATETIME(3) NULL AFTER status,
  ADD COLUMN purged_at DATETIME(3) NULL AFTER deleted_at,
  MODIFY COLUMN status TINYINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '0 正常 1 禁用 2 已注销',
  ADD UNIQUE KEY uk_email (email);

CREATE TABLE user_oauth_identities (
  id               BIGINT UNSIGNED NOT NULL,
  user_id          BIGINT UNSIGNED NOT NULL,
  provider         VARCHAR(32)     NOT NULL COMMENT 'github/google',
  provider_user_id VARCHAR(191)    CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  created_at       DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  last_login_at    DATETIME(3)     NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_provider_user (provider, provider_user_id),
  UNIQUE KEY uk_user_provider (user_id, provider),
  KEY idx_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='第三方登录身份，不保存提供方令牌';

CREATE TABLE email_tasks (
  id              BIGINT UNSIGNED NOT NULL,
  scene           VARCHAR(32)     NOT NULL COMMENT 'login/password_reset/email_bind/account_delete',
  email           VARCHAR(254)    NOT NULL COMMENT '规范化后的收件邮箱',
  user_id         BIGINT UNSIGNED NULL,
  auth_version    BIGINT UNSIGNED NULL,
  code_ciphertext VARBINARY(255)  NULL COMMENT '验证码密文，不存明文',
  code_expires_at DATETIME(3)     NULL,
  status          TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0 待发送 1 处理中 2 已发送 3 失败 4 跳过',
  attempts        INT UNSIGNED    NOT NULL DEFAULT 0,
  available_at    DATETIME(3)     NOT NULL,
  locked_until    DATETIME(3)     NULL,
  created_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  sent_at         DATETIME(3)     NULL,
  PRIMARY KEY (id),
  KEY idx_pending (status, available_at),
  KEY idx_created (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='邮箱任务队列，按保留期清理';
