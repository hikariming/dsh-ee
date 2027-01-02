-- 移动办公：聊天软件接入（docs/mobile-office.md）。
CREATE TABLE channels (
  id           BIGINT        NOT NULL AUTO_INCREMENT PRIMARY KEY,
  platform     VARCHAR(16)   NOT NULL,
  name         VARCHAR(128)  NOT NULL,
  config       TEXT          NOT NULL,
  secret       BLOB          NOT NULL,
  enabled      TINYINT(1)    NOT NULL DEFAULT 0,
  -- 只发链接：正文留在 dsh-ee，不发到聊天软件
  link_only    TINYINT(1)    NOT NULL DEFAULT 0,
  hourly_limit INT           NOT NULL DEFAULT 60,
  status       VARCHAR(16)   NOT NULL DEFAULT 'off',
  status_note  VARCHAR(512)  NOT NULL DEFAULT '',
  status_at    DATETIME(3)   NULL,
  created_at   DATETIME(3)   NOT NULL,
  updated_at   DATETIME(3)   NOT NULL
);

-- 收到的消息。(channel_id, event_id) 唯一，用来去重；正文处理完即清，行保留 7 天。
-- status：new 待处理 → ready 已认人、附件已取 → done。batch_id 是合并成同一轮的第一条消息。
CREATE TABLE channel_events (
  id              BIGINT       NOT NULL AUTO_INCREMENT PRIMARY KEY,
  channel_id      BIGINT       NOT NULL,
  event_id        VARCHAR(191) NOT NULL,
  sender_id       VARCHAR(191) NOT NULL,
  thread_key      CHAR(64)     NOT NULL,
  user_id         BIGINT       NOT NULL DEFAULT 0,
  payload         MEDIUMTEXT   NULL,
  uploads         TEXT         NULL,
  conversation_id BIGINT       NOT NULL DEFAULT 0,
  status          VARCHAR(8)   NOT NULL DEFAULT 'new',
  attempts        INT          NOT NULL DEFAULT 0,
  batch_id        BIGINT       NOT NULL DEFAULT 0,
  created_at      DATETIME(3)  NOT NULL,
  UNIQUE KEY uq_channel_event (channel_id, event_id),
  KEY idx_channel_event_status (status, id),
  KEY idx_channel_event_user (user_id, created_at),
  KEY idx_channel_event_created (created_at)
);

-- 由聊天软件触发的轮次。群聊的上下文也从这里取（content 是 @ 机器人的原话）。
-- state：running → done。
CREATE TABLE channel_turns (
  task_id     BIGINT        NOT NULL PRIMARY KEY,
  channel_id  BIGINT        NOT NULL,
  group_id    BIGINT        NOT NULL DEFAULT 0,
  template_id BIGINT        NOT NULL DEFAULT 0,
  user_id     BIGINT        NOT NULL,
  thread_key  CHAR(64)      NOT NULL,
  target      TEXT          NOT NULL,
  content     TEXT          NOT NULL,
  progress    VARCHAR(512)  NOT NULL DEFAULT '',
  shown       VARCHAR(512)  NOT NULL DEFAULT '',
  state       VARCHAR(8)    NOT NULL DEFAULT 'running',
  created_at  DATETIME(3)   NOT NULL,
  KEY idx_channel_turn_state (state, channel_id),
  KEY idx_channel_turn_thread (channel_id, thread_key, task_id)
);

-- 机器人进过的群。默认关，由管理员逐个开通；connections 是允许的能力 ID（JSON 数组），NULL 表示不额外限制。
CREATE TABLE channel_groups (
  id          BIGINT       NOT NULL AUTO_INCREMENT PRIMARY KEY,
  channel_id  BIGINT       NOT NULL,
  chat_id     VARCHAR(191) NOT NULL,
  name        VARCHAR(255) NOT NULL DEFAULT '',
  enabled     TINYINT(1)   NOT NULL DEFAULT 0,
  assets      TEXT         NULL,
  created_at  DATETIME(3)  NOT NULL,
  updated_at  DATETIME(3)  NOT NULL,
  UNIQUE KEY uq_channel_group (channel_id, chat_id)
);

