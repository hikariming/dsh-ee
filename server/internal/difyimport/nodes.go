package difyimport

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// node 转换一个节点，返回它这一段的入口和出口。c.before 里攒着要先执行的辅助节点。
func (c *converter) node(g *graph, n *dnode, all []dedge) (head, tail string, err error) {
	id := c.ids[n.id]
	c.before = nil
	title := str(n.data["title"])
	d, at := n.data, n.id
	var typ string
	var config any
	switch n.typ {
	case "answer":
		typ, config = workflow.TypeAnswer, dict{"text": c.text(at, str(d["answer"]))}
	case "llm":
		typ, config = workflow.TypeLLM, c.llm(at, id, d)
	case "if-else":
		typ, config = c.ifElse(at, d)
	case "code":
		typ, config = workflow.TypeCode, c.code(at, d)
	case "template-transform":
		typ, config = c.jinja(at, str(d["template"]), list(d["variables"]))
	case "variable-aggregator", "variable-assigner":
		groups := dict{}
		refs := func(v any) []any {
			out := []any{}
			for _, sel := range list(v) {
				out = append(out, c.ref(at, strs(sel)))
			}
			return out
		}
		if s := m(d["advanced_settings"]); b(s["group_enabled"]) {
			for _, item := range list(s["groups"]) {
				groups[str(m(item)["group_name"])] = refs(m(item)["variables"])
			}
		} else {
			groups["output"] = refs(d["variables"])
		}
		typ, config = workflow.TypeAggregate, dict{"groups": groups}
	case "assigner":
		return c.assigner(g, n)
	case "question-classifier":
		classes := []any{}
		for _, item := range list(d["classes"]) {
			classes = append(classes, dict{"id": str(m(item)["id"]), "name": first(c.text(at, str(m(item)["name"])), str(m(item)["label"]), str(m(item)["id"]))})
		}
		typ, config = workflow.TypeClassify, c.instruct(at, d, dict{"model": c.model(at, d), "query": c.ref(at, strs(d["query_variable_selector"])), "classes": classes})
	case "parameter-extractor":
		params := []any{}
		for _, item := range list(d["parameters"]) {
			p := m(item)
			t := str(p["type"])
			t = first(map[string]string{"bool": "boolean", "select": "string"}[t], t)
			out := dict{"name": str(p["name"]), "type": t, "description": str(p["description"]), "required": b(p["required"])}
			if options := strs(p["options"]); len(options) > 0 {
				out["options"] = options
			}
			params = append(params, out)
		}
		typ, config = workflow.TypeExtract, c.instruct(at, d, dict{"model": c.model(at, d), "query": c.ref(at, strs(d["query"])), "parameters": params})
	case "http-request":
		typ, config = workflow.TypeHTTP, c.http(at, id, d)
	case "list-operator":
		typ, config = c.listOperator(at, d)
	case "document-extractor":
		typ, config = workflow.TypeDocument, dict{"files": c.ref(at, strs(d["variable_selector"]))}
	case "knowledge-retrieval":
		typ, config = workflow.TypeKnowledge, c.knowledge(at, d)
	case "human-input":
		typ, config = workflow.TypeHuman, c.human(at, d)
	case "tool":
		typ, config = c.tool(at, d)
	case "agent":
		typ, config = workflow.TypeAssistant, c.agent(at, d)
	case "iteration":
		return c.iteration(g, n, all)
	case "loop":
		return c.loop(g, n, all)
	case "loop-end":
		typ, config = workflow.TypeTemplate, dict{"template": "break"}
	default:
		c.report(at, LevelTodo, "不支持「%s」节点，已放一个占位节点，运行到这里会失败", n.typ)
		typ, config = workflow.TypeTool, dict{"connection": "todo", "tool": strings.ReplaceAll(n.typ, "-", "_"), "read_only": true}
	}
	head = c.flush(g, n, id)
	node := g.add(id, typ, config)
	c.settings(node, n)
	c.shareSettings(g, node)
	c.place(id, n, title, 0)
	return head, id, nil
}

// flush 把攒着的辅助节点接在 id 前面，返回新的入口。
func (c *converter) flush(g *graph, n *dnode, id string) string {
	head := id
	for i, extra := range c.before {
		g.nodes = append(g.nodes, extra)
		to := id
		if i+1 < len(c.before) {
			to = c.before[i+1].ID
		}
		g.edges = append(g.edges, workflow.Edge{From: extra.ID, To: to})
		if n != nil {
			c.place(extra.ID, n, "", -110*float64(len(c.before)-i))
		}
		if i == 0 {
			head = extra.ID
		}
	}
	c.before = nil
	return head
}

func (c *converter) helper(id, typ string, config any) {
	c.before = append(c.before, workflow.Node{ID: id, Type: typ, Config: raws(config)})
}

// shareSettings 让插件换成的 HTTP 节点也按原来的设置重试；它最终失败时交给后面的代码节点报错，由那里统一处理。
func (c *converter) shareSettings(g *graph, node *workflow.Node) {
	i := slices.IndexFunc(g.nodes, func(x workflow.Node) bool { return x.ID == c.calls[node.ID] })
	if i < 0 {
		return
	}
	call := &g.nodes[i]
	call.Retry, node.Retry = node.Retry, 0 // 整理结果的代码重跑没有意义
	if node.OnError != "" {
		call.OnError, call.DefaultOutput = workflow.OnErrorDefault, raws(dict{"status": 0, "body": "", "json": nil})
	}
}

// settings 转换重试和失败处理。
func (c *converter) settings(node *workflow.Node, n *dnode) {
	if slices.Contains([]string{workflow.TypeAnswer, workflow.TypeAssign, workflow.TypeIf, workflow.TypeSwitch, workflow.TypeHuman}, node.Type) {
		return
	}
	if r := m(n.data["retry_config"]); b(r["retry_enabled"]) || b(r["enabled"]) {
		node.Retry = min(max(int(num(r["max_retries"])), 0), 5)
		if num(r["max_retries"]) > 5 {
			c.report(n.id, LevelNote, "重试次数最多 5 次，已从 %v 改成 5", r["max_retries"])
		}
	}
	switch str(n.data["error_strategy"]) {
	case "fail-branch":
		if node.Type == workflow.TypeClassify {
			c.report(n.id, LevelTodo, "分类节点不支持失败分支，失败时整个运行会失败")
			return
		}
		node.OnError = workflow.OnErrorBranch
	case "default-value":
		out := dict{}
		for _, item := range list(n.data["default_value"]) {
			v := m(item)
			value := v["value"]
			if s, ok := value.(string); ok && str(v["type"]) != "string" {
				var parsed any
				if json.Unmarshal([]byte(s), &parsed) == nil {
					value = parsed
				}
			}
			key := c.field(n.id, n, []string{str(v["key"])})
			out[key[len(key)-1]] = value
		}
		if node.Type == workflow.TypeClassify {
			c.report(n.id, LevelTodo, "分类节点的失败默认值要重新填（填 class_id）")
			return
		}
		node.OnError, node.DefaultOutput = workflow.OnErrorDefault, raws(out)
	}
}

