-- 多因素认证：每个用户最多一组 TOTP 密钥；密钥用主密钥加密后保存。
-- confirmed=0 是刚生成、还没用验证码确认的待启用状态；last_used_step 防止同一时间步的验证码重放。
CREATE TABLE user_mfa (
  user_id        BIGINT        NOT NULL,
  secret_enc     VARBINARY(1024) NOT NULL,
  confirmed      TINYINT(1)    NOT NULL DEFAULT 0,
  last_used_step BIGINT        NOT NULL DEFAULT 0,
  created_at     DATETIME(3)   NOT NULL,
  confirmed_at   DATETIME(3)   NULL,
  PRIMARY KEY (user_id)
);
