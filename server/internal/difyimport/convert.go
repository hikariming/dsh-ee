// Package difyimport 把 Dify 导出的应用（DSL）转成这里的工作流草稿。
//
// 转换是确定的，不调用模型。转不了或行为有差别的地方都写进报告，不会悄悄丢掉：
// 认不出的节点变成一个运行时必定报错的占位节点，直到有人处理。
package difyimport

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

const MaxDSLBytes = 2 << 20

// Options 把 Dify 里的名字对到这里的资源；没有对应关系的列在结果里让人选。
type Options struct {
	Models   map[string]string `json:"models"`   // 模型名 → 这里的模型名
	Datasets map[string]int64  `json:"datasets"` // 知识库 ID → 这里的知识库 ID
	Tools    map[string]string `json:"tools"`    // provider/tool → 连接/工具，或 workflow:编号
	// Model 用在 Dify 里不是模型节点、这里要用模型实现的地方，如翻译插件。
	Model string `json:"-"`
}

// 报告里每一条的程度。
const (
	LevelNote = "note" // 已转换，行为有差别
	LevelTodo = "todo" // 要人处理，否则运行会失败或结果不对
)

type Item struct {
	Node    string `json:"node,omitempty"`
	Title   string `json:"title,omitempty"`
	Type    string `json:"type,omitempty"`
	Level   string `json:"level"`
	Message string `json:"message"`
	// Code 标出「代码要改写」这一类，改写完就不用再提。
	Code bool `json:"code,omitempty"`
}

type Trigger struct {
	Kind   string         `json:"kind"`
	Name   string         `json:"name"`
	Config map[string]any `json:"config"`
}

type Result struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Mode        string          `json:"mode"`
	DSLVersion  string          `json:"dsl_version"`
	Spec        json.RawMessage `json:"spec"`
	Layout      json.RawMessage `json:"layout"`
	Items       []Item          `json:"items"`
	Models      []string        `json:"models"`
	Datasets    []string        `json:"datasets"`
	Tools       []string        `json:"tools"`
	Triggers    []Trigger       `json:"triggers"`
	// SecretNames 是流程用到的密钥；Secrets 是文件里带着的值，只用来加密保存，不能返回给浏览器。
	SecretNames []string          `json:"secrets"`
	Secrets     map[string]string `json:"-"`
	// Outputs 是代码节点在 Dify 里声明的输出，改写时用来核对。
	Outputs   map[string][]string `json:"-"`
	Converted int                 `json:"converted"`
	Total     int                 `json:"total"`
}

type dict = map[string]any

type dnode struct {
	id, typ, parent string
	data            dict
	x, y            float64
}

type dedge struct{ from, to, handle string }

type converter struct {
	opts   Options
	res    *Result
	nodes  map[string]*dnode
	order  []string
	ids    map[string]string // Dify 节点 → 这里的 id
	used   map[string]bool
	layout dict
	env    map[string]any
	conv   map[string]string // 会话变量 → 类型
	chat   bool
	// scope 是正在转换的循环；引用循环变量时要知道它现在的值在哪个节点上。
	scopes []*scope
	// before 是正在转换的节点要先执行的辅助节点。
	before []workflow.Node
	// calls 是插件换成的 HTTP 节点，按它后面那个代码节点的 id 找。
	calls map[string]string
	// carry 和 stops 由循环节点交给它的循环体。
	carry map[string][]string
	stops []string
}

// graph 是一层图，最外层或循环体。
type graph struct {
	nodes []workflow.Node
	edges []workflow.Edge
}

type scope struct {
	id       string // Dify 循环节点
	kind     string
	labels   map[string]bool
	assigned map[string][]assignment // 循环变量 → 依次修改它的节点
	upstream map[string]map[string]bool
	carry    map[string][]string // 循环变量 → 退出条件用到的循环体内输出
	stops    []string            // 「退出循环」节点
	start    string
	edges    []dedge
	exits    map[string]int // 分支节点有几个出口
}

