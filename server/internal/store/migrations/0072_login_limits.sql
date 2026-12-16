-- 登录失败限流的多实例共享状态。
-- kind = 'ip'：按来源 IP 的固定窗口失败计数；kind = 'lock'：按用户名+IP（或提权 key）的失败锁定。
-- 只存 sha256 摘要，不存 IP / 用户名原文；lock_until 为空表示当前没有锁定。
CREATE TABLE login_limits (
  kind         VARCHAR(16)  NOT NULL,
  key_hash     CHAR(64)     NOT NULL,
  window_start DATETIME(3)  NOT NULL,
  fail_count   INT          NOT NULL DEFAULT 0,
  lock_until   DATETIME(3)  NULL,
  PRIMARY KEY (kind, key_hash),
  KEY idx_login_limits_expiry (window_start, lock_until)
);
