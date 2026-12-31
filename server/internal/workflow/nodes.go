package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// 这里是第二批节点的配置，以及其中不需要外部服务的执行器。

const (
	TypeSwitch    = "switch"
	TypeTemplate  = "template"
	TypeAggregate = "aggregate"
	TypeList      = "list"
	TypeClassify  = "classify"
	TypeExtract   = "extract"
	TypeKnowledge = "knowledge"
	TypeHTTP      = "http"
	TypeWorkflow  = "workflow"
)

// 分支出口名。
const (
	handleElse    = "else"
	handleSuccess = "success"
	handleError   = "error"
)

// 节点最终失败后的处理方式。
const (
	OnErrorDefault = "default" // 改用 default_output 继续
	OnErrorBranch  = "branch"  // 走 when: "error" 的出边
)

// SwitchConfig 依次判断，走第一个成立的 case；都不成立走 else。
type SwitchConfig struct {
	Cases []SwitchCase `json:"cases"`
}

type SwitchCase struct {
	ID         string      `json:"id"`
	Match      string      `json:"match"`
	Conditions []Condition `json:"conditions"`
}

type TemplateConfig struct {
	Template string `json:"template"`
}

// AggregateConfig 每组取第一个非空值，用来汇合互斥的分支。
type AggregateConfig struct {
	Groups map[string][]any `json:"groups"`
}

type ListConfig struct {
	Items  any         `json:"items"`
	Filter *ListFilter `json:"filter,omitempty"`
	Sort   *ListSort   `json:"sort,omitempty"`
	Limit  int         `json:"limit,omitempty"`
}

type ListFilter struct {
	Match      string          `json:"match"`
	Conditions []ListCondition `json:"conditions"`
}

// ListCondition 的 Key 是元素里的字段路径，空表示元素本身。
type ListCondition struct {
	Key   string `json:"key,omitempty"`
	Op    string `json:"op"`
	Right any    `json:"right,omitempty"`
}

type ListSort struct {
	Key   string `json:"key,omitempty"`
	Order string `json:"order"`
}

type ClassifyConfig struct {
	Model       string  `json:"model"`
	Query       string  `json:"query"`
	Instruction string  `json:"instruction,omitempty"`
	Classes     []Class `json:"classes"`
}

type Class struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type ExtractConfig struct {
	Model       string      `json:"model"`
	Query       string      `json:"query"`
	Instruction string      `json:"instruction,omitempty"`
	Parameters  []Parameter `json:"parameters"`
}

type Parameter struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Options     []string `json:"options,omitempty"`
}

var parameterTypes = []string{"string", "number", "boolean", "object", "array[string]", "array[number]", "array[boolean]", "array[object]"}

type KnowledgeConfig struct {
	Query string `json:"query"`
	// KBIDs 为空表示提交者能读的全部知识库。
	KBIDs  []int64 `json:"kb_ids,omitempty"`
	Mode   string  `json:"mode,omitempty"`
	Folder string  `json:"folder,omitempty"`
	Limit  int     `json:"limit,omitempty"`
}

type HTTPConfig struct {
	Method  string         `json:"method"`
	URL     string         `json:"url"`
	Headers map[string]any `json:"headers,omitempty"`
	Query   map[string]any `json:"query,omitempty"`
	// Body 是文本时原样发送，是对象或数组时按 JSON 发送；Form 按 urlencoded 发送。
	Body any            `json:"body,omitempty"`
	Form map[string]any `json:"form,omitempty"`
	// Multipart 按 multipart/form-data 发送，可以带文件；BodyFile 直接用一个文件作请求体。
	Multipart []HTTPPart `json:"multipart,omitempty"`
	BodyFile  any        `json:"body_file,omitempty"`
	// SaveFile 把响应存成文件。不是文本的响应总是存成文件。
	SaveFile bool `json:"save_file,omitempty"`
	// AllowErrorStatus 为真时 4xx / 5xx 也算成功，由后面的节点判断 status。
	AllowErrorStatus bool `json:"allow_error_status,omitempty"`
}

