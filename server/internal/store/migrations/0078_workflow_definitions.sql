-- 工作流定义（docs/workflow-engine.md §8）。草稿可以不完整；发布时校验并生成不可变的版本。
-- scope 是批准后的共享范围，别人运行的固定是 shared_version；pending_* 是等管理员处理的申请。
CREATE TABLE workflows (
  id                BIGINT        NOT NULL AUTO_INCREMENT PRIMARY KEY,
  owner_id          BIGINT        NOT NULL,
  mode              VARCHAR(16)   NOT NULL DEFAULT 'workflow',
  name              VARCHAR(128)  NOT NULL,
  description       VARCHAR(1024) NOT NULL DEFAULT '',
  draft             MEDIUMTEXT    NOT NULL,
  layout            MEDIUMTEXT    NOT NULL,
  revision          BIGINT        NOT NULL DEFAULT 1,
  published_version INT           NOT NULL DEFAULT 0,
  scope             TEXT          NOT NULL,
  shared_version    INT           NOT NULL DEFAULT 0,
  pending_scope     TEXT          NULL,
  pending_version   INT           NOT NULL DEFAULT 0,
  share_note        VARCHAR(1024) NOT NULL DEFAULT '',
  created_at        DATETIME(3)   NOT NULL,
  updated_at        DATETIME(3)   NOT NULL,
  KEY idx_workflow_owner (owner_id, updated_at),
  KEY idx_workflow_shared (shared_version),
  KEY idx_workflow_pending (pending_version)
);

CREATE TABLE workflow_versions (
  workflow_id BIGINT       NOT NULL,
  version     INT          NOT NULL,
  spec        MEDIUMTEXT   NOT NULL,
  layout      MEDIUMTEXT   NOT NULL,
  note        VARCHAR(512) NOT NULL DEFAULT '',
  created_by  BIGINT       NOT NULL,
  created_at  DATETIME(3)  NOT NULL,
  PRIMARY KEY (workflow_id, version)
);

CREATE TABLE workflow_secrets (
  workflow_id BIGINT         NOT NULL,
  name        VARBINARY(64)  NOT NULL,
  value_enc   VARBINARY(8192) NOT NULL,
  hint        VARCHAR(16)    NOT NULL,
  updated_at  DATETIME(3)    NOT NULL,
  PRIMARY KEY (workflow_id, name)
);

-- workflow_id 为 0 是直接提交流程内容的运行；version 为 0 是草稿试运行。
ALTER TABLE workflow_runs
  ADD COLUMN workflow_id BIGINT      NOT NULL DEFAULT 0,
  ADD COLUMN version     INT         NOT NULL DEFAULT 0,
  ADD COLUMN source      VARCHAR(16) NOT NULL DEFAULT 'api';
ALTER TABLE workflow_runs ADD KEY idx_workflow_run_workflow (workflow_id, owner_id, id);
