-- 子工作流：parent_run_id 是调用它的那次运行，depth 用来限制互相调用的层数。
ALTER TABLE workflow_runs
  ADD COLUMN parent_run_id BIGINT NOT NULL DEFAULT 0,
  ADD COLUMN depth         INT    NOT NULL DEFAULT 0;
ALTER TABLE workflow_runs ADD KEY idx_workflow_run_parent (parent_run_id);

-- 免登录网页（docs/workflow-engine.md §12）。version 是管理员批准的版本，0 表示还没开通；pending_* 是等处理的申请。
-- origins 是允许用 iframe 嵌入的网站。
CREATE TABLE workflow_sites (
  workflow_id     BIGINT        NOT NULL PRIMARY KEY,
  token           VARCHAR(64)   NOT NULL,
  version         INT           NOT NULL DEFAULT 0,
  origins         TEXT          NOT NULL,
  daily_limit     INT           NOT NULL DEFAULT 0,
  pending_version INT           NOT NULL DEFAULT 0,
  pending_origins TEXT          NOT NULL,
  pending_limit   INT           NOT NULL DEFAULT 0,
  note            VARCHAR(1024) NOT NULL DEFAULT '',
  updated_at      DATETIME(3)   NOT NULL,
  UNIQUE KEY uq_workflow_site_token (token),
  KEY idx_workflow_site_pending (pending_version)
);

-- 回答后的推荐问题。第一次有人看时生成，之后直接用。
ALTER TABLE workflow_messages ADD COLUMN suggested TEXT NULL;
