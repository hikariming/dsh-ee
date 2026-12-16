-- 工具定义钉扎：重新同步时比较声明指纹。上游把已批准工具的描述、Schema 或读写属性改掉时，
-- 先停用并等管理员重新启用确认；approved_fingerprint 记录上一次批准的定义。
ALTER TABLE connection_tools
  ADD COLUMN fingerprint CHAR(64) NOT NULL DEFAULT '',
  ADD COLUMN approved_fingerprint CHAR(64) NOT NULL DEFAULT '';