// HTTPPart 的 File 引用一个文件或文件数组，与 Value 二选一。
type HTTPPart struct {
	Name  string `json:"name"`
	Value any    `json:"value,omitempty"`
	File  any    `json:"file,omitempty"`
}

// SubConfig 调用另一个已发布的工作流，等它结束。
type SubConfig struct {
	WorkflowID int64          `json:"workflow_id"`
	Inputs     map[string]any `json:"inputs,omitempty"`
}

var httpMethods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}

// safeMethod 的请求按约定没有副作用，崩溃后可以重发。
func safeMethod(m string) bool { return m == "GET" || m == "HEAD" || m == "OPTIONS" }

// handles 返回节点出边允许的 when；nil 表示出边不分支。
func handles(n *Node) []string {
	switch n.Type {
	case TypeIf:
		return []string{"true", "false"}
	case TypeSwitch:
		var c SwitchConfig
		_ = Decode(n.Config, &c)
		out := []string{}
		for _, item := range c.Cases {
			out = append(out, item.ID)
		}
		return append(out, handleElse)
	case TypeClassify:
		var c ClassifyConfig
		_ = Decode(n.Config, &c)
		out := []string{}
		for _, item := range c.Classes {
			out = append(out, item.ID)
		}
		return out
	case TypeHuman:
		var c HumanConfig
		_ = Decode(n.Config, &c)
		return c.exits()
	}
	if n.OnError == OnErrorBranch {
		return []string{handleSuccess, handleError}
	}
	return nil
}

// failedOutput 是走了错误分支的节点的输出。两条分支汇合后，引用它原本的字段得到 null 而不是报错。
type failedOutput map[string]any

// route 从节点结果取它走了哪个出口。
func route(n *Node, output any) string {
	m, _ := output.(map[string]any)
	switch n.Type {
	case TypeIf:
		return branch(output)
	case TypeSwitch:
		id, _ := m["case"].(string)
		return id
	case TypeClassify:
		id, _ := m["class_id"].(string)
		return id
	case TypeHuman:
		id, _ := m["action"].(string)
		return id
	}
	if _, failed := output.(failedOutput); failed {
		return handleError
	}
	return handleSuccess
}

// replayOf 决定崩溃后怎么处理：节点自己的设置优先，其次是会写外部系统的请求，最后才是节点类型的默认值。
func replayOf(n *Node, fallback Replay) Replay {
	switch n.OnCrash {
	case OnCrashManual:
		return ReplayManual
	case OnCrashRerun:
		return fallback
	}
	if n.Type == TypeTool {
		var c ToolConfig
		if Decode(n.Config, &c) != nil || !c.ReadOnly {
			return ReplayManual
		}
	}
	if n.Type == TypeHTTP {
		var c HTTPConfig
		if Decode(n.Config, &c) != nil || !safeMethod(c.Method) {
			return ReplayManual
		}
	}
	return fallback
}

