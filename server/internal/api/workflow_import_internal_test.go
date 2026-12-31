package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/difyimport"
	"github.com/hikariming/dsh-ee/server/internal/openapi"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

func dsl(mode, body string) string {
	return "kind: app\nversion: 0.6.0\napp: {name: 样例, mode: " + mode + "}\nworkflow:\n" + body
}

// 循环里按条件改数组：i 每轮加一，偶数记下来，加到 5 停。退出条件看的是改过之后的 i。
const loopDSL = `
  environment_variables:
  - {name: PREFIX, value: "结果", value_type: string}
  graph:
    nodes:
    - {id: "1", data: {type: start, title: 开始, variables: [{variable: step, label: 步长, type: number, required: true}]}}
    - id: "2"
      data:
        type: loop
        title: Loop
        start_node_id: 2start
        loop_count: 10
        logical_operator: and
        break_conditions: [{comparison_operator: "≥", value: "5", varType: number, variable_selector: ["2", i]}]
        loop_variables:
        - {label: i, value: "0", value_type: constant, var_type: number}
        - {label: evens, value: "[]", value_type: constant, var_type: "array[number]"}
    - {id: 2start, parentId: "2", data: {type: loop-start}}
    - {id: "3", parentId: "2", data: {type: assigner, title: Add, version: "2", items: [{variable_selector: ["2", i], operation: "+=", input_type: variable, value: ["1", step]}]}}
    - {id: "4", parentId: "2", data: {type: code, title: Parity, code_language: python3, code: "def main(n):\n    return {'even': 1 if n % 2 == 0 else 0}", variables: [{variable: n, value_selector: ["2", i]}]}}
    - {id: "5", parentId: "2", data: {type: if-else, title: Even, cases: [{case_id: "true", logical_operator: and, conditions: [{comparison_operator: "=", value: "1", varType: number, variable_selector: ["4", even]}]}]}}
    - {id: "6", parentId: "2", data: {type: assigner, title: Keep, version: "2", items: [{variable_selector: ["2", evens], operation: append, input_type: variable, value: ["2", i]}]}}
    - {id: "7", data: {type: end, title: 结束, outputs: [{variable: i, value_selector: ["2", i]}, {variable: evens, value_selector: ["2", evens]}, {variable: name, value_selector: [env, PREFIX]}]}}
    edges:
    - {source: "1", target: "2", sourceHandle: source}
    - {source: 2start, target: "3", sourceHandle: source}
    - {source: "3", target: "4", sourceHandle: source}
    - {source: "4", target: "5", sourceHandle: source}
    - {source: "5", target: "6", sourceHandle: "true"}
    - {source: "2", target: "7", sourceHandle: source}
`

// 迭代结果是数组时默认接平；多分支、聚合和两个结束节点里的同名输出。
const branchDSL = `
  graph:
    nodes:
    - {id: "1", data: {type: start, title: 开始, variables: [{variable: kind, type: text-input}, {variable: words, type: json_object}]}}
    - {id: "2", data: {type: iteration, title: Each, start_node_id: 2s, iterator_selector: ["1", words], output_selector: ["3", pair], error_handle_mode: terminated}}
    - {id: 2s, parentId: "2", data: {type: iteration-start}}
    - {id: "3", parentId: "2", data: {type: code, title: Pair, code_language: javascript, code: "function main({w, i}) { return {pair: [w, i]} }", variables: [{variable: w, value_selector: ["2", item]}, {variable: i, value_selector: ["2", index]}]}}
    - {id: "4", data: {type: if-else, title: Kind, cases: [{case_id: aaa, logical_operator: or, conditions: [{comparison_operator: is, value: x, varType: string, variable_selector: ["1", kind]}]}, {case_id: bbb, logical_operator: and, conditions: [{comparison_operator: start with, value: y, varType: string, variable_selector: ["1", kind]}]}]}}
    - {id: "5", data: {type: template-transform, title: 甲, template: "甲 {{ k }}", variables: [{variable: k, value_selector: ["1", kind]}]}}
    - {id: "6", data: {type: template-transform, title: 乙, template: "乙 {{ k }}", variables: [{variable: k, value_selector: ["1", kind]}]}}
    - {id: "7", data: {type: variable-aggregator, title: Merge, output_type: string, variables: [["5", output], ["6", output]]}}
    - {id: "8", data: {type: end, title: 完, outputs: [{variable: out, value_selector: ["7", output]}, {variable: list, value_selector: ["2", output]}]}}
    - {id: "9", data: {type: end, title: 其他, outputs: [{variable: out, value_selector: ["1", kind]}]}}
    - {id: "10", data: {type: template-transform, title: 没接上, template: x, variables: []}}
    edges:
    - {source: "1", target: "2", sourceHandle: source}
    - {source: 2s, target: "3", sourceHandle: source}
    - {source: "2", target: "4", sourceHandle: source}
    - {source: "4", target: "5", sourceHandle: aaa}
    - {source: "4", target: "6", sourceHandle: bbb}
    - {source: "4", target: "9", sourceHandle: "false"}
    - {source: "5", target: "7", sourceHandle: source}
    - {source: "6", target: "7", sourceHandle: source}
    - {source: "7", target: "8", sourceHandle: source}
`

