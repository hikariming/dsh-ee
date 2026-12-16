package api

import (
	"testing"
)

func TestParseSCIMFilter(t *testing.T) {
	cases := []struct {
		raw      string
		username string
		external string
		id       int64
		active   *bool
		bad      bool
	}{
		{raw: `userName eq "Alice@Example.com"`, username: "alice@example.com"},
		{raw: `externalId eq "ext-1"`, external: "ext-1"},
		{raw: `id eq "42"`, id: 42},
		{raw: `active eq false`, active: boolPtr(false)},
		{raw: `userName eq "alice" and active eq true`, bad: true},
		{raw: `displayName eq "Alice"`, bad: true},
		{raw: `id eq "nope"`, bad: true},
		{raw: `active eq maybe`, bad: true},
	}
	for _, tc := range cases {
		f, err := parseSCIMFilter(tc.raw)
		if tc.bad {
			if err == nil {
				t.Fatalf("%q 应被拒绝，得到 %+v", tc.raw, f)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%q 解析失败：%v", tc.raw, err)
		}
		if f.UserName != tc.username || f.ExternalID != tc.external || f.ID != tc.id {
			t.Fatalf("%q 解析结果不对：%+v", tc.raw, f)
		}
		if (f.Active == nil) != (tc.active == nil) || (f.Active != nil && *f.Active != *tc.active) {
			t.Fatalf("%q active 解析不对：%+v", tc.raw, f.Active)
		}
	}
}

func TestSCIMUserInput(t *testing.T) {
	parsed, reason := parseSCIMUserInput(&scimUserInput{
		UserName:    "Alice@Example.com",
		ExternalID:  "ext-1",
		DisplayName: "Alice",
		Emails:      []scimEmail{{Value: "alice@example.com", Primary: true}},
	})
	if parsed == nil {
		t.Fatalf("应能解析邮箱用户名：%s", reason)
	}
	if parsed.UserName != "alice" || parsed.SCIMName != "alice@example.com" || parsed.DisplayName != "Alice" || parsed.Email != "alice@example.com" {
		t.Fatalf("字段映射不对：%+v", parsed)
	}
	if parsed.Active != true {
		t.Fatal("未提供 active 时应默认启用")
	}
	if p, _ := parseSCIMUserInput(&scimUserInput{UserName: "bad user"}); p != nil {
		t.Fatalf("非法用户名应被拒绝：%+v", p)
	}
}

func boolPtr(v bool) *bool { return &v }
