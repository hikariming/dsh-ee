-- 等人处理的节点（docs/workflow-engine.md §9）：wait_spec 是给人看的表单，resume_data 是人的回应。
ALTER TABLE workflow_node_runs
  ADD COLUMN wait_spec   MEDIUMTEXT  NULL,
  ADD COLUMN resume_data MEDIUMTEXT  NULL,
  ADD COLUMN wait_until  DATETIME(3) NULL;
ALTER TABLE workflow_node_runs ADD KEY idx_workflow_node_wait (status, wait_until);

-- context 是提交时的快照：对话历史、会话变量和系统变量；conv 是运行结束时的会话变量。
ALTER TABLE workflow_runs
  ADD COLUMN context MEDIUMTEXT NULL,
  ADD COLUMN conv    MEDIUMTEXT NULL;

-- 谁能处理某个等待中的节点。节点处理完后这里的行不删，列表按节点状态过滤。
CREATE TABLE workflow_assignees (
  run_id  BIGINT         NOT NULL,
  node_id VARBINARY(300) NOT NULL,
  user_id BIGINT         NOT NULL,
  PRIMARY KEY (run_id, node_id, user_id),
  KEY idx_workflow_assignee_user (user_id, run_id)
);

-- 定时和 webhook 触发。都以工作流所有者的身份运行已发布的版本。
CREATE TABLE workflow_triggers (
  id          BIGINT        NOT NULL AUTO_INCREMENT PRIMARY KEY,
  workflow_id BIGINT        NOT NULL,
  kind        VARCHAR(16)   NOT NULL,
  name        VARCHAR(128)  NOT NULL,
  config      TEXT          NOT NULL,
  token_hash  VARCHAR(64)   NULL,
  enabled     TINYINT(1)    NOT NULL DEFAULT 1,
  next_run_at DATETIME(3)   NULL,
  last_run_at DATETIME(3)   NULL,
  last_run_id BIGINT        NOT NULL DEFAULT 0,
  last_error  VARCHAR(1024) NOT NULL DEFAULT '',
  created_at  DATETIME(3)   NOT NULL,
  UNIQUE KEY uq_workflow_trigger_token (token_hash),
  KEY idx_workflow_trigger_due (enabled, next_run_at),
  KEY idx_workflow_trigger_workflow (workflow_id)
);

-- 流式输出的片段。运行结束就删，完整内容在节点输出里。
CREATE TABLE workflow_deltas (
  run_id  BIGINT         NOT NULL,
  node_id VARBINARY(300) NOT NULL,
  attempt INT            NOT NULL,
  seq     INT            NOT NULL,
  content TEXT           NOT NULL,
  PRIMARY KEY (run_id, node_id, attempt, seq)
);