func (c *converter) model(at string, d dict) string {
	name := str(m(d["model"])["name"])
	if name == "" {
		c.report(at, LevelTodo, "没有选模型")
		return "todo"
	}
	c.res.Models = append(c.res.Models, name)
	return first(c.opts.Models[name], name)
}

func (c *converter) instruct(at string, d, out dict) dict {
	if s := c.text(at, str(d["instruction"])); s != "" {
		out["instruction"] = s
	}
	if b(m(m(d["memory"])["window"])["enabled"]) {
		c.report(at, LevelNote, "这个节点不带对话记忆")
	}
	if b(m(d["vision"])["enabled"]) {
		c.report(at, LevelNote, "这个节点不读图片")
	}
	return out
}

// ---- 大模型与模板 ----

var (
	jinjaVar   = regexp.MustCompile(`\{\{-?\s*([A-Za-z_][A-Za-z0-9_]*)\s*-?\}\}`)
	jinjaOther = regexp.MustCompile(`\{\{|\{%|\{#`)
)

// jinja 转换 Jinja2 模板。只有变量替换时用模板节点；有语法时编译成 JavaScript 代码节点。
func (c *converter) jinja(at, template string, variables []any) (string, any) {
	inputs := dict{}
	for _, item := range variables {
		v := m(item)
		inputs[str(v["variable"])] = c.ref(at, strs(v["value_selector"]))
	}
	simple := !jinjaOther.MatchString(jinjaVar.ReplaceAllStringFunc(template, func(s string) string {
		if _, ok := inputs[jinjaVar.FindStringSubmatch(s)[1]]; ok && !strings.Contains(s, "-") {
			return ""
		}
		return s
	}))
	if simple && template != "" {
		return workflow.TypeTemplate, dict{"template": jinjaVar.ReplaceAllStringFunc(template, func(s string) string {
			return inputs[jinjaVar.FindStringSubmatch(s)[1]].(string)
		})}
	}
	source, err := jinjaJS(template)
	if err != nil {
		c.report(at, LevelTodo, "Jinja2 模板用了没有对应的写法（%v），原文留在代码节点里，要改写成 JavaScript", err)
		c.res.Items[len(c.res.Items)-1].Code = true
		c.res.Outputs[c.ids[at]] = []string{"text"}
		return workflow.TypeCode, dict{"language": workflow.LangJinja, "inputs": inputs, "source": template}
	}
	return workflow.TypeCode, dict{"language": workflow.LangJavaScript, "inputs": inputs, "source": source}
}

func (c *converter) llm(at, id string, d dict) dict {
	out := dict{"model": c.model(at, d)}
	contextRef := ""
	if s := m(d["context"]); b(s["enabled"]) {
		sel := strs(s["variable_selector"])
		if n := c.nodes[first(append(sel, "")...)]; n != nil && n.typ == "knowledge-retrieval" {
			contextRef = join(c.ids[n.id], []string{"text"})
		} else if len(sel) > 1 {
			contextRef = c.ref(at, sel)
		}
	}
	// 先占位，等其余文字转换完再写成引用，否则写好的引用会被当成普通花括号改掉。
	text := func(s string) string {
		s = strings.NewReplacer("{{#context#}}", "\x00context\x00", "{{#query#}}", "\x00query\x00", "{{#histories#}}", "").Replace(s)
		return strings.NewReplacer("\x00context\x00", contextRef, "\x00query\x00", "{{sys.query}}").Replace(c.text(at, s))
	}

	prompts := list(d["prompt_template"])
	if single := m(d["prompt_template"]); single != nil {
		single["role"] = "user"
		prompts = []any{single}
	}
	var system, user []string
	turns, fence := 0, ""
	for i, item := range prompts {
		p := m(item)
		s := text(str(p["text"]))
		if str(p["edition_type"]) == "jinja2" {
			typ, config := c.jinja(at, first(str(p["jinja2_text"]), str(p["text"])), list(m(d["prompt_config"])["jinja2_variables"]))
			if typ == workflow.TypeTemplate {
				s = config.(dict)["template"].(string)
			} else {
				helper := c.fresh(fmt.Sprintf("%s_prompt_%d", id, i+1))
				c.helper(helper, typ, config)
				s = "{{" + helper + ".text}}"
			}
		}
		if strings.TrimSpace(s) == "" {
			continue
		}
		switch str(p["role"]) {
		case "system":
			system = append(system, s)
		case "assistant":
			if open := openFence.FindStringSubmatch(strings.TrimSpace(s)); open != nil && i == len(prompts)-1 {
				fence = first(open[1], "原文")
				continue
			}
			turns++
			user = append(user, "助手：\n"+s)
		default:
			user = append(user, s)
		}
	}
	if turns > 0 {
		c.report(at, LevelNote, "提示词里的多轮示例已合并成一段文字")
	}
	if memory := m(d["memory"]); memory != nil {
		size := workflow.MaxMemory
		if w := m(memory["window"]); b(w["enabled"]) && num(w["size"]) > 0 {
			size = min(int(num(w["size"])), size)
		}
		out["memory"] = size
		// 开了记忆时，Dify 会把用户这次的问题接在最后。
		query := first(text(str(memory["query_prompt_template"])), "{{sys.query}}")
		if !strings.Contains(strings.Join(user, "\n"), "{{sys.query}}") {
			user = append(user, query)
		}
	}
	if len(user) == 0 {
		user, system = system, nil
	}
	if fence != "" {
		// 原流程替模型写好了代码块的开头，再用 ``` 作停止词。这里不能预填，模型会自己写开头，一写就被停住。
		user = append(user, "只输出内容本身（"+fence+"），不要写 ``` 代码块标记，也不要解释。")
		c.report(at, LevelNote, "原来预填了代码块的开头，已改成在提示词里要求只输出内容")
	}
	if len(user) == 0 {
		c.report(at, LevelTodo, "提示词是空的")
	}
	out["prompt"] = strings.Join(user, "\n\n")
	if len(system) > 0 {
		out["system"] = strings.Join(system, "\n\n")
	}
	params, dropped := maps.Clone(m(m(d["model"])["completion_params"])), []string{}
	if stop := strs(params["stop"]); fence != "" && len(stop) > 0 {
		kept := []any{}
		for _, x := range stop {
			if !strings.HasPrefix(x, "```") {
				kept = append(kept, x)
			}
		}
		params["stop"] = kept
	}
	for _, key := range slices.Sorted(maps.Keys(params)) {
		switch key {
		case "temperature", "top_p":
			out[key] = params[key]
		case "presence_penalty", "frequency_penalty":
			if num(params[key]) != 0 {
				out[key] = params[key]
			}
		case "stop":
			if stop := strs(params[key]); len(stop) > 0 {
				out[key] = stop
			}
		case "max_tokens":
			out[key] = int(num(params[key]))
		default:
			dropped = append(dropped, key)
		}
	}
	if len(dropped) > 0 {
		c.report(at, LevelNote, "没有导入模型参数 %s", strings.Join(dropped, "、"))
	}
	if v := m(d["vision"]); b(v["enabled"]) {
		sel := strs(m(v["configs"])["variable_selector"])
		if len(sel) == 0 {
			sel = []string{"sys", "files"}
		}
		if sel[0] != "sys" || c.chat {
			out["images"] = c.ref(at, sel)
		}
	}
	if schema := m(m(d["structured_output"])["schema"]); schema != nil && (b(d["structured_output_enabled"]) || b(d["structured_output_switch_on"])) {
		out["schema"] = schema
	}
	return out
}