// Convert 转换一份 DSL。文件本身读不懂时才返回错误。
func Convert(raw []byte, opts Options) (*Result, error) {
	if len(raw) > MaxDSLBytes {
		return nil, errors.New("文件超过 2 MiB")
	}
	var root dict
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, errors.New("不是有效的 YAML：" + err.Error())
	}
	app := m(root["app"])
	// 早期版本导出的文件没有 kind 和 version。
	if kind := str(root["kind"]); app == nil || kind != "app" && (kind != "" || m(root["workflow"]) == nil && m(root["model_config"]) == nil) {
		return nil, errors.New("不是 Dify 导出的应用")
	}
	c := &converter{opts: opts, res: &Result{Name: str(app["name"]), Description: str(app["description"]), DSLVersion: str(root["version"]), Mode: "workflow",
		Items: []Item{}, Models: []string{}, Datasets: []string{}, Tools: []string{}, Triggers: []Trigger{}, SecretNames: []string{}, Secrets: map[string]string{}, Outputs: map[string][]string{}},
		nodes: map[string]*dnode{}, ids: map[string]string{}, used: map[string]bool{"iter": true, "loop": true, "secret": true, "sys": true, "conv": true, "start": true, "end": true, "env": true},
		layout: dict{}, env: dict{}, conv: map[string]string{}, calls: map[string]string{}}
	if c.res.Name == "" {
		c.res.Name = "导入的工作流"
	}
	mode := str(app["mode"])
	c.chat = mode == "advanced-chat" || mode == "chat" || mode == "agent-chat" || mode == "agent"
	if c.chat {
		c.res.Mode = "chat"
	}
	flow := m(root["workflow"])
	var g *graph
	var start dict
	var err error
	switch {
	case flow != nil && m(flow["graph"]) != nil:
		g, start, err = c.workflow(flow)
	case m(root["model_config"]) != nil && slices.Contains([]string{"chat", "agent-chat", "completion"}, mode):
		g, start, err = c.simpleApp(mode, m(root["model_config"]))
	case mode == "agent" && m(root["agent_packages"]) != nil:
		g, start, err = c.agentApp(m(m(root["agent_packages"])[str(m(root["agent"])["package_ref"])]))
	default:
		return nil, fmt.Errorf("暂不支持导入 %q 类型的应用", mode)
	}
	if err != nil {
		return nil, err
	}
	g.nodes[0].Config = raws(start)
	spec := workflow.Spec{Version: 1, Nodes: g.nodes, Edges: g.edges}
	if c.res.Spec, err = json.Marshal(spec); err != nil {
		return nil, err
	}
	if len(c.layout) > 0 {
		c.res.Layout = raws(c.layout)
	} else {
		c.res.Layout = json.RawMessage(`{}`)
	}
	for _, list := range []*[]string{&c.res.Models, &c.res.Datasets, &c.res.Tools, &c.res.SecretNames} {
		slices.Sort(*list)
		*list = slices.Compact(*list)
	}
	return c.res, nil
}

func (c *converter) report(id, level, format string, args ...any) {
	it := Item{Level: level, Message: fmt.Sprintf(format, args...)}
	if n := c.nodes[id]; n != nil {
		it.Node, it.Title, it.Type = c.ids[id], str(n.data["title"]), n.typ
	}
	c.res.Items = append(c.res.Items, it)
}

// ---- 图 ----

func (c *converter) workflow(flow dict) (*graph, dict, error) {
	g := m(flow["graph"])
	for _, item := range list(g["nodes"]) {
		n := m(item)
		data := m(n["data"])
		d := &dnode{id: str(n["id"]), typ: str(data["type"]), data: data, parent: first(str(n["parentId"]), str(data["iteration_id"]), str(data["loop_id"]))}
		if d.id == "" || d.typ == "" { // 便签
			continue
		}
		if c.nodes[d.id] != nil {
			return nil, nil, fmt.Errorf("节点 id %q 重复", d.id)
		}
		p := m(n["position"])
		d.x, d.y = num(p["x"]), num(p["y"])
		c.nodes[d.id] = d
		c.order = append(c.order, d.id)
	}
	edges := []dedge{}
	for _, item := range list(g["edges"]) {
		e := m(item)
		d := dedge{str(e["source"]), str(e["target"]), first(str(e["sourceHandle"]), "source")}
		if c.nodes[d.from] != nil && c.nodes[d.to] != nil && !slices.Contains(edges, d) {
			edges = append(edges, d)
		}
	}
	// 老版本的循环体没有单独的起点，只在容器上写了从哪个节点开始。
	for _, id := range slices.Clone(c.order) {
		n := c.nodes[id]
		begin := c.nodes[str(n.data["start_node_id"])]
		if (n.typ == "iteration" || n.typ == "loop") && begin != nil && !isBodyStart(begin.typ) {
			s := &dnode{id: id + "__start", typ: n.typ + "-start", parent: id, data: dict{}, x: n.x, y: n.y}
			c.nodes[s.id] = s
			c.order = append(c.order, s.id)
			edges = append(edges, dedge{s.id, begin.id, "source"})
		}
	}
	c.variables(flow)
	for _, id := range c.order {
		c.name(c.nodes[id])
	}
	start, triggers := c.entries()
	feature := m(flow["features"])
	c.features(feature)
	c.followUp(start, feature)
	if c.chat {
		start["opening"], start["suggestions"] = c.text("", str(feature["opening_statement"])), strs(feature["suggested_questions"])
		if len(c.convFields(flow)) > 0 {
			start["conversation"] = c.convFields(flow)
		}
	}
	out, err := c.graph("", edges, triggers)
	if err != nil {
		return nil, nil, err
	}
	return out, start, nil
}

var badID = regexp.MustCompile(`[^A-Za-z0-9]+`)