func (v *validator) nodeConfig(n *Node, config func(any) bool, text func(string, string)) bool {
	model := func(value string) {
		text("config.model", value)
		if hasRef(value) {
			v.add(n.ID, "config.model", "不能使用引用")
		}
	}
	conditions := func(field, match string, count int) {
		if match != "all" && match != "any" {
			v.add(n.ID, field+".match", "只能是 all 或 any")
		}
		if count == 0 {
			v.add(n.ID, field+".conditions", "至少要有一个条件")
		}
	}
	op := func(field, op string) {
		if !slices.Contains(operators, op) {
			v.add(n.ID, field, "只能是 %s", strings.Join(operators, " / "))
		}
	}
	// 出口名会写进连线，必须唯一且不和保留名冲突。
	ids := func(field string, list []string) {
		seen := map[string]bool{handleElse: true}
		for i, id := range list {
			if !handleID.MatchString(id) || seen[id] {
				v.add(n.ID, fmt.Sprintf("%s[%d].id", field, i), "要唯一，只含字母、数字、下划线和连字符，最长 64，且不能是 else")
			}
			seen[id] = true
		}
	}
	switch n.Type {
	case TypeSwitch:
		var c SwitchConfig
		if !config(&c) {
			return true
		}
		if len(c.Cases) == 0 {
			v.add(n.ID, "config.cases", "至少要有一个分支")
		}
		list := []string{}
		for i, item := range c.Cases {
			list = append(list, item.ID)
			field := fmt.Sprintf("config.cases[%d]", i)
			conditions(field, item.Match, len(item.Conditions))
			for j, cond := range item.Conditions {
				op(fmt.Sprintf("%s.conditions[%d].op", field, j), cond.Op)
			}
		}
		ids("config.cases", list)
	case TypeTemplate:
		var c TemplateConfig
		if config(&c) {
			text("config.template", c.Template)
		}
	case TypeAggregate:
		var c AggregateConfig
		if config(&c) && len(c.Groups) == 0 {
			v.add(n.ID, "config.groups", "至少要有一组")
		}
	case TypeList:
		var c ListConfig
		if !config(&c) {
			return true
		}
		if s, isText := c.Items.(string); c.Items == nil || isText && !hasRef(s) {
			v.add(n.ID, "config.items", "要引用一个数组")
		}
		if c.Limit < 0 {
			v.add(n.ID, "config.limit", "不能为负数")
		}
		if c.Sort != nil && c.Sort.Order != "asc" && c.Sort.Order != "desc" {
			v.add(n.ID, "config.sort.order", "只能是 asc 或 desc")
		}
		if c.Filter != nil {
			conditions("config.filter", c.Filter.Match, len(c.Filter.Conditions))
			for i, cond := range c.Filter.Conditions {
				op(fmt.Sprintf("config.filter.conditions[%d].op", i), cond.Op)
			}
		}
	case TypeClassify:
		var c ClassifyConfig
		if !config(&c) {
			return true
		}
		model(c.Model)
		text("config.query", c.Query)
		if len(c.Classes) == 0 {
			v.add(n.ID, "config.classes", "至少要有一个分类")
		}
		list := []string{}
		for i, item := range c.Classes {
			list = append(list, item.ID)
			text(fmt.Sprintf("config.classes[%d].name", i), item.Name)
		}
		ids("config.classes", list)
		var fallback struct {
			ClassID string `json:"class_id"`
		}
		if n.OnError == OnErrorDefault && (json.Unmarshal(n.DefaultOutput, &fallback) != nil || !slices.Contains(list, fallback.ClassID)) {
			v.add(n.ID, "default_output", "class_id 必须是已有的分类")
		}
	case TypeExtract:
		var c ExtractConfig
		if !config(&c) {
			return true
		}
		model(c.Model)
		text("config.query", c.Query)
		if len(c.Parameters) == 0 {
			v.add(n.ID, "config.parameters", "至少要有一个参数")
		}
		seen := map[string]bool{}
		for i, p := range c.Parameters {
			field := fmt.Sprintf("config.parameters[%d]", i)
			if !handleID.MatchString(p.Name) || seen[p.Name] {
				v.add(n.ID, field+".name", "要唯一，只含字母、数字、下划线和连字符，最长 64")
			}
			seen[p.Name] = true
			if !slices.Contains(parameterTypes, p.Type) {
				v.add(n.ID, field+".type", "只能是 %s", strings.Join(parameterTypes, " / "))
			}
			if len(p.Options) > 0 && p.Type != "string" {
				v.add(n.ID, field+".options", "只有 string 类型能限定选项")
			}
		}
	case TypeKnowledge:
		var c KnowledgeConfig
		if !config(&c) {
			return true
		}
		text("config.query", c.Query)
		if !slices.Contains([]string{"", "any", "all", "phrase"}, c.Mode) {
			v.add(n.ID, "config.mode", "只能是 any、all 或 phrase")
		}
		if c.Limit < 0 || c.Limit > 30 {
			v.add(n.ID, "config.limit", "要在 0–30 之间，0 表示默认 10")
		}
	case TypeHTTP:
		var c HTTPConfig
		if !config(&c) {
			return true
		}
		if !slices.Contains(httpMethods, c.Method) {
			v.add(n.ID, "config.method", "只能是 %s", strings.Join(httpMethods, " / "))
		}
		text("config.url", c.URL)
		kinds := 0
		for _, set := range []bool{c.Body != nil, c.Form != nil, c.Multipart != nil, c.BodyFile != nil} {
			if set {
				kinds++
			}
		}
		if kinds > 1 {
			v.add(n.ID, "config.body", "body、form、multipart 和 body_file 只能用一个")
		}
		for i, p := range c.Multipart {
			at := fmt.Sprintf("config.multipart[%d]", i)
			text(at+".name", p.Name)
			if s, isText := p.File.(string); isText && !hasRef(s) {
				v.add(n.ID, at+".file", "要引用一个文件或文件数组")
			}
			if p.File != nil && p.Value != nil {
				v.add(n.ID, at, "value 和 file 只能用一个")
			}
		}
		if s, isText := c.BodyFile.(string); isText && !hasRef(s) {
			v.add(n.ID, "config.body_file", "要引用一个文件")
		}
	case TypeWorkflow:
		var c SubConfig
		if config(&c) {
			if c.WorkflowID <= 0 {
				v.add(n.ID, "config.workflow_id", "要选一个工作流")
			}
			if n.TimeoutSeconds != 0 {
				v.add(n.ID, "timeout_seconds", "子工作流按自己的节点计时，不能在这里设")
			}
		}
	default:
		return v.interactiveConfig(n, config, text)
	}
	return true
}

