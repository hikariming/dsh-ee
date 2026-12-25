package api_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/api"
	"github.com/hikariming/dsh-ee/server/internal/rbac"
	"github.com/hikariming/dsh-ee/server/internal/secret"
)

func TestSCIMGroupsAndRoles(t *testing.T) {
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

	createRole := func(roleCode, roleName string) int64 {
		t.Helper()
		code, body := admin.do("POST", "/api/admin/roles", map[string]any{
			"code": roleCode, "name": roleName, "permissions": []string{rbac.PortalView},
		}, nil)
		expect(t, "创建角色 "+roleCode, code, 201, body)
		return decodeAs[struct{ ID int64 }](t, body).ID
	}
	salesRole := createRole("sales", "Sales")
	supportRole := createRole("support", "Support")

	code, body = admin.do("PUT", "/api/admin/auth/oidc", map[string]any{
		"enabled": true, "preset": "keycloak", "name": "Test SSO", "issuer": idp.URL, "clientId": "dsh-ee", "clientSecret": "idp-secret",
		"scopes": "profile email", "usernameClaim": "preferred_username", "nameClaim": "name", "emailClaim": "email",
		"departmentClaim": "department", "groupsClaim": "groups", "autoCreate": false,
		"roleMappings": []map[string]any{
			{"group": "sales", "roleId": salesRole},
			{"group": "support", "roleId": supportRole},
		},
	}, nil)
	expect(t, "配置 OIDC 组映射", code, 200, body)

	code, body = admin.do("POST", "/api/admin/scim/tokens", map[string]any{"name": "Okta"}, nil)
	expect(t, "创建 SCIM 令牌", code, 201, body)
	var issue struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &issue); err != nil {
		t.Fatal(err)
	}
	scim := newClient(t, ts.URL)
	auth := map[string]string{"Authorization": "Bearer " + issue.Token}
	scimHeaders := map[string]string{"Authorization": "Bearer " + issue.Token, "Content-Type": "application/scim+json"}

	createUser := func(name string) int64 {
		t.Helper()
		code, body := scim.do("POST", "/scim/v2/Users", map[string]any{
			"schemas":  []string{"urn:ietf:params:scim:schemas:core:2.0:User"},
			"userName": name + "@example.com", "displayName": strings.ToUpper(name), "active": true,
			"emails": []map[string]any{{"value": name + "@example.com", "type": "work", "primary": true}},
		}, scimHeaders)
		expect(t, "创建 SCIM 用户 "+name, code, 201, body)
		id, err := strconv.ParseInt(decodeAs[struct{ ID string }](t, body).ID, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	alice := createUser("alice")
	bob := createUser("bob")
	hasRole := func(userID, roleID int64) bool {
		t.Helper()
		a, err := st.UserAccess(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Contains(a.RoleIDs, roleID)
	}

	// 发现接口声明 Group。
	code, body = scim.do("GET", "/scim/v2/ResourceTypes", nil, auth)
	expect(t, "SCIM ResourceTypes", code, 200, body)
	if !strings.Contains(string(body), `"id":"Group"`) || !strings.Contains(string(body), `"/Groups"`) {
		t.Fatalf("ResourceTypes 应包含 Group：%s", body)
	}
	code, body = scim.do("GET", "/scim/v2/Schemas", nil, auth)
	expect(t, "SCIM Schemas", code, 200, body)
	if !strings.Contains(string(body), "urn:ietf:params:scim:schemas:core:2.0:Group") {
		t.Fatalf("Schemas 应包含 Group schema：%s", body)
	}

	code, body = scim.do("POST", "/scim/v2/Groups", map[string]any{
		"schemas":     []string{"urn:ietf:params:scim:schemas:core:2.0:Group"},
		"displayName": "sales", "externalId": "g-sales",
		"members": []map[string]any{{"value": strconv.FormatInt(alice, 10)}, {"value": strconv.FormatInt(bob, 10)}},
	}, scimHeaders)
	expect(t, "创建 SCIM 组", code, 201, body)
	group := decodeAs[struct {
		ID          string `json:"id"`
		DisplayName string `json:"displayName"`
		ExternalID  string `json:"externalId"`
		Members     []struct {
			Value string `json:"value"`
		} `json:"members"`
	}](t, body)
	groupID, err := strconv.ParseInt(group.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if group.DisplayName != "sales" || group.ExternalID != "g-sales" || len(group.Members) != 2 {
		t.Fatalf("组创建结果不对：%s", body)
	}
	if !hasRole(alice, salesRole) || !hasRole(bob, salesRole) {
		t.Fatalf("成员应获得 sales 角色：alice=%v bob=%v", hasRole(alice, salesRole), hasRole(bob, salesRole))
	}

	// 列表过滤与分页形状。
	code, body = scim.do("GET", "/scim/v2/Groups?filter="+url.QueryEscape(`displayName eq "sales"`), nil, auth)
	expect(t, "按 displayName 过滤组", code, 200, body)
	if !strings.Contains(string(body), `"totalResults":1`) {
		t.Fatalf("按 displayName 过滤应返回 1 条：%s", body)
	}
	code, body = scim.do("GET", "/scim/v2/Groups?filter="+url.QueryEscape(`externalId eq "g-sales"`), nil, auth)
	expect(t, "按 externalId 过滤组", code, 200, body)
	if !strings.Contains(string(body), `"totalResults":1`) {
		t.Fatalf("按 externalId 过滤应返回 1 条：%s", body)
	}
	code, body = scim.do("GET", "/scim/v2/Groups?filter="+url.QueryEscape(fmt.Sprintf(`id eq "%d"`, groupID)), nil, auth)
	expect(t, "按 id 过滤组", code, 200, body)
	if !strings.Contains(string(body), `"totalResults":1`) {
		t.Fatalf("按 id 过滤应返回 1 条：%s", body)
	}
	code, body = scim.do("GET", "/scim/v2/Groups/"+group.ID, nil, auth)
	expect(t, "读取组", code, 200, body)

	// 重复名称 / externalId、非法成员都要按 SCIM 错误返回。
	code, body = scim.do("POST", "/scim/v2/Groups", map[string]any{"displayName": "sales"}, scimHeaders)
	expect(t, "重复组名", code, 409, body)
	code, body = scim.do("POST", "/scim/v2/Groups", map[string]any{"displayName": "other", "externalId": "g-sales"}, scimHeaders)
	expect(t, "重复 externalId", code, 409, body)
	code, body = scim.do("POST", "/scim/v2/Groups", map[string]any{
		"displayName": "broken", "members": []map[string]any{{"value": "999999999"}},
	}, scimHeaders)
	expect(t, "非 SCIM 成员", code, 400, body)

	// PATCH 移除成员：alice 收回角色，bob 保持。
	patch := func(body map[string]any) (int, []byte) {
		t.Helper()
		return scim.do("PATCH", "/scim/v2/Groups/"+group.ID, body, scimHeaders)
	}
	code, body = patch(map[string]any{
		"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []map[string]any{
			{"op": "remove", "path": fmt.Sprintf(`members[value eq "%d"]`, alice)},
		},
	})
	expect(t, "PATCH 移除组成员", code, 200, body)
	if hasRole(alice, salesRole) || !hasRole(bob, salesRole) {
		t.Fatalf("移除成员后角色不对：alice=%v bob=%v", hasRole(alice, salesRole), hasRole(bob, salesRole))
	}

	// 组名对应 OIDC 组映射；改名后角色跟着换。
	code, body = patch(map[string]any{
		"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []map[string]any{
			{"op": "replace", "path": "displayName", "value": "support"},
		},
	})
	expect(t, "PATCH 改组名", code, 200, body)
	if hasRole(bob, salesRole) || !hasRole(bob, supportRole) {
		t.Fatalf("改组名后角色应换成 support：sales=%v support=%v", hasRole(bob, salesRole), hasRole(bob, supportRole))
	}
	code, body = patch(map[string]any{
		"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []map[string]any{
			{"op": "add", "path": "members", "value": []map[string]any{{"value": strconv.FormatInt(alice, 10)}}},
		},
	})
	expect(t, "PATCH 添加组成员", code, 200, body)
	if !hasRole(alice, supportRole) {
		t.Fatal("重新加入组的 alice 应获得 support 角色")
	}

	// OIDC 登录时也要把 SCIM 组名纳入映射，不能因为 ID token 没带组就把组角色删掉。
	bobClient := newClient(t, ts.URL)
	idp.login(t, bobClient, map[string]any{
		"sub": "u-bob", "preferred_username": "bob@example.com", "name": "Bobby", "email": "bob@example.com",
	}, nil)
	if !hasRole(bob, supportRole) {
		t.Fatal("OIDC 登录后 SCIM 组的 support 角色应保留")
	}

	// 删除组：成员收回角色，组从列表消失。
	code, body = scim.do("DELETE", "/scim/v2/Groups/"+group.ID, nil, auth)
	expect(t, "删除 SCIM 组", code, 204, body)
	if hasRole(alice, supportRole) || hasRole(bob, supportRole) {
		t.Fatal("删除组后成员应收回 support 角色")
	}
	code, body = scim.do("GET", "/scim/v2/Groups", nil, auth)
	expect(t, "删除后组列表", code, 200, body)
	if !strings.Contains(string(body), `"totalResults":0`) {
		t.Fatalf("删除后组列表应为空：%s", body)
	}
	code, body = scim.do("GET", "/scim/v2/Groups/"+group.ID, nil, auth)
	expect(t, "删除后读取组", code, 404, body)
}
