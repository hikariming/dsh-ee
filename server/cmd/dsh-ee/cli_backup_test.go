package main

import (
	"strings"
	"testing"
)

func TestCLIBackupUsageAndGuards(t *testing.T) {
	if _, code, out, _ := cli("backup", "--help"); code != 0 || !strings.Contains(out, "dsh-ee backup create") || !strings.Contains(out, "dsh-ee backup restore") {
		t.Fatalf("backup --help 应给用法：%d\n%s", code, out)
	}
	if _, code, _, errOut := cli("backup"); code != 2 || !strings.Contains(errOut, "dsh-ee backup create") {
		t.Fatalf("backup 无子命令应报用法：%d\n%s", code, errOut)
	}
	if _, code, _, errOut := cli("backup", "restore", "--in", "x"); code != 2 || !strings.Contains(errOut, "--yes") {
		t.Fatalf("restore 未确认应被拒绝：%d\n%s", code, errOut)
	}
	t.Setenv("DSH_EE_DSN", "")
	t.Setenv("DSH_EE_DATA_DIR", "")
	if _, code, _, errOut := cli("backup", "create", "--out", "x"); code != 2 || !strings.Contains(errOut, "DSH_EE_DSN") {
		t.Fatalf("create 缺环境变量应报配置错误：%d\n%s", code, errOut)
	}
	t.Setenv("DSH_EE_DSN", "root:@tcp(127.0.0.1:4000)/")
	t.Setenv("DSH_EE_DATA_DIR", "relative/data")
	if _, code, _, errOut := cli("backup", "create", "--out", "x"); code != 2 || !strings.Contains(errOut, "绝对路径") {
		t.Fatalf("create 相对数据目录应被拒绝：%d\n%s", code, errOut)
	}
	if _, code, _, errOut := cli("backup", "nope"); code != 2 || !strings.Contains(errOut, "不认识的命令") {
		t.Fatalf("未知 backup 子命令应报用法：%d\n%s", code, errOut)
	}
}
