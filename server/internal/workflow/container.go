package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 迭代和循环。循环体是一张完整的子图，每一轮的每个节点都单独记录，
// 所以崩溃后从断点所在的那一轮、那一步继续，做完的轮次不重跑。

const (
	TypeIterate = "iterate"
	TypeLoop    = "loop"

	refIter = "iter" // 迭代体里用 {{iter.item}}、{{iter.index}}
	refLoop = "loop" // 循环体里用 {{loop.变量名}}、{{loop.index}}

	maxDepth        = 3
	maxItems        = 500
	maxRounds       = 100
	maxItemParallel = 10
)

type Body struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
}

// IterateConfig 对 Items 的每个元素跑一遍 Body，结果按原顺序收集。
type IterateConfig struct {
	Items any  `json:"items"`
	Body  Body `json:"body"`
	// Output 选循环体 end 输出里的一个字段；为空时收集整个对象。
	Output   string `json:"output,omitempty"`
	Parallel int    `json:"parallel,omitempty"`
	// OnItemError：空表示整体失败；null 用空值占位；skip 去掉这一项。
	OnItemError string `json:"on_item_error,omitempty"`
	// Flatten 为真且每一项的结果都是数组时，把它们接成一个数组。
	Flatten bool `json:"flatten,omitempty"`
}

// LoopConfig 反复跑 Body。循环体 end 输出里与 Vars 同名的字段成为下一轮的值。
type LoopConfig struct {
	Vars  map[string]any `json:"vars,omitempty"`
	Max   int            `json:"max"`
	Until *IfConfig      `json:"until,omitempty"`
	Body  Body           `json:"body"`
}

func isContainer(n *Node) bool { return n.Type == TypeIterate || n.Type == TypeLoop }

// body 取容器的循环体；不是容器时返回 nil。
func body(n *Node) *Body {
	if !isContainer(n) {
		return nil
	}
	var c struct {
		Body Body `json:"body"`
	}
	if json.Unmarshal(n.Config, &c) != nil {
		return nil
	}
	return &c.Body
}

// Each 访问所有节点，包括循环体里的。
func (s *Spec) Each(fn func(*Node)) { each(s.Nodes, fn) }

// 输出字段固定的节点。其他类型的字段由配置决定，或者没有必要查。
var outputFields = map[string][]string{
	TypeLLM:       {"text", "json", "usage", "finish_reason"},
	TypeTool:      {"text", "json", "files"},
	TypeHTTP:      {"status", "headers", "body", "json", "files"},
	TypeClassify:  {"class_id", "class_name", "usage"},
	TypeKnowledge: {"text", "hits", "count"},
	TypeTemplate:  {"text"},
	TypeAnswer:    {"text"},
	TypeList:      {"items", "first", "last", "count"},
	TypeIterate:   {"items", "count", "failed"},
	TypeDocument:  {"text", "documents", "count"},
}

// BadFields 找出引用了上游没有的输出字段的地方：要到运行时才会失败，AI 改流程时先拦下来。
// 不放进 Parse：引用可能在走不到的分支里，不能让已经发布的流程因此停下。
func (s *Spec) BadFields() ValidationError {
	known := map[string][]string{}
	s.Each(func(n *Node) {
		fields := outputFields[n.Type]
		var c LLMConfig
		switch {
		case fields == nil || n.OnError == "default": // 失败时的默认输出可以是任何字段
			return
		case n.Type == TypeLLM && json.Unmarshal(n.Config, &c) == nil && len(c.Schema) == 0:
			fields = []string{"text", "usage", "finish_reason"}
		}
		known[n.ID] = fields
	})
	var out ValidationError
	s.Each(func(n *Node) {
		for _, ref := range append(configRefs(n), untilRefs(n)...) {
			parts := strings.Split(ref, ".")
			fields := known[parts[0]]
			if len(parts) < 2 || fields == nil || parts[1] == "error_message" || slices.Contains(fields, parts[1]) {
				continue
			}
			hint := ""
			if parts[1] == "json" {
				hint = "；模型节点写了 schema 才有 json"
			}
			out = append(out, Problem{Node: n.ID, Field: "config", Message: fmt.Sprintf("引用 {{%s}}：节点 %s 只输出 %s%s", ref, parts[0], strings.Join(fields, " / "), hint)})
		}
	})
	return out
}

func each(nodes []Node, fn func(*Node)) {
	for i := range nodes {
		fn(&nodes[i])
		if b := body(&nodes[i]); b != nil {
			each(b.Nodes, fn)
		}
	}
}

