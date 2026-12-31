-- 流程里用的文件。内容在 DSH_EE_DATA_DIR/workflow-files。
CREATE TABLE workflow_files (
  id          BIGINT       NOT NULL AUTO_INCREMENT PRIMARY KEY,
  owner_id    BIGINT       NOT NULL,
  name        VARCHAR(255) NOT NULL,
  mime        VARCHAR(128) NOT NULL,
  size        BIGINT       NOT NULL,
  storage_key VARCHAR(64)  NOT NULL,
  created_at  DATETIME(3)  NOT NULL,
  UNIQUE KEY uk_workflow_file_key (storage_key),
  KEY idx_workflow_file_owner (owner_id, id)
);

-- 对话。owner_id 是以谁的权限执行；end_user 是通过 API 接入时对方系统里的用户标识。
CREATE TABLE workflow_conversations (
  id          BIGINT        NOT NULL AUTO_INCREMENT PRIMARY KEY,
  public_id   VARCHAR(36)   NOT NULL,
  workflow_id BIGINT        NOT NULL,
  owner_id    BIGINT        NOT NULL,
  end_user    VARBINARY(255) NOT NULL DEFAULT '',
  title       VARCHAR(255)  NOT NULL DEFAULT '',
  vars        MEDIUMTEXT    NOT NULL,
  inputs      MEDIUMTEXT    NOT NULL,
  draft       TINYINT(1)    NOT NULL DEFAULT 0,
  created_at  DATETIME(3)   NOT NULL,
  updated_at  DATETIME(3)   NOT NULL,
  UNIQUE KEY uq_workflow_conversation_public (public_id),
  KEY idx_workflow_conversation_owner (workflow_id, owner_id, end_user, updated_at)
);

-- 一条消息对应一次运行。settled 表示回答和会话变量已经写回。
CREATE TABLE workflow_messages (
  id              BIGINT       NOT NULL AUTO_INCREMENT PRIMARY KEY,
  public_id       VARCHAR(36)  NOT NULL,
  conversation_id BIGINT       NOT NULL,
  run_id          BIGINT       NOT NULL,
  query           MEDIUMTEXT   NOT NULL,
  files           TEXT         NOT NULL,
  answer          MEDIUMTEXT   NOT NULL,
  status          VARCHAR(16)  NOT NULL,
  error           TEXT         NOT NULL,
  settled         TINYINT(1)   NOT NULL DEFAULT 0,
  feedback        VARCHAR(8)   NOT NULL DEFAULT '',
  created_at      DATETIME(3)  NOT NULL,
  UNIQUE KEY uq_workflow_message_public (public_id),
  UNIQUE KEY uq_workflow_message_run (run_id),
  KEY idx_workflow_message_conversation (conversation_id, id)
);

-- 给外部系统用的密钥，只存摘要。
CREATE TABLE workflow_api_keys (
  id           BIGINT       NOT NULL AUTO_INCREMENT PRIMARY KEY,
  workflow_id  BIGINT       NOT NULL,
  name         VARCHAR(128) NOT NULL,
  hint         VARCHAR(16)  NOT NULL,
  key_hash     VARCHAR(64)  NOT NULL,
  created_at   DATETIME(3)  NOT NULL,
  last_used_at DATETIME(3)  NULL,
  UNIQUE KEY uq_workflow_api_key (key_hash),
  KEY idx_workflow_api_key_workflow (workflow_id)
);

ALTER TABLE workflow_runs ADD COLUMN end_user VARBINARY(255) NOT NULL DEFAULT '';
