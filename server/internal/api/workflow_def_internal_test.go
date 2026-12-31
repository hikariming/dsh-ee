package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/rbac"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

// as 以某个用户的身份直接调用路由（跳过登录），返回状态码和响应体。
func (f *workflowFixture) as(s *Server, u *store.User, method, path string, body any) (int, string) {
	f.t.Helper()
	access, err := f.st.UserAccess(context.Background(), u.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	mux := http.NewServeMux()
	for _, r := range s.workflowRoutes() {
		mux.Handle(r.pattern, r.inner(s))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req.WithContext(withUser(req.Context(), u, access)))
	return rec.Code, rec.Body.String()
}

func (f *workflowFixture) member(name string) *store.User {
	f.t.Helper()
	ctx := context.Background()
	role, err := f.st.GetRoleByCode(ctx, rbac.RoleMember)
	if err != nil {
		f.t.Fatal(err)
	}
	u := &store.User{Username: name, DisplayName: name}
	if err := f.st.CreateUser(ctx, u); err != nil {
		f.t.Fatal(err)
	}
	if err := f.st.SetUserRoles(ctx, u.ID, []int64{role.ID}); err != nil {
		f.t.Fatal(err)
	}
	return u
}

func parseBody[T any](t *testing.T, code, want int, body string) (v T) {
	t.Helper()
	if code != want {
		t.Fatalf("HTTP %d，期望 %d：%s", code, want, body)
	}
	if body != "" {
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatal(err, body)
		}
	}
	return v
}