func (v *validator) containerConfig(n *Node, config func(any) bool, depth int) {
	if n.TimeoutSeconds != 0 {
		v.add(n.ID, "timeout_seconds", "%s 节点不能设，请设在循环体的节点上", n.Type)
	}
	if n.OnCrash != "" {
		v.add(n.ID, "on_crash", "%s 节点不能设，请设在循环体的节点上", n.Type)
	}
	var b Body
	if n.Type == TypeIterate {
		var c IterateConfig
		if !config(&c) {
			return
		}
		b = c.Body
		if s, isText := c.Items.(string); c.Items == nil || isText && !hasRef(s) {
			v.add(n.ID, "config.items", "要引用一个数组")
		}
		if c.Parallel < 0 || c.Parallel > maxItemParallel {
			v.add(n.ID, "config.parallel", "要在 0–%d 之间", maxItemParallel)
		}
		if c.OnItemError != "" && c.OnItemError != "null" && c.OnItemError != "skip" {
			v.add(n.ID, "config.on_item_error", "只能是 null、skip 或不填")
		}
	} else {
		var c LoopConfig
		if !config(&c) {
			return
		}
		b = c.Body
		if c.Max < 1 || c.Max > maxRounds {
			v.add(n.ID, "config.max", "要在 1–%d 之间", maxRounds)
		}
		for name := range c.Vars {
			if !handleID.MatchString(name) || name == "index" || name == "count" {
				v.add(n.ID, "config.vars", "变量名 %q 无效：只含字母、数字、下划线和连字符，且不能是 index 或 count", name)
			}
		}
		if c.Until != nil {
			v.condition(n.ID, "config.until", *c.Until)
		}
	}
	if depth >= maxDepth {
		v.add(n.ID, "config.body", "最多嵌套 %d 层", maxDepth)
		return
	}
	v.collect(b.Nodes, b.Edges, n.ID, "config.body.", depth+1)
}

// outcome 是一张图推进到不能再推进时的结论。
type outcome struct {
	status  string // succeeded / failed / waiting
	output  json.RawMessage
	message string
}

// journal 是本次领取期间所有节点的最新状态，容器重试和各轮次共用。
type journal struct {
	mu    sync.Mutex
	nodes map[string]store.WorkflowNode
	conv  map[string]any
	// assigning 让赋值节点逐个执行；lastAssign 是上一次赋值的完成时间，只在持有它时读写。
	assigning  sync.Mutex
	lastAssign time.Time
}

// tick 保证每次赋值的完成时间（毫秒精度）严格递增，恢复时才能按时间还原先后。
func (j *journal) tick() {
	now := time.Now().UTC().Truncate(time.Millisecond)
	if !now.After(j.lastAssign) {
		time.Sleep(min(j.lastAssign.Sub(now)+time.Millisecond, time.Second))
	}
}

// newJournal 从数据库里的状态恢复，会话变量按当时赋值的先后重新算一遍。
func newJournal(spec *Spec, saved []store.WorkflowNode, conv map[string]any) *journal {
	j := &journal{nodes: make(map[string]store.WorkflowNode, len(saved)), conv: map[string]any{}}
	for _, f := range spec.conversation() {
		j.conv[f.Name] = f.Default
		if v, ok := conv[f.Name]; ok {
			j.conv[f.Name] = v
		}
	}
	types := map[string]string{}
	spec.Each(func(n *Node) { types[n.ID] = n.Type })
	var assigned []store.WorkflowNode
	for _, n := range saved {
		j.nodes[n.NodeID] = n
		id := n.NodeID[strings.LastIndexByte(n.NodeID, '.')+1:]
		if types[id] == TypeAssign && n.Status == store.WorkflowSucceeded && n.FinishedAt != nil {
			assigned = append(assigned, n)
		}
	}
	slices.SortStableFunc(assigned, func(a, b store.WorkflowNode) int { return a.FinishedAt.Compare(*b.FinishedAt) })
	for _, n := range assigned {
		_ = j.assign(n.Output)
		j.lastAssign = *n.FinishedAt
	}
	return j
}

func (j *journal) conversation() map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	return maps.Clone(j.conv)
}

func (j *journal) assign(output json.RawMessage) error {
	v, err := decodeOutput(output)
	if err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	maps.Copy(j.conv, v)
	return nil
}

func (j *journal) get(id string) *store.WorkflowNode {
	j.mu.Lock()
	defer j.mu.Unlock()
	n, ok := j.nodes[id]
	if !ok {
		return nil
	}
	return &n
}

func (j *journal) put(n *store.WorkflowNode) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.nodes[n.NodeID] = *n
}

// container 执行一个迭代或循环节点。scope 是启动时的上游输出快照。
// waiting 表示循环体里有节点在等人处理，容器保持 running，处理完再从这里接着跑。
func (x *execution) container(n *Node, st *store.WorkflowNode, config json.RawMessage, scope map[string]any) (output any, waiting bool, err error) {
	run := func(ctx context.Context, index int, name string, vars map[string]any) (*outcome, error) {
		ctx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		b := body(n)
		outputs := maps.Clone(scope)
		outputs[name] = vars
		child := &execution{
			engine: x.engine, run: x.run, ctx: ctx, cancel: cancel, results: make(chan result), journal: x.journal, context: x.context,
			spec: &Spec{Version: SpecVersion, Nodes: b.Nodes, Edges: b.Edges}, inputs: json.RawMessage(`{}`),
			prefix: fmt.Sprintf("%s%s[%d].", x.prefix, n.ID, index), outputs: outputs, retry: x.retry || st.Attempt > 1,
		}
		return child.walk()
	}
	if n.Type == TypeLoop {
		return x.loop(n, config, scope, run)
	}
	return x.iterate(config, run)
}