// Writes 列出会改变外部数据、不能放心重跑的节点。subs 是它调用的其他工作流，要由调用方接着查。
func (s *Spec) Writes() (nodes []string, subs []int64) {
	s.Each(func(n *Node) {
		switch n.Type {
		case TypeAgent, TypeHuman:
			nodes = append(nodes, n.ID)
		case TypeWorkflow:
			var c SubConfig
			_ = Decode(n.Config, &c)
			subs = append(subs, c.WorkflowID)
		case TypeTool, TypeHTTP:
			plain := *n
			plain.OnCrash = ""
			if replayOf(&plain, ReplayRerun) == ReplayManual {
				nodes = append(nodes, n.ID)
			}
		case TypeAssistant:
			var c AssistantConfig
			_ = Decode(n.Config, &c)
			for _, t := range c.Tools {
				if t.WorkflowID > 0 {
					subs = append(subs, t.WorkflowID)
				}
			}
		}
	})
	return nodes, subs
}

// pureNode 是不访问外部的节点，崩溃后重算即可。
type pureNode func(raw json.RawMessage) (any, error)

func (pureNode) Replay() Replay { return ReplayRerun }

func (f pureNode) Execute(_ context.Context, t Task) (any, error) {
	out, err := f(t.Config)
	if err != nil {
		return nil, Permanent(err)
	}
	return out, nil
}

func runSwitch(raw json.RawMessage) (any, error) {
	var c SwitchConfig
	if err := Decode(raw, &c); err != nil {
		return nil, err
	}
	for _, item := range c.Cases {
		ok, err := evalIf(IfConfig{Match: item.Match, Conditions: item.Conditions})
		if err != nil {
			return nil, fmt.Errorf("分支 %s：%w", item.ID, err)
		}
		if ok {
			return map[string]any{"case": item.ID}, nil
		}
	}
	return map[string]any{"case": handleElse}, nil
}

func runTemplate(raw json.RawMessage) (any, error) {
	// 整个模板就是一个引用时，展开结果可能不是文本。
	var c struct {
		Template any `json:"template"`
	}
	if err := Decode(raw, &c); err != nil {
		return nil, err
	}
	s, err := Text(c.Template)
	return map[string]any{"text": s}, err
}

func runAggregate(raw json.RawMessage) (any, error) {
	var c AggregateConfig
	if err := Decode(raw, &c); err != nil {
		return nil, err
	}
	out := map[string]any{}
	for name, values := range c.Groups {
		out[name] = nil
		for _, v := range values {
			if v != nil {
				out[name] = v
				break
			}
		}
	}
	return out, nil
}