// TestWorkflowDefinitions 覆盖草稿、发布、密钥、共享审批和单节点调试。
func TestWorkflowDefinitions(t *testing.T) {
	f := newWorkflowFixture(t)
	const key = "sk-very-secret-value"
	seen := make(chan string, 4)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen <- r.Header.Get("Authorization") + "|" + string(b)
		fmt.Fprintf(w, "你发来的是 %s", r.Header.Get("Authorization"))
	}))
	defer target.Close()
	s := f.server(func(string) {})
	s.opts.WorkflowHTTPHosts = []string{"127.0.0.1"}
	e := fastWorkflowEngine(s)
	e.Executors["http"] = workflowHTTP{s, target.Client()} // 拨号限制另有测试
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.Work(ctx) }()
	defer func() { stop(); <-done }()

	other := f.member("workflow-other")
	draft := json.RawMessage(`{"version":1,"nodes":[{"id":"start","type":"start","config":{"fields":[{"name":"text","type":"text","required":true}]}},
		{"id":"call","type":"http","config":{"method":"POST","url":"` + target.URL + `","headers":{"Authorization":"Bearer {{secret.api}}"},"body":"{{start.text}}"}},
		{"id":"end","type":"end","config":{"outputs":{"reply":"{{call.body}}"}}}],
		"edges":[{"from":"start","to":"call"},{"from":"call","to":"end"}]}`)

	code, body := f.as(s, f.employee, "POST", "/api/workflows", map[string]any{"name": "转发"})
	wf := parseBody[workflowView](t, code, 201, body)
	path := fmt.Sprintf("/api/workflows/%d", wf.ID)
	save := map[string]any{"name": "转发", "draft": draft, "layout": map[string]any{}, "revision": wf.Revision}
	code, body = f.as(s, f.employee, "PUT", path, save)
	wf = parseBody[workflowView](t, code, 200, body)
	if code, _ = f.as(s, f.employee, "PUT", path, save); code != 409 {
		t.Errorf("用旧的 revision 保存：HTTP %d", code)
	}
	if code, body = f.as(s, f.employee, "POST", path+"/publish", map[string]any{"revision": wf.Revision}); code != 400 || !strings.Contains(body, "还没有设置这个密钥") {
		t.Errorf("缺密钥时发布：HTTP %d %s", code, body)
	}
	code, body = f.as(s, f.employee, "PUT", path+"/secrets/api", map[string]any{"value": key})
	parseBody[any](t, code, 204, body)
	if code, body = f.as(s, f.employee, "GET", path+"/secrets", nil); code != 200 || strings.Contains(body, key) {
		t.Errorf("密钥列表：HTTP %d %s", code, body)
	}
	code, body = f.as(s, f.employee, "POST", path+"/publish", map[string]any{"revision": wf.Revision, "note": "第一版"})
	parseBody[any](t, code, 200, body)

	// 输入里写的 {{secret.api}} 只是普通文本；密钥不进节点输入，也不会从回显里漏出来。
	code, body = f.as(s, f.employee, "POST", path+"/run", map[string]any{"inputs": map[string]any{"text": "偷 {{secret.api}}"}})
	id := parseBody[store.WorkflowRun](t, code, 202, body).ID
	f.wait(id, store.WorkflowSucceeded)
	if got := <-seen; got != "Bearer "+key+"|偷 {{secret.api}}" {
		t.Errorf("对方收到 %q", got)
	}
	code, body = f.as(s, f.employee, "GET", fmt.Sprintf("/api/workflow/runs/%d", id), nil)
	if code != 200 || strings.Contains(body, key) || !strings.Contains(body, "你发来的是 Bearer ••••••") {
		t.Errorf("运行详情：HTTP %d %s", code, body)
	}

	// 没批准共享之前别人看不到；批准后只能运行批准的版本，看不到内容。
	if code, _ = f.as(s, other, "GET", path, nil); code != 404 {
		t.Errorf("未共享：HTTP %d", code)
	}
	scope := map[string]any{"users": []int64{other.ID}}
	code, body = f.as(s, f.employee, "POST", path+"/share", map[string]any{"version": 1, "scope": scope})
	parseBody[any](t, code, 204, body)
	if code, _ = f.as(s, other, "GET", path, nil); code != 404 {
		t.Errorf("申请中：HTTP %d", code)
	}
	resolve := map[string]any{"version": 1, "scope": scope, "approve": true}
	admin := fmt.Sprintf("/api/admin/workflow-shares/%d", wf.ID)
	if code, _ = f.as(s, f.employee, "POST", admin, resolve); code != 403 {
		t.Errorf("员工自己批准：HTTP %d", code)
	}
	boss, err := f.st.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if code, body = f.as(s, boss, "POST", admin, map[string]any{"version": 1, "scope": map[string]any{"all": true}, "approve": true}); code != 409 {
		t.Errorf("批准的范围与申请不一致：HTTP %d %s", code, body)
	}
	code, body = f.as(s, boss, "POST", admin, resolve)
	parseBody[any](t, code, 204, body)
	code, body = f.as(s, f.employee, "POST", path+"/publish", map[string]any{"revision": wf.Revision, "note": "第二版"})
	parseBody[any](t, code, 200, body)
	code, body = f.as(s, other, "GET", path, nil)
	shared := parseBody[workflowView](t, code, 200, body)
	if shared.CanEdit || shared.RunVersion != 1 || shared.Draft != nil || len(shared.Fields) != 1 || strings.Contains(body, target.URL) {
		t.Errorf("使用者看到的定义：%s", body)
	}
	for _, p := range []string{path + "/versions", path + "/secrets"} {
		if code, _ = f.as(s, other, "GET", p, nil); code != 404 {
			t.Errorf("使用者读 %s：HTTP %d", p, code)
		}
	}
	code, body = f.as(s, other, "POST", path+"/run", map[string]any{"draft": true, "inputs": map[string]any{"text": "x"}})
	if code != 404 {
		t.Errorf("使用者运行草稿：HTTP %d %s", code, body)
	}
	code, body = f.as(s, other, "POST", path+"/run", map[string]any{"inputs": map[string]any{"text": "x"}})
	run := parseBody[store.WorkflowRun](t, code, 202, body)
	if run.Version != 1 || strings.Contains(body, target.URL) {
		t.Errorf("使用者的运行：%s", body)
	}

	// 单节点调试：别的节点不执行，只用给的模拟结果。
	code, body = f.as(s, f.employee, "POST", path+"/debug", map[string]any{"node": "end", "mocks": map[string]any{"call": map[string]any{"body": "模拟"}}})
	id = parseBody[store.WorkflowRun](t, code, 202, body).ID
	if out := f.wait(id, store.WorkflowSucceeded); string(out.Outputs) != `{"reply":"模拟"}` {
		t.Errorf("调试结果 %s", out.Outputs)
	}

	code, body = f.as(s, f.employee, "GET", fmt.Sprintf("/api/workflow/runs?workflow_id=%d", wf.ID), nil)
	if list := parseBody[struct{ Runs []store.WorkflowRunSummary }](t, code, 200, body); len(list.Runs) != 2 {
		t.Errorf("运行列表 %s", body)
	}
	code, body = f.as(s, f.employee, "DELETE", path+"/share", nil)
	parseBody[any](t, code, 204, body)
	if code, _ = f.as(s, other, "GET", path, nil); code != 404 {
		t.Errorf("停止共享后：HTTP %d", code)
	}
}