type runRound func(ctx context.Context, index int, name string, vars map[string]any) (*outcome, error)

func (x *execution) iterate(config json.RawMessage, run runRound) (any, bool, error) {
	var c IterateConfig
	if err := decodeStrict(config, &c); err != nil {
		return nil, false, Permanent(err)
	}
	items, ok := c.Items.([]any)
	if !ok && c.Items != nil {
		return nil, false, Permanent(errors.New("items 必须是数组"))
	}
	if len(items) > maxItems {
		return nil, false, Permanent(fmt.Errorf("最多迭代 %d 项，现在有 %d 项", maxItems, len(items)))
	}
	ctx, cancel := context.WithCancelCause(x.ctx)
	defer cancel(nil)
	outcomes, failures := make([]*outcome, len(items)), make([]error, len(items))
	slots := make(chan struct{}, max(c.Parallel, 1))
	var wg sync.WaitGroup
	for i, item := range items {
		slots <- struct{}{}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			outcomes[i], failures[i] = run(ctx, i, refIter, map[string]any{"item": item, "index": json.Number(strconv.Itoa(i))})
			switch {
			case failures[i] != nil:
				cancel(failures[i])
			case outcomes[i].status == store.WorkflowFailed && c.OnItemError == "":
				cancel(ErrAborted)
			}
		})
	}
	wg.Wait()
	// 先报真正失败的那一项，而不是被它连带取消的。
	for _, o := range outcomes {
		if o != nil && o.status == store.WorkflowFailed && c.OnItemError == "" {
			return nil, false, errors.New(o.message)
		}
	}
	for _, err := range failures {
		if err != nil {
			return nil, false, roundError{err}
		}
	}
	if x.ctx.Err() != nil {
		return nil, false, roundError{context.Cause(x.ctx)}
	}
	collected := []any{}
	failed := 0
	for _, o := range outcomes {
		switch o.status {
		case store.WorkflowWaiting:
			return nil, true, nil
		case store.WorkflowFailed:
			failed++
			if c.OnItemError == "null" {
				collected = append(collected, nil)
			}
		default:
			v, err := decodeOutput(o.output)
			if err != nil {
				return nil, false, Permanent(err)
			}
			if c.Output == "" {
				collected = append(collected, v)
			} else {
				collected = append(collected, v[c.Output])
			}
		}
	}
	if c.Flatten {
		collected = flatten(collected)
	}
	return map[string]any{"items": collected, "count": len(collected), "failed": failed}, false, nil
}

func flatten(items []any) []any {
	out := []any{}
	for _, item := range items {
		list, ok := item.([]any)
		if !ok && item != nil {
			return items
		}
		out = append(out, list...)
	}
	return out
}

func (x *execution) loop(n *Node, config json.RawMessage, scope map[string]any, run runRound) (any, bool, error) {
	var c LoopConfig
	if err := decodeStrict(config, &c); err != nil {
		return nil, false, Permanent(err)
	}
	var original struct {
		Until json.RawMessage `json:"until"`
	}
	if err := json.Unmarshal(n.Config, &original); err != nil {
		return nil, false, Permanent(err)
	}
	vars := maps.Clone(c.Vars)
	if vars == nil {
		vars = map[string]any{}
	}
	count := 0
	for count < c.Max {
		round := maps.Clone(vars)
		round["index"] = json.Number(strconv.Itoa(count))
		o, err := run(x.ctx, count, refLoop, round)
		if err != nil {
			return nil, false, roundError{err}
		}
		switch o.status {
		case store.WorkflowWaiting:
			return nil, true, nil
		case store.WorkflowFailed:
			return nil, false, errors.New(o.message)
		}
		out, err := decodeOutput(o.output)
		if err != nil {
			return nil, false, Permanent(err)
		}
		for name := range vars {
			if v, ok := out[name]; ok {
				vars[name] = v
			}
		}
		count++
		if original.Until == nil {
			continue
		}
		outputs, seen := maps.Clone(scope), maps.Clone(vars)
		seen["index"] = round["index"]
		outputs[refLoop] = seen
		stop, err := evalTemplated(original.Until, outputs)
		if err != nil {
			return nil, false, Permanent(fmt.Errorf("退出条件：%w", err))
		}
		if stop {
			break
		}
	}
	vars["count"] = count
	return vars, false, nil
}

func evalTemplated(raw json.RawMessage, outputs map[string]any) (bool, error) {
	var v any
	if err := decodeStrict(raw, &v); err != nil {
		return false, err
	}
	v, err := walkStrings(v, func(s string) (any, error) { return expand(s, outputs) })
	if err != nil {
		return false, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return false, err
	}
	var c IfConfig
	if err := decodeStrict(b, &c); err != nil {
		return false, err
	}
	return evalIf(c)
}

// roundError 是停机、接管或数据库故障打断了容器，不是业务失败。
type roundError struct{ error }

func (e roundError) Unwrap() error { return e.error }