// agent 换成在服务内运行的智能体节点。Dify 的策略各有各的参数，这里只认得通用的几个和「收集信息」策略。
func (c *converter) agent(at string, d dict) dict {
	params := m(d["agent_parameters"])
	get := func(key string) string { return first(fmt.Sprint(first1(c.value(at, m(params[key])))), "") }
	out := dict{"prompt": first(get("query"), "{{sys.query}}")}
	if out["model"] = "todo"; params["model"] != nil {
		if name := str(m(m(params["model"])["value"])["model"]); name != "" {
			c.res.Models = append(c.res.Models, name)
			out["model"] = first(c.opts.Models[name], name)
		}
	}
	system := get("instruction")
	if schema := first(get("task_schema"), get("information_schema")); schema != "" {
		system = strings.TrimSpace(system + "\n\n你负责通过对话收集下面这份清单里的信息。对照历史对话，看哪些已经知道；还缺必填项时，每次只问一项，用清单里的问题。全部收集齐后，用一句话复述结果，再输出一个 JSON 代码块，键是各项的 name。\n清单：\n" + schema)
		c.report(at, LevelNote, "信息收集策略改用智能体节点实现，进度从对话历史里判断，不另外存储")
		if c.chat {
			out["memory"] = workflow.MaxMemory
		}
	}
	if w := m(m(d["memory"])["window"]); c.chat && m(d["memory"]) != nil {
		out["memory"] = workflow.MaxMemory
		if b(w["enabled"]) && num(w["size"]) > 0 {
			out["memory"] = min(int(num(w["size"])), workflow.MaxMemory)
		}
	}
	if system != "" {
		out["system"] = system
	}
	tools := []any{}
	for _, item := range list(m(params["tools"])["value"]) {
		v := m(item)
		if v["enabled"] != nil && !b(v["enabled"]) {
			continue
		}
		provider, name := str(v["provider_name"]), str(v["tool_name"])
		if strings.HasSuffix(provider, "time") {
			c.report(at, LevelNote, "时间工具不用接：智能体节点本来就知道当前时间")
			continue
		}
		if t := c.agentTool(at, provider, name); t != nil {
			tools = append(tools, t)
		}
	}
	if server := get("mcp_server"); server != "" {
		host, _, _ := strings.Cut(server, "?")
		c.report(at, LevelTodo, "智能体要用的 MCP 服务 %s 要由管理员接成企业连接，再在节点里选工具", host)
	}
	if len(tools) > 0 {
		out["tools"] = tools
	}
	if n := int(num(m(params["maximum_iterations"])["value"])); n > 0 {
		out["max_steps"] = min(n, 20)
	}
	return out
}

// agentTool 找智能体要用的工具对应哪个连接或工作流；没有对应时写进报告并返回 nil。
func (c *converter) agentTool(at, provider, name string) dict {
	source := provider + "/" + name
	c.res.Tools = append(c.res.Tools, source)
	if id := subWorkflow(c.opts.Tools[source]); id > 0 {
		return dict{"workflow_id": id}
	}
	if connection, tool, ok := strings.Cut(c.opts.Tools[source], "/"); ok {
		return dict{"connection": connection, "tool": tool}
	}
	c.report(at, LevelTodo, "智能体要用的工具 %s 没有对应，要接成企业连接后选上", source)
	return nil
}

// subWorkflow 认出「workflow:编号」形式的对应关系。
func subWorkflow(v string) int64 {
	text, ok := strings.CutPrefix(v, "workflow:")
	if !ok {
		return 0
	}
	id, _ := strconv.ParseInt(text, 10, 64)
	return id
}

// first1 把没有填的参数当成空文本。
func first1(v any) any {
	if v == nil {
		return ""
	}
	return v
}

// value 取 Dify 的 {type, value} 参数。
func (c *converter) value(at string, v dict) any {
	switch str(v["type"]) {
	case "variable":
		if len(strs(v["value"])) == 0 {
			return nil
		}
		return c.ref(at, strs(v["value"]))
	case "constant":
		if s, ok := v["value"].(string); ok {
			return c.text(at, s)
		}
		return v["value"]
	}
	return c.text(at, str(v["value"]))
}

// ---- 分支 ----

var difyOps = map[string]string{
	"contains": "contains", "not contains": "not_contains", "start with": "starts_with", "end with": "ends_with", "is": "eq", "is not": "ne", "empty": "empty", "not empty": "not_empty",
	"in": "in", "not in": "not_in", "=": "eq", "≠": "ne", ">": "gt", "<": "lt", "≥": "gte", "≤": "lte", "null": "empty", "not null": "not_empty", "exists": "not_empty", "not exists": "empty",
}

func (c *converter) condition(at string, d dict, left string) (dict, bool) {
	op := difyOps[str(d["comparison_operator"])]
	if op == "" || m(d["sub_variable_condition"]) != nil {
		c.report(at, LevelTodo, "条件「%s」没有对应，要重新设", first(str(d["comparison_operator"]), "?"))
		return dict{"left": left, "op": "not_empty"}, false
	}
	out := dict{"left": left, "op": op}
	if op == "empty" || op == "not_empty" {
		return out, true
	}
	right := d["value"]
	kind := first(str(d["varType"]), str(d["var_type"]))
	if s, ok := right.(string); ok {
		right = c.text(at, s)
		switch {
		case kind == "boolean" && (s == "true" || s == "false"):
			right = s == "true"
		case kind == "number", slices.Contains([]string{"=", "≠", ">", "<", "≥", "≤"}, str(d["comparison_operator"])):
			right = number(right)
		}
	}
	if right == nil {
		right = ""
	}
	out["right"] = right
	return out, true
}

func (c *converter) conditions(at string, items []any) []any {
	out := []any{}
	for _, item := range items {
		if sub := m(m(item)["sub_variable_condition"]); sub != nil {
			out = append(out, c.fileCondition(at, m(item), sub))
			continue
		}
		cond, _ := c.condition(at, m(item), c.ref(at, strs(m(item)["variable_selector"])))
		out = append(out, cond)
	}
	return out
}

