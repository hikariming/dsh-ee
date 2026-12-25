-- 多因素认证恢复码：每个用户最多一组，码本身只存 SHA-256 哈希，用后记 used_at，不能重放。
CREATE TABLE user_mfa_recovery_codes (
  user_id    BIGINT      NOT NULL,
  code_hash  BINARY(32)  NOT NULL,
  used_at    DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, code_hash)
);
