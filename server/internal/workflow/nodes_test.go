package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

func TestPureNodes(t *testing.T) {
	for _, tc := range []struct {
		name         string
		run          pureNode
		config, want string // want 为空表示应当报错
	}{
		{"switch 走第一个成立的", runSwitch, `{"cases":[{"id":"a","match":"all","conditions":[{"left":1,"op":"gt","right":2}]},
			{"id":"b","match":"any","conditions":[{"left":"xy","op":"starts_with","right":"x"}]},{"id":"c","match":"any","conditions":[{"left":1,"op":"eq","right":1}]}]}`, `{"case":"b"}`},
		{"switch 都不成立", runSwitch, `{"cases":[{"id":"a","match":"all","conditions":[{"left":"q","op":"in","right":["x","y"]}]}]}`, `{"case":"else"}`},
		{"模板里的非文本", runTemplate, `{"template":{"a":1}}`, `{"text":"{\"a\":1}"}`},
		{"聚合取第一个非空", runAggregate, `{"groups":{"x":[null,0,1],"y":[null]}}`, `{"x":0,"y":null}`},
		{"列表筛选排序截断", runList, `{"items":[{"n":3},{"n":1},{"n":2},{"n":9},{"m":0}],"filter":{"match":"any","conditions":[{"key":"n","op":"empty"},{"key":"n","op":"not_in","right":[9]}]},
			"sort":{"key":"n","order":"desc"},"limit":2}`, `{"count":4,"first":{"n":3},"items":[{"n":3},{"n":2}],"last":{"n":2}}`},
		{"空值升降序都在最后", runList, `{"items":[null,2,1],"sort":{"order":"desc"}}`, `{"count":3,"first":2,"items":[2,1,null],"last":null}`},
		{"列表来自跳过的节点", runList, `{"items":null}`, `{"count":0,"first":null,"items":[],"last":null}`},
		{"类型混杂不能排序", runList, `{"items":[1,"a"],"sort":{"order":"asc"}}`, ``},
		{"不是数组", runList, `{"items":"abc"}`, ``},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.run.Execute(context.Background(), Task{Config: json.RawMessage(tc.config)})
			if tc.want == "" {
				if err == nil {
					t.Fatalf("应当报错，得到 %v", got)
				}
				return
			}
			b, _ := json.Marshal(got)
			if err != nil || string(b) != tc.want {
				t.Fatalf("got  %s (%v)\nwant %s", b, err, tc.want)
			}
		})
	}
}