-- 发件箱。dedupe_key 保证同一件事只发一次；status：pending → sent / failed，held 是等员工下次发消息再补发。
CREATE TABLE channel_outbox (
  id          BIGINT       NOT NULL AUTO_INCREMENT PRIMARY KEY,
  channel_id  BIGINT       NOT NULL,
  user_id     BIGINT       NOT NULL DEFAULT 0,
  task_id     BIGINT       NOT NULL DEFAULT 0,
  dedupe_key  VARCHAR(128) NOT NULL,
  target      TEXT         NOT NULL,
  message     MEDIUMTEXT   NULL,
  ref         VARCHAR(191) NOT NULL DEFAULT '',
  status      VARCHAR(8)   NOT NULL DEFAULT 'pending',
  attempts    INT          NOT NULL DEFAULT 0,
  next_at     DATETIME(3)  NOT NULL,
  error       VARCHAR(512) NOT NULL DEFAULT '',
  created_at  DATETIME(3)  NOT NULL,
  updated_at  DATETIME(3)  NOT NULL,
  UNIQUE KEY uq_channel_outbox (channel_id, dedupe_key),
  KEY idx_channel_outbox_due (channel_id, status, next_at),
  KEY idx_channel_outbox_created (created_at)
);

-- 员工的聊天账号。单独存，不进 user_identities：绑定聊天账号不能变成登录凭据。
-- 个人微信的令牌、游标和 context_token 也在这里（加密）。
CREATE TABLE channel_accounts (
  id           BIGINT        NOT NULL AUTO_INCREMENT PRIMARY KEY,
  channel_id   BIGINT        NOT NULL,
  user_id      BIGINT        NOT NULL,
  subject      VARCHAR(191)  NOT NULL,
  secret       BLOB          NULL,
  base_url     VARCHAR(255)  NOT NULL DEFAULT '',
  recv_cursor  MEDIUMTEXT    NULL,
  reply_token  BLOB          NULL,
  expired      TINYINT(1)    NOT NULL DEFAULT 0,
  problem      VARCHAR(512)  NOT NULL DEFAULT '',
  created_at   DATETIME(3)   NOT NULL,
  updated_at   DATETIME(3)   NOT NULL,
  UNIQUE KEY uq_channel_account_subject (channel_id, subject),
  UNIQUE KEY uq_channel_account_user (channel_id, user_id)
);

CREATE TABLE channel_bind_codes (
  code_hash  CHAR(64)    NOT NULL PRIMARY KEY,
  user_id    BIGINT      NOT NULL,
  expires_at DATETIME(3) NOT NULL,
  KEY idx_channel_bind_user (user_id)
);

-- 默认助手：员工第一次发消息时照它建好自己的机器人。department 为空是全公司。
CREATE TABLE runtime_bot_templates (
  id             BIGINT        NOT NULL AUTO_INCREMENT PRIMARY KEY,
  name           VARCHAR(128)  NOT NULL,
  prompt         TEXT          NOT NULL,
  department     VARCHAR(128)  NOT NULL DEFAULT '',
  approval_mode  VARCHAR(16)   NOT NULL DEFAULT 'manual',
  approval_rules TEXT          NULL,
  assets         TEXT          NULL,
  enabled        TINYINT(1)    NOT NULL DEFAULT 1,
  created_at     DATETIME(3)   NOT NULL,
  updated_at     DATETIME(3)   NOT NULL,
  UNIQUE KEY uq_runtime_bot_template_department (department)
);
ALTER TABLE runtime_bots ADD COLUMN template_id BIGINT NULL;
ALTER TABLE runtime_bots ADD UNIQUE KEY uq_runtime_bot_template_owner (template_id, owner_id);

-- 两段式审批：deferred=1 表示那一轮已经结束，批准后由服务端按存下的参数执行。
-- outcome 是执行结果，followed 表示已经把结果告诉员工；card_sent 表示卡片已发到聊天软件；code 是文字口令的编号。
ALTER TABLE write_confirmations ADD COLUMN deferred TINYINT(1) NOT NULL DEFAULT 0;
ALTER TABLE write_confirmations ADD COLUMN outcome MEDIUMTEXT NULL;
ALTER TABLE write_confirmations ADD COLUMN followed TINYINT(1) NOT NULL DEFAULT 0;
ALTER TABLE write_confirmations ADD COLUMN card_sent TINYINT(1) NOT NULL DEFAULT 0;
ALTER TABLE write_confirmations ADD COLUMN code VARCHAR(8) NOT NULL DEFAULT '';
ALTER TABLE write_confirmations ADD KEY idx_write_confirm_deferred (deferred, followed, status);
