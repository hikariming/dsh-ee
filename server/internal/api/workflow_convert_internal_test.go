package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

const editDraft = `{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"a","type":"template","config":{"template":"x"}},
{"id":"it","type":"iterate","config":{"items":"{{sys.files}}","body":{"nodes":[{"id":"bs","type":"start"},{"id":"be","type":"end","config":{"outputs":{}}}],"edges":[{"from":"bs","to":"be"}]}}},
{"id":"end","type":"end","config":{"outputs":{}}}],"edges":[{"from":"start","to":"a"},{"from":"a","to":"it"},{"from":"it","to":"end"}]}`

func TestApplyEdits(t *testing.T) {
	apply := func(edits string) (string, error) {
		e := &flowEdits{}
		if err := json.Unmarshal([]byte(edits), e); err != nil {
			t.Fatal(err)
		}
		out, err := applyEdits(json.RawMessage(editDraft), e)
		if err == nil {
			if _, bad := workflow.Parse(out); bad != nil {
				t.Fatalf("%s：%v\n%s", edits, bad, out)
			}
		}
		return string(out), err
	}
	for name, c := range map[string]struct{ edits, has, not, fail string }{
		"替换节点":     {edits: `{"nodes":[{"id":"a","type":"template","config":{"template":"新的"}}]}`, has: "新的", not: `"template":"x"`},
		"插入节点":     {edits: `{"nodes":[{"id":"b","type":"template","config":{"template":"{{a.text}}"}}],"disconnect":[{"from":"a","to":"it"}],"connect":[{"from":"a","to":"b"},{"from":"b","to":"it"}]}`, has: `{"from":"b","to":"it"}`, not: `{"from":"a","to":"it"}`},
		"删除并接上":    {edits: `{"remove":["a"],"connect":[{"from":"start","to":"it"}]}`, has: `{"from":"start","to":"it"}`, not: `"id":"a"`},
		"放进循环体":    {edits: `{"nodes":[{"id":"b","in":"it","type":"template","config":{"template":"{{iter.item}}"}}],"connect":[{"from":"bs","to":"b"},{"from":"b","to":"be"}]}`, has: `{"from":"b","to":"be"}`, not: `"in"`},
		"循环体保留":    {edits: `{"nodes":[{"id":"it","type":"iterate","config":{"items":"{{sys.files}}","parallel":3}}]}`, has: `"id":"bs"`},
		"删除不存在的":   {edits: `{"remove":["no"]}`, fail: "不存在"},
		"连到不存在的":   {edits: `{"connect":[{"from":"no","to":"a"}]}`, fail: "不存在"},
		"放进不存在的循环": {edits: `{"nodes":[{"id":"b","in":"no","type":"template","config":{"template":""}}]}`, fail: "不存在"},
	} {
		out, err := apply(c.edits)
		if c.fail != "" {
			if err == nil || !strings.Contains(err.Error(), c.fail) {
				t.Errorf("%s：%v %s", name, err, out)
			}
			continue
		}
		if err != nil || !strings.Contains(out, c.has) || c.not != "" && strings.Contains(out, c.not) {
			t.Errorf("%s：%v %s", name, err, out)
		}
	}
}

func TestCheckRewrite(t *testing.T) {
	tests := func(raw string) (out []any) {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		return
	}
	good := tests(`[{"inputs":{"n":1},"output":{"r":2}},{"inputs":{"n":-1},"output":{"r":0}}]`)
	for _, c := range []struct {
		source string
		tests  []any
		fail   string
	}{
		{"return { r: inputs.n + 1 }", good, ""},
		{"return { r: inputs.n }", good, "结果不对"},
		{"return { r: inputs.n + 1 }", good[:1], "2 到 6 组"},
		{"return 1", good, "不是对象"},
		{"return {", good, "执行失败"},
		{"", good, "缺少 source"},
		{"return { x: 1 }", tests(`[{"inputs":{},"output":null},{"inputs":{},"output":null}]`), "没有返回字段 r"},
	} {
		err := checkRewrite(context.Background(), c.source, c.tests, []string{"r"})
		if c.fail == "" && err != nil || c.fail != "" && (err == nil || !strings.Contains(err.Error(), c.fail)) {
			t.Errorf("%q：%v", c.source, err)
		}
	}
}

