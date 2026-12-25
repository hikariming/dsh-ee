-- SCIM 2.0 Groups：组与成员；角色仍由「登录方式 → 组与角色映射」决定，不按组名直接授予角色。
CREATE TABLE scim_groups (
  id           BIGINT       NOT NULL AUTO_INCREMENT,
  display_name VARCHAR(255) NOT NULL,
  external_id  VARCHAR(255) NULL,
  created_at   DATETIME(3)  NOT NULL,
  updated_at   DATETIME(3)  NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_scim_groups_display_name (display_name),
  UNIQUE KEY uk_scim_groups_external_id (external_id)
);

CREATE TABLE scim_group_members (
  group_id   BIGINT      NOT NULL,
  user_id    BIGINT      NOT NULL,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (group_id, user_id),
  KEY idx_scim_group_members_user (user_id)
);

-- 最近一次 OIDC 登录声明里的组名：SCIM 组变更时与 SCIM 组一起按 OIDC 组→角色映射重算，
-- 避免把只在 ID token 里的组授予的角色误删。
CREATE TABLE user_oidc_groups (
  user_id    BIGINT       NOT NULL,
  group_name VARCHAR(255) NOT NULL,
  updated_at DATETIME(3)  NOT NULL,
  PRIMARY KEY (user_id, group_name)
);
