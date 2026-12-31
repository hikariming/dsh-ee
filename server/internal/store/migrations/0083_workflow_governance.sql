-- 协作者、转让、停用、网页可见范围和密钥限制（docs/workflow-engine.md §15）。
-- draft_editor 是上次发布之后改过草稿的协作者，所有者发布前要看到。pending_owner 是等对方接受的转让。
ALTER TABLE workflows
  ADD COLUMN draft_editor  BIGINT        NOT NULL DEFAULT 0,
  ADD COLUMN pending_owner BIGINT        NOT NULL DEFAULT 0,
  ADD COLUMN suspended     TINYINT(1)    NOT NULL DEFAULT 0,
  ADD COLUMN suspend_note  VARCHAR(1024) NOT NULL DEFAULT '';

-- 协作者能改草稿和试运行，不能发布：发布后的版本会以所有者的权限运行。
CREATE TABLE workflow_collaborators (
  workflow_id BIGINT      NOT NULL,
  user_id     BIGINT      NOT NULL,
  created_at  DATETIME(3) NOT NULL,
  PRIMARY KEY (workflow_id, user_id),
  KEY idx_workflow_collaborator_user (user_id)
);

-- access：public 免登录，org 登录的员工，scope 指定范围。
ALTER TABLE workflow_sites
  ADD COLUMN access         VARCHAR(16) NOT NULL DEFAULT 'public',
  ADD COLUMN scope          TEXT        NULL,
  ADD COLUMN pending_access VARCHAR(16) NOT NULL DEFAULT 'public',
  ADD COLUMN pending_scope  TEXT        NULL;

ALTER TABLE workflow_api_keys
  ADD COLUMN expires_at DATETIME(3)   NULL,
  ADD COLUMN per_minute INT           NOT NULL DEFAULT 0,
  ADD COLUMN allow_ips  VARCHAR(1024) NOT NULL DEFAULT '';
