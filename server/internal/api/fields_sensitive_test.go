package api_test

import (
	"fmt"
	"strings"
	"testing"
)

// 敏感字段：非字段管理员拿到的是脱敏值、不能改；字段管理员仍可查看和修改；审计里不落原文。
func TestSensitiveFieldMasking(t *testing.T) {
	f := newSvcFixture(t)
	admin := f.admin
	alice, _ := f.user("alice")
	code, body := admin.do("GET", "/api/admin/users", nil, nil)
	expect(t, "列出用户", code, 200, body)
	users := decodeAs[struct {
		Users []struct {
			ID       int64
			Username string
		}
	}](t, body)
	var aliceID int64
	for _, u := range users.Users {
		if u.Username == "alice" {
			aliceID = u.ID
		}
	}
	if aliceID == 0 {
		t.Fatalf("没找到 alice：%s", body)
	}

	code, body = admin.do("POST", "/api/admin/fields", map[string]any{
		"object": "user", "key": "phone", "label": "手机号", "type": "text", "access": false, "sensitive": true,
	}, nil)
	expect(t, "建敏感字段", code, 201, body)
	field := decodeAs[struct {
		ID        int64
		Sensitive bool
	}](t, body)
	if field.ID == 0 || !field.Sensitive {
		t.Fatalf("敏感字段定义不对：%s", body)
	}

	// PATCH 也能改敏感标记（字段管理员）。
	code, body = admin.do("POST", "/api/admin/fields", map[string]any{
		"object": "user", "key": "note", "label": "备注", "type": "text", "access": false,
	}, nil)
	expect(t, "建普通字段", code, 201, body)
	note := decodeAs[struct {
		ID        int64
		Sensitive bool
	}](t, body)
	code, body = admin.do("PATCH", fmt.Sprintf("/api/admin/fields/%d", note.ID), map[string]any{"sensitive": true}, nil)
	expect(t, "改成敏感字段", code, 200, body)
	if !decodeAs[struct{ Sensitive bool }](t, body).Sensitive {
		t.Fatalf("PATCH sensitive 没生效：%s", body)
	}

	phone := "13800138000"
	code, body = admin.do("PUT", fmt.Sprintf("/api/fields/user/%d", aliceID), map[string]any{
		"values": map[string]any{"phone": phone},
	}, nil)
	expect(t, "字段管理员写敏感值", code, 200, body)

	type view struct {
		Key       string
		Value     any
		Redacted  bool
		Editable  bool
		Sensitive bool
	}
	var aliceView struct {
		Fields []view
	}
	code, body = alice.do("GET", fmt.Sprintf("/api/fields/user/%d", aliceID), nil, nil)
	expect(t, "员工看自己的敏感字段", code, 200, body)
	aliceView = decodeAs[struct{ Fields []view }](t, body)
	if len(aliceView.Fields) == 0 {
		t.Fatalf("没有字段视图：%s", body)
	}
	sawRedacted := false
	for _, v := range aliceView.Fields {
		if v.Key != "phone" {
			continue
		}
		sawRedacted = true
		if v.Value != nil || !v.Redacted || v.Editable || !v.Sensitive {
			t.Fatalf("员工看到的敏感字段应脱敏且不可编辑：%+v", v)
		}
	}
	if !sawRedacted {
		t.Fatalf("响应里没有 phone 字段：%s", body)
	}

	var adminView struct {
		Fields []view
	}
	code, body = admin.do("GET", fmt.Sprintf("/api/fields/user/%d", aliceID), nil, nil)
	expect(t, "字段管理员看敏感字段", code, 200, body)
	adminView = decodeAs[struct{ Fields []view }](t, body)
	for _, v := range adminView.Fields {
		if v.Key == "phone" && (v.Value != phone || v.Redacted || !v.Editable) {
			t.Fatalf("字段管理员应看到原值：%+v", v)
		}
	}

	code, body = alice.do("PUT", fmt.Sprintf("/api/fields/user/%d", aliceID), map[string]any{
		"values": map[string]any{"phone": "13900139000"},
	}, nil)
	expect(t, "员工不能改敏感字段", code, 403, body)

	code, body = admin.do("GET", "/api/admin/audit?action=field.value", nil, nil)
	expect(t, "读字段审计", code, 200, body)
	if strings.Contains(string(body), phone) {
		t.Fatalf("审计接口不应出现敏感字段原文：%s", body)
	}
	if !strings.Contains(string(body), "[redacted]") {
		t.Fatalf("审计里应记录脱敏占位：%s", body)
	}
}

// 知识库维护者能改普通字段，但敏感字段仍只有字段管理员能改（不能只因是维护者就绕过脱敏）。
func TestSensitiveFieldRequiresManageToEdit(t *testing.T) {
	f := newSvcFixture(t)
	admin := f.admin
	alice, _ := f.user("alice")
	code, body := admin.do("GET", "/api/admin/users", nil, nil)
	expect(t, "列出用户", code, 200, body)
	users := decodeAs[struct {
		Users []struct {
			ID       int64
			Username string
		}
	}](t, body)
	var aliceID int64
	for _, u := range users.Users {
		if u.Username == "alice" {
			aliceID = u.ID
		}
	}

	code, body = admin.do("POST", "/api/kb", map[string]any{
		"slug": "secret-plan", "title": "敏感规划", "maintainers": map[string]any{"users": []int64{aliceID}},
	}, nil)
	expect(t, "建知识库", code, 201, body)
	kbID := decodeAs[struct{ ID int64 }](t, body).ID
	code, body = admin.do("POST", "/api/admin/fields", map[string]any{
		"object": "kbase", "key": "phone", "label": "手机号", "type": "text", "access": false, "sensitive": true,
	}, nil)
	expect(t, "建知识库敏感字段", code, 201, body)

	code, body = admin.do("PUT", fmt.Sprintf("/api/fields/kbase/%d", kbID), map[string]any{
		"values": map[string]any{"phone": "13800138000"},
	}, nil)
	expect(t, "字段管理员写知识库敏感值", code, 200, body)

	code, body = alice.do("PUT", fmt.Sprintf("/api/fields/kbase/%d", kbID), map[string]any{
		"values": map[string]any{"phone": "13900139000"},
	}, nil)
	expect(t, "知识库维护者不能改敏感字段", code, 403, body)
}
