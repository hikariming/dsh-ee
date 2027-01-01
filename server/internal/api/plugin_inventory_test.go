package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/rbac"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

type inventoryView struct {
	Days    int            `json:"days"`
	Summary map[string]int `json:"summary"`
	Plugins []struct {
		Name            string         `json:"name"`
		Managed         bool           `json:"managed"`
		Official        bool           `json:"official"`
		LatestVersion   string         `json:"latest_version"`
		Devices         int            `json:"devices"`
		Users           int            `json:"users"`
		EnabledDevices  int            `json:"enabled_devices"`
		OutdatedDevices int            `json:"outdated_devices"`
		SourceKinds     map[string]int `json:"source_kinds"`
		Versions        []struct {
			Version string `json:"version"`
			Devices int    `json:"devices"`
		} `json:"versions"`
	} `json:"plugins"`
	Installs []struct {
		Name       string `json:"name"`
		Version    string `json:"version"`
		Username   string `json:"username"`
		Department string `json:"department"`
		SourceKind string `json:"source_kind"`
		Outdated   bool   `json:"outdated"`
	} `json:"installs"`
}

func TestDshPluginInventoryReportAndAdminStats(t *testing.T) {
	f := newPrincipalFixture(t)
	scopes := []string{rbac.ScopeModels, rbac.ScopeHub, rbac.ScopeConnections}
	ua := f.user(t, "inv-user-a", nil)
	ub := f.user(t, "inv-user-b", nil)
	f.token(t, ua.ID, "ee_at_inv_a", scopes, nil, nil)
	f.token(t, ub.ID, "ee_at_inv_b", scopes, nil, nil)

	// 企业源里上架 @company/tool 1.2.0，作为「最新版本」的参照。
	ctx := context.Background()
	if _, err := f.st.PublishHosted(ctx,
		&store.NpmPackage{Name: "@company/tool", Origin: "hosted", IsPlugin: true},
		&store.NpmVersion{Name: "@company/tool", Version: "1.2.0", IsPlugin: true, Status: "published", Manifest: json.RawMessage(`{}`)},
		map[string]string{"latest": "1.2.0"}, store.CatalogPatch{}); err != nil {
		t.Fatal(err)
	}

	c := newClient(t, f.ts.URL)
	report := func(token string, plugins any) (int, []byte) {
		t.Helper()
		return c.do("POST", "/api/dsh/plugin-inventory", map[string]any{"plugins": plugins, "future_field": 1}, bearer(token))
	}
	code, body := report("ee_at_inv_a", []map[string]any{
		{"name": "@company/tool", "version": "1.0.0", "enabled": true, "source_kind": "registry"},
		{"name": "community-x", "version": "2.0.0", "enabled": true, "source_kind": "path"},
		{"name": "@deepseek-ai/shipped", "version": "0.9.0", "enabled": false, "official": true, "source_kind": "registry"},
		{"name": "@deepseek-ai/dsh-base", "version": "0.4.0", "enabled": true, "source_kind": "registry"},
		{"name": "@deepseek-ai/fake", "version": "1.0.0", "enabled": true, "source_kind": "path"},
		{"name": "../bad", "version": "1.0.0"},
		{"name": "community-x", "version": "9.9.9"},
	})
	expect(t, "员工 A 上报", code, 200, body)
	if got := decode[map[string]any](t, body)["accepted"]; got != float64(5) {
		t.Fatalf("应收下 5 个插件（丢掉非法名与重复名），得到 %v", got)
	}
	// 只把私装的告诉员工：企业源里上架的、DSH 官方自带的（包括没带官方标记的基础包）不算；本机目录里冒名的算
	if got := decode[struct{ Unmanaged []string }](t, body).Unmanaged; strings.Join(got, ",") != "community-x,@deepseek-ai/fake" {
		t.Fatalf("私装名单不对：%s", body)
	}
	code, body = report("ee_at_inv_b", []map[string]any{
		{"name": "@company/tool", "version": "1.2.0", "enabled": true, "source_kind": "weird"},
	})
	expect(t, "员工 B 上报", code, 200, body)

	// 同名的包一台是官方自带、一台来自本机目录：管理端仍要算私装
	code, body = report("ee_at_inv_b", []map[string]any{
		{"name": "@company/tool", "version": "1.2.0", "enabled": true, "source_kind": "weird"},
		{"name": "@deepseek-ai/dsh-base", "version": "0.4.0", "enabled": true, "source_kind": "path"},
	})
	expect(t, "员工 B 装了冒名的包", code, 200, body)
	code, body = f.admin.do("GET", "/api/admin/plugin-installs", nil, nil)
	expect(t, "装机统计", code, 200, body)
	for _, p := range decode[inventoryView](t, body).Plugins {
		if p.Name == "@deepseek-ai/dsh-base" && p.Official {
			t.Fatalf("有一台是本机目录装的，不能算官方：%s", body)
		}
	}
	code, body = report("ee_at_inv_b", []map[string]any{
		{"name": "@company/tool", "version": "1.2.0", "enabled": true, "source_kind": "weird"},
	})
	expect(t, "员工 B 卸掉", code, 200, body)

	// 再报一次整体替换：A 卸掉了官方插件。
	code, body = report("ee_at_inv_a", []map[string]any{
		{"name": "@company/tool", "version": "1.0.0", "enabled": true, "source_kind": "registry"},
		{"name": "community-x", "version": "2.0.0", "enabled": false, "source_kind": "path"},
	})
	expect(t, "员工 A 再次上报", code, 200, body)

	code, body = f.admin.do("GET", "/api/admin/plugin-installs", nil, nil)
	expect(t, "管理员看装机统计", code, 200, body)
	v := decode[inventoryView](t, body)
	if v.Days != 30 || v.Summary["devices"] != 2 || v.Summary["users"] != 2 || v.Summary["plugins"] != 2 || v.Summary["unmanaged_plugins"] != 1 {
		t.Fatalf("汇总不对：%s", body)
	}
	tool, community := v.Plugins[0], v.Plugins[1]
	if tool.Name != "@company/tool" || !tool.Managed || tool.LatestVersion != "1.2.0" || tool.Devices != 2 || tool.Users != 2 ||
		tool.EnabledDevices != 2 || tool.OutdatedDevices != 1 || len(tool.Versions) != 2 || tool.Versions[0].Version != "1.2.0" {
		t.Fatalf("@company/tool 统计不对：%+v", tool)
	}
	if tool.SourceKinds["registry"] != 1 || tool.SourceKinds["other"] != 1 {
		t.Fatalf("未知来源类别应记为 other：%+v", tool.SourceKinds)
	}
	if community.Name != "community-x" || community.Managed || community.Devices != 1 || community.EnabledDevices != 0 || community.SourceKinds["path"] != 1 {
		t.Fatalf("community-x 统计不对：%+v", community)
	}
	if v.Installs != nil {
		t.Fatalf("不带 name 不应返回明细")
	}

	code, body = f.admin.do("GET", "/api/admin/plugin-installs?name="+url.QueryEscape("@company/tool"), nil, nil)
	expect(t, "插件明细", code, 200, body)
	v = decode[inventoryView](t, body)
	if len(v.Installs) != 2 {
		t.Fatalf("明细应有 2 台设备：%s", body)
	}
	for _, it := range v.Installs {
		if it.Department != "研发效能部" || it.Outdated != (it.Username == "inv-user-a") {
			t.Fatalf("明细不对：%+v", it)
		}
	}

	code, body = f.admin.do("GET", "/api/admin/plugin-installs?department="+url.QueryEscape("不存在的部门"), nil, nil)
	expect(t, "按部门筛选", code, 200, body)
	if v = decode[inventoryView](t, body); v.Summary["devices"] != 0 || len(v.Plugins) != 0 {
		t.Fatalf("别的部门不应有数据：%s", body)
	}
	code, body = f.admin.do("GET", "/api/admin/plugin-installs?days=91", nil, nil)
	expect(t, "days 越界", code, 400, body)

	// 员工看不到管理端统计；网页会话（没有接入令牌）不能上报；一次报太多被拒。
	code, body = c.do("GET", "/api/admin/plugin-installs", nil, bearer("ee_at_inv_a"))
	if code == 200 {
		t.Fatalf("员工令牌不应能看装机统计：%s", body)
	}
	code, body = f.admin.do("POST", "/api/dsh/plugin-inventory", map[string]any{"plugins": []any{}}, nil)
	if code == 200 {
		t.Fatalf("网页会话不应能上报：%s", body)
	}
	many := make([]map[string]any, 501)
	for i := range many {
		many[i] = map[string]any{"name": fmt.Sprintf("p%d", i), "version": "1.0.0"}
	}
	code, body = report("ee_at_inv_a", many)
	expect(t, "超过 500 个插件", code, 400, body)

	// 报空清单等于全部卸载。
	code, body = report("ee_at_inv_b", []any{})
	expect(t, "员工 B 报空清单", code, 200, body)
	code, body = f.admin.do("GET", "/api/admin/plugin-installs", nil, nil)
	expect(t, "清空后的统计", code, 200, body)
	if v = decode[inventoryView](t, body); v.Summary["devices"] != 1 || v.Plugins[0].Devices != 1 {
		t.Fatalf("B 清空后只剩 A 一台设备：%s", body)
	}
}
