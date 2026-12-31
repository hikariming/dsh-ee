-- sensitive 是 OceanBase 的保留字，要加反引号。
-- 敏感字段：值只对字段管理员显示、只有字段管理员能改；写入审计前脱敏。
ALTER TABLE field_defs ADD COLUMN `sensitive` TINYINT NOT NULL DEFAULT 0;