// name 给节点取能看懂的 id：标题是英文就用标题，否则用类型加序号。
func (c *converter) name(n *dnode) {
	if slices.Contains(entryTypes, n.typ) {
		c.ids[n.id] = "start"
		return
	}
	title := str(n.data["title"])
	base := strings.ToLower(strings.Trim(badID.ReplaceAllString(title, "_"), "_"))
	ascii := !strings.ContainsFunc(title, func(r rune) bool { return r > 127 })
	if !ascii || base == "" || base[0] < 'a' || base[0] > 'z' {
		base = strings.ReplaceAll(n.typ, "-", "_")
	}
	if len(base) > 40 {
		base = base[:40]
	}
	c.ids[n.id] = c.fresh(base)
	if parent := c.nodes[n.parent]; parent == nil || n.typ != parent.typ+"-start" {
		c.res.Total++
	}
}

func (c *converter) fresh(base string) string {
	id := base
	for i := 2; c.used[id]; i++ {
		id = fmt.Sprintf("%s_%d", base, i)
	}
	c.used[id] = true
	return id
}

func (c *converter) place(id string, n *dnode, title string, dy float64) {
	c.layout[id] = dict{"x": n.x, "y": n.y + dy, "title": title}
}

var entryTypes = []string{"start", "trigger-webhook", "trigger-schedule", "trigger-plugin"}

func isBodyStart(typ string) bool { return typ == "iteration-start" || typ == "loop-start" }

