package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 与人和外部系统打交道的节点：人工处理、企业工具、知识库研究，以及对话用的回答和会话变量。

const (
	TypeHuman    = "human"
	TypeTool     = "tool"
	TypeResearch = "research"
	// TypeAssistant 让模型自己决定调用哪些只读工具，在服务内执行，不需要云端运行时。
	TypeAssistant = "assistant"
	TypeDocument  = "document"
	TypeAnswer    = "answer"
	TypeAssign    = "assign"

	refSys  = "sys"
	refConv = "conv"

	// HumanTimeout 是没人处理、等到超时后走的出口。
	HumanTimeout = "timeout"
	maxWaitHours = 24 * 90
	// MaxMemory 是最多带几轮历史对话。
	MaxMemory   = 50
	maxResearch = 20
)

// sysKeys 是可以引用的系统变量；当前运行里没有的是 null。
var sysKeys = []string{"run_id", "workflow_id", "user_id", "user", "time", "source", "query", "files", "conversation_id", "message_id", "turn", "dialogue_count"}

// Turn 是历史对话里的一轮。
type Turn struct {
	Query  string `json:"query"`
	Answer string `json:"answer"`
}

// RunContext 随运行一起保存，重跑时看到的历史和变量与提交时一致。
type RunContext struct {
	Sys     map[string]any `json:"sys,omitempty"`
	Conv    map[string]any `json:"conv,omitempty"`
	History []Turn         `json:"history,omitempty"`
	Stream  bool           `json:"stream,omitempty"`
}

func (c *RunContext) system(r *store.WorkflowRun) map[string]any {
	out := map[string]any{}
	for _, k := range sysKeys {
		out[k] = c.Sys[k]
	}
	number := func(n int64) json.Number { return json.Number(fmt.Sprint(n)) }
	out["run_id"], out["workflow_id"], out["user_id"] = number(r.ID), number(r.WorkflowID), number(r.OwnerID)
	out["time"], out["source"] = r.CreatedAt.UTC().Format(time.RFC3339), r.Source
	return out
}

// File 是已上传文件的引用，流程里传的是它，不是内容。
type File struct {
	ID   int64  `json:"file_id"`
	Name string `json:"name"`
	Mime string `json:"mime"`
	Size int64  `json:"size"`
}

func isFile(v any) bool {
	m, _ := v.(map[string]any)
	id, ok := m["file_id"].(json.Number)
	n, err := id.Int64()
	return ok && err == nil && n > 0
}

// Files 从一个值里取出文件引用，接受单个文件、文件数组或空值。
func Files(v any) ([]int64, error) {
	list, isList := v.([]any)
	if !isList && v != nil {
		list = []any{v}
	}
	out := []int64{}
	for _, item := range list {
		if item == nil {
			continue
		}
		if !isFile(item) {
			return nil, errors.New("引用的内容不是文件")
		}
		id, _ := item.(map[string]any)["file_id"].(json.Number).Int64()
		out = append(out, id)
	}
	return out, nil
}

// HumanConfig 停下来等人处理。Assignees 为空时由运行者本人处理；
// 指定了别人时运行者不能自己处理，否则审批就没有意义。
type HumanConfig struct {
	Title        string        `json:"title"`
	Body         string        `json:"body,omitempty"`
	Fields       []Field       `json:"fields,omitempty"`
	Actions      []HumanAction `json:"actions"`
	Assignees    []int64       `json:"assignees,omitempty"`
	ExpiresHours int           `json:"expires_hours,omitempty"`
}

type HumanAction struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func (c *HumanConfig) exits() []string {
	out := []string{}
	for _, a := range c.Actions {
		out = append(out, a.ID)
	}
	if c.ExpiresHours > 0 {
		out = append(out, HumanTimeout)
	}
	return out
}

// 等人处理的两种情形。
const (
	PromptForm    = "form"    // 人工节点
	PromptConfirm = "confirm" // 工具写操作，执行前确认参数
)

// Prompt 是给处理人看的内容。
type Prompt struct {
	Kind    string          `json:"kind"`
	Title   string          `json:"title"`
	Body    string          `json:"body,omitempty"`
	Fields  []Field         `json:"fields,omitempty"`
	Actions []HumanAction   `json:"actions"`
	Args    json.RawMessage `json:"args,omitempty"`
}

// Response 是人的回应。
type Response struct {
	Action string         `json:"action"`
	Values map[string]any `json:"values,omitempty"`
	ByID   int64          `json:"by_id,omitempty"`
	By     string         `json:"by,omitempty"`
}