func (f *workflowFixture) importDSL(s *Server, text string, options map[string]any) (*workflowView, difyimport.Result, map[string]string) {
	f.t.Helper()
	code, body := f.as(s, f.employee, "POST", "/api/workflow/import", map[string]any{"dsl": text, "options": options, "model": "chat"})
	if code == 200 {
		_, done, ok := strings.Cut(body, "event: done\ndata: ")
		if !ok {
			f.t.Fatalf("导入没有完成：%s", body)
		}
		body, code = strings.SplitN(done, "\n", 2)[0], 201
	}
	out := parseBody[struct {
		Workflow workflowView
		Result   difyimport.Result
		Webhooks map[string]string
	}](f.t, code, 201, body)
	if len(out.Workflow.Problems) > 0 {
		f.t.Logf("草稿的问题：%v", out.Workflow.Problems)
	}
	return &out.Workflow, out.Result, out.Webhooks
}

func (f *workflowFixture) outputs(s *Server, wf *workflowView, inputs any) map[string]any {
	f.t.Helper()
	path := fmt.Sprintf("/api/workflows/%d", wf.ID)
	code, body := f.as(s, f.employee, "POST", path+"/publish", map[string]any{"revision": wf.Revision})
	parseBody[any](f.t, code, 200, body)
	code, body = f.as(s, f.employee, "POST", path+"/run", map[string]any{"inputs": inputs})
	run := f.wait(parseBody[store.WorkflowRun](f.t, code, 202, body).ID, store.WorkflowSucceeded)
	var out map[string]any
	if err := json.Unmarshal(run.Outputs, &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func TestWorkflowDifyImport(t *testing.T) {
	f := newWorkflowFixture(t)
	s := f.server(func(string) {})
	got := make(chan string, 8)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- r.Header.Get("Authorization") + " " + r.URL.RawQuery + " " + string(b)
		w.WriteHeader(http.StatusTeapot)
	}))
	defer target.Close()
	s.opts.WorkflowHTTPHosts = []string{"127.0.0.1"}
	f.engine(s)

	wf, _, _ := f.importDSL(s, dsl("workflow", loopDSL), nil)
	want := map[string]any{"i": 5.0, "evens": []any{2.0, 4.0}, "name": "结果"}
	if out := f.outputs(s, wf, map[string]any{"step": 1}); !reflect.DeepEqual(out, want) {
		t.Errorf("循环：%v\n%s", out, wf.Draft)
	}

	flat := []any{"a", 0.0, "b", 1.0}
	for kind, want := range map[string]map[string]any{
		"x":  {"out": "甲 x", "list": flat},
		"y1": {"out": "乙 y1", "list": flat},
		"z":  {"out": "z", "list": nil}, // 走到的结束节点没有 list
	} {
		wf, res, _ := f.importDSL(s, dsl("workflow", branchDSL), nil)
		if out := f.outputs(s, wf, map[string]any{"kind": kind, "words": []string{"a", "b"}}); !reflect.DeepEqual(out, want) {
			t.Errorf("分支 %s：%v", kind, out)
		}
		if !slices.ContainsFunc(res.Items, func(it difyimport.Item) bool { return it.Title == "没接上" }) {
			t.Error("没接上的节点没有写进报告")
		}
	}

	// HTTP：文件里的密钥加密保存、不出现在响应里；没设重试时 4xx 不算失败；JSON 里没加引号的引用保留类型。
	const key = "sk-dify-plain-key"
	wf, _, _ = f.importDSL(s, dsl("workflow", `
  graph:
    nodes:
    - {id: "1", data: {type: start, title: 开始, variables: [{variable: n, type: number}]}}
    - {id: "2", data: {type: http-request, title: Call, method: post, url: "`+target.URL+`", params: "a:{{#1.n#}}", headers: "", authorization: {type: api-key, config: {type: bearer, api_key: `+key+`}}, body: {type: json, data: [{type: text, value: '{"n": {{#1.n#}}, "s": "第{{#1.n#}}个"}'}]}}}
    - {id: "3", data: {type: end, title: 完, outputs: [{variable: code, value_selector: ["2", status_code]}]}}
    edges:
    - {source: "1", target: "2", sourceHandle: source}
    - {source: "2", target: "3", sourceHandle: source}
`), nil)
	if strings.Contains(string(wf.Draft), key) {
		t.Error("密钥明文进了草稿")
	}
	if out := f.outputs(s, wf, map[string]any{"n": 7}); out["code"] != 418.0 {
		t.Errorf("HTTP：%v", out)
	}
	if g := <-got; g != "Bearer "+key+` a=7 {"n":7,"s":"第7个"}` {
		t.Errorf("对方收到 %q", g)
	}

	// 触发器导入后是停用的；认不出的节点拦住发布。
	wf, res, hooks := f.importDSL(s, dsl("workflow", `
  graph:
    nodes:
    - {id: "1", data: {type: trigger-webhook, title: 订单, body: [{name: order_id, type: string, required: true}], headers: [], params: []}}
    - {id: "2", data: {type: datasource, title: 数据源}}
    - {id: "3", data: {type: trigger-schedule, title: 每天, mode: visual, frequency: weekly, visual_config: {time: "2:30 PM", weekdays: [mon, fri]}, timezone: Asia/Shanghai}}
    - {id: "4", data: {type: template-transform, title: T, template: "x", variables: []}}
    edges: [{source: "1", target: "2", sourceHandle: source}, {source: "3", target: "4", sourceHandle: source}]
`), nil)
	path := fmt.Sprintf("/api/workflows/%d", wf.ID)
	if code, body := f.as(s, f.employee, "POST", path+"/publish", map[string]any{"revision": wf.Revision}); code != 400 || !strings.Contains(body, "还没有选对应的工具") {
		t.Errorf("有占位节点仍能发布：HTTP %d %s", code, body)
	}
	triggers, err := f.st.WorkflowTriggers(context.Background(), wf.ID)
	if err != nil || len(triggers) != 2 || triggers[0].Enabled || triggers[1].Enabled || len(hooks) != 1 {
		t.Errorf("触发器 %v %v %v", triggers, hooks, err)
	}
	if i := slices.IndexFunc(res.Triggers, func(t difyimport.Trigger) bool { return t.Kind == "schedule" }); i < 0 || res.Triggers[i].Config["cron"] != "30 14 * * 1,5" {
		t.Errorf("定时 %+v", res.Triggers)
	}

	// 助手：编造的工具会被退回，结果不保存。
	for _, n := range strings.Split(string(wf.Draft), `"id":"`)[1:] {
		if id, rest, _ := strings.Cut(n, `"`); strings.Contains(rest[:min(len(rest), 80)], `"type":"tool"`) {
			f.assistNode = id
		}
	}
	code, body := f.as(s, f.employee, "POST", path+"/assist", map[string]any{"model": "chat", "instruction": "把占位节点换掉"})
	reply := parseBody[struct {
		Draft   json.RawMessage
		Summary string
	}](t, code, 200, body)
	if !strings.Contains(string(reply.Draft), "改好了") || reply.Summary == "" {
		t.Errorf("助手：%s", body)
	}
	if now, _ := f.st.Workflow(context.Background(), wf.ID); now.Revision != wf.Revision {
		t.Error("助手的结果不该自动保存")
	}

	// 老的聊天助手。
	wf, _, _ = f.importDSL(s, "kind: app\nversion: 0.1.5\napp: {name: 助手, mode: chat}\nmodel_config:\n  model: {name: chat, provider: openai}\n  pre_prompt: 用{{lang}}回答\n  opening_statement: 你好\n  user_input_form: [{text-input: {variable: lang, label: 语言, required: true}}]\n", nil)
	if wf.Mode != "chat" || len(wf.Problems) > 0 || !strings.Contains(string(wf.Draft), "用{{start.lang}}回答") {
		t.Errorf("聊天助手：%s %v", wf.Draft, wf.Problems)
	}
	if code, _ := f.as(s, f.employee, "POST", "/api/workflow/import", map[string]any{"dsl": "a: [", "model": "chat"}); code != 400 {
		t.Errorf("坏文件：HTTP %d", code)
	}
	if code, body := f.as(s, f.employee, "POST", "/api/workflow/import", map[string]any{"dsl": dsl("workflow", loopDSL), "preview": true}); code != 400 || !strings.Contains(body, "要选一个") {
		t.Errorf("没选模型也能导入：HTTP %d %s", code, body)
	}
}

