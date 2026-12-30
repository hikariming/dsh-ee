// Package workflow 是可续跑的 AI 工作流引擎（docs/workflow-engine.md）。
//
// 这里只管流程格式、调度和崩溃恢复，不知道模型网关、沙箱和云任务怎么实现；
// 真实执行器由 internal/api 注入。
package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

const (
	SpecVersion   = 1
	MaxSpecBytes  = 256 << 10
	MaxDataBytes  = 1 << 20
	MaxNodes      = 100
	maxRetry      = 5
	maxPromptRune = 100_000
)

// 节点类型。
const (
	TypeStart = "start"
	TypeEnd   = "end"
	TypeIf    = "if"
	TypeLLM   = "llm"
	TypeCode  = "code"
	TypeAgent = "agent"
)

// OnCrashManual 表示执行中崩溃后不自动重跑，等人处理。
const OnCrashManual = "manual"

type Spec struct {
	Version int    `json:"version"`
	Nodes   []Node `json:"nodes"`
	Edges   []Edge `json:"edges"`
}

type Node struct {
	ID     string          `json:"id"`
	Type   string          `json:"type"`
	Config json.RawMessage `json:"config,omitempty"`
	// Retry 是失败后最多再试几次。
	Retry int `json:"retry,omitempty"`
	// TimeoutSeconds 为 0 时用默认值（MaxTimeout）。
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	OnCrash        string `json:"on_crash,omitempty"`
}

type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
	When string `json:"when,omitempty"`
}

type LLMConfig struct {
	Model     string `json:"model"`
	System    string `json:"system,omitempty"`
	Prompt    string `json:"prompt"`
	MaxTokens int    `json:"max_tokens,omitempty"`
}

// CodeConfig 的 Source 不做模板替换：上游内容只能作为数据从 Inputs 进来，不会变成代码。
type CodeConfig struct {
	Source string         `json:"source"`
	Inputs map[string]any `json:"inputs,omitempty"`
}

type AgentConfig struct {
	Prompt string `json:"prompt"`
}

type EndConfig struct {
	Outputs map[string]any `json:"outputs"`
}

type IfConfig struct {
	Match      string      `json:"match"`
	Conditions []Condition `json:"conditions"`
}

type Condition struct {
	Left  any    `json:"left"`
	Op    string `json:"op"`
	Right any    `json:"right,omitempty"`
}

