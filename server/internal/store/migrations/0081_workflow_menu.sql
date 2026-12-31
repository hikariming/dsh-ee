-- 工作流页面（docs/workflow-engine.md §8）：给已有部署补一条菜单，挂在「我的应用」后面。
-- 没有启用工作流（DSH_EE_WORKFLOW）时接口不返回这一项。全新部署由 rbac.DefaultMenus 写入。
INSERT INTO menus (parent_id, kind, title, path, page_key, icon, permission, sort, visible, created_at, updated_at)
SELECT b.parent_id, 'page', '工作流', '/workflows', 'workflows', 'Workflow', 'portal.view', b.sort + 5, 1, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3)
FROM menus b
WHERE b.page_key = 'build'
  AND NOT EXISTS (SELECT 1 FROM menus WHERE page_key = 'workflows' OR path = '/workflows')
ORDER BY b.id LIMIT 1;