// graph 转换 owner 里面的一层；owner 为空时是最外层。
func (c *converter) graph(owner string, all []dedge, entries []string) (*graph, error) {
	members, inner := map[string]bool{}, []dedge{}
	for _, id := range c.order {
		if c.nodes[id].parent == owner {
			members[id] = true
		}
	}
	next, in := map[string][]string{}, map[string]int{}
	for _, e := range all {
		if members[e.from] && members[e.to] {
			inner = append(inner, e)
			next[e.from] = append(next[e.from], e.to)
		}
	}
	if owner != "" {
		for id := range members {
			if isBodyStart(c.nodes[id].typ) {
				entries = append(entries, id)
			}
		}
	}
	if len(entries) == 0 {
		return nil, errors.New("流程里没有开始节点")
	}
	// 只转换从开始节点走得到的部分。
	reach := map[string]bool{}
	for stack := slices.Clone(entries); len(stack) > 0; {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !reach[id] {
			reach[id] = true
			stack = append(stack, next[id]...)
		}
	}
	for _, id := range c.order {
		if members[id] && !reach[id] {
			c.report(id, LevelNote, "从开始节点走不到，没有导入")
		}
	}
	inner = slices.DeleteFunc(inner, func(e dedge) bool { return !reach[e.from] || !reach[e.to] })
	for _, e := range inner {
		in[e.to]++
	}
	upstream, sorted := map[string]map[string]bool{}, []string{}
	queue := []string{}
	for _, id := range c.order {
		if reach[id] {
			upstream[id] = map[string]bool{}
			if in[id] == 0 {
				queue = append(queue, id)
			}
		}
	}
	for ; len(queue) > 0; queue = queue[1:] {
		id := queue[0]
		sorted = append(sorted, id)
		for _, e := range inner {
			if e.from != id {
				continue
			}
			upstream[e.to][id] = true
			maps.Copy(upstream[e.to], upstream[id])
			if in[e.to]--; in[e.to] == 0 {
				queue = append(queue, e.to)
			}
		}
	}
	if len(sorted) != len(reach) {
		return nil, errors.New("流程里有环")
	}

	startID, endID := "start", "end"
	if owner != "" {
		startID, endID = c.fresh(c.ids[owner]+"_start"), c.fresh(c.ids[owner]+"_end")
	}
	g := &graph{nodes: []workflow.Node{{ID: startID, Type: workflow.TypeStart}}}
	// 每个 Dify 节点可能变成一小段：入口和出口分别记下来，再按原来的连线接起来。
	heads, tails := map[string]string{}, map[string]string{}
	for _, id := range entries {
		heads[id], tails[id] = startID, startID
	}
	root := startID
	if owner == "" {
		root = c.prelude(g, startID)
		for _, id := range entries {
			tails[id] = root
		}
		if len(entries) > 1 {
			root = c.fresh("entry")
			cases := []any{}
			for _, id := range entries {
				cases = append(cases, dict{"id": c.entryName(id), "match": "all", "conditions": []any{dict{"left": "{{start.entry}}", "op": "eq", "right": c.entryName(id)}}})
				tails[id] = root
			}
			g.add(root, workflow.TypeSwitch, dict{"cases": cases})
			g.edges = append(g.edges, workflow.Edge{From: tailOf(g, startID, root), To: root})
		}
	}
	var sc *scope
	if owner != "" {
		sc = &scope{id: owner, kind: c.nodes[owner].typ, labels: map[string]bool{}, assigned: map[string][]assignment{}, upstream: upstream, carry: c.carry, stops: c.stops, start: entries[0], edges: inner, exits: map[string]int{}}
		c.carry, c.stops = nil, nil
		for id := range reach {
			sc.exits[id] = exitCount(c.nodes[id])
		}
		for _, v := range list(c.nodes[owner].data["loop_variables"]) {
			sc.labels[str(m(v)["label"])] = true
		}
		c.scopes = append(c.scopes, sc)
		defer func() { c.scopes = c.scopes[:len(c.scopes)-1] }()
	}
	ends := []string{}
	count := 0
	for _, id := range sorted {
		if c.nodes[id].typ == "end" {
			count++
		}
	}
	several := count > 1
	for _, id := range sorted {
		n := c.nodes[id]
		if slices.Contains(entries, id) {
			continue
		}
		if n.typ == "end" {
			ends = append(ends, id)
			c.res.Converted++
			if several {
				groups := dict{}
				for name, v := range c.endValues(id) {
					groups[name] = []any{v}
				}
				typ, config := workflow.TypeAggregate, dict{"groups": groups}
				if len(groups) == 0 {
					typ, config = workflow.TypeTemplate, dict{"template": "结束"}
				}
				g.add(c.ids[id], typ, config)
				c.place(c.ids[id], n, str(n.data["title"]), 0)
				heads[id], tails[id] = c.ids[id], c.ids[id]
			}
			continue
		}
		before := len(c.res.Items)
		head, tail, err := c.node(g, n, all)
		if err != nil {
			return nil, fmt.Errorf("节点 %s：%w", first(str(n.data["title"]), id), err)
		}
		heads[id], tails[id] = head, tail
		if !slices.ContainsFunc(c.res.Items[before:], func(it Item) bool { return it.Level == LevelTodo }) {
			c.res.Converted++
		}
	}

	// 连线。没有接下去的出口都接到 end，和 Dify「走到头就结束」一致。
	wired := map[string]map[string]bool{}
	link := func(from, to, when string) {
		e := workflow.Edge{From: from, To: to, When: when}
		if from != to && !slices.Contains(g.edges, e) {
			g.edges = append(g.edges, e)
		}
		if wired[from] == nil {
			wired[from] = map[string]bool{}
		}
		wired[from][when] = true
	}
	tailEnd := endID
	outputs, merge := dict{}, dict{}
	if sc != nil {
		outputs = c.bodyOutputs(sc)
		tailEnd = c.flush(g, nil, endID)
	}
	if owner == "" {
		outputs, merge = c.endOutputs(ends)
		if len(merge) > 0 {
			tailEnd = c.fresh("outputs")
			g.add(tailEnd, workflow.TypeAggregate, dict{"groups": merge})
			for name := range merge {
				outputs[name] = "{{" + tailEnd + "." + name + "}}"
			}
		}
	}
	for _, e := range inner {
		to := heads[e.to]
		if c.nodes[e.to].typ == "end" && !several {
			to = tailEnd
		}
		if slices.Contains(entries, e.from) && len(entries) > 1 {
			link(tails[e.from], to, c.entryName(e.from))
			continue
		}
		link(tails[e.from], to, c.handle(g, tails[e.from], c.nodes[e.from], e.handle))
	}
	for _, n := range slices.Clone(g.nodes) {
		exits := exitsOf(&n)
		if exits == nil {
			if !slices.ContainsFunc(g.edges, func(e workflow.Edge) bool { return e.From == n.ID }) && n.ID != tailEnd {
				link(n.ID, tailEnd, "")
			}
			continue
		}
		for _, exit := range exits {
			if !slices.ContainsFunc(g.edges, func(e workflow.Edge) bool { return e.From == n.ID && e.When == exit }) {
				link(n.ID, tailEnd, exit)
			}
		}
	}
	if owner == "" && tailEnd != endID {
		link(tailEnd, endID, "")
	}
	g.add(endID, workflow.TypeEnd, dict{"outputs": outputs})
	if len(ends) == 1 {
		c.place(endID, c.nodes[ends[0]], "结束", 0)
	}
	return g, nil
}

// exitCount 是分支节点的出口数；不分支时是 0。
func exitCount(n *dnode) int {
	switch n.typ {
	case "if-else":
		return max(len(list(n.data["cases"])), 1) + 1
	case "question-classifier":
		return len(list(n.data["classes"]))
	case "human-input":
		return len(list(n.data["user_actions"])) + 1
	}
	if str(n.data["error_strategy"]) == "fail-branch" {
		return 2
	}
	return 0
}

// tailOf 是 start 之后、id 之前的最后一个节点（可能插了环境变量节点）。
func tailOf(g *graph, start, id string) string {
	for i := len(g.nodes) - 2; i > 0; i-- {
		if g.nodes[i+1].ID == id {
			return g.nodes[i].ID
		}
	}
	return start
}

