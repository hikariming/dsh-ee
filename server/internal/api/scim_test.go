package api_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/api"
	"github.com/hikariming/dsh-ee/server/internal/secret"
)

func TestSCIMProvisioning(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	if _, err := api.Bootstrap(ctx, st, "admin", adminPassword); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, _ := secret.NewBox(key)
	idp := newFakeIdP(t)
	ts := httptest.NewServer(api.New(st, box, api.Options{DataDir: t.TempDir(), OIDCClient: idp.Client()}, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler())
	defer ts.Close()

	admin := newClient(t, ts.URL)
	code, body := admin.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": adminPassword}, nil)
	expect(t, "管理员登录", code, 200, body)

	code, body = admin.do("POST", "/api/admin/scim/tokens", map[string]any{"name": "Okta"}, nil)
	expect(t, "创建 SCIM 令牌", code, 201, body)
	var issue struct {
		Token string `json:"token"`
		Info  struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"info"`
	}
	if err := json.Unmarshal(body, &issue); err != nil {
		t.Fatal(err)
	}
	if issue.Token == "" || issue.Info.ID == 0 || issue.Info.Name != "Okta" {
		t.Fatalf("SCIM 令牌响应不完整：%s", body)
	}
	code, body = admin.do("GET", "/api/admin/scim/tokens", nil, nil)
	expect(t, "列出 SCIM 令牌", code, 200, body)
	if strings.Contains(string(body), issue.Token) {
		t.Fatal("列表接口不应返回 SCIM 令牌明文")
	}

	scim := newClient(t, ts.URL)
	auth := map[string]string{"Authorization": "Bearer " + issue.Token}
	code, body = scim.do("GET", "/scim/v2/Users", nil, nil)
	expect(t, "缺少 SCIM 令牌", code, 401, body)
	code, body = scim.do("GET", "/scim/v2/ServiceProviderConfig", nil, map[string]string{"Authorization": "Bearer wrong"})
	expect(t, "错误 SCIM 令牌", code, 401, body)
	code, body = scim.do("GET", "/scim/v2/ServiceProviderConfig", nil, auth)
	expect(t, "SCIM 发现接口", code, 200, body)
	code, body = scim.do("GET", "/scim/v2/Users", nil, auth)
	expect(t, "SCIM 用户列表初始为空", code, 200, body)

	createBody := map[string]any{
		"schemas":     []string{"urn:ietf:params:scim:schemas:core:2.0:User"},
		"userName":    "Alice@Example.com",
		"externalId":  "ext-1",
		"displayName": "Alice",
		"name":        map[string]any{"givenName": "Alice", "familyName": "A"},
		"emails":      []map[string]any{{"value": "alice@example.com", "type": "work", "primary": true}},
		"active":      true,
	}
	scimHeaders := map[string]string{"Authorization": "Bearer " + issue.Token, "Content-Type": "application/scim+json"}
	code, body = scim.do("POST", "/scim/v2/Users", createBody, scimHeaders)
	expect(t, "SCIM 创建用户", code, 201, body)
	var created struct {
		ID          string `json:"id"`
		UserName    string `json:"userName"`
		ExternalID  string `json:"externalId"`
		Active      bool   `json:"active"`
		DisplayName string `json:"displayName"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.UserName != "alice@example.com" || created.ExternalID != "ext-1" || !created.Active || created.DisplayName != "Alice" {
		t.Fatalf("SCIM 创建结果不对：%s", body)
	}

	filter := url.QueryEscape(`userName eq "alice@example.com"`)
	code, body = scim.do("GET", "/scim/v2/Users?filter="+filter, nil, auth)
	expect(t, "SCIM 按 userName 过滤", code, 200, body)
	if !strings.Contains(string(body), `"totalResults":1`) {
		t.Fatalf("按 userName 过滤应返回 1 条：%s", body)
	}
	code, body = scim.do("GET", "/scim/v2/Users/"+created.ID, nil, auth)
	expect(t, "SCIM 读取用户", code, 200, body)

	// 本地账号不能被 SCIM 接管。
	code, body = admin.do("POST", "/api/admin/users", map[string]any{
		"username": "localuser", "password": "local-password-1", "display_name": "Local User",
	}, nil)
	expect(t, "建本地用户", code, 201, body)
	code, body = scim.do("POST", "/scim/v2/Users", map[string]any{"userName": "localuser", "displayName": "Nope"}, auth)
	expect(t, "SCIM 不能接管本地用户", code, 409, body)

	code, body = scim.do("PATCH", "/scim/v2/Users/"+created.ID, map[string]any{
		"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []map[string]any{
			{"op": "replace", "path": "active", "value": false},
		},
	}, scimHeaders)
	expect(t, "SCIM 停用用户", code, 200, body)
	if !strings.Contains(string(body), `"active":false`) {
		t.Fatalf("停用后 active 应为 false：%s", body)
	}
	code, body = admin.do("GET", "/api/admin/users", nil, nil)
	expect(t, "读取用户列表", code, 200, body)
	if !strings.Contains(string(body), `"username":"alice"`) || !strings.Contains(string(body), `"disabled":true`) {
		t.Fatalf("停用后用户应显示为 disabled：%s", body)
	}

	code, body = scim.do("PUT", "/scim/v2/Users/"+created.ID, map[string]any{
		"schemas":     []string{"urn:ietf:params:scim:schemas:core:2.0:User"},
		"userName":    "alice@example.com",
		"externalId":  "ext-2",
		"displayName": "Alice B",
		"emails":      []map[string]any{{"value": "alice2@example.com", "primary": true}},
		"active":      true,
	}, scimHeaders)
	expect(t, "SCIM 替换用户", code, 200, body)
	if !strings.Contains(string(body), `"displayName":"Alice B"`) || !strings.Contains(string(body), `"externalId":"ext-2"`) || !strings.Contains(string(body), `"active":true`) {
		t.Fatalf("PUT 结果不对：%s", body)
	}
	code, body = scim.do("GET", "/scim/v2/Users?filter="+url.QueryEscape(`externalId eq "ext-2"`), nil, auth)
	expect(t, "SCIM 按 externalId 过滤", code, 200, body)
	if !strings.Contains(string(body), `"totalResults":1`) {
		t.Fatalf("按 externalId 过滤应返回 1 条：%s", body)
	}

	code, body = scim.do("PATCH", "/scim/v2/Users/"+created.ID, map[string]any{
		"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []map[string]any{
			{"op": "replace", "path": "name.formatted", "value": "Alice C"},
			{"op": "replace", "path": `emails[type eq "work"].value`, "value": "alice3@example.com"},
		},
	}, scimHeaders)
	expect(t, "SCIM PATCH 资料", code, 200, body)
	if !strings.Contains(string(body), `"displayName":"Alice C"`) || !strings.Contains(string(body), "alice3@example.com") {
		t.Fatalf("PATCH 结果不对：%s", body)
	}

	code, body = scim.do("DELETE", "/scim/v2/Users/"+created.ID, nil, auth)
	expect(t, "SCIM 删除用户", code, 204, body)
	code, body = scim.do("GET", "/scim/v2/Users/"+created.ID, nil, auth)
	expect(t, "删除后 SCIM 用户不可见", code, 404, body)
	code, body = scim.do("GET", "/scim/v2/Users", nil, auth)
	expect(t, "删除后列表为空", code, 200, body)
	if !strings.Contains(string(body), `"totalResults":0`) {
		t.Fatalf("删除后列表应为空：%s", body)
	}
	code, body = admin.do("GET", "/api/admin/users", nil, nil)
	expect(t, "删除后用户仍在用户列表", code, 200, body)
	if !strings.Contains(string(body), `"username":"alice"`) || !strings.Contains(string(body), `"disabled":true`) {
		t.Fatalf("SCIM 删除应保留账号并停用：%s", body)
	}

	// 软删除后重新开通：应复用同一账号，而不是新建第二个。
	code, body = scim.do("POST", "/scim/v2/Users", map[string]any{
		"userName": "alice@example.com", "externalId": "ext-1", "displayName": "Alice Again", "active": true,
	}, scimHeaders)
	expect(t, "SCIM 重新开通用户", code, 201, body)
	var recreated struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &recreated)
	if recreated.ID != created.ID {
		t.Fatalf("重新开通应复用用户 %s，实际 %s：%s", created.ID, recreated.ID, body)
	}

	// SCIM 预建的 OIDC 账号可以在关闭自动建号时直接登录，并在首次 SSO 登录时绑定 sub。
	code, body = admin.do("PUT", "/api/admin/auth/oidc", map[string]any{
		"enabled": true, "preset": "keycloak", "name": "Test SSO", "issuer": idp.URL, "clientId": "dsh-ee", "clientSecret": "idp-secret",
		"scopes": "profile email", "usernameClaim": "preferred_username", "nameClaim": "name", "emailClaim": "email",
		"departmentClaim": "department", "groupsClaim": "groups", "autoCreate": false,
	}, nil)
	expect(t, "配置 OIDC", code, 200, body)
	emp := newClient(t, ts.URL)
	if loc := idp.login(t, emp, map[string]any{
		"sub": "u-scim", "preferred_username": "alice@example.com", "name": "Alice SSO", "email": "alice@example.com",
	}, nil); loc != "/build" {
		t.Fatalf("SCIM 预建账号 OIDC 登录应回 next：%s", loc)
	}
	code, body = emp.do("GET", "/api/auth/me", nil, nil)
	expect(t, "SCIM 预建账号 OIDC 登录后的 me", code, 200, body)
	var me struct {
		Username   string `json:"username"`
		AuthSource string `json:"auth_source"`
		ExternalDN string `json:"external_dn"`
	}
	_ = json.Unmarshal(body, &me)
	if me.Username != "alice" || me.AuthSource != "oidc" || me.ExternalDN != "u-scim" {
		t.Fatalf("SCIM 预建账号应登录同一 OIDC 用户并绑定 sub：%s", body)
	}

	code, body = admin.do("DELETE", "/api/admin/scim/tokens/"+itoa(issue.Info.ID), nil, nil)
	expect(t, "撤销 SCIM 令牌", code, 204, body)
	code, body = scim.do("GET", "/scim/v2/Users", nil, auth)
	expect(t, "撤销后的 SCIM 令牌失效", code, 401, body)
}
