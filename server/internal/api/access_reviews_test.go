package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 特权访问评审：按快照逐项保留 / 撤销，撤销后角色权限立即消失；最后一个超级管理员不能撤。
func TestAccessReviewWorkflow(t *testing.T) {
	f := newSvcFixture(t)
	admin := f.admin

	member, _ := f.user("review-member")
	code, body := admin.do("POST", "/api/admin/roles", map[string]any{
		"code": "review_auditor", "name": "评审审计员", "description": "", "permissions": []string{"audit.view"},
	}, nil)
	expect(t, "建特权角色", code, 201, body)
	auditorRoleID := decodeAs[struct{ ID int64 }](t, body).ID
	code, body = admin.do("POST", "/api/admin/users", map[string]any{
		"username": "review-target", "password": "review-target-password-1", "display_name": "审计员",
		"department": "审计部", "role_ids": []int64{auditorRoleID},
	}, nil)
	expect(t, "建评审对象", code, 201, body)
	targetID := decodeAs[struct{ ID int64 }](t, body).ID
	targetClient := newClient(t, f.ts.URL)
	code, body = targetClient.do("POST", "/api/auth/login", map[string]string{"username": "review-target", "password": "review-target-password-1"}, nil)
	expect(t, "评审对象登录", code, 200, body)

	// 没有角色管理权限的人连评审列表都看不到。
	code, body = member.do("GET", "/api/admin/access-reviews", nil, nil)
	expect(t, "普通员工看评审", code, 403, body)
	code, body = admin.do("GET", "/api/me/menus", nil, nil)
	expect(t, "管理员读菜单", code, 200, body)
	if !strings.Contains(string(body), "admin-access-reviews") {
		t.Fatalf("默认菜单应有访问评审：%s", body)
	}
	code, body = member.do("GET", "/api/me/menus", nil, nil)
	expect(t, "普通员工读菜单", code, 200, body)
	if strings.Contains(string(body), "admin-access-reviews") {
		t.Fatalf("普通员工不应看到访问评审菜单：%s", body)
	}
	code, body = admin.do("POST", "/api/admin/access-reviews", map[string]any{"title": "范围错误", "scope": "everything"}, nil)
	expect(t, "非法评审范围", code, 400, body)

	code, body = admin.do("POST", "/api/admin/access-reviews", map[string]any{
		"title": "2026-12 特权访问评审", "scope": "privileged",
	}, nil)
	expect(t, "创建特权评审", code, 201, body)
	review := decodeAs[struct{ Review store.AccessReview }](t, body).Review
	if review.Status != store.AccessReviewStatusOpen || review.ItemCount != 2 || len(review.Items) != 2 {
		t.Fatalf("评审快照应只有 admin 和 review-target 两个特权角色项：%+v", review)
	}
	var adminItem, targetItem *store.AccessReviewItem
	for _, it := range review.Items {
		switch it.Username {
		case "admin":
			adminItem = it
		case "review-target":
			targetItem = it
		}
	}
	if adminItem == nil || targetItem == nil || !adminItem.RoleIsSuper || targetItem.RoleCode != "review_auditor" {
		t.Fatalf("评审项不对：%+v", review.Items)
	}

	// 最后一个超级管理员的角色不能通过评审撤销。
	itemPath := func(itemID int64) string {
		return fmt.Sprintf("/api/admin/access-reviews/%d/items/%d", review.ID, itemID)
	}
	code, body = admin.do("POST", itemPath(adminItem.ID), map[string]any{"decision": "revoke"}, nil)
	expect(t, "撤销最后一个超级管理员", code, 400, body)
	code, body = admin.do("POST", itemPath(adminItem.ID), map[string]any{"decision": "keep"}, nil)
	expect(t, "保留超级管理员", code, 200, body)
	code, body = admin.do("POST", itemPath(targetItem.ID), map[string]any{"decision": "revoke"}, nil)
	expect(t, "撤销审计员角色", code, 200, body)

	// 角色撤销立即生效：目标用户仍有账号，但不再拥有 audit.view。
	var target *store.User
	code, body = admin.do("GET", "/api/admin/users", nil, nil)
	expect(t, "读用户", code, 200, body)
	for _, u := range decodeAs[struct{ Users []store.User }](t, body).Users {
		if u.ID == targetID {
			target = &u
		}
	}
	if target == nil {
		t.Fatal("没找到评审对象")
	}
	for _, r := range target.Roles {
		if r.Code == "review_auditor" {
			t.Fatalf("评审撤销后不应还有 review_auditor：%+v", target.Roles)
		}
	}
	code, body = targetClient.do("GET", "/api/admin/audit?limit=1", nil, nil)
	expect(t, "撤销后目标用户访问审计", code, http.StatusForbidden, body)

	code, body = admin.do("POST", fmt.Sprintf("/api/admin/access-reviews/%d/close", review.ID), nil, nil)
	expect(t, "关闭评审", code, 200, body)
	closed := decodeAs[struct{ Review store.AccessReview }](t, body).Review
	if closed.Status != store.AccessReviewStatusClosed || closed.PendingCount != 0 || closed.RevokeCount != 1 || closed.KeepCount != 1 {
		t.Fatalf("关闭后的评审统计不对：%+v", closed)
	}
	code, body = admin.do("POST", itemPath(targetItem.ID), map[string]any{"decision": "keep"}, nil)
	expect(t, "关闭后改决定", code, 409, body)
	code, body = admin.do("POST", fmt.Sprintf("/api/admin/access-reviews/%d/close", review.ID), nil, nil)
	expect(t, "重复关闭", code, 409, body)

	// 全部角色范围会包含普通员工角色。
	code, body = admin.do("POST", "/api/admin/access-reviews", map[string]any{
		"title": "2026-12 全部角色评审", "scope": "all",
	}, nil)
	expect(t, "创建全部角色评审", code, 201, body)
	all := decodeAs[struct{ Review store.AccessReview }](t, body).Review
	foundMember := false
	for _, it := range all.Items {
		if it.Username == "review-member" && it.RoleCode == "member" {
			foundMember = true
		}
	}
	if !foundMember {
		t.Fatalf("全部角色评审应包含员工角色：%+v", all.Items)
	}

	code, body = admin.do("GET", "/api/admin/access-reviews", nil, nil)
	expect(t, "列出评审", code, 200, body)
	if !strings.Contains(string(body), "2026-12 特权访问评审") || !strings.Contains(string(body), "2026-12 全部角色评审") {
		t.Fatalf("评审列表缺少新建的评审：%s", body)
	}
	code, body = admin.do("GET", "/api/admin/audit?action=access_review.&limit=100", nil, nil)
	expect(t, "读评审审计", code, 200, body)
	for _, action := range []string{"access_review.create", "access_review.decide", "access_review.close"} {
		if !strings.Contains(string(body), `"`+action+`"`) {
			t.Fatalf("审计里缺少 %s：%s", action, body)
		}
	}
}