func (g *graph) add(id, typ string, config any) *workflow.Node {
	g.nodes = append(g.nodes, workflow.Node{ID: id, Type: typ, Config: raws(config)})
	return &g.nodes[len(g.nodes)-1]
}

func (g *graph) node(id string) *workflow.Node {
	for i := range g.nodes {
		if g.nodes[i].ID == id {
			return &g.nodes[i]
		}
	}
	return nil
}

// exitsOf 是节点的出口；nil 表示不分支。
func exitsOf(n *workflow.Node) []string {
	var c struct {
		Cases   []struct{ ID string }
		Classes []struct{ ID string }
		Actions []struct{ ID string }
		Expires int `json:"expires_hours"`
	}
	_ = json.Unmarshal(n.Config, &c)
	var out []string
	switch n.Type {
	case workflow.TypeIf:
		return []string{"true", "false"}
	case workflow.TypeSwitch:
		for _, item := range c.Cases {
			out = append(out, item.ID)
		}
		return append(out, "else")
	case workflow.TypeClassify:
		for _, item := range c.Classes {
			out = append(out, item.ID)
		}
		return out
	case workflow.TypeHuman:
		for _, item := range c.Actions {
			out = append(out, item.ID)
		}
		if c.Expires > 0 {
			out = append(out, workflow.HumanTimeout)
		}
		return out
	}
	if n.OnError == workflow.OnErrorBranch {
		return []string{"success", "error"}
	}
	return nil
}

func (c *converter) handle(g *graph, tail string, n *dnode, handle string) string {
	t := g.node(tail)
	exits := exitsOf(t)
	if exits == nil {
		return ""
	}
	switch handle {
	case "success-branch", "source":
		return "success"
	case "fail-branch":
		return "error"
	case "__timeout":
		return workflow.HumanTimeout
	case "false":
		if t.Type == workflow.TypeSwitch {
			return "else"
		}
		return "false"
	}
	if t.Type == workflow.TypeIf {
		return "true"
	}
	return handle
}

// prelude 在 start 后面放好环境变量，返回后续节点该接在谁后面。
func (c *converter) prelude(g *graph, start string) string {
	if len(c.env) == 0 {
		return start
	}
	groups := dict{}
	for k, v := range c.env {
		groups[k] = []any{v}
	}
	g.add("env", workflow.TypeAggregate, dict{"groups": groups})
	c.layout["env"] = dict{"x": -240, "y": 0, "title": "环境变量"}
	g.edges = append(g.edges, workflow.Edge{From: start, To: "env"})
	return "env"
}

func (c *converter) endValues(id string) dict {
	out := dict{}
	for _, item := range list(c.nodes[id].data["outputs"]) {
		o := m(item)
		if name := str(o["variable"]); name != "" {
			out[name] = o["value"]
			if o["value_selector"] != nil {
				out[name] = c.ref(id, strs(o["value_selector"]))
			}
		}
	}
	return out
}

// endOutputs 是最后的输出。有多个结束节点时，它们各自先记下自己的值（没走到的整个是 null），
// 同名的取走到的那一个；不能直接引用原来的变量，那样没走到的分支也会有值。
func (c *converter) endOutputs(ends []string) (outputs, merge dict) {
	outputs, merge = dict{}, dict{}
	if len(ends) == 1 {
		return c.endValues(ends[0]), merge
	}
	for _, id := range ends {
		for _, item := range list(c.nodes[id].data["outputs"]) {
			name := str(m(item)["variable"])
			if name == "" {
				continue
			}
			values, _ := merge[name].([]any)
			merge[name] = append(values, join(c.ids[id], []string{name}))
		}
	}
	for name, values := range merge {
		if len(values.([]any)) == 1 {
			outputs[name] = values.([]any)[0]
			delete(merge, name)
		}
	}
	if len(ends) > 1 {
		c.report(ends[0], LevelNote, "原来有 %d 个结束节点，已合并成一个；没走到的分支的输出是 null", len(ends))
	}
	return outputs, merge
}

// ---- 变量与引用 ----

func (c *converter) variables(flow dict) {
	for _, item := range list(flow["environment_variables"]) {
		v := m(item)
		name := str(v["name"])
		if str(v["value_type"]) == "secret" {
			c.secret(name, str(v["value"]))
			continue
		}
		c.env[name] = v["value"]
	}
	for _, item := range list(flow["conversation_variables"]) {
		c.conv[str(m(item)["name"])] = str(m(item)["value_type"])
	}
	if len(c.conv) > 0 && !c.chat {
		c.report("", LevelTodo, "会话变量只能用在对话流程里")
	}
}

// secret 登记一个密钥；Dify 导出时常会清空它的值，那就要人补填。
func (c *converter) secret(name, value string) string {
	c.res.SecretNames = append(c.res.SecretNames, name)
	if value != "" && !strings.Contains(value, "[__HIDDEN__]") {
		c.res.Secrets[name] = value
	} else if _, ok := c.res.Secrets[name]; !ok {
		c.report("", LevelTodo, "密钥 %s 的值没有随文件导出，要在「密钥」里补填", name)
	}
	return "{{secret." + name + "}}"
}