// Check 核对回应是否合乎表单，返回补全后的填写内容。
func (p *Prompt) Check(r *Response) error {
	if !slices.ContainsFunc(p.Actions, func(a HumanAction) bool { return a.ID == r.Action }) {
		return ValidationError{{Field: "action", Message: "没有这个选项"}}
	}
	if r.Values == nil {
		r.Values = map[string]any{}
	}
	raw, err := json.Marshal(r.Values)
	if err != nil {
		return err
	}
	if len(p.Fields) == 0 {
		if len(r.Values) > 0 {
			return ValidationError{{Field: "values", Message: "这里没有要填的内容"}}
		}
		return nil
	}
	out, err := prepareFields(p.Fields, raw)
	if err != nil {
		return err
	}
	return decodeStrict(out, &r.Values)
}

type humanNode struct{}

func (humanNode) Replay() Replay { return ReplayRerun }

func (humanNode) Execute(_ context.Context, t Task) (any, error) {
	var c HumanConfig
	if err := decodeStrict(t.Config, &c); err != nil {
		return nil, Permanent(err)
	}
	if t.Resume == nil {
		wait := Suspend{Prompt: Prompt{Kind: PromptForm, Title: c.Title, Body: c.Body, Fields: c.Fields, Actions: c.Actions}, Assignees: c.Assignees}
		if len(wait.Assignees) == 0 {
			wait.Assignees = []int64{t.OwnerID}
		}
		if c.ExpiresHours > 0 {
			until := time.Now().UTC().Add(time.Duration(c.ExpiresHours) * time.Hour)
			wait.Until = &until
		}
		return nil, wait
	}
	var r Response
	if err := decodeStrict(t.Resume, &r); err != nil {
		return nil, Permanent(err)
	}
	values := map[string]any{}
	for _, f := range c.Fields {
		values[f.Name] = nil
	}
	maps.Copy(values, r.Values)
	return map[string]any{"action": r.Action, "values": values, "by": r.By, "timed_out": r.Action == HumanTimeout}, nil
}

// ToolConfig 调用一个企业连接里的工具。ReadOnly 由编辑器按工具的定义填写，执行时会再核对。
type ToolConfig struct {
	Connection string         `json:"connection"`
	Tool       string         `json:"tool"`
	Args       map[string]any `json:"args,omitempty"`
	ReadOnly   bool           `json:"read_only,omitempty"`
}

// ResearchConfig 让模型自己检索、翻阅知识库后回答，不用向量。
type ResearchConfig struct {
	Model       string  `json:"model"`
	Question    string  `json:"question"`
	Instruction string  `json:"instruction,omitempty"`
	KBIDs       []int64 `json:"kb_ids,omitempty"`
	// MaxSteps 是最多调用几次检索工具，0 表示默认 8。
	MaxSteps int `json:"max_steps,omitempty"`
}

// AssistantConfig 只能用会读取数据的工具：模型自己决定的写操作没法在崩溃后判断做没做过。
type AssistantConfig struct {
	Model  string          `json:"model"`
	Prompt string          `json:"prompt"`
	System string          `json:"system,omitempty"`
	Memory int             `json:"memory,omitempty"`
	Tools  []AssistantTool `json:"tools,omitempty"`
	KBIDs  []int64         `json:"kb_ids,omitempty"`
	// MaxSteps 是最多调用几次工具，0 表示默认 8。
	MaxSteps int `json:"max_steps,omitempty"`
}

type AssistantTool struct {
	Connection string `json:"connection,omitempty"`
	Tool       string `json:"tool,omitempty"`
	// WorkflowID 把一个已发布、只读的工作流当工具用，和上面两项二选一。
	WorkflowID int64 `json:"workflow_id,omitempty"`
}

// DocumentConfig 把上传的文件转成文本。
type DocumentConfig struct {
	Files any `json:"files"`
}

type AnswerConfig struct {
	Text string `json:"text"`
}

// AssignConfig 修改会话变量。Append 往数组末尾加一项。
type AssignConfig struct {
	Set    map[string]any `json:"set,omitempty"`
	Append map[string]any `json:"append,omitempty"`
	// Current 由引擎填入，不能写在流程里。
	Current map[string]any `json:"current,omitempty"`
}

