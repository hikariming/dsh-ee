package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// gateNode 代替代码节点：放行之前一直等，并记下执行了几次。
type gateNode struct {
	calls *atomic.Int32
	open  chan struct{}
}

func (gateNode) Replay() workflow.Replay { return workflow.ReplayRerun }
func (g gateNode) Execute(ctx context.Context, _ workflow.Task) (any, error) {
	g.calls.Add(1)
	select {
	case <-g.open:
		return map[string]any{"ok": true}, nil
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

const (
	childSpec = `{"version":1,"nodes":[{"id":"start","type":"start","config":{"fields":[{"name":"n","type":"number","required":true}]}},
		{"id":"code","type":"code","config":{"language":"javascript","source":"return {}"}},
		{"id":"end","type":"end","config":{"outputs":{"twice":"{{start.n}}"}}}],"edges":[{"from":"start","to":"code"},{"from":"code","to":"end"}]}`
	parentSpec = `{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"sub","type":"workflow","config":{"workflow_id":%d,"inputs":{"n":7}}},
		{"id":"end","type":"end","config":{"outputs":{"got":"{{sub.twice}}","child":"{{sub.run_id}}"}}}],"edges":[{"from":"start","to":"sub"},{"from":"sub","to":"end"}]}`
)

func (f *workflowFixture) until(what string, ok func() bool) {
	f.t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			f.t.Fatal("等不到：" + what)
		}
	}
}

func (f *workflowFixture) children(parent int64) (ids []int64, status string) {
	f.t.Helper()
	rows, err := f.st.DB().Query(`SELECT id, status FROM workflow_runs WHERE parent_run_id=?`, parent)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id, &status); err != nil {
			f.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids, status
}

// TestWorkflowSubSurvivesRestart：上级在等子流程时换实例，要接上原来那条子运行，不能再建一条。
func TestWorkflowSubSurvivesRestart(t *testing.T) {
	f := newWorkflowFixture(t)
	s := f.server(func(string) {})
	child, _ := f.publish(s, f.employee, "workflow", childSpec)
	_, path := f.publish(s, f.employee, "workflow", fmt.Sprintf(parentSpec, child))
	gate := gateNode{new(atomic.Int32), make(chan struct{})}
	start := func() func() {
		e := fastWorkflowEngine(s)
		e.Executors[workflow.TypeCode] = gate
		s.workflowEngine.Store(e)
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); e.Work(ctx) }()
		return func() { stop(); <-done }
	}
	stop := start()
	code, body := f.as(s, f.employee, "POST", path+"/run", map[string]any{"inputs": map[string]any{}})
	id := parseBody[store.WorkflowRun](t, code, 202, body).ID
	f.until("子流程开始", func() bool { return gate.calls.Load() > 0 })
	stop()
	if ids, status := f.children(id); len(ids) != 1 || status == store.WorkflowCanceled {
		t.Fatalf("停机后子运行 %v %s", ids, status)
	}
	stop = start()
	defer func() { stop() }()
	f.until("子流程重新执行", func() bool { return gate.calls.Load() > 1 })
	close(gate.open)
	run := f.wait(id, store.WorkflowSucceeded)
	ids, _ := f.children(id)
	var out struct {
		Got   int
		Child int64
	}
	if err := json.Unmarshal(run.Outputs, &out); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || out.Got != 7 || out.Child != ids[0] {
		t.Errorf("输出 %s，子运行 %v", run.Outputs, ids)
	}
}