// Problem 指出流程里的一处错误，精确到节点和字段。
type Problem struct {
	Node    string `json:"node,omitempty"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

type ValidationError []Problem

func (e ValidationError) Error() string {
	parts := make([]string, len(e))
	for i, p := range e {
		parts[i] = strings.TrimPrefix(p.Node+"."+p.Field, ".") + ": " + p.Message
	}
	return strings.Join(parts, "; ")
}

const (
	// MaxTimeout 与云任务的上限一致。
	MaxTimeout = 300
	minTimeout = 15
)

var nodeID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)

// Parse 解析并校验流程。流程本身有错时返回 ValidationError，列出全部问题。
func Parse(raw []byte) (*Spec, error) {
	if len(raw) > MaxSpecBytes {
		return nil, ValidationError{{Field: "spec", Message: "流程定义超过 256 KiB"}}
	}
	var s Spec
	if err := decodeStrict(raw, &s); err != nil {
		return nil, ValidationError{{Field: "spec", Message: err.Error()}}
	}
	v := &validator{spec: &s, nodes: map[string]*Node{}}
	v.run()
	if len(v.problems) > 0 {
		return nil, v.problems
	}
	return &s, nil
}

// decodeStrict 拒绝未知字段和多余内容；数字保留原样，不丢大整数精度。
func decodeStrict(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("JSON 后面有多余内容")
	}
	return nil
}

type validator struct {
	spec     *Spec
	nodes    map[string]*Node
	problems ValidationError
}

func (v *validator) add(node, field, format string, args ...any) {
	v.problems = append(v.problems, Problem{Node: node, Field: field, Message: fmt.Sprintf(format, args...)})
}

func (v *validator) run() {
	if v.spec.Version != SpecVersion {
		v.add("", "version", "只支持版本 %d", SpecVersion)
	}
	if len(v.spec.Nodes) > MaxNodes {
		v.add("", "nodes", "最多 %d 个节点", MaxNodes)
		return
	}
	count := map[string]int{}
	for i := range v.spec.Nodes {
		n := &v.spec.Nodes[i]
		if !nodeID.MatchString(n.ID) {
			v.add(n.ID, "id", "第 %d 个节点的 id 无效：以字母开头，只含字母、数字、下划线和连字符，最长 64", i+1)
			continue
		}
		if v.nodes[n.ID] != nil {
			v.add(n.ID, "id", "id 重复")
			continue
		}
		v.nodes[n.ID] = n
		count[n.Type]++
		v.node(n)
	}
	for _, typ := range []string{TypeStart, TypeEnd} {
		if count[typ] != 1 {
			v.add("", "nodes", "必须恰好有一个 %s 节点，现在有 %d 个", typ, count[typ])
		}
	}
	v.edges()
	if len(v.problems) > 0 {
		return // 图不完整时，后面的检查只会产生误导
	}
	v.graph()
}

func (v *validator) node(n *Node) {
	if n.Retry < 0 || n.Retry > maxRetry {
		v.add(n.ID, "retry", "要在 0–%d 之间", maxRetry)
	}
	if n.TimeoutSeconds != 0 && (n.TimeoutSeconds < minTimeout || n.TimeoutSeconds > MaxTimeout) {
		v.add(n.ID, "timeout_seconds", "要在 %d–%d 之间", minTimeout, MaxTimeout)
	}
	if n.OnCrash != "" && n.OnCrash != OnCrashManual {
		v.add(n.ID, "on_crash", "只能是 manual 或不填")
	}
	config := func(dst any) bool {
		raw := n.Config
		if raw == nil {
			raw = json.RawMessage(`{}`)
		}
		if err := decodeStrict(raw, dst); err != nil {
			v.add(n.ID, "config", "%s", err)
			return false
		}
		return true
	}
	text := func(field, value string) {
		if strings.TrimSpace(value) == "" {
			v.add(n.ID, field, "不能为空")
		} else if len([]rune(value)) > maxPromptRune {
			v.add(n.ID, field, "过长")
		}
	}
	switch n.Type {
	case TypeStart:
		config(&struct{}{})
	case TypeEnd:
		config(&EndConfig{})
	case TypeLLM:
		var c LLMConfig
		if config(&c) {
			text("config.model", c.Model)
			text("config.prompt", c.Prompt)
			if hasRef(c.Model) {
				v.add(n.ID, "config.model", "不能使用引用")
			}
			if c.MaxTokens < 0 {
				v.add(n.ID, "config.max_tokens", "不能为负数")
			}
		}
	case TypeCode:
		var c CodeConfig
		if config(&c) {
			text("config.source", c.Source)
		}
	case TypeAgent:
		var c AgentConfig
		if config(&c) {
			text("config.prompt", c.Prompt)
		}
	case TypeIf:
		var c IfConfig
		if !config(&c) {
			return
		}
		if c.Match != "all" && c.Match != "any" {
			v.add(n.ID, "config.match", "只能是 all 或 any")
		}
		if len(c.Conditions) == 0 {
			v.add(n.ID, "config.conditions", "至少要有一个条件")
		}
		for i, cond := range c.Conditions {
			if !slices.Contains(operators, cond.Op) {
				v.add(n.ID, fmt.Sprintf("config.conditions[%d].op", i), "只能是 %s", strings.Join(operators, " / "))
			}
		}
	default:
		v.add(n.ID, "type", "不支持的节点类型 %q", n.Type)
	}
}

func (v *validator) edges() {
	seen := map[Edge]bool{}
	for i, e := range v.spec.Edges {
		field := fmt.Sprintf("edges[%d]", i)
		from, to := v.nodes[e.From], v.nodes[e.To]
		if from == nil {
			v.add("", field+".from", "节点 %q 不存在", e.From)
		}
		if to == nil {
			v.add("", field+".to", "节点 %q 不存在", e.To)
		}
		if seen[e] {
			v.add("", field, "连线重复")
		}
		seen[e] = true
		if from == nil || to == nil {
			continue
		}
		if from.Type == TypeIf && e.When != "true" && e.When != "false" {
			v.add("", field+".when", "if 节点的出边必须是 true 或 false")
		}
		if from.Type != TypeIf && e.When != "" {
			v.add("", field+".when", "只有 if 节点的出边能写 when")
		}
		if from.Type == TypeEnd {
			v.add("", field+".from", "end 节点不能有出边")
		}
		if to.Type == TypeStart {
			v.add("", field+".to", "start 节点不能有入边")
		}
	}
}

// graph 检查成环、可达和引用。沿拓扑序累积每个节点的上游集合。
func (v *validator) graph() {
	indegree := map[string]int{}
	next := map[string][]string{}
	for _, e := range v.spec.Edges {
		indegree[e.To]++
		next[e.From] = append(next[e.From], e.To)
	}
	upstream := map[string]map[string]bool{}
	var queue []string
	for _, n := range v.spec.Nodes {
		upstream[n.ID] = map[string]bool{}
		if indegree[n.ID] == 0 {
			queue = append(queue, n.ID)
			if n.Type != TypeStart {
				v.add(n.ID, "id", "从 start 走不到这个节点")
			}
		}
	}
	visited := 0
	for ; len(queue) > 0; queue = queue[1:] {
		id := queue[0]
		visited++
		for _, to := range next[id] {
			upstream[to][id] = true
			for up := range upstream[id] {
				upstream[to][up] = true
			}
			if indegree[to]--; indegree[to] == 0 {
				queue = append(queue, to)
			}
		}
	}
	if visited != len(v.spec.Nodes) {
		v.add("", "edges", "流程里有环")
		return
	}
	for _, n := range v.spec.Nodes {
		for _, ref := range configRefs(&n) {
			id, _, hasField := strings.Cut(ref, ".")
			switch {
			case !hasField:
				v.add(n.ID, "config", "引用 {{%s}} 要写成 {{节点.字段}}", ref)
			case !upstream[n.ID][id]:
				v.add(n.ID, "config", "引用 {{%s}} 指向的不是上游节点", ref)
			}
		}
	}
}
