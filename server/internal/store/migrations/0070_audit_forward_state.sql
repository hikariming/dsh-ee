-- 审计日志增量外发（webhook）的游标。last_id 是最后一条已经成功投递的 audit_logs.id。
CREATE TABLE audit_forward_state (
  name       VARCHAR(32) NOT NULL,
  last_id    BIGINT      NOT NULL DEFAULT 0,
  updated_at DATETIME(3) NOT NULL,
  PRIMARY KEY (name)
);