func (c *converter) convFields(flow dict) []any {
	out := []any{}
	for _, item := range list(flow["conversation_variables"]) {
		v := m(item)
		typ := map[string]string{"string": "text", "number": "number", "integer": "number", "boolean": "boolean"}[str(v["value_type"])]
		if typ == "" {
			typ = "json"
		}
		if typ == "text" && len([]rune(str(v["value"]))) > 200 {
			typ = "paragraph"
		}
		out = append(out, dict{"name": str(v["name"]), "type": typ, "default": v["value"], "hint": str(v["description"])})
	}
	return out
}

var sysNames = map[string]string{"query": "query", "files": "files", "conversation_id": "conversation_id", "user_id": "user", "workflow_run_id": "run_id", "workflow_id": "workflow_id", "app_id": "workflow_id", "dialogue_count": "dialogue_count", "timestamp": "time"}

// ref 把 Dify 的变量选择器换成这里的引用；at 是引用它的节点。
func (c *converter) ref(at string, sel []string) string {
	if len(sel) < 2 {
		c.report(at, LevelTodo, "有一处变量没有选择，已留空")
		return ""
	}
	id, rest := sel[0], slices.Clone(sel[1:])
	// 早期版本把系统变量写在开始节点下面：[开始节点, sys.query]。
	if n := c.nodes[id]; n != nil && n.typ == "start" {
		if key, ok := strings.CutPrefix(strings.Join(rest, "."), "sys."); ok {
			id, rest = "sys", strings.Split(key, ".")
		}
	}
	switch id {
	case "sys":
		name, ok := sysNames[rest[0]]
		if !ok {
			c.report(at, LevelTodo, "系统变量 sys.%s 没有对应", rest[0])
			name = rest[0]
		}
		rest[0] = name
		return join("sys", rest)
	case "env":
		if slices.Contains(c.res.SecretNames, rest[0]) {
			return join("secret", rest)
		}
		return join("env", rest)
	case "conversation":
		return join("conv", rest)
	}
	n := c.nodes[id]
	if n == nil {
		c.report(at, LevelTodo, "引用了不存在的节点 %s", id)
		return join(id, rest)
	}
	for i := len(c.scopes) - 1; i >= 0; i-- {
		if sc := c.scopes[i]; sc.id == id {
			if sc.kind == "iteration" {
				return join("iter", rest)
			}
			return c.loopRef(sc, at, rest)
		}
	}
	return join(c.ids[id], c.field(at, n, rest))
}

func join(id string, rest []string) string { return "{{" + id + "." + strings.Join(rest, ".") + "}}" }

var renamed = map[string]map[string]string{
	"http-request":        {"status_code": "status"},
	"list-operator":       {"result": "items", "first_record": "first", "last_record": "last"},
	"iteration":           {"output": "items"},
	"template-transform":  {"output": "text"},
	"knowledge-retrieval": {"result": "hits"},
	"llm":                 {"structured_output": "json"},
	"human-input":         {"__action_id": "action"},
}

var unsupportedFields = map[string][]string{
	"llm":                 {"reasoning_content", "files"},
	"agent":               {"files", "json"},
	"parameter-extractor": {"__is_success", "__reason", "__usage"},
	"human-input":         {"__rendered_content", "__action_value"},
}

// field 换算节点输出的字段名。
func (c *converter) field(at string, n *dnode, rest []string) []string {
	if slices.Contains(unsupportedFields[n.typ], rest[0]) {
		c.report(at, LevelTodo, "引用了「%s」的 %s，这里没有这个输出", str(n.data["title"]), rest[0])
	}
	if n.typ == "variable-aggregator" && b(m(n.data["advanced_settings"])["group_enabled"]) && len(rest) > 1 && rest[1] == "output" {
		return append(rest[:1], rest[2:]...)
	}
	if strings.HasPrefix(rest[0], "error_") && str(n.data["error_strategy"]) != "" {
		if rest[0] == "error_type" {
			c.report(at, LevelNote, "没有错误类型 error_type，已改用错误信息")
		}
		rest[0] = "error_message"
		return rest
	}
	if name := renamed[n.typ][rest[0]]; name != "" {
		rest[0] = name
	} else if n.typ == "human-input" {
		rest = append([]string{"values"}, rest...)
	}
	return rest
}