func runList(raw json.RawMessage) (any, error) {
	var c ListConfig
	if err := Decode(raw, &c); err != nil {
		return nil, err
	}
	var items []any
	switch v := c.Items.(type) {
	case nil: // 上游被跳过
	case []any:
		items = v
	default:
		return nil, errors.New("items 必须是数组")
	}
	kept := []any{}
	for i, item := range items {
		if c.Filter != nil {
			check := IfConfig{Match: c.Filter.Match}
			for _, cond := range c.Filter.Conditions {
				check.Conditions = append(check.Conditions, Condition{Left: field(item, cond.Key), Op: cond.Op, Right: cond.Right})
			}
			ok, err := evalIf(check)
			if err != nil {
				return nil, fmt.Errorf("第 %d 个元素：%w", i+1, err)
			}
			if !ok {
				continue
			}
		}
		kept = append(kept, item)
	}
	if c.Sort != nil {
		var failed error
		slices.SortStableFunc(kept, func(a, b any) int {
			cmp, err := compare(field(a, c.Sort.Key), field(b, c.Sort.Key), c.Sort.Order == "desc")
			if err != nil {
				failed = err
			}
			return cmp
		})
		if failed != nil {
			return nil, failed
		}
	}
	count := len(kept)
	if c.Limit > 0 && len(kept) > c.Limit {
		kept = kept[:c.Limit]
	}
	out := map[string]any{"items": kept, "count": count, "first": nil, "last": nil}
	if len(kept) > 0 {
		out["first"], out["last"] = kept[0], kept[len(kept)-1]
	}
	return out, nil
}

// compare 比较两个数字或两段文本；空值不论升降序都排在最后。
func compare(a, b any, desc bool) (int, error) {
	if a == nil || b == nil {
		switch {
		case a == nil && b == nil:
			return 0, nil
		case a == nil:
			return 1, nil
		}
		return -1, nil
	}
	cmp := 0
	if l, r, ok := numbers(a, b); ok {
		cmp = l.Cmp(r)
	} else {
		l, ok1 := a.(string)
		r, ok2 := b.(string)
		if !ok1 || !ok2 {
			return 0, errors.New("只能按数字或文本排序，且类型要一致")
		}
		cmp = strings.Compare(l, r)
	}
	if desc {
		cmp = -cmp
	}
	return cmp, nil
}

// field 取元素里的字段；不存在时是 nil。
func field(item any, key string) any {
	if key == "" {
		return item
	}
	v, _ := lookup("item."+key, map[string]any{"item": item})
	return v
}

// CheckParameters 核对模型提取出的参数，返回只含声明过的参数的结果；可选参数缺失时是 nil。
func CheckParameters(params []Parameter, got map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for _, p := range params {
		v := got[p.Name]
		out[p.Name] = v
		if v == nil {
			if p.Required {
				return nil, fmt.Errorf("没有提取到必填参数 %s", p.Name)
			}
			continue
		}
		element, isArray := strings.CutPrefix(p.Type, "array[")
		if !isArray {
			if !hasType(v, p.Type) {
				return nil, fmt.Errorf("参数 %s 不是 %s", p.Name, p.Type)
			}
			if s, _ := v.(string); len(p.Options) > 0 && !slices.Contains(p.Options, s) {
				return nil, fmt.Errorf("参数 %s 不在可选范围内", p.Name)
			}
			continue
		}
		list, ok := v.([]any)
		for _, item := range list {
			ok = ok && hasType(item, strings.TrimSuffix(element, "]"))
		}
		if !ok {
			return nil, fmt.Errorf("参数 %s 不是 %s", p.Name, p.Type)
		}
	}
	return out, nil
}

func hasType(v any, typ string) (ok bool) {
	switch typ {
	case "string":
		_, ok = v.(string)
	case "number":
		_, ok = v.(json.Number)
	case "boolean":
		_, ok = v.(bool)
	case "object":
		_, ok = v.(map[string]any)
	}
	return ok
}