func (v *validator) interactiveConfig(n *Node, config func(any) bool, text func(string, string)) bool {
	switch n.Type {
	case TypeHuman:
		var c HumanConfig
		if !config(&c) {
			return true
		}
		text("config.title", c.Title)
		v.fields(n.ID, "config.fields", c.Fields, 0)
		if len(c.Actions) == 0 {
			v.add(n.ID, "config.actions", "至少要有一个选项")
		}
		seen := map[string]bool{HumanTimeout: true}
		for i, a := range c.Actions {
			if !handleID.MatchString(a.ID) || seen[a.ID] {
				v.add(n.ID, fmt.Sprintf("config.actions[%d].id", i), "要唯一，只含字母、数字、下划线和连字符，最长 64，且不能是 timeout")
			}
			seen[a.ID] = true
			text(fmt.Sprintf("config.actions[%d].label", i), a.Label)
		}
		if c.ExpiresHours < 0 || c.ExpiresHours > maxWaitHours {
			v.add(n.ID, "config.expires_hours", "要在 0–%d 之间，0 表示一直等", maxWaitHours)
		}
		if n.Retry != 0 || n.TimeoutSeconds != 0 || n.OnCrash != "" {
			v.add(n.ID, "config", "人工节点不能设重试、超时秒数和崩溃处理")
		}
	case TypeTool:
		var c ToolConfig
		if config(&c) {
			text("config.connection", c.Connection)
			text("config.tool", c.Tool)
			if hasRef(c.Connection) || hasRef(c.Tool) {
				v.add(n.ID, "config.tool", "连接和工具不能使用引用")
			}
			if n.OnCrash == OnCrashRerun && !c.ReadOnly {
				v.add(n.ID, "on_crash", "会写入数据的工具不能自动重跑")
			}
		}
	case TypeResearch:
		var c ResearchConfig
		if config(&c) {
			text("config.model", c.Model)
			text("config.question", c.Question)
			if hasRef(c.Model) {
				v.add(n.ID, "config.model", "不能使用引用")
			}
			if c.MaxSteps < 0 || c.MaxSteps > maxResearch {
				v.add(n.ID, "config.max_steps", "要在 0–%d 之间", maxResearch)
			}
		}
	case TypeAssistant:
		var c AssistantConfig
		if config(&c) {
			text("config.model", c.Model)
			text("config.prompt", c.Prompt)
			if hasRef(c.Model) {
				v.add(n.ID, "config.model", "不能使用引用")
			}
			if c.Memory < 0 || c.Memory > MaxMemory {
				v.add(n.ID, "config.memory", "要在 0–%d 之间", MaxMemory)
			}
			if c.MaxSteps < 0 || c.MaxSteps > maxResearch {
				v.add(n.ID, "config.max_steps", "要在 0–%d 之间", maxResearch)
			}
			for i, t := range c.Tools {
				named := t.Connection != "" && t.Tool != "" && !hasRef(t.Connection+t.Tool)
				if t.WorkflowID < 0 || (t.WorkflowID > 0) == named || t.WorkflowID > 0 && t.Connection+t.Tool != "" {
					v.add(n.ID, fmt.Sprintf("config.tools[%d]", i), "要选连接和工具，或选一个工作流；不能使用引用")
				}
			}
		}
	case TypeDocument:
		var c DocumentConfig
		if config(&c) {
			if s, isText := c.Files.(string); c.Files == nil || isText && !hasRef(s) {
				v.add(n.ID, "config.files", "要引用一个文件或文件数组")
			}
		}
	case TypeAnswer:
		var c AnswerConfig
		if config(&c) {
			text("config.text", c.Text)
		}
	case TypeAssign:
		var c AssignConfig
		if !config(&c) {
			return true
		}
		if c.Current != nil {
			v.add(n.ID, "config.current", "不能填写")
		}
		if len(c.Set)+len(c.Append) == 0 {
			v.add(n.ID, "config.set", "至少要改一个会话变量")
		}
		for _, m := range []map[string]any{c.Set, c.Append} {
			for name := range m {
				if !slices.ContainsFunc(v.conv, func(f Field) bool { return f.Name == name }) {
					v.add(n.ID, "config.set", "开始节点没有声明会话变量 %q", name)
				}
			}
		}
	default:
		return false
	}
	return true
}

func runAnswer(raw json.RawMessage) (any, error) {
	var c struct {
		Text any `json:"text"`
	}
	if err := Decode(raw, &c); err != nil {
		return nil, err
	}
	s, err := Text(c.Text)
	return map[string]any{"text": s}, err
}

func withCurrent(config json.RawMessage, conv map[string]any) (json.RawMessage, error) {
	var c AssignConfig
	if err := decodeStrict(config, &c); err != nil {
		return nil, err
	}
	for name := range c.Append {
		if c.Current == nil {
			c.Current = map[string]any{}
		}
		c.Current[name] = conv[name]
	}
	return json.Marshal(c)
}

