package difyimport

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

const entriesDSL = `
app: {name: t, mode: workflow}
kind: app
version: 0.6.0
workflow:
  graph:
    nodes:
      - {id: '1', position: {x: 0, y: 0}, data: {type: start, title: 开始, variables: [{variable: q, label: q, type: text-input, required: true}]}}
      - {id: '4', position: {x: 0, y: 1}, data: {type: trigger-webhook, title: 回调, headers: [{name: X-Trace, required: false}], params: [{name: order-id, type: string, required: true}], body: []}}
      - {id: '3', position: {x: 2, y: 0}, data: {type: end, title: 结束, outputs: [{variable: out, value_selector: ['4', order-id]}]}}
    edges:
      - {id: a, source: '1', target: '3', sourceHandle: source, targetHandle: target}
      - {id: b, source: '4', target: '3', sourceHandle: source, targetHandle: target}
`

func TestTriggerInputsMatchDeclaredFields(t *testing.T) {
	res, spec := converted(t, entriesDSL, Options{})
	if len(res.Triggers) != 1 {
		t.Fatal(res.Triggers)
	}
	inputs := res.Triggers[0].Config["inputs"].(dict)
	if inputs["order-id"] != "{{query.order-id}}" || inputs["X_Trace"] != "{{headers.x-trace}}" {
		t.Errorf("映射 %v", inputs)
	}
	raw, _ := json.Marshal(inputs)
	// 不带手动入口的 q 也能启动
	if _, err := spec.PrepareInputs(raw); err != nil {
		t.Error(err)
	}
	noted := false
	for _, x := range res.Items {
		noted = noted || strings.Contains(x.Message, "已改成选填")
	}
	if !noted {
		t.Error("报告里没有说明 q 改成了选填")
	}
}

func TestPluginKeepsFailureSettings(t *testing.T) {
	for _, strategy := range []string{"default-value", "fail-branch"} {
		dsl := strings.Replace(fmt.Sprintf(pluginDSL, "tavily", "tavily_search", "query"), "{type: tool,",
			"{type: tool, retry_config: {retry_enabled: true, max_retries: 2}, error_strategy: "+strategy+", default_value: [{key: text, type: string, value: 没查到}],", 1)
		if strategy == "fail-branch" {
			dsl = strings.Replace(dsl, "source: '2', target: '3', sourceHandle: source", "source: '2', target: '3', sourceHandle: success-branch", 1)
		}
		_, spec := converted(t, dsl, Options{})
		spec.Each(func(n *workflow.Node) {
			switch n.Type {
			case workflow.TypeHTTP:
				if n.Retry != 2 || n.OnError != workflow.OnErrorDefault || !strings.Contains(string(n.DefaultOutput), `"status":0`) {
					t.Errorf("%s：HTTP 节点 %+v", strategy, n)
				}
			case workflow.TypeCode:
				if n.Retry != 0 || n.OnError == "" || !strings.Contains(string(n.Config), "inputs.status") {
					t.Errorf("%s：代码节点 %+v", strategy, n)
				}
			}
		})
	}
}