// 检查时不许碰已经测过的代码；新写的代码要带测试并真的通过。
func TestReviewedGuardsCode(t *testing.T) {
	flow := func(language, source string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"version": 1, "nodes": []any{map[string]any{"id": "start", "type": "start"},
			map[string]any{"id": "c", "type": "code", "config": map[string]any{"language": language, "source": source, "inputs": map[string]any{}}},
			map[string]any{"id": "end", "type": "end", "config": map[string]any{"outputs": map[string]any{"r": "{{c.r}}"}}}},
			"edges": []any{map[string]any{"from": "start", "to": "c"}, map[string]any{"from": "c", "to": "end"}}})
		return b
	}
	edit := func(source, output string) *flowEdits {
		e := &flowEdits{}
		raw := `{"nodes":[{"id":"c","type":"code","config":{"language":"javascript","source":` + strings.TrimSpace(mustJSONText(source)) + `,"inputs":{}},"tests":[{"inputs":{},"output":` + output + `},{"inputs":{},"output":` + output + `}]}]}`
		if err := json.Unmarshal([]byte(raw), e); err != nil {
			t.Fatal(err)
		}
		return e
	}
	c := &flowConverter{catalog: &workflowCatalog{}}
	for name, x := range map[string]struct {
		before json.RawMessage
		edits  *flowEdits
		fail   string
	}{
		"替换没法运行的": {flow("python", "import os"), edit("return { r: 1 }", `{"r":1}`), ""},
		"测试不通过":   {flow("python", "import os"), edit("return { r: 1 }", `{"r":2}`), "结果不对"},
		"改动测过的代码": {flow("javascript", "return { r: 1 }"), edit("return { r: 2 }", `{"r":2}`), "不能修改"},
	} {
		out, changed, err := c.reviewed(context.Background(), x.before, x.edits)
		if x.fail == "" && (err != nil || len(changed) != 1 || strings.Contains(string(out), `"tests"`)) || x.fail != "" && (err == nil || !strings.Contains(err.Error(), x.fail)) {
			t.Errorf("%s：%v %v %s", name, changed, err, out)
		}
	}
}

func mustJSONText(s string) string { b, _ := json.Marshal(s); return string(b) }

// 新循环节点没写循环体时，后面的节点仍然能放进去。
func TestApplyEditsNewLoop(t *testing.T) {
	e := &flowEdits{Nodes: []map[string]any{
		{"id": "fresh", "type": "iterate", "config": map[string]any{"items": "{{start.list}}", "output": "r"}},
		{"id": "b_start", "type": "start", "in": "fresh"},
	}}
	out, err := applyEdits(json.RawMessage(editDraft), e)
	if err != nil || !strings.Contains(string(out), `"body":{"edges":[],"nodes":[{"id":"b_start","type":"start"}]}`) {
		t.Errorf("%s %v", out, err)
	}
}

// 工具是不是只读按清单填，不看模型写了什么；循环体里的也要填。
func TestMarkReadOnly(t *testing.T) {
	c := &workflowCatalog{Tools: []catalogTool{{Connection: "w", Tool: "get", ReadOnly: true}, {Connection: "w", Tool: "put"}}}
	out, err := markReadOnly(json.RawMessage(`{"nodes":[{"id":"p","type":"tool","config":{"connection":"w","tool":"put","read_only":true}},
		{"id":"x","type":"iterate","config":{"body":{"nodes":[{"id":"g","type":"tool","config":{"connection":"w","tool":"get"}}]}}}]}`), c)
	if err != nil || strings.Count(string(out), `"read_only":true`) != 1 || !strings.Contains(string(out), `"connection":"w","read_only":true,"tool":"get"`) {
		t.Errorf("%s %v", out, err)
	}
}