// fileProps 按 Dify 的叫法给出文件的各个属性。
const fileProps = `const ext = f => { const i = f.name.lastIndexOf('.'); return i < 0 ? '' : f.name.slice(i) }
const kind = f => ['image', 'audio', 'video'].find(k => f.mime.startsWith(k + '/')) ?? 'document'
const prop = (f, key) => ({ type: kind(f), size: f.size, name: f.name, mime_type: f.mime, extension: ext(f), transfer_method: 'local_file', url: '' })[key]
const test = (v, op, want) => {
  if (['=', '≠', '>', '<', '≥', '≤'].includes(op)) want = Number(want)
  switch (op) {
    case 'in': return [].concat(want).includes(v)
    case 'not in': return ![].concat(want).includes(v)
    case 'contains': return String(v).includes(want)
    case 'not contains': return !String(v).includes(want)
    case 'start with': return String(v).startsWith(want)
    case 'end with': return String(v).endsWith(want)
    case 'is': case '=': return v === want
    case 'is not': case '≠': return v !== want
    case '>': return v > want
    case '<': return v < want
    case '≥': return v >= want
    case '≤': return v <= want
    case 'empty': return !v
    case 'not empty': return !!v
  }
  throw new Error('不支持的文件条件 ' + op)
}
const files = inputs.files ?? []
const dot = c => c.key === 'extension' && typeof c.value === 'string' && c.value && !c.value.startsWith('.') ? '.' + c.value : c.value
`

// fileConditions 取出比较方式和值；引用要经过 inputs 传进去。
func (c *converter) fileConditions(at string, items []any) []any {
	out := []any{}
	for _, item := range items {
		v := m(item)
		value := v["value"]
		if s, ok := value.(string); ok {
			value = c.text(at, s)
		}
		out = append(out, dict{"key": str(v["key"]), "op": str(v["comparison_operator"]), "value": value})
	}
	return out
}

// fileCondition 用代码节点先算好「文件里有没有符合条件的」。规则与 Dify 相同：否定条件要全部文件都满足，其他只要有一个满足。
func (c *converter) fileCondition(at string, d, sub dict) dict {
	id := c.fresh(c.ids[at] + "_files")
	every := str(sub["logical_operator"]) != "or"
	c.helper(id, workflow.TypeCode, dict{"language": workflow.LangJavaScript, "inputs": dict{"files": c.ref(at, strs(d["variable_selector"])), "conditions": c.fileConditions(at, list(sub["conditions"])), "every": every},
		"source": fileProps + `const one = c => files[c.op.includes('not') ? 'every' : 'some'](f => test(prop(f, c.key), c.op, dot(c)))
return { ok: inputs.conditions[inputs.every ? 'every' : 'some'](one) }`})
	return dict{"left": "{{" + id + ".ok}}", "op": "eq", "right": str(d["comparison_operator"]) != "not contains"}
}

func match(op any) string {
	if str(op) == "or" {
		return "any"
	}
	return "all"
}

func (c *converter) ifElse(at string, d dict) (string, any) {
	cases := list(d["cases"])
	if len(cases) == 0 {
		cases = []any{dict{"case_id": "true", "logical_operator": d["logical_operator"], "conditions": d["conditions"]}}
	}
	out := []any{}
	for i, item := range cases {
		k := m(item)
		out = append(out, dict{"id": first(str(k["case_id"]), str(k["id"]), fmt.Sprint(i+1)), "match": match(k["logical_operator"]), "conditions": c.conditions(at, list(k["conditions"]))})
	}
	if len(out) == 1 {
		one := out[0].(dict)
		return workflow.TypeIf, dict{"match": one["match"], "conditions": one["conditions"]}
	}
	return workflow.TypeSwitch, dict{"cases": out}
}

// ---- 代码、HTTP、列表、知识库、人工、工具 ----

var networkImport = regexp.MustCompile(`(?m)^\s*(?:import|from)\s+(requests|httpx|urllib|socket|aiohttp|numpy|pandas|matplotlib|jieba|sympy|json_repair|os|subprocess|pathlib)\b`)

func (c *converter) code(at string, d dict) dict {
	inputs := dict{}
	for _, item := range list(d["variables"]) {
		v := m(item)
		inputs[str(v["variable"])] = c.ref(at, strs(v["value_selector"]))
	}
	source, lang := str(d["code"]), workflow.LangPython
	if str(d["code_language"]) == "javascript" {
		source, lang = source+"\nreturn main(inputs)", workflow.LangJavaScript
	} else {
		c.report(at, LevelTodo, "Python 代码要改写成 JavaScript")
		c.res.Items[len(c.res.Items)-1].Code = true
		c.res.Outputs[c.ids[at]] = slices.Sorted(maps.Keys(m(d["outputs"])))
		if found := networkImport.FindStringSubmatch(source); found != nil {
			c.report(at, LevelTodo, "代码用了 %s：代码节点不能联网和读写文件，也没有第三方库，要改用 HTTP、文件转文本等节点", found[1])
			c.res.Items[len(c.res.Items)-1].Code = true
		}
	}
	return dict{"language": lang, "source": source, "inputs": inputs}
}

// pairs 解析「键:值」逐行写的请求头和参数。
func (c *converter) pairs(at, s string) dict {
	out := dict{}
	for _, line := range strings.Split(s, "\n") {
		key, value, _ := strings.Cut(line, ":")
		if key = strings.TrimSpace(key); key != "" {
			out[c.text(at, key)] = c.text(at, strings.TrimSpace(value))
		}
	}
	return out
}

