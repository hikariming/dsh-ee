-- AI 工作流运行（docs/workflow-engine.md §4）。spec / inputs 是提交时的快照。
-- epoch 每次被领取加一，所有写入核对它：旧实例醒来后的写入会被拒绝。
CREATE TABLE workflow_runs (
  id              BIGINT         NOT NULL AUTO_INCREMENT PRIMARY KEY,
  owner_id        BIGINT         NOT NULL,
  status          VARCHAR(16)    NOT NULL,
  spec            MEDIUMTEXT     NOT NULL,
  inputs          MEDIUMTEXT     NOT NULL,
  outputs         MEDIUMTEXT     NULL,
  error           TEXT           NOT NULL,
  idempotency_key VARBINARY(128) NULL,
  epoch           BIGINT         NOT NULL DEFAULT 0,
  lease_until     DATETIME(3)    NULL,
  created_at      DATETIME(3)    NOT NULL,
  updated_at      DATETIME(3)    NOT NULL,
  finished_at     DATETIME(3)    NULL,
  UNIQUE KEY uq_workflow_run_idempotency (owner_id, idempotency_key),
  KEY idx_workflow_run_claim (status, lease_until, id),
  KEY idx_workflow_run_owner (owner_id, status, id)
);

CREATE TABLE workflow_node_runs (
  run_id      BIGINT         NOT NULL,
  node_id     VARBINARY(64)  NOT NULL,
  status      VARCHAR(16)    NOT NULL,
  attempt     INT            NOT NULL DEFAULT 0,
  input       MEDIUMTEXT     NULL,
  output      MEDIUMTEXT     NULL,
  error       TEXT           NOT NULL,
  started_at  DATETIME(3)    NULL,
  finished_at DATETIME(3)    NULL,
  PRIMARY KEY (run_id, node_id)
);

CREATE TABLE workflow_events (
  id         BIGINT        NOT NULL AUTO_INCREMENT PRIMARY KEY,
  run_id     BIGINT        NOT NULL,
  node_id    VARBINARY(64) NOT NULL,
  status     VARCHAR(16)   NOT NULL,
  attempt    INT           NOT NULL,
  epoch      BIGINT        NOT NULL,
  created_at DATETIME(3)   NOT NULL,
  KEY idx_workflow_events_run (run_id, id)
);