func runAssign(raw json.RawMessage) (any, error) {
	var c AssignConfig
	if err := Decode(raw, &c); err != nil {
		return nil, err
	}
	out := map[string]any{}
	maps.Copy(out, c.Set)
	for name, item := range c.Append {
		list, ok := c.Current[name].([]any)
		if !ok && c.Current[name] != nil {
			return nil, fmt.Errorf("会话变量 %s 不是数组，不能追加", name)
		}
		out[name] = append(slices.Clone(list), item)
	}
	return out, nil
}

func (s *Spec) start() StartConfig {
	var c StartConfig
	for i := range s.Nodes {
		if s.Nodes[i].Type == TypeStart {
			_ = decodeStrict(s.Nodes[i].Config, &c)
		}
	}
	return c
}

// Start 返回开始节点的配置。
func (s *Spec) Start() StartConfig { return s.start() }

func (s *Spec) conversation() []Field { return s.start().Conversation }

// Expand 用 vars 展开 v 里的引用，给触发器映射输入用；找不到的字段是 null。
func Expand(v any, vars map[string]any) (any, error) {
	return walkStrings(v, func(text string) (any, error) { return expand(text, vars) })
}

// Lenient 让引用这个对象里不存在的字段时得到 null。
func Lenient(m map[string]any) any { return failedOutput(m) }

// ---- 对话的回答 ----

// Answer 算出到目前为止的回答：已完成的 answer 节点按完成先后拼接，再接上确定会执行的
// 下一个 answer 节点里已经生成的部分。deltas 是模型节点当前这次尝试已输出的文本。
// partial 为假时只算已完成的部分。
func (s *Spec) Answer(nodes []store.WorkflowNode, deltas map[string]string, partial bool) string {
	types := map[string]string{}
	s.Each(func(n *Node) { types[n.ID] = n.Type })
	state := map[string]store.WorkflowNode{}
	var done []store.WorkflowNode
	for _, n := range nodes {
		state[n.NodeID] = n
		id := n.NodeID[strings.LastIndexByte(n.NodeID, '.')+1:] // 循环体里的 answer 也算
		if types[id] == TypeAnswer && n.Status == store.WorkflowSucceeded && n.FinishedAt != nil {
			done = append(done, n)
		}
	}
	var next *Node
	for i := range s.Nodes {
		n := &s.Nodes[i]
		if n.Type != TypeAnswer {
			continue
		}
		st := state[n.ID]
		if partial && next == nil && (st.Status == store.WorkflowRunning || st.Status == "" && s.certain(n.ID, state)) {
			next = n
		}
	}
	slices.SortStableFunc(done, func(a, b store.WorkflowNode) int { return a.FinishedAt.Compare(*b.FinishedAt) })
	parts := []string{}
	for _, n := range done {
		v, _ := decodeOutput(n.Output)
		text, _ := v["text"].(string)
		parts = append(parts, text)
	}
	if next != nil {
		if text := s.preview(next, state, deltas); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// certain 判断节点一定会执行：有一条不带条件的入边来自正在执行或已完成的节点。
func (s *Spec) certain(id string, state map[string]store.WorkflowNode) bool {
	return slices.ContainsFunc(s.Edges, func(e Edge) bool {
		from := state[e.From].Status
		return e.To == id && e.When == "" && (from == store.WorkflowRunning || from == store.WorkflowSucceeded)
	})
}

func (s *Spec) preview(n *Node, state map[string]store.WorkflowNode, deltas map[string]string) string {
	var c AnswerConfig
	if decodeStrict(n.Config, &c) != nil {
		return ""
	}
	var out strings.Builder
	last := 0
	for _, m := range refPattern.FindAllStringSubmatchIndex(c.Text, -1) {
		out.WriteString(c.Text[last:m[0]])
		last = m[1]
		ref := c.Text[m[2]:m[3]]
		id, field, _ := strings.Cut(ref, ".")
		st, ok := state[id]
		if !ok || st.Status != store.WorkflowSucceeded {
			if field == "text" {
				out.WriteString(deltas[id])
			}
			return out.String() // 后面的内容要等它完成
		}
		v, err := decodeOutput(st.Output)
		if err != nil {
			return out.String()
		}
		value, err := lookup(ref, map[string]any{id: v})
		if err != nil {
			return out.String()
		}
		text, _ := Text(value)
		out.WriteString(text)
	}
	out.WriteString(c.Text[last:])
	return out.String()
}
