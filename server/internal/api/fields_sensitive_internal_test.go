package api

import (
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/access"
)

func TestRedactSensitiveExplainSteps(t *testing.T) {
	c := &access.Config{
		Fields: []access.Field{
			{Object: access.ObjectUser, Key: "level", Label: "等级", Type: access.TypeLevel, Options: []string{"普通", "核心"}},
			{Object: access.ObjectDocument, Key: "secret", Label: "敏感", Type: access.TypeText, Sensitive: true},
			{Object: access.ObjectDocument, Key: "public", Label: "公开", Type: access.TypeText},
		},
		Rules: []access.Rule{
			{Name: "敏感规则", UserField: "level", DocField: "secret"},
			{Name: "普通规则", UserField: "level", DocField: "public"},
		},
	}
	sensitive := &access.Step{Rule: "敏感规则", UserValue: []string{"核心"}, DocValue: []string{"核心机密"}, Reason: "用户的等级（核心）不低于秘密"}
	normal := &access.Step{Rule: "普通规则", UserValue: []string{"核心"}, DocValue: []string{"公开值"}, Reason: "正常判断"}
	steps := []explainStep{{Stage: "字段规则", Step: sensitive}, {Stage: "字段规则", Step: normal}}
	redactSensitiveSteps(c, steps, false)
	if sensitive.UserValue != nil || sensitive.DocValue != nil || sensitive.Reason != "规则涉及敏感字段，值已脱敏" {
		t.Fatalf("敏感规则步骤未脱敏：%+v", sensitive)
	}
	if len(normal.DocValue) != 1 || normal.DocValue[0] != "公开值" {
		t.Fatalf("普通规则不应受影响：%+v", normal)
	}
	if normal.Reason != "正常判断" {
		t.Fatalf("普通规则原因被误改：%s", normal.Reason)
	}
}
