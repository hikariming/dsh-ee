package difyimport

import (
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

func converted(t *testing.T, dsl string, o Options) (*Result, *workflow.Spec) {
	t.Helper()
	res, err := Convert([]byte(dsl), o)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := workflow.Parse(res.Spec)
	if err != nil {
		t.Fatalf("%v\n%s", err, res.Spec)
	}
	return res, spec
}

func has(t *testing.T, raw string, want ...string) {
	t.Helper()
	for _, x := range want {
		if !strings.Contains(raw, x) {
			t.Errorf("缺少 %s\n%s", x, raw)
		}
	}
}

func TestStandaloneAgentApp(t *testing.T) {
	res, _ := converted(t, `
kind: app
version: 0.7.0
app: {name: 研究员, mode: agent}
agent: {package_ref: a}
agent_packages:
  a:
    soul:
      prompt: {system_prompt: "你是{{role}}，用 [§tool:搜索/web_search§] 查资料，{{unknown}}"}
      model: {model: gpt-4o}
      app_variables: [{name: role, type: string, required: true}]
      app_features: {opening_statement: 你好, suggested_questions: [查什么], suggested_questions_after_answer: {enabled: true}}
      tools: {dify_tools: [{provider_id: tavily, tool_name: search}], cli_tools: [{name: git}]}
      knowledge: {sets: [{datasets: [{id: kb-1, name: 资料}]}]}
`, Options{Models: map[string]string{"gpt-4o": "chat"}, Model: "chat", Tools: map[string]string{"tavily/search": "ext/find"}, Datasets: map[string]int64{"kb-1": 9}})
	has(t, string(res.Spec), `"type":"assistant"`, `{{start.role}}`, `"model":"chat"`, `"follow_up"`, `"opening":"你好"`, `"kb_ids":[9]`, `"connection":"ext"`)
	if strings.Contains(string(res.Spec), "§") {
		t.Errorf("提示词里留下了标记：%s", res.Spec)
	}
	said := ""
	for _, it := range res.Items {
		said += it.Message + "\n"
	}
	has(t, said, "命令行工具没有导入")
}

func TestHTTPFilesAndWorkflowTool(t *testing.T) {
	const dsl = `
kind: app
version: 0.6.0
app: {name: t, mode: workflow}
workflow:
  graph:
    nodes:
      - {id: '1', data: {type: start, title: 开始, variables: [{variable: f, label: f, type: file, required: true}]}}
      - id: '2'
        data: {type: http-request, title: 上传, method: post, url: 'https://a.example.com', authorization: {type: no-auth}, headers: '', params: '', body: {type: form-data, data: [{type: text, key: kind, value: 合同}, {type: file, key: doc, file: ['1', f]}]}}
      - {id: '3', data: {type: tool, title: 子流程, provider_id: abc, provider_type: workflow, provider_name: 子流程, tool_name: child, tool_configurations: {}, tool_parameters: {q: {type: mixed, value: '{{#2.body#}}'}}}}
      - {id: '4', data: {type: end, title: 结束, outputs: [{variable: out, value_selector: ['3', text]}]}}
    edges:
      - {source: '1', target: '2', sourceHandle: source}
      - {source: '2', target: '3', sourceHandle: source}
      - {source: '3', target: '4', sourceHandle: source}
`
	res, _ := converted(t, dsl, Options{})
	has(t, string(res.Spec), `"multipart"`, `"file":"{{start.f}}"`, `"value":"合同"`)
	if len(res.Tools) != 1 {
		t.Fatalf("要对应的工具：%v", res.Tools)
	}
	res, spec := converted(t, dsl, Options{Tools: map[string]string{res.Tools[0]: "workflow:42"}})
	_, subs := spec.Writes()
	if len(subs) != 1 || subs[0] != 42 {
		t.Errorf("没有转成工作流节点：%s", res.Spec)
	}
}

// 原流程预填 ```yaml 并用 ``` 作停止词；照搬的话模型一开口就停，返回空文本。
func TestPrefilledFence(t *testing.T) {
	res, _ := converted(t, "kind: app\nversion: 0.6.0\napp: {name: t, mode: workflow}\nworkflow:\n  graph:\n    nodes:\n"+
		"      - {id: '1', data: {type: start, title: s, variables: [{variable: q, type: text-input}]}}\n"+
		"      - {id: '2', data: {type: llm, title: l, model: {name: m, mode: chat, completion_params: {stop: ['```', END]}}, prompt_template: [{role: user, text: '写 {{#1.q#}}'}, {role: assistant, text: '```yaml'}]}}\n"+
		"      - {id: '3', data: {type: end, title: e, outputs: [{variable: o, value_selector: ['2', text]}]}}\n"+
		"    edges: [{source: '1', target: '2', sourceHandle: source}, {source: '2', target: '3', sourceHandle: source}]\n", Options{Model: "m"})
	has(t, string(res.Spec), `"stop":["END"]`, "只输出内容本身（yaml）")
	if strings.Contains(string(res.Spec), "助手：") {
		t.Errorf("预填内容还在：%s", res.Spec)
	}
}

// {{#context#}}、{{#query#}} 要变成引用；没有 # 的 {{名字}} 才是普通文字。
func TestContextPlaceholder(t *testing.T) {
	res, _ := converted(t, "kind: app\nversion: 0.6.0\napp: {name: t, mode: advanced-chat}\nworkflow:\n  graph:\n    nodes:\n"+
		"      - {id: '1', data: {type: start, title: s, variables: [{variable: q, type: text-input}]}}\n"+
		"      - {id: '2', data: {type: llm, title: l, model: {name: m, mode: chat}, context: {enabled: true, variable_selector: ['1', q]}, prompt_template: [{role: system, text: '依据 {{#context#}} {{word}}'}, {role: user, text: '问 {{#query#}}'}]}}\n"+
		"      - {id: '3', data: {type: answer, title: a, answer: '{{#2.text#}}'}}\n"+
		"    edges: [{source: '1', target: '2', sourceHandle: source}, {source: '2', target: '3', sourceHandle: source}]\n", Options{Model: "m"})
	has(t, string(res.Spec), "依据 {{start.q}} {word}", "问 {{sys.query}}")
}