func TestCheckParameters(t *testing.T) {
	params := []Parameter{{Name: "city", Type: "string", Required: true, Options: []string{"杭州"}}, {Name: "tags", Type: "array[number]"}}
	for raw, ok := range map[string]bool{
		`{"city":"杭州","tags":[1,2],"x":1}`: true, `{"city":"杭州"}`: true, `{"city":null}`: false,
		`{"city":"北京"}`: false, `{"city":1}`: false, `{"city":"杭州","tags":["1"]}`: false, `{"city":"杭州","tags":1}`: false,
	} {
		var got map[string]any
		if err := Decode([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		out, err := CheckParameters(params, got)
		if (err == nil) != ok || ok && len(out) != 2 {
			t.Errorf("%s = %v, %v", raw, out, err)
		}
	}
}

func TestParseNewNodes(t *testing.T) {
	spec := func(node, edges string) string {
		return `{"version":1,"nodes":[{"id":"start","type":"start"},` + node + `,{"id":"end","type":"end"}],"edges":[{"from":"start","to":"a"},` + edges + `]}`
	}
	const plain = `{"from":"a","to":"end"}`
	for _, tc := range []struct{ name, node, edges, want string }{
		{"错误分支", `{"id":"a","type":"llm","on_error":"branch","config":{"model":"m","prompt":"p"}}`, `{"from":"a","to":"end","when":"success"},{"from":"a","to":"end","when":"error"}`, ""},
		{"错误分支缺 when", `{"id":"a","type":"llm","on_error":"branch","config":{"model":"m","prompt":"p"}}`, plain, "edges[1].when"},
		{"默认值缺内容", `{"id":"a","type":"llm","on_error":"default","config":{"model":"m","prompt":"p"}}`, plain, "a.default_output"},
		{"分支名重复", `{"id":"a","type":"classify","config":{"model":"m","query":"q","classes":[{"id":"x","name":"1"},{"id":"x","name":"2"}]}}`, `{"from":"a","to":"end","when":"x"}`, "a.config.classes[1].id"},
		{"分类默认值不存在", `{"id":"a","type":"classify","on_error":"default","default_output":{"class_id":"y"},"config":{"model":"m","query":"q","classes":[{"id":"x","name":"1"}]}}`, `{"from":"a","to":"end","when":"x"}`, "a.default_output"},
		{"HTTP 方法", `{"id":"a","type":"http","config":{"method":"get","url":"https://x"}}`, plain, "a.config.method"},
		{"提取类型", `{"id":"a","type":"extract","config":{"model":"m","query":"q","parameters":[{"name":"p","type":"date"}]}}`, plain, "a.config.parameters[0].type"},
		{"switch 出口", `{"id":"a","type":"switch","config":{"cases":[{"id":"v","match":"all","conditions":[{"left":1,"op":"eq","right":1}]}]}}`, `{"from":"a","to":"end","when":"nope"}`, "edges[1].when"},
	} {
		_, err := Parse([]byte(spec(tc.node, tc.edges)))
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s：%v", tc.name, err)
		}
	}
}

func TestOnError(t *testing.T) {
	f := newFixture(t)
	f.nodes[TypeLLM].run = func(context.Context, Task) (any, error) { return nil, errors.New("上游 503") }
	f.work()
	run := f.submit(one(`{"id":"a","type":"llm","retry":1,"on_error":"default","default_output":{"text":"兜底"},"config":{"model":"m","prompt":"p"}}`))
	if got := f.wait(run.ID, store.WorkflowSucceeded); string(got.Outputs) != `{"text":"兜底"}` {
		t.Fatal(string(got.Outputs))
	}
	if n := f.node(run.ID, "a"); n.Attempt != 2 || n.Error != "上游 503" {
		t.Fatalf("没有先重试或没留下错误：%+v", n)
	}
	const spec = `{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"a","type":"llm","on_error":"branch","config":{"model":"m","prompt":"p"}},
		{"id":"good","type":"template","config":{"template":"好"}},{"id":"bad","type":"template","config":{"template":"坏：{{a.error_message}}"}},
		{"id":"end","type":"end","config":{"outputs":{"a":"{{a.text}}","good":"{{good.text}}","bad":"{{bad.text}}"}}}],
		"edges":[{"from":"start","to":"a"},{"from":"a","to":"good","when":"success"},{"from":"a","to":"bad","when":"error"},{"from":"good","to":"end"},{"from":"bad","to":"end"}]}`
	run = f.submit(spec)
	if got := f.wait(run.ID, store.WorkflowSucceeded); string(got.Outputs) != `{"a":null,"bad":"坏：上游 503","good":null}` {
		t.Fatal(string(got.Outputs))
	}
}

// 错误分支的结论在重启后仍然有效，不会因为节点状态是 succeeded 就走到成功分支。
func TestErrorBranchSurvivesRestart(t *testing.T) {
	f := newFixture(t)
	run := f.submit(`{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"a","type":"llm","on_error":"branch","config":{"model":"m","prompt":"p"}},
		{"id":"good","type":"code","config":{"source":"x"}},{"id":"end","type":"end","config":{"outputs":{"good":"{{good.text}}"}}}],
		"edges":[{"from":"start","to":"a"},{"from":"a","to":"good","when":"success"},{"from":"a","to":"end","when":"error"},{"from":"good","to":"end"}]}`)
	f.crash(run, started, store.WorkflowNode{NodeID: "a", Status: store.WorkflowSucceeded, Attempt: 1, Error: "上游 503", Output: json.RawMessage(`{"error_message":"上游 503"}`)})
	f.work()
	if got := f.wait(run.ID, store.WorkflowSucceeded); string(got.Outputs) != `{"good":null}` || f.nodes[TypeCode].calls.Load() != 0 {
		t.Fatal(string(got.Outputs))
	}
}

func TestHTTPCrashPolicy(t *testing.T) {
	f := newFixture(t)
	f.nodes[TypeHTTP] = &fakeNode{run: ok}
	for _, tc := range []struct {
		method, extra, status string
		calls                 int32
	}{
		{"GET", "", store.WorkflowSucceeded, 1},
		{"POST", "", store.WorkflowWaiting, 0},
		{"POST", `"on_crash":"rerun",`, store.WorkflowSucceeded, 1},
	} {
		before := f.nodes[TypeHTTP].calls.Load()
		run := f.submit(one(`{"id":"a","type":"http",` + tc.extra + `"config":{"method":"` + tc.method + `","url":"https://example.com"}}`))
		f.crash(run, started, store.WorkflowNode{NodeID: "a", Status: store.WorkflowRunning, Attempt: 1, Input: json.RawMessage(`{}`)})
		stop := f.work()
		f.wait(run.ID, tc.status)
		stop()
		if n := f.nodes[TypeHTTP].calls.Load() - before; n != tc.calls {
			t.Errorf("%s %s 崩溃后又请求了 %d 次", tc.method, tc.extra, n)
		}
	}
}
