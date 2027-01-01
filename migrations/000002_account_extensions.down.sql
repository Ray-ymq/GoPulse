DROP TABLE IF EXISTS email_tasks;
DROP TABLE IF EXISTS user_oauth_identities;

ALTER TABLE users
  DROP INDEX uk_email,
  DROP COLUMN purged_at,
  DROP COLUMN deleted_at,
  DROP COLUMN email_verified_at,
  DROP COLUMN email,
  DROP COLUMN auth_version,
  MODIFY COLUMN status TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0 正常 1 禁用',
  MODIFY COLUMN password_hash VARCHAR(100) NOT NULL COMMENT 'bcrypt 哈希，永不存明文';
