-- 按 IP 的通用固定窗口限流：设备码发起 / 轮询、API 客户端换令牌。
-- 每个 kind + key 只留当前窗口一行；窗口起点由第一次请求决定，保持原有语义。
CREATE TABLE ip_rate_limits (
  kind         VARCHAR(32)  NOT NULL,
  key_hash     CHAR(64)     NOT NULL,
  window_start DATETIME(3)  NOT NULL,
  count        INT          NOT NULL DEFAULT 0,
  PRIMARY KEY (kind, key_hash),
  KEY idx_ip_rate_limits_window (window_start)
);
