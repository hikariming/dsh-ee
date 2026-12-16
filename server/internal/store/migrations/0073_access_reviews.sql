-- 特权访问评审：创建时快照当前角色分配，逐项保留或撤销，全部决定后关闭。
-- 条目保存用户 / 角色快照，用户改资料、角色改名或删除后仍能看懂当时评审的是什么。
CREATE TABLE access_reviews (
  id          BIGINT        NOT NULL AUTO_INCREMENT,
  title       VARCHAR(128)  NOT NULL,
  scope       VARCHAR(16)   NOT NULL DEFAULT 'privileged',
  status      VARCHAR(16)   NOT NULL DEFAULT 'open',
  created_by  BIGINT        NULL,
  created_at  DATETIME(3)   NOT NULL,
  closed_by   BIGINT        NULL,
  closed_at   DATETIME(3)   NULL,
  PRIMARY KEY (id),
  KEY idx_access_reviews_status (status, created_at)
);

CREATE TABLE access_review_items (
  id             BIGINT        NOT NULL AUTO_INCREMENT,
  review_id      BIGINT        NOT NULL,
  user_id        BIGINT        NOT NULL,
  role_id        BIGINT        NOT NULL,
  username       VARCHAR(64)   NOT NULL,
  display_name   VARCHAR(128)  NOT NULL,
  department     VARCHAR(128)  NOT NULL,
  auth_source    VARCHAR(16)   NOT NULL,
  disabled       TINYINT(1)    NOT NULL DEFAULT 0,
  role_code      VARCHAR(64)   NOT NULL,
  role_name      VARCHAR(64)   NOT NULL,
  role_is_super  TINYINT(1)    NOT NULL DEFAULT 0,
  decision       VARCHAR(16)   NOT NULL DEFAULT 'pending',
  decided_by     BIGINT        NULL,
  decided_at     DATETIME(3)   NULL,
  created_at     DATETIME(3)   NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uq_access_review_item (review_id, user_id, role_id),
  KEY idx_access_review_item_decision (review_id, decision)
);

-- 已有部署把「访问评审」放进「账号与权限」；菜单为空或管理员改过分组名时不硬塞。
INSERT INTO menus (parent_id, kind, title, path, page_key, icon, permission, sort, visible, created_at, updated_at)
SELECT g.id, 'page', '访问评审', '/admin/access-reviews', 'admin-access-reviews', 'ClipboardCheck', 'roles.manage', 50, 1, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3)
FROM menus g
WHERE g.kind = 'group' AND g.parent_id IS NULL AND g.title = '账号与权限'
  AND NOT EXISTS (SELECT 1 FROM menus WHERE page_key = 'admin-access-reviews')
ORDER BY g.id DESC
LIMIT 1;
