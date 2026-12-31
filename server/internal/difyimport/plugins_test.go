package difyimport

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

const pluginDSL = `
app: {name: t, mode: workflow}
kind: app
version: 0.6.0
workflow:
  graph:
    nodes:
      - {id: '1', position: {x: 0, y: 0}, data: {type: start, title: 开始, variables: [{variable: q, label: q, type: text-input, required: true}]}}
      - id: '2'
        position: {x: 1, y: 0}
        data: {type: tool, title: 插件, provider_id: %[1]q, provider_type: builtin, tool_name: %[2]q, tool_configurations: {}, tool_parameters: {%[3]s: {type: mixed, value: '{{#1.q#}}'}}}
      - {id: '3', position: {x: 2, y: 0}, data: {type: end, title: 结束, outputs: [{variable: out, value_selector: ['2', text]}]}}
    edges:
      - {id: a, source: '1', target: '2', sourceHandle: source, targetHandle: target}
      - {id: b, source: '2', target: '3', sourceHandle: source, targetHandle: target}
`

func TestPluginsBecomeNativeNodes(t *testing.T) {
	for _, c := range []struct {
		provider, tool, arg string
		types               []string
		has                 string
	}{
		{"jina", "jina_reader", "url", []string{"http", "code"}, "https://r.jina.ai/{{start.q}}"},
		{"langgenius/tavily/tavily", "tavily_search", "query", []string{"http", "code"}, "{{secret.TAVILY_API_KEY}}"},
		{"searxng", "searxng_search", "query", []string{"http", "code"}, "{{secret.SEARXNG_URL}}/search"},
		{"wikipedia", "wikipedia_search", "query", []string{"http", "code"}, "en.wikipedia.org"},
		{"google_translate", "translate", "content", []string{"llm"}, "{{start.q}}"},
		{"aws", "lambda_yaml_to_json", "yaml_content", []string{"code"}, "parseYAML"},
	} {
		res, err := Convert(fmt.Appendf(nil, pluginDSL, c.provider, c.tool, c.arg), Options{Model: "m"})
		if err != nil {
			t.Fatal(c.provider, err)
		}
		spec, err := workflow.Parse(res.Spec)
		if err != nil {
			t.Fatalf("%s：%v\n%s", c.provider, err, res.Spec)
		}
		var types []string
		spec.Each(func(n *workflow.Node) {
			if n.Type != "start" && n.Type != "end" {
				types = append(types, n.Type)
			}
		})
		if len(res.Tools) > 0 || fmt.Sprint(types) != fmt.Sprint(c.types) || !strings.Contains(string(res.Spec), c.has) {
			t.Errorf("%s：节点 %v，未处理的工具 %v\n%s", c.provider, types, res.Tools, res.Spec)
		}
	}
	// 不认识的插件保留占位，由人或模型换成企业工具
	res, err := Convert(fmt.Appendf(nil, pluginDSL, "nobody", "x", "query"), Options{Model: "m"})
	if err != nil || len(res.Tools) != 1 {
		t.Fatal(res, err)
	}
}