// TestWorkflowSubLimits：取消会传下去；互相调用有层数上限；没权限的、会写入的流程不能随便调用。
func TestWorkflowSubLimits(t *testing.T) {
	f := newWorkflowFixture(t)
	s := f.server(func(string) {})
	e := fastWorkflowEngine(s)
	gate := gateNode{new(atomic.Int32), make(chan struct{})}
	e.Executors[workflow.TypeCode] = gate
	s.workflowEngine.Store(e)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.Work(ctx) }()
	defer func() { stop(); <-done }()
	run := func(path string) int64 {
		t.Helper()
		code, body := f.as(s, f.employee, "POST", path+"/run", map[string]any{"inputs": map[string]any{}})
		return parseBody[store.WorkflowRun](t, code, 202, body).ID
	}

	child, childPath := f.publish(s, f.employee, "workflow", childSpec)
	_, path := f.publish(s, f.employee, "workflow", fmt.Sprintf(parentSpec, child))
	id := run(path)
	f.until("子流程开始", func() bool { return gate.calls.Load() > 0 })
	if code, body := f.as(s, f.employee, "POST", fmt.Sprintf("/api/workflow/runs/%d/cancel", id), nil); code != 204 {
		t.Fatalf("取消：HTTP %d %s", code, body)
	}
	f.until("子流程被取消", func() bool { _, status := f.children(id); return status == store.WorkflowCanceled })
	close(gate.open)

	// 自己调用自己
	code, body := f.as(s, f.employee, "GET", childPath, nil)
	view := parseBody[workflowView](t, code, 200, body)
	loop := strings.Replace(fmt.Sprintf(parentSpec, child), `"type":"start"}`, `"type":"start","config":{"fields":[{"name":"n","type":"number"}]}}`, 1)
	code, body = f.as(s, f.employee, "PUT", childPath, map[string]any{"name": "自己", "draft": json.RawMessage(loop), "layout": map[string]any{}, "revision": view.Revision})
	view = parseBody[workflowView](t, code, 200, body)
	code, body = f.as(s, f.employee, "POST", childPath+"/publish", map[string]any{"revision": view.Revision})
	parseBody[any](t, code, 200, body)
	if r := f.wait(run(childPath), store.WorkflowFailed); !strings.Contains(r.Error, "超过 5 层") {
		t.Errorf("自己调用自己：%s", r.Error)
	}

	// 别人的流程
	other := f.member("sub-other")
	secret, _ := f.publish(s, other, "workflow", childSpec)
	_, path = f.publish(s, f.employee, "workflow", fmt.Sprintf(parentSpec, secret))
	if r := f.wait(run(path), store.WorkflowFailed); !strings.Contains(r.Error, "没有权限") {
		t.Errorf("调用别人的流程：%s", r.Error)
	}

	// 会写入外部数据的流程不能交给模型
	writes, _ := f.publish(s, f.employee, "workflow", `{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"pay","type":"http","config":{"method":"POST","url":"https://pay.example.com"}},{"id":"end","type":"end","config":{"outputs":{}}}],"edges":[{"from":"start","to":"pay"},{"from":"pay","to":"end"}]}`)
	v, err := s.workflowViewer(ctx, f.employee.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.startSub(ctx, v, subCall{workflowID: writes, key: "test", readOnly: true}); err == nil || !strings.Contains(err.Error(), "会写入数据") {
		t.Errorf("模型调用会写入的流程：%v", err)
	}
}

// TestWorkflowDSHTools：员工在自己的 DSH 里经 /mcp 列出、运行工作流和查结果。
func TestWorkflowDSHTools(t *testing.T) {
	f := newWorkflowFixture(t)
	s := f.server(func(string) {})
	f.engine(s)
	ctx := context.Background()
	v, err := s.workflowViewer(ctx, f.employee.ID)
	if err != nil {
		t.Fatal(err)
	}
	if defs, err := s.flowToolDefs(ctx, v); err != nil || defs != nil {
		t.Errorf("没有流程时也给了工具：%v %v", defs, err)
	}
	child, _ := f.publish(s, f.employee, "workflow", childSpec)
	f.publish(s, f.employee, "chat", chatSpec)
	call := func(v viewer, name string, args any) (string, bool) {
		t.Helper()
		raw, _ := json.Marshal(args)
		req, _ := http.NewRequestWithContext(ctx, "POST", "/mcp", nil)
		out := s.flowCall(req.WithContext(withUser(ctx, v.user, v.access)), v, name, raw)
		var res struct {
			IsError bool
			Content []struct{ Text string }
		}
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatal(err)
		}
		return res.Content[0].Text, res.IsError
	}
	if defs, err := s.flowToolDefs(ctx, v); err != nil || len(defs) != 3 {
		t.Errorf("工具 %v %v", defs, err)
	}
	if text, bad := call(v, "flow__list", nil); bad || strings.Count(text, `"writes"`) != 1 || !strings.Contains(text, `"required":["n"]`) {
		t.Errorf("清单 %s", text)
	}
	if text, bad := call(v, "flow__run", map[string]any{"id": child, "inputs": map[string]any{}}); !bad || !strings.Contains(text, "n") {
		t.Errorf("漏填输入：%s", text)
	}
	text, bad := call(v, "flow__run", map[string]any{"id": child, "inputs": map[string]any{"n": 5}})
	var out struct {
		RunID   int64 `json:"run_id"`
		Outputs struct{ Twice int }
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || bad || out.Outputs.Twice != 5 {
		t.Fatalf("运行 %s", text)
	}
	// 会写数据的流程：接入插件分辨不出来、不弹审批卡，所以 DSH 令牌也要先在网页上确认
	pay, _ := f.publish(s, f.employee, "workflow", `{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"pay","type":"http","config":{"method":"POST","url":"https://pay.example.com"}},{"id":"end","type":"end","config":{"outputs":{}}}],"edges":[{"from":"start","to":"pay"},{"from":"pay","to":"end"}]}`)
	dv := v
	dv.clientKind = store.ClientKindDSH
	if text, bad := call(dv, "flow__run", map[string]any{"id": pay}); !bad || !strings.Contains(text, "/confirm/") {
		t.Errorf("DSH 里运行会写数据的流程应先确认：%s", text)
	}
	other := f.member("mcp-other")
	ov, err := s.workflowViewer(ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if text, bad := call(ov, "flow__result", map[string]any{"run_id": out.RunID}); !bad {
		t.Errorf("别人能看结果：%s", text)
	}
	if text, bad := call(ov, "flow__run", map[string]any{"id": child}); !bad {
		t.Errorf("别人能运行：%s", text)
	}
}