var bareRef = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|\{\{#[^#{}]+#\}\}`)

func (c *converter) http(at, id string, d dict) dict {
	out := dict{"method": strings.ToUpper(first(str(d["method"]), "GET")), "url": c.text(at, str(d["url"]))}
	headers, query := c.pairs(at, str(d["headers"])), c.pairs(at, str(d["params"]))
	if auth := m(d["authorization"]); str(auth["type"]) == "api-key" {
		config := m(auth["config"])
		key, kind := str(config["api_key"]), str(config["type"])
		if kind == "basic" {
			key = basic(key)
		}
		var value string
		if strings.Contains(key, "{{#") {
			value = c.text(at, key)
			if kind == "basic" && strings.Contains(str(config["api_key"]), ":") {
				c.report(at, LevelTodo, "Basic 认证里引用了变量，要把 base64 后的结果存成密钥")
			}
		} else {
			value = c.secret(strings.ToUpper(id)+"_KEY", key)
		}
		switch kind {
		case "basic":
			headers["Authorization"] = "Basic " + value
		case "bearer":
			headers["Authorization"] = "Bearer " + value
		default:
			headers[first(str(config["header"]), "Authorization")] = value
		}
	}
	body := m(d["body"])
	data := list(body["data"])
	raw := str(body["data"])
	if len(data) > 0 {
		raw = str(m(data[0])["value"])
	}
	switch kind := str(body["type"]); kind {
	case "json":
		// 引号外的引用先加上引号，才能当 JSON 解析；整个值就是一个引用时会保留原来的类型。
		quoted := bareRef.ReplaceAllStringFunc(raw, func(s string) string {
			if s[0] == '"' {
				return s
			}
			return `"` + s + `"`
		})
		var parsed any
		if json.Unmarshal([]byte(quoted), &parsed) == nil {
			out["body"] = c.deep(at, parsed)
		} else if raw != "" {
			out["body"] = c.text(at, raw)
			if headers["Content-Type"] == nil {
				headers["Content-Type"] = "application/json"
			}
		}
	case "raw-text":
		out["body"] = c.text(at, raw)
	case "form-data":
		parts := []any{}
		if data == nil {
			form := c.pairs(at, raw)
			for _, key := range slices.Sorted(maps.Keys(form)) {
				parts = append(parts, dict{"name": key, "value": form[key]})
			}
		}
		for _, item := range data {
			v := m(item)
			part := dict{"name": c.text(at, str(v["key"]))}
			if str(v["type"]) == "file" {
				part["file"] = c.ref(at, strs(v["file"]))
			} else {
				part["value"] = c.text(at, str(v["value"]))
			}
			if part["name"] != "" {
				parts = append(parts, part)
			}
		}
		out["multipart"] = parts
	case "x-www-form-urlencoded":
		form := dict{}
		if data == nil {
			form = c.pairs(at, raw)
		}
		for _, item := range data {
			v := m(item)
			form[str(v["key"])] = c.text(at, str(v["value"]))
		}
		out["form"] = form
	case "binary":
		if len(data) > 0 && len(strs(m(data[0])["file"])) > 0 {
			out["body_file"] = c.ref(at, strs(m(data[0])["file"]))
		} else {
			c.report(at, LevelTodo, "请求体要用一个文件，但原流程没有选")
		}
	}
	if len(headers) > 0 {
		out["headers"] = headers
	}
	if len(query) > 0 {
		out["query"] = query
	}
	// Dify 只在设了重试或失败处理时才把 4xx / 5xx 当失败。
	if str(d["error_strategy"]) == "" && !b(m(d["retry_config"])["retry_enabled"]) {
		out["allow_error_status"] = true
	}
	return out
}

func (c *converter) deep(at string, v any) any {
	switch v := v.(type) {
	case string:
		return c.text(at, v)
	case dict:
		out := dict{}
		for k, item := range v {
			out[k] = c.deep(at, item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = c.deep(at, item)
		}
		return out
	}
	return v
}

func (c *converter) listKey(at, key string) string {
	switch key {
	case "", "name", "size":
		return key
	case "mime_type":
		return "mime"
	}
	c.report(at, LevelTodo, "按文件的 %s 筛选或排序没有对应", key)
	return key
}

func (c *converter) listOperator(at string, d dict) (string, any) {
	f, o, e := m(d["filter_by"]), m(d["order_by"]), m(d["extract_by"])
	files := func(key string) bool {
		return !slices.Contains([]string{"", "name", "size", "mime_type"}, key)
	}
	custom := b(o["enabled"]) && files(str(o["key"])) || b(e["enabled"])
	for _, item := range list(f["conditions"]) {
		custom = custom || b(f["enabled"]) && (files(str(m(item)["key"])) || str(d["var_type"]) == "array[file]")
	}
	if custom {
		return c.listCode(at, d)
	}
	return workflow.TypeList, c.plainList(at, d)
}

// listCode 处理列表节点做不到的：按文件类型等属性筛选、取第几项。输出字段与列表节点相同。
func (c *converter) listCode(at string, d dict) (string, any) {
	f, o, e, l := m(d["filter_by"]), m(d["order_by"]), m(d["extract_by"]), m(d["limit"])
	inputs := dict{"files": c.ref(at, strs(d["variable"])), "file": strings.HasSuffix(str(d["var_type"]), "[file]"), "conditions": []any{}, "sort": nil, "limit": 0, "serial": nil}
	if b(f["enabled"]) {
		inputs["conditions"] = c.fileConditions(at, list(f["conditions"]))
	}
	if b(o["enabled"]) {
		inputs["sort"] = dict{"key": str(o["key"]), "desc": str(o["value"]) == "desc"}
	}
	if b(l["enabled"]) {
		inputs["limit"] = int(num(l["size"]))
	}
	if b(e["enabled"]) {
		inputs["serial"] = c.text(at, str(e["serial"]))
	}
	return workflow.TypeCode, dict{"language": workflow.LangJavaScript, "inputs": inputs, "source": fileProps + `const pick = (v, key) => inputs.file ? prop(v, key) : v
let items = files.filter(v => inputs.conditions.every(c => test(pick(v, c.key), c.op, dot(c))))
if (inputs.sort) { const { key, desc } = inputs.sort; items.sort((a, b) => { a = pick(a, key); b = pick(b, key); return (a < b ? -1 : a > b ? 1 : 0) * (desc ? -1 : 1) }) }
if (inputs.serial !== null) {
  const n = Number(inputs.serial)
  if (!(n >= 1 && n <= items.length)) throw new Error('没有第 ' + inputs.serial + ' 项，一共 ' + items.length + ' 项')
  items = [items[n - 1]]
}
const count = items.length
if (inputs.limit > 0) items = items.slice(0, inputs.limit)
return { items, count, first: items[0] ?? null, last: items[items.length - 1] ?? null }`}
}

func (c *converter) plainList(at string, d dict) dict {
	out := dict{"items": c.ref(at, strs(d["variable"]))}
	if f := m(d["filter_by"]); b(f["enabled"]) {
		conditions := []any{}
		for _, item := range list(f["conditions"]) {
			cond, _ := c.condition(at, m(item), "")
			delete(cond, "left")
			if key := c.listKey(at, str(m(item)["key"])); key != "" {
				cond["key"] = key
			}
			conditions = append(conditions, cond)
		}
		if len(conditions) > 0 {
			out["filter"] = dict{"match": "all", "conditions": conditions}
		}
	}
	if o := m(d["order_by"]); b(o["enabled"]) {
		out["sort"] = dict{"key": c.listKey(at, str(o["key"])), "order": first(str(o["value"]), "asc")}
	}
	if l := m(d["limit"]); b(l["enabled"]) && num(l["size"]) > 0 {
		out["limit"] = int(num(l["size"]))
	}

	return out
}

func (c *converter) knowledge(at string, d dict) dict {
	ids := []int64{}
	for _, id := range strs(d["dataset_ids"]) {
		c.res.Datasets = append(c.res.Datasets, id)
		if kb := c.opts.Datasets[id]; kb > 0 {
			ids = append(ids, kb)
		} else {
			c.report(at, LevelTodo, "知识库 %s 还没有对应；不选的话会查运行者能读的全部知识库", id)
		}
	}
	out := dict{"query": c.ref(at, strs(d["query_variable_selector"]))}
	if len(ids) > 0 {
		out["kb_ids"] = ids
	}
	if k := int(num(m(d["multiple_retrieval_config"])["top_k"])); k > 0 {
		out["limit"] = min(k, 20)
	}
	if mode := str(d["metadata_filtering_mode"]); mode != "" && mode != "disabled" {
		c.report(at, LevelTodo, "没有导入元数据过滤条件")
	}
	c.report(at, LevelNote, "向量检索改成关键词检索；问题不含原文关键词时，建议换成「知识库研究」节点，由模型自己检索和阅读")
	return out
}

var outputSlot = regexp.MustCompile(`\{\{#\$output\.([^#{}]+)#\}\}`)

func (c *converter) human(at string, d dict) dict {
	fields, actions := []any{}, []any{}
	for _, item := range list(d["inputs"]) {
		v := m(item)
		f := dict{"name": str(v["output_variable_name"]), "required": true}
		switch str(v["type"]) {
		case "select":
			f["type"], f["options"] = "select", strs(m(v["option_source"])["value"])
			if str(m(v["option_source"])["type"]) == "variable" {
				c.report(at, LevelTodo, "选项 %s 来自变量，要改成固定选项", f["name"])
			}
		case "file":
			f["type"] = "file"
		case "file-list":
			f["type"] = "files"
		default:
			f["type"] = "paragraph"
			if def := m(v["default"]); str(def["type"]) == "constant" && str(def["value"]) != "" {
				f["default"] = str(def["value"])
			} else if str(def["type"]) == "variable" {
				c.report(at, LevelNote, "输入 %s 的默认值来自变量，没有导入", f["name"])
			}
		}
		fields = append(fields, f)
	}
	for _, item := range list(d["user_actions"]) {
		actions = append(actions, dict{"id": str(m(item)["id"]), "label": first(str(m(item)["title"]), str(m(item)["id"]))})
	}
	hours := int(num(d["timeout"]))
	if hours == 0 {
		hours = 36
	}
	if str(d["timeout_unit"]) == "day" {
		hours *= 24
	}
	out := dict{"title": first(str(d["title"]), "等待处理"), "actions": actions, "expires_hours": min(hours, 24*90)}
	if body := c.text(at, outputSlot.ReplaceAllString(str(d["form_content"]), "（$1）")); body != "" {
		out["body"] = body
	}
	if len(fields) > 0 {
		out["fields"] = fields
	}
	c.report(at, LevelTodo, "处理人要重新指定（不指定就由运行者本人处理）；待办在「待我处理」里，不发邮件")
	return out
}

func (c *converter) tool(at string, d dict) (string, any) {
	provider, name := first(str(d["provider_id"]), str(d["provider_name"])), str(d["tool_name"])
	if strings.HasSuffix(provider, "time") && name == "current_time" {
		c.report(at, LevelNote, "获取当前时间改用 sys.time，是运行开始的时间")
		return workflow.TypeTemplate, dict{"template": "{{sys.time}}"}
	}
	args := dict{}
	for key, v := range m(d["tool_configurations"]) {
		if s := m(v); s != nil && s["type"] != nil {
			v = c.value(at, s)
		} else if s, ok := v.(string); ok {
			v = c.text(at, s)
		}
		if v != nil && v != "" {
			args[key] = v
		}
	}
	for key, v := range m(d["tool_parameters"]) {
		if v = c.value(at, m(v)); v != nil && v != "" {
			args[key] = v
		}
	}
	source := provider + "/" + name
	if c.opts.Tools[source] == "" && str(d["provider_type"]) != "workflow" && str(d["provider_type"]) != "mcp" && str(d["provider_type"]) != "api" {
		if typ, config, ok := c.plugin(at, provider, name, args); ok {
			return typ, config
		}
	}
	c.res.Tools = append(c.res.Tools, source)
	if id := subWorkflow(c.opts.Tools[source]); id > 0 {
		return workflow.TypeWorkflow, dict{"workflow_id": id, "inputs": args}
	}
	connection, tool, ok := strings.Cut(c.opts.Tools[source], "/")
	if !ok {
		connection, tool = "todo", first(name, "tool")
		what := "插件工具"
		switch str(d["provider_type"]) {
		case "workflow":
			c.report(at, LevelTodo, "调用了另一个工作流 %s：先把它导入并发布，再在这里换成「工作流」节点；或导入时直接选好对应的工作流", source)
			return workflow.TypeTool, dict{"connection": connection, "tool": tool, "args": args}
		case "api":
			what = "自定义 API 工具（可以把它的 OpenAPI 文档接成企业连接）"
		case "mcp":
			what = "MCP 工具（可以把同一个 MCP 地址接成企业连接）"
		}
		c.report(at, LevelTodo, "%s %s 要对应到一个企业连接", what, source)
	}
	return workflow.TypeTool, dict{"connection": connection, "tool": tool, "args": args}
}

// ---- 赋值与循环 ----

func zero(typ string) any {
	switch {
	case strings.HasPrefix(typ, "array"):
		return []any{}
	case typ == "number", typ == "integer", typ == "float":
		return 0
	case typ == "boolean":
		return false
	case typ == "object":
		return dict{}
	}
	return ""
}

const assignSource = `const v = {}
for (const [target, op, key] of ops) {
  const now = target in v ? v[target] : inputs['now_' + target]
  const x = inputs[key]
  v[target] = op === 'append' ? [...(now ?? []), x]
    : op === 'extend' ? [...(now ?? []), ...(x ?? [])]
    : op === 'remove-first' ? (now ?? []).slice(1)
    : op === 'remove-last' ? (now ?? []).slice(0, -1)
    : op === '+=' ? (typeof now === 'string' ? now + String(x) : Number(now) + Number(x))
    : op === '-=' ? now - x
    : op === '*=' ? now * x
    : op === '/=' ? now / x
    : x
}
return v`

// assigner 转换变量赋值。会话变量用 assign 节点改；循环变量没有可变状态，改成新值从节点输出往下传。
func (c *converter) assigner(g *graph, n *dnode) (string, string, error) {
	c.before = nil
	id, at := c.ids[n.id], n.id
	items := list(n.data["items"])
	if len(items) == 0 {
		op := first(str(n.data["write_mode"]), "over-write")
		items = []any{dict{"variable_selector": n.data["assigned_variable_selector"], "operation": op, "input_type": "variable", "value": n.data["input_variable_selector"]}}
	}
	values, inputs, ops := dict{}, dict{}, []any{}
	var convs, loops []string
	simple := true
	var sc *scope
	for i, item := range items {
		v := m(item)
		sel := strs(v["variable_selector"])
		if len(sel) < 2 {
			c.report(at, LevelTodo, "有一项没有选要改的变量")
			continue
		}
		name, op := sel[1], str(v["operation"])
		typ := c.conv[name]
		if sel[0] == "conversation" {
			convs = append(convs, name)
		} else {
			for _, s := range c.scopes {
				if s.id == sel[0] {
					sc = s
				}
			}
			if sc == nil || !sc.labels[name] {
				c.report(at, LevelTodo, "不能修改变量 %s", strings.Join(sel, "."))
				continue
			}
			for _, lv := range list(c.nodes[sel[0]].data["loop_variables"]) {
				if str(m(lv)["label"]) == name {
					typ = str(m(lv)["var_type"])
				}
			}
			loops = append(loops, name)
		}
		value := v["value"]
		if sel := strs(value); str(v["input_type"]) != "constant" && len(sel) > 1 {
			value = c.ref(at, sel)
		} else if s, ok := value.(string); ok {
			value = c.text(at, s)
			if typ == "number" {
				value = number(value)
			} else if typ != "string" && typ != "" {
				var parsed any
				if json.Unmarshal([]byte(s), &parsed) == nil {
					value = parsed
				}
			}
		}
		switch op {
		case "clear":
			op, value = "set", zero(typ)
		case "over-write", "set":
			op = "set"
		default:
			simple = false
		}
		if _, twice := values[name]; twice {
			simple = false
		}
		values[name] = value
		key := fmt.Sprintf("v%d", i)
		ops = append(ops, []any{name, op, key})
		inputs[key] = value
		inputs["now_"+name] = c.ref(at, sel)
	}
	if len(ops) == 0 {
		g.add(id, workflow.TypeTemplate, dict{"template": "未导入"})
		c.place(id, n, str(n.data["title"]), 0)
		return id, id, nil
	}
	source := id // 新值从哪个节点读
	if !simple {
		if len(convs) > 0 {
			source = c.fresh(id + "_calc")
		}
		config := dict{"language": workflow.LangJavaScript, "source": "const ops = " + string(raws(ops)) + "\n" + assignSource, "inputs": inputs}
		if source == id {
			head := c.flush(g, n, id)
			g.add(id, workflow.TypeCode, config)
			c.place(id, n, str(n.data["title"]), 0)
			c.assigned(sc, n, loops, id)
			return head, id, nil
		}
		c.helper(source, workflow.TypeCode, config)
		for name := range values {
			values[name] = "{{" + source + "." + name + "}}"
		}
	} else if len(loops) > 0 {
		groups := dict{}
		for _, name := range loops {
			groups[name] = []any{values[name]}
		}
		if len(convs) == 0 {
			head := c.flush(g, n, id)
			g.add(id, workflow.TypeAggregate, dict{"groups": groups})
			c.place(id, n, str(n.data["title"]), 0)
			c.assigned(sc, n, loops, id)
			return head, id, nil
		}
		source = c.fresh(id + "_calc")
		c.helper(source, workflow.TypeAggregate, dict{"groups": groups})
	}
	set := dict{}
	for _, name := range convs {
		set[name] = values[name]
	}
	head := c.flush(g, n, id)
	g.add(id, workflow.TypeAssign, dict{"set": set})
	c.place(id, n, str(n.data["title"]), 0)
	c.assigned(sc, n, loops, source)
	return head, id, nil
}

type assignment struct{ dify, node string }

func (c *converter) assigned(sc *scope, n *dnode, names []string, source string) {
	for _, name := range names {
		sc.assigned[name] = append(sc.assigned[name], assignment{n.id, source})
	}
}

// loopRef 引用循环变量现在的值：上游改过就用改过的；改它的节点可能被跳过时，取最近一个真正执行了的。
func (c *converter) loopRef(sc *scope, at string, rest []string) string {
	sources := []any{}
	for _, a := range slices.Backward(sc.assigned[rest[0]]) {
		if at != "" && !sc.upstream[at][a.dify] {
			continue
		}
		ref := join(a.node, rest[:1])
		if len(sources) == 0 && sc.always(a.dify, at) {
			return join(a.node, rest)
		}
		sources = append(sources, ref)
	}
	if len(sources) == 0 {
		return join("loop", rest)
	}
	helper := c.fresh("now_" + strings.ToLower(badID.ReplaceAllString(rest[0], "_")))
	c.helper(helper, workflow.TypeAggregate, dict{"groups": dict{rest[0]: append(sources, join("loop", rest[:1]))}})
	return join(helper, rest)
}

// always 判断走到 at 之前是否一定执行过 via；at 为空表示循环体结束。
func (sc *scope) always(via, at string) bool {
	seen, stack := map[string]bool{via: true}, []string{sc.start}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		if id == at {
			return false
		}
		exits := map[string]bool{}
		for _, e := range sc.edges {
			if e.from == id {
				stack = append(stack, e.to)
				exits[e.handle] = true
			}
		}
		// 分支节点有没接的出口时，也会从那里直接结束。
		if at == "" && (len(exits) == 0 || len(exits) < sc.exits[id]) {
			return false
		}
	}
	return true
}

func (c *converter) bodyOf(n *dnode, all []dedge) (*graph, error) {
	before := c.before
	g, err := c.graph(n.id, all, nil)
	c.before = before
	return g, err
}

func (c *converter) iteration(g *graph, n *dnode, all []dedge) (string, string, error) {
	id, d := c.ids[n.id], n.data
	config := dict{"items": c.ref(n.id, strs(d["iterator_selector"])), "output": "output"}
	inner, err := c.bodyOf(n, all)
	if err != nil {
		return "", "", err
	}
	config["body"] = dict{"nodes": inner.nodes, "edges": inner.edges}
	if b(d["is_parallel"]) {
		config["parallel"] = min(max(int(num(d["parallel_nums"])), 1), 10)
	}
	switch str(d["error_handle_mode"]) {
	case "continue-on-error":
		config["on_item_error"] = "null"
	case "remove-abnormal-output":
		config["on_item_error"] = "skip"
	}
	if f, ok := d["flatten_output"].(bool); !ok || f {
		config["flatten"] = true
	}
	head := c.flush(g, n, id)
	node := g.add(id, workflow.TypeIterate, config)
	c.settings(node, n)
	c.place(id, n, str(d["title"]), 0)
	return head, id, nil
}

func (c *converter) loop(g *graph, n *dnode, all []dedge) (string, string, error) {
	id, d := c.ids[n.id], n.data
	vars := dict{}
	for _, item := range list(d["loop_variables"]) {
		v := m(item)
		value := v["value"]
		if str(v["value_type"]) == "variable" {
			value = c.ref(n.id, strs(value))
		} else if s, ok := value.(string); ok && str(v["var_type"]) != "string" {
			var parsed any
			if json.Unmarshal([]byte(s), &parsed) == nil {
				value = parsed
			} else {
				value = zero(str(v["var_type"]))
			}
		}
		vars[str(v["label"])] = value
	}
	// 退出条件只能看循环变量，用到的循环体内输出先带出来。
	carry, until := map[string][]string{}, []any{}
	for i, item := range list(d["break_conditions"]) {
		sel := strs(m(item)["variable_selector"])
		var left string
		switch {
		case len(sel) > 1 && sel[0] == n.id:
			left = join("loop", sel[1:])
		case len(sel) > 1 && c.nodes[sel[0]] != nil && c.nodes[sel[0]].parent == n.id:
			name := fmt.Sprintf("check_%d", i+1)
			carry[name], vars[name] = sel, nil
			left = "{{loop." + name + "}}"
		default:
			left = c.ref(n.id, sel)
		}
		cond, _ := c.condition(n.id, m(item), left)
		until = append(until, cond)
	}
	mode, stops := match(d["logical_operator"]), []string{}
	for _, k := range c.order {
		if c.nodes[k].typ == "loop-end" && c.nodes[k].parent == n.id {
			stops = append(stops, k)
		}
	}
	if len(stops) > 0 {
		vars["stop"] = nil
		if mode == "all" && len(until) > 1 {
			c.report(n.id, LevelTodo, "同时用了「退出循环」节点和多个且条件，只保留了退出节点，条件要重新设")
			until = nil
		}
		mode = "any"
		until = append(until, dict{"left": "{{loop.stop}}", "op": "not_empty"})
	}
	c.carry, c.stops = carry, stops
	inner, err := c.bodyOf(n, all)
	if err != nil {
		return "", "", err
	}
	limit := int(num(d["loop_count"]))
	if limit > 100 {
		c.report(n.id, LevelTodo, "循环最多 100 次，已从 %d 改成 100", limit)
	}
	config := dict{"vars": vars, "max": min(max(limit, 1), 100), "body": dict{"nodes": inner.nodes, "edges": inner.edges}}
	if len(until) > 0 {
		config["until"] = dict{"match": mode, "conditions": until}
	}
	head := c.flush(g, n, id)
	node := g.add(id, workflow.TypeLoop, config)
	c.settings(node, n)
	c.place(id, n, str(d["title"]), 0)
	return head, id, nil
}

// bodyOutputs 是循环体结束时要交回的值。
func (c *converter) bodyOutputs(sc *scope) dict {
	owner := c.nodes[sc.id]
	if sc.kind == "iteration" {
		return dict{"output": c.ref("", strs(owner.data["output_selector"]))}
	}
	out := dict{}
	for name := range sc.labels {
		if len(sc.assigned[name]) > 0 {
			out[name] = c.loopRef(sc, "", []string{name})
		}
	}
	for name, sel := range sc.carry {
		out[name] = c.ref("", sel)
	}
	stop := ""
	for _, id := range sc.stops {
		stop += "{{" + c.ids[id] + ".text}}"
	}
	if stop != "" {
		out["stop"] = stop
	}
	return out
}

// ---- 没有画布的老应用 ----

// simpleApp 把聊天助手、文本生成和 Agent 应用转成等价的小流程。
func (c *converter) simpleApp(mode string, conf dict) (*graph, dict, error) {
	fields := []any{}
	for _, item := range list(conf["user_input_form"]) {
		for typ, v := range m(item) {
			f := maps.Clone(m(v))
			if f == nil {
				continue
			}
			f["type"] = first(str(f["type"]), typ)
			fields = append(fields, c.startField("", f))
		}
	}
	names := map[string]bool{}
	for _, f := range fields {
		names[str(f.(dict)["name"])] = true
	}
	start := dict{"fields": fields}
	c.features(conf)
	c.followUp(start, conf)
	c.res.Total = 1
	at := ""
	system := c.formText("", str(conf["pre_prompt"]), names)
	config := dict{"model": c.model(at, conf)}
	g := &graph{nodes: []workflow.Node{{ID: "start", Type: workflow.TypeStart}}}
	tail := "start"
	chain := func(id, typ string, config any) {
		g.add(id, typ, config)
		g.edges = append(g.edges, workflow.Edge{From: tail, To: id})
		tail = id
		c.layout[id] = dict{"x": 300 * len(g.nodes), "y": 0}
	}
	datasets := []any{}
	for _, item := range list(m(m(conf["dataset_configs"])["datasets"])["datasets"]) {
		if id := str(m(m(item)["dataset"])["id"]); id != "" {
			datasets = append(datasets, id)
		}
	}
	query := "{{sys.query}}"
	if !c.chat {
		query = ""
		if v := str(conf["dataset_query_variable"]); v != "" {
			query = "{{start." + v + "}}"
		}
	}
	if len(datasets) > 0 && query != "" {
		k := c.knowledge(at, dict{"dataset_ids": datasets})
		c.res.Items = slices.DeleteFunc(c.res.Items, func(it Item) bool { return strings.HasPrefix(it.Message, "有一处变量没有选择") })
		k["query"] = query
		chain("knowledge", workflow.TypeKnowledge, k)
		system += "\n\n参考资料：\n{{knowledge.text}}"
	}
	if c.chat {
		config["prompt"], config["memory"] = query, workflow.MaxMemory
		if strings.TrimSpace(system) != "" {
			config["system"] = system
		}
		start["opening"], start["suggestions"] = str(conf["opening_statement"]), strs(conf["suggested_questions"])
	} else {
		config["prompt"] = system
		if names["query"] && !strings.Contains(system, "{{start.query}}") {
			config["prompt"] = strings.TrimSpace(system + "\n\n{{start.query}}")
		}
	}
	params := m(m(conf["model"])["completion_params"])
	for _, key := range []string{"temperature", "top_p"} {
		if params[key] != nil {
			config[key] = params[key]
		}
	}
	if n := int(num(params["max_tokens"])); n > 0 {
		config["max_tokens"] = n
	}
	c.res.Converted = 1
	kind := workflow.TypeLLM
	if a := m(conf["agent_mode"]); len(list(a["tools"])) > 0 && (mode == "agent-chat" || b(a["enabled"])) {
		kind = workflow.TypeAssistant
		for _, key := range []string{"temperature", "top_p", "max_tokens"} {
			delete(config, key)
		}
		tools := []any{}
		for _, item := range list(a["tools"]) {
			v := m(item)
			if v["enabled"] != nil && !b(v["enabled"]) {
				continue
			}
			if t := c.agentTool(at, first(str(v["provider_id"]), str(v["provider_name"])), str(v["tool_name"])); t != nil {
				tools = append(tools, t)
			}
		}
		if len(tools) > 0 {
			config["tools"] = tools
		}
		if n := int(num(a["max_iteration"])); n > 0 {
			config["max_steps"] = min(n, 20)
		}
	}
	chain("llm", kind, config)
	outputs := dict{"text": "{{llm.text}}"}
	if c.chat {
		chain("answer", workflow.TypeAnswer, dict{"text": "{{llm.text}}"})
		outputs = dict{}
	}
	chain("end", workflow.TypeEnd, dict{"outputs": outputs})
	return g, start, nil
}

// openFence 是只有开头、等模型接着写的代码块。
var openFence = regexp.MustCompile("^```([^\\n`]*)$")
