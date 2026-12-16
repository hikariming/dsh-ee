-- SCIM 2.0：企业 IdP 用独立 Bearer 令牌推送用户。
-- 令牌只存 sha256；SCIM 管理的是 scim_user_links 里绑定的 OIDC 预建账号，不直接接管本地/LDAP 账号。
CREATE TABLE scim_tokens (
  id           BIGINT       NOT NULL AUTO_INCREMENT,
  name         VARCHAR(128) NOT NULL,
  token_hash   CHAR(64)     NOT NULL,
  created_by   BIGINT       NULL,
  created_at   DATETIME(3)  NOT NULL,
  last_used_at DATETIME(3)  NULL,
  revoked_at   DATETIME(3)  NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_scim_tokens_hash (token_hash),
  KEY idx_scim_tokens_active (revoked_at)
);

-- SCIM 的 userName 可能是完整邮箱，dsh-ee 用户名只允许邮箱前缀；两者分开存。
-- deleted_at 是 SCIM DELETE 的软删除标记：账号保留（资产/审计不丢），但从 SCIM 列表消失，可被重新开通。
CREATE TABLE scim_user_links (
  user_id       BIGINT       NOT NULL,
  scim_username VARCHAR(255) NOT NULL,
  external_id   VARCHAR(255) NULL,
  created_at    DATETIME(3)  NOT NULL,
  updated_at    DATETIME(3)  NOT NULL,
  deleted_at    DATETIME(3)  NULL,
  PRIMARY KEY (user_id),
  UNIQUE KEY uk_scim_user_links_username (scim_username),
  UNIQUE KEY uk_scim_user_links_external_id (external_id)
);
