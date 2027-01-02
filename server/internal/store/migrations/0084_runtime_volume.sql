-- 员工云电脑的持久卷：沙箱被删除或宿主机重启后，换一台沙箱挂回同一个卷，文件不丢。
-- 空串表示没有卷（未开启 DSH_EE_RUNTIME_VOLUMES，或还没建过电脑）。
ALTER TABLE runtime_computers ADD COLUMN volume_key VARCHAR(64) NOT NULL DEFAULT '';