// TestWorkflowToolAndResearch 覆盖企业工具的写确认和知识库研究。
func TestWorkflowToolAndResearch(t *testing.T) {
	f := newWorkflowFixture(t)
	s := f.server(func(string) {})
	f.engine(s)
	ctx := context.Background()
	calls := make(chan string, 4)
	erp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls <- r.Method + " " + r.URL.Path + " " + string(b)
		writeJSON(w, http.StatusOK, map[string]any{"id": 42})
	}))
	defer erp.Close()
	spec, _ := json.Marshal(map[string]any{"title": "ERP", "description": "d", "type": "openapi", "url": erp.URL})
	a := &store.Asset{Kind: store.KindConnection, Slug: "erp", Title: "ERP", Scope: store.Scope{All: true}}
	if err := f.st.CreateAsset(ctx, a, spec, store.StatusPublished, 0); err != nil {
		t.Fatal(err)
	}
	op := func(method, path string, body bool) json.RawMessage {
		raw, _ := json.Marshal(openapi.Operation{Method: method, Path: path, Body: body, Params: []openapi.Param{}})
		return raw
	}
	if err := f.st.ReplaceConnectionTools(ctx, a.ID, []*store.ConnectionTool{
		{Name: "create_order", InputSchema: json.RawMessage(`{"type":"object"}`), Operation: op("POST", "/orders", true), Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	if code, body := f.as(s, f.employee, "GET", "/api/workflow/catalog", nil); code != 200 || !strings.Contains(body, `"tool":"create_order"`) || !strings.Contains(body, `"name":"chat"`) {
		t.Errorf("可选项：HTTP %d %s", code, body)
	}
	id := f.run(s, `{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"order","type":"tool","config":{"connection":"erp","tool":"create_order","args":{"body":{"q":"{{start.q}}"}}}},
		{"id":"end","type":"end","config":{"outputs":{"id":"{{order.json.id}}"}}}],"edges":[{"from":"start","to":"order"},{"from":"order","to":"end"}]}`)
	f.wait(id, store.WorkflowWaiting)
	if len(calls) != 0 {
		t.Fatal("本人还没确认就写了外部系统")
	}
	if code, body := f.as(s, f.employee, "POST", fmt.Sprintf("/api/workflow/runs/%d/nodes/order/respond", id), map[string]any{"action": "approve"}); code != 204 {
		t.Fatalf("确认：HTTP %d %s", code, body)
	}
	if out := string(f.wait(id, store.WorkflowSucceeded).Outputs); !strings.Contains(out, "42") {
		t.Errorf("输出 %s", out)
	}
	if got := <-calls; got != `POST /orders {"q":"我要退款"}` || len(calls) != 0 {
		t.Errorf("外部系统收到 %q", got)
	}

	// 等待确认期间，并行的分支改了参数引用的值：要按新参数重新确认，不能直接执行。
	id = f.run(s, `{"version":1,"nodes":[{"id":"start","type":"start","config":{"fields":[{"name":"q","type":"text"}],"conversation":[{"name":"to","type":"text","default":"A"}]}},
		{"id":"order","type":"tool","config":{"connection":"erp","tool":"create_order","args":{"body":{"q":"{{conv.to}}"}}}},
		{"id":"ask","type":"human","config":{"title":"改？","actions":[{"id":"ok","label":"好"}]}},{"id":"set","type":"assign","config":{"set":{"to":"B"}}},
		{"id":"hold","type":"human","config":{"title":"再等","actions":[{"id":"ok","label":"好"}]}},
		{"id":"end","type":"end","config":{"outputs":{"id":"{{order.json.id}}"}}}],
		"edges":[{"from":"start","to":"order"},{"from":"start","to":"ask"},{"from":"ask","to":"set","when":"ok"},{"from":"set","to":"hold"},{"from":"hold","to":"end","when":"ok"},{"from":"order","to":"end"}]}`)
	respond := func(node, action string) {
		t.Helper()
		if code, body := f.as(s, f.employee, "POST", fmt.Sprintf("/api/workflow/runs/%d/nodes/%s/respond", id, node), map[string]any{"action": action}); code != 204 {
			t.Fatalf("回应 %s：HTTP %d %s", node, code, body)
		}
	}
	waiting := func(node, has string) {
		t.Helper()
		for i := 0; ; i++ {
			nodes, err := f.st.WorkflowNodes(ctx, id)
			if err != nil || i > 500 {
				t.Fatalf("等不到 %s 停在 %s：%+v %v", node, has, nodes, err)
			}
			for _, n := range nodes {
				if n.NodeID == node && n.Status == store.WorkflowWaiting && strings.Contains(string(n.Wait), has) {
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waiting("order", `"A"`)
	waiting("ask", "")
	respond("ask", "ok")
	waiting("hold", "")
	respond("order", "approve")
	waiting("order", `"B"`)
	if len(calls) != 0 {
		t.Fatal("参数变了却没有重新确认")
	}
	respond("order", "approve")
	respond("hold", "ok")
	f.wait(id, store.WorkflowSucceeded)
	if got := <-calls; got != `POST /orders {"q":"B"}` || len(calls) != 0 {
		t.Errorf("外部系统收到 %q", got)
	}

	base := &store.KBase{Slug: "policy", Title: "制度", Scope: store.Scope{All: true}}
	if err := f.st.CreateKBase(ctx, base, f.employee.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.st.CreateKDoc(ctx, &store.KDoc{BaseID: base.ID, Title: "报销制度", SourceName: "a.md"}, "# 报销\n\n三十天内报销。\n", "", f.employee.ID); err != nil {
		t.Fatal(err)
	}
	run := f.wait(f.run(s, `{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"ask","type":"research","config":{"model":"chat","question":"多久内要报销"}},
		{"id":"end","type":"end","config":{"outputs":{"text":"{{ask.text}}","sources":"{{ask.sources}}"}}}],"edges":[{"from":"start","to":"ask"},{"from":"ask","to":"end"}]}`), store.WorkflowSucceeded)
	if out := string(run.Outputs); !strings.Contains(out, "模型回答") || !strings.Contains(out, "报销制度") {
		t.Errorf("研究 %s", out)
	}
}