var plainBraces = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*)\s*\}\}`)

var difyRef = regexp.MustCompile(`\{\{#([^#{}]+)#\}\}`)

// formText 处理没有画布的应用：声明过的 {{变量}} 指向开始节点，其余是普通文字。
func (c *converter) formText(at, s string, names map[string]bool) string {
	return plainBraces.ReplaceAllStringFunc(s, func(found string) string {
		name := plainBraces.FindStringSubmatch(found)[1]
		if names[name] {
			return "{{start." + name + "}}"
		}
		c.report(at, LevelNote, "提示词里的 %s 没有对应的变量，已改写成单层花括号", found)
		return "{" + name + "}"
	})
}

// text 换掉文本里的 {{#节点.字段#}}。
func (c *converter) text(at, s string) string {
	// Dify 的引用都带 #，单独的 {{名字}} 是普通文字；这里会被当成引用，所以少写一层花括号。
	s = plainBraces.ReplaceAllStringFunc(s, func(found string) string {
		c.report(at, LevelNote, "文字里的 %s 在 Dify 里不会被替换，为避免当成引用已改写成单层花括号", found)
		return "{" + plainBraces.FindStringSubmatch(found)[1] + "}"
	})
	return difyRef.ReplaceAllStringFunc(s, func(found string) string {
		sel := strings.Split(difyRef.FindStringSubmatch(found)[1], ".")
		if len(sel) < 2 {
			c.report(at, LevelTodo, "认不出的引用 %s", found)
			return found
		}
		return c.ref(at, sel)
	})
}

// ---- 开始节点与触发器 ----

func (c *converter) entryName(id string) string {
	n := c.nodes[id]
	return strings.ReplaceAll(n.typ, "-", "_") + "_" + strconv.Itoa(slices.Index(c.order, id)+1)
}

func (c *converter) entries() (dict, []string) {
	fields, ids := []any{}, []string{}
	seen := map[string]bool{}
	add := func(f dict) {
		if name := str(f["name"]); !seen[name] {
			seen[name] = true
			fields = append(fields, f)
		}
	}
	for _, id := range c.order {
		n := c.nodes[id]
		if n.parent == "" && slices.Contains(entryTypes, n.typ) {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		n, inputs := c.nodes[id], dict{}
		name := first(str(n.data["title"]), n.typ)
		if len(ids) > 1 {
			inputs["entry"] = c.entryName(id)
		}
		switch n.typ {
		case "start":
			for _, v := range list(n.data["variables"]) {
				f := c.startField(id, m(v))
				// 输入是所有入口共用的：定时和 webhook 不会带手动入口的输入，必填会让它们启动不了
				if len(ids) > 1 && f["required"] == true {
					f["required"] = false
					c.report(id, LevelTodo, "输入 %s 原来必填；这个流程有多个入口，已改成选填，手动运行时要自己确认填了", str(f["name"]))
				}
				add(f)
			}
		case "trigger-webhook":
			for part, items := range map[string][]any{"headers": list(n.data["headers"]), "query": list(n.data["params"]), "body": list(n.data["body"])} {
				for _, item := range items {
					v := m(item)
					key := str(v["name"])
					typ := map[string]string{"string": "text", "number": "number", "boolean": "boolean"}[first(str(v["type"]), "string")]
					if typ == "" {
						typ = "json"
					}
					field := key // Dify 只把请求头名字里的连字符换成下划线
					if part == "headers" {
						field = strings.ReplaceAll(key, "-", "_")
						inputs[field] = "{{headers." + strings.ToLower(key) + "}}"
					} else {
						inputs[field] = "{{" + part + "." + key + "}}"
					}
					add(dict{"name": field, "type": typ, "required": b(v["required"]) && len(ids) == 1})
				}
			}
			c.res.Triggers = append(c.res.Triggers, Trigger{"webhook", name, dict{"inputs": inputs}})
			c.report(id, LevelTodo, "webhook 会有新地址，要改到调用方那里；这里立即返回 202，不使用自定义的响应内容")
		case "trigger-schedule":
			cron, err := cronOf(n.data)
			if err != nil {
				c.report(id, LevelTodo, "定时设置没能转换（%s），要重新设", err)
				continue
			}
			c.res.Triggers = append(c.res.Triggers, Trigger{"schedule", name, dict{"cron": cron, "timezone": first(str(n.data["timezone"]), "UTC"), "inputs": inputs}})
			c.report(id, LevelTodo, "定时触发已建好但没有启用，确认后再打开，避免和 Dify 重复执行")
		default:
			c.report(id, LevelTodo, "插件触发器没有对应，要改用 webhook 或定时")
		}
	}
	if len(ids) > 1 {
		options := []any{}
		for _, id := range ids {
			options = append(options, c.entryName(id))
		}
		fields = append(fields, dict{"name": "entry", "label": "入口", "type": "select", "options": options, "required": true})
	}
	return dict{"fields": fields}, ids
}

func (c *converter) startField(id string, v dict) dict {
	typ := map[string]string{"text-input": "text", "paragraph": "paragraph", "select": "select", "number": "number", "checkbox": "boolean", "file": "file", "file-list": "files", "json_object": "json", "json": "json"}[str(v["type"])]
	if typ == "" {
		c.report(id, LevelTodo, "输入 %s 的类型 %s 没有对应，按文本处理", str(v["variable"]), str(v["type"]))
		typ = "text"
	}
	f := dict{"name": str(v["variable"]), "label": str(v["label"]), "type": typ, "required": b(v["required"])}
	if h := str(v["hint"]); h != "" {
		f["hint"] = h
	}
	if typ == "select" {
		f["options"] = strs(v["options"])
	}
	if n := num(v["max_length"]); n > 0 && (typ == "text" || typ == "paragraph") {
		f["max_length"] = int(n)
	}
	if d := v["default"]; d != nil && d != "" && typ != "file" && typ != "files" {
		if typ == "number" {
			d = number(d)
		}
		if s, ok := d.(string); ok && typ == "json" {
			var parsed any
			if json.Unmarshal([]byte(s), &parsed) == nil {
				d = parsed
			}
		}
		if s, ok := d.(string); ok && typ == "boolean" {
			d = s == "true"
		}
		f["default"] = d
	}
	return f
}

func cronOf(d dict) (string, error) {
	if str(d["mode"]) == "cron" {
		if e := str(d["cron_expression"]); e != "" {
			return e, nil
		}
		return "", errors.New("没有表达式")
	}
	v := m(d["visual_config"])
	if str(d["frequency"]) == "hourly" {
		return fmt.Sprintf("%d * * * *", int(num(v["on_minute"]))), nil
	}
	var hour, minute int
	var half string
	if _, err := fmt.Sscanf(strings.ToUpper(first(str(v["time"]), "12:00 AM")), "%d:%d %s", &hour, &minute, &half); err != nil {
		return "", errors.New("时间格式不对")
	}
	hour %= 12
	if half == "PM" {
		hour += 12
	}
	days := strings.Join(strs(v["weekdays"]), ",")
	switch str(d["frequency"]) {
	case "daily":
		return fmt.Sprintf("%d %d * * *", minute, hour), nil
	case "weekly":
		if days == "" {
			return "", errors.New("没有选星期")
		}
		index := map[string]string{"sun": "0", "mon": "1", "tue": "2", "wed": "3", "thu": "4", "fri": "5", "sat": "6"}
		out := []string{}
		for _, day := range strings.Split(days, ",") {
			out = append(out, index[day])
		}
		return fmt.Sprintf("%d %d * * %s", minute, hour, strings.Join(out, ",")), nil
	case "monthly":
		out := strs(v["monthly_days"])
		if len(out) == 0 || slices.Contains(out, "last") {
			return "", errors.New("不支持每月最后一天")
		}
		return fmt.Sprintf("%d %d %s * *", minute, hour, strings.Join(out, ",")), nil
	}
	return "", errors.New("没有频率")
}

func (c *converter) features(f dict) {
	for key, label := range map[string]string{"speech_to_text": "语音输入", "text_to_speech": "语音朗读", "sensitive_word_avoidance": "敏感词过滤", "annotation_reply": "标注回复"} {
		if b(m(f[key])["enabled"]) {
			level := LevelNote
			if key == "sensitive_word_avoidance" {
				level = LevelTodo // 这是安全措施，不能只提一句
			}
			c.report("", level, "没有「%s」功能，未导入", label)
		}
	}
}

// followUp 转换回答后的推荐问题。没有单独选模型时，用负责导入的那个。
func (c *converter) followUp(start, f dict) {
	set := m(f["suggested_questions_after_answer"])
	if !c.chat || !b(set["enabled"]) {
		return
	}
	model := c.opts.Model
	if name := str(m(set["model"])["name"]); name != "" {
		c.res.Models = append(c.res.Models, name)
		model = first(c.opts.Models[name], name)
	}
	if model == "" {
		c.report("", LevelTodo, "回答后的推荐问题还没有选模型，没有导入")
		return
	}
	out := dict{"model": model}
	if v := str(set["prompt"]); v != "" {
		out["instruction"] = v
	}
	start["follow_up"] = out
}

// ---- 小工具 ----

func m(v any) dict     { d, _ := v.(dict); return d }
func list(v any) []any { l, _ := v.([]any); return l }
func b(v any) bool     { t, _ := v.(bool); return t }

func str(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case dict, []any:
		return ""
	}
	return fmt.Sprint(v)
}

func strs(v any) []string {
	out := []string{}
	for _, item := range list(v) {
		out = append(out, str(item))
	}
	return out
}

func num(v any) float64 {
	f, _ := strconv.ParseFloat(str(v), 64)
	return f
}

// number 把数字文本换成数字；不是数字时原样返回。
func number(v any) any {
	s, ok := v.(string)
	var n json.Number
	if ok && json.Unmarshal([]byte(strings.TrimSpace(s)), &n) == nil {
		return n
	}
	return v
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func raws(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil { // YAML 里的非文本键等；调用方都是这里自己拼的数据
		return json.RawMessage(`{}`)
	}
	return raw
}

func basic(value string) string {
	if strings.Contains(value, ":") {
		return base64.StdEncoding.EncodeToString([]byte(value))
	}
	return value
}
