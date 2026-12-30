-- 迭代与循环里的节点按「容器[轮次].节点」记录，最多嵌套三层，原来的 64 字节放不下。
ALTER TABLE workflow_node_runs MODIFY COLUMN node_id VARBINARY(300) NOT NULL;
ALTER TABLE workflow_events MODIFY COLUMN node_id VARBINARY(300) NOT NULL;
