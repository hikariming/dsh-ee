package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/mcp"
	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// 把工作流当工具用（docs/workflow-engine.md §13）：流程里的 workflow 节点、assistant 节点的工具，
// 以及员工在自己的 DSH 里经 /mcp 调用。三处都新建一条普通的运行，用的是运行者本人的权限。

const (
	maxSubDepth = 5
	subTimeout  = time.Hour
	flowConn    = "flow"
)

type subCall struct {
	workflowID int64
	inputs     map[string]any
	key        string
	parent     int64
	depth      int
	// readOnly 为真时拒绝会写入外部数据的流程。
	readOnly bool
}

// callable 返回这个人能当工具用的那个版本。
func (s *Server) callable(ctx context.Context, v viewer, id int64) (*store.Workflow, int, *workflow.Spec, json.RawMessage, error) {
	wf, err := s.store.Workflow(ctx, id)
	if err != nil && !notFound(err) {
		return nil, 0, nil, nil, err
	}
	version := 0
	if err == nil {
		version = usableVersion(v, wf)
	}
	switch {
	case version == 0:
		return nil, 0, nil, nil, workflow.Permanent(fmt.Errorf("工作流 %d 不存在、没有发布，或运行者没有权限", id))
	case wf.Mode != store.WorkflowModeFlow:
		return nil, 0, nil, nil, workflow.Permanent(fmt.Errorf("「%s」是对话流程，不能当工具调用", wf.Name))
	}
	saved, err := s.store.WorkflowVersion(ctx, id, version)
	if err != nil {
		return nil, 0, nil, nil, err
	}
	spec, err := workflow.Parse(saved.Spec)
	if err != nil {
		return nil, 0, nil, nil, workflow.Permanent(err)
	}
	return wf, version, spec, saved.Spec, nil
}

// workflowWrites 判断流程（连同它调用的其他流程）会不会写入外部数据。看不了的按会写算。
func (s *Server) workflowWrites(ctx context.Context, v viewer, spec *workflow.Spec, depth int) bool {
	return s.specWrites(ctx, v, spec, depth, map[[2]int64]bool{})
}

// specWrites 记住同一层查过的流程，重复引用不再查一遍。
func (s *Server) specWrites(ctx context.Context, v viewer, spec *workflow.Spec, depth int, seen map[[2]int64]bool) bool {
	nodes, subs := spec.Writes()
	if len(nodes) > 0 || depth > maxSubDepth {
		return true
	}
	return slices.ContainsFunc(subs, func(id int64) bool {
		key := [2]int64{id, int64(depth)}
		writes, ok := seen[key]
		if !ok {
			_, _, sub, _, err := s.callable(ctx, v, id)
			writes = err != nil || s.specWrites(ctx, v, sub, depth+1, seen)
			seen[key] = writes
		}
		return writes
	})
}

// startSub 新建一条子运行；同一个 key 已经建过就返回原来那条。
func (s *Server) startSub(ctx context.Context, v viewer, c subCall) (*store.WorkflowRun, error) {
	run, err := s.store.WorkflowRunByKey(ctx, v.user.ID, c.key)
	if err == nil || !notFound(err) {
		return run, err
	}
	if c.depth > maxSubDepth {
		return nil, workflow.Permanent(fmt.Errorf("工作流互相调用超过 %d 层", maxSubDepth))
	}
	wf, version, spec, raw, err := s.callable(ctx, v, c.workflowID)
	if err != nil {
		return nil, err
	}
	human := false
	spec.Each(func(n *workflow.Node) { human = human || n.Type == workflow.TypeHuman })
	if human {
		return nil, workflow.Permanent(fmt.Errorf("「%s」里有人工节点，不能当工具调用", wf.Name))
	}
	if c.readOnly && s.workflowWrites(ctx, v, spec, c.depth) {
		return nil, workflow.Permanent(fmt.Errorf("「%s」会写入数据，不能交给模型自己调用；请改用单独的工作流节点", wf.Name))
	}
	if c.inputs == nil {
		c.inputs = map[string]any{}
	}
	inputs, err := json.Marshal(startedInputs(spec, c.inputs))
	if err != nil {
		return nil, workflow.Permanent(err)
	}
	run, err = s.enqueueWorkflow(ctx, store.WorkflowRun{OwnerID: v.user.ID, WorkflowID: wf.ID, Version: version, Source: store.WorkflowSourceSub,
		Spec: raw, Inputs: inputs, IdempotencyKey: c.key, ParentRunID: c.parent, Depth: c.depth})
	var invalid workflow.ValidationError
	if errors.As(err, &invalid) {
		err = workflow.Permanent(fmt.Errorf("「%s」：%w", wf.Name, err))
	}
	return run, err
}

// runSub 运行并等到结束。ctx 结束时返回它的原因，子运行怎么办由调用方决定。
func (s *Server) runSub(ctx context.Context, v viewer, c subCall) (map[string]any, error) {
	var run *store.WorkflowRun
	for {
		var err error
		if run == nil {
			run, err = s.startSub(ctx, v, c)
		} else {
			var status string
			if status, err = s.store.WorkflowRunStatus(ctx, run.ID); err == nil && status != run.Status {
				run, err = s.store.WorkflowRun(ctx, run.ID, v.user.ID)
			}
		}
		switch {
		case ctx.Err() != nil:
			return nil, context.Cause(ctx)
		case errors.Is(err, store.ErrWorkflowQueueFull):
			run = nil
		case err != nil:
			return nil, err
		case run.Status == store.WorkflowSucceeded:
			out, err := subOutput(run.Outputs)
			if _, taken := out["run_id"]; err == nil && !taken {
				out["run_id"] = run.ID // 运行记录里据此跳到子运行
			}
			return out, err
		case run.Status == store.WorkflowFailed:
			return nil, fmt.Errorf("子工作流运行 %d 失败：%s", run.ID, run.Error)
		case run.Status == store.WorkflowCanceled:
			return nil, workflow.Permanent(fmt.Errorf("子工作流运行 %d 已被取消", run.ID))
		case time.Since(run.CreatedAt) > subTimeout:
			s.stopQuietly(ctx, run.ID, v.user.ID)
			return nil, workflow.Permanent(fmt.Errorf("子工作流运行 %d 超过 %d 分钟没有结束，已取消", run.ID, int(subTimeout.Minutes())))
		}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-time.After(watchEvery):
		}
	}
}

// subOutput 把子流程的输出摊平到节点输出上，另加一份文本。
func subOutput(raw json.RawMessage) (map[string]any, error) {
	out := map[string]any{}
	if len(raw) > 0 {
		if err := workflow.Decode(raw, &out); err != nil {
			return nil, err
		}
	}
	if _, taken := out["text"]; !taken {
		text := string(raw)
		if len(out) == 1 {
			for _, v := range out {
				if one, ok := v.(string); ok {
					text = one
				}
			}
		}
		out["text"] = text
	}
	return out, nil
}

func (s *Server) stopQuietly(ctx context.Context, id, owner int64) {
	c, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	if err := s.stopWorkflow(c, id, owner); err != nil && !errors.Is(err, store.ErrConflict) && !notFound(err) {
		s.log.Warn("取消子工作流失败", "workflow_run", id, "err", err)
	}
}

type workflowSub struct{ s *Server }

// Replay：子运行有自己的租约和断点，崩溃后按幂等键接上原来那条。
func (workflowSub) Replay() workflow.Replay { return workflow.ReplayAttach }

func (e workflowSub) Execute(ctx context.Context, t workflow.Task) (any, error) {
	var c workflow.SubConfig
	if err := workflow.Decode(t.Config, &c); err != nil {
		return nil, workflow.Permanent(err)
	}
	return e.s.subFrom(ctx, t, subCall{workflowID: c.WorkflowID, inputs: c.Inputs, key: t.Key})
}

// subFrom 从流程的一个节点里调用另一个流程。
func (s *Server) subFrom(ctx context.Context, t workflow.Task, c subCall) (map[string]any, error) {
	v, err := s.workflowViewer(ctx, t.OwnerID)
	if err != nil {
		return nil, err
	}
	parent, err := s.store.WorkflowRun(ctx, t.RunID, t.OwnerID)
	if err != nil {
		return nil, err
	}
	c.parent, c.depth = parent.ID, parent.Depth+1
	defer t.Idle()()
	out, err := s.runSub(ctx, v, c)
	if ctx.Err() != nil {
		s.abandonSub(ctx, t, c.key)
	}
	return out, err
}

// abandonSub 在上级失败、超时或取消时取消子运行；停机或换实例时不动它，接手的一方还要接着等。
func (s *Server) abandonSub(ctx context.Context, t workflow.Task, key string) {
	c, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	if cause := context.Cause(ctx); !errors.Is(cause, workflow.ErrAborted) && !errors.Is(cause, context.DeadlineExceeded) {
		run, err := s.store.WorkflowRun(c, t.RunID, t.OwnerID)
		if err != nil || run.Status != store.WorkflowCanceled && run.Status != store.WorkflowFailed {
			return
		}
	}
	if run, err := s.store.WorkflowRunByKey(c, t.OwnerID, key); err == nil {
		s.stopQuietly(c, run.ID, t.OwnerID)
	}
}

// toolKey 让同一次尝试里参数相同的调用接上同一条运行。
func toolKey(t workflow.Task, name string, args json.RawMessage) string {
	return fmt.Sprintf("sub:%x", sha256.Sum256([]byte(t.Key+"\n"+name+"\n"+string(args))))
}

// fieldsSchema 把流程的输入声明转成 JSON Schema；有必填的文件时模型没法填，返回 false。
func fieldsSchema(fields []workflow.Field) (map[string]any, bool) {
	props, required := map[string]any{}, []string{}
	for _, f := range fields {
		p := map[string]any{}
		switch f.Type {
		case "file", "files":
			if f.Required {
				return nil, false
			}
			continue
		case "number", "boolean":
			p["type"] = f.Type
		case "json":
		default:
			p["type"] = "string"
			if f.Type == "select" {
				p["enum"] = f.Options
			}
			if f.MaxLength > 0 {
				p["maxLength"] = f.MaxLength
			}
		}
		if about := strings.TrimSpace(f.Label + " " + f.Hint); about != "" {
			p["description"] = about
		}
		props[f.Name] = p
		if f.Required {
			required = append(required, f.Name)
		}
	}
	return map[string]any{"type": "object", "properties": props, "required": required}, true
}

// ---- 在 DSH 里调用 ----

type flowTool struct {
	ID          int64          `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Inputs      map[string]any `json:"inputs"`
	// Writes 为真时会修改外部系统的数据。
	Writes bool `json:"writes"`
	fields []workflow.Field
}

// flowTools 列出这个人能当工具用的流程；limit 为 0 时不限。必填文件的流程只有 nodes 为真（给流程里的节点选）时才列。
func (s *Server) flowTools(ctx context.Context, v viewer, limit int, nodes bool) ([]flowTool, error) {
	out := []flowTool{}
	if !s.workflowEnabled() {
		return out, nil
	}
	list, err := s.store.Workflows(ctx, v.user.ID)
	if err != nil {
		return nil, err
	}
	for _, wf := range list {
		if wf.Mode != store.WorkflowModeFlow || wf.Suspended || usableVersion(v, wf) == 0 {
			continue
		}
		_, _, spec, _, err := s.callable(ctx, v, wf.ID)
		if err != nil {
			s.log.Warn("读取工作流失败，不作为工具列出", "workflow", wf.ID, "err", err)
			continue
		}
		schema, ok := fieldsSchema(spec.Fields())
		human := false
		spec.Each(func(n *workflow.Node) { human = human || n.Type == workflow.TypeHuman })
		if (!ok && !nodes) || human {
			continue
		}
		if out = append(out, flowTool{wf.ID, wf.Name, wf.Description, schema, s.workflowWrites(ctx, v, spec, 0), spec.Fields()}); len(out) == limit {
			break
		}
	}
	return out, nil
}

// flowToolDefs 只给三个固定的工具：流程多了也不会把模型的工具清单撑大。没有可用的流程时一个也不给。
func (s *Server) flowToolDefs(ctx context.Context, v viewer) ([]map[string]any, error) {
	any, err := s.flowTools(ctx, v, 1, false)
	if err != nil || len(any) == 0 {
		return nil, err
	}
	object := func(required []string, props map[string]map[string]string) map[string]interface{} {
		return map[string]interface{}{"type": "object", "properties": props, "required": required}
	}
	return []map[string]interface{}{
		{"name": flowConn + "__list", "description": "【工作流】列出当前员工能运行的工作流：id、用途、要填的输入（JSON Schema），以及会不会修改外部数据（writes）。",
			"inputSchema": object([]string{}, map[string]map[string]string{}), "annotations": map[string]bool{"readOnlyHint": true}},
		{"name": flowConn + "__run", "description": "【工作流】运行一个工作流。先用 " + flowConn + "__list 查 id 和输入。最多等 90 秒，没跑完就返回 run_id，用 " + flowConn + "__result 接着查，不要重复运行。",
			"inputSchema": object([]string{"id"}, map[string]map[string]string{"id": {"type": "integer", "description": "工作流 id"}, "inputs": {"type": "object", "description": "按该工作流的 inputs 填写"}}),
			"annotations": map[string]bool{"readOnlyHint": false}},
		{"name": flowConn + "__result", "description": "【工作流】查一次运行的状态和结果；还在运行时最多再等 90 秒。",
			"inputSchema": object([]string{"run_id"}, map[string]map[string]string{"run_id": {"type": "integer", "description": flowConn + "__run 返回的 run_id"}}), "annotations": map[string]bool{"readOnlyHint": true}},
	}, nil
}

// isFlowTool 没启用工作流时一律返回 false：老版本里可能已经有名叫 flow 的连接，不能抢它的工具。
func (s *Server) isFlowTool(name string) bool {
	return s.workflowEnabled() && (name == flowConn+"__list" || name == flowConn+"__run" || name == flowConn+"__result")
}

const flowWait = 90 * time.Second

func (s *Server) flowCall(r *http.Request, v viewer, name string, raw json.RawMessage) json.RawMessage {
	ctx := r.Context()
	fail := func(err error) json.RawMessage {
		var invalid workflow.ValidationError
		switch {
		case notFound(err):
			return mcp.TextResult("没有这次运行", true)
		case errors.Is(err, store.ErrWorkflowSuspended):
			return mcp.TextResult(suspendedText, true)
		case errors.Is(err, errWorkflowOwner), errors.Is(err, store.ErrWorkflowQueueFull), errors.As(err, &invalid), workflow.IsPermanent(err):
			return mcp.TextResult(err.Error(), true)
		}
		s.log.Error("工作流工具出错", "tool", name, "err", err)
		return mcp.TextResult("服务器内部错误", true)
	}
	if !s.workflowEnabled() {
		return mcp.TextResult("没有启用工作流", true)
	}
	var in struct {
		ID     int64          `json:"id"`
		Inputs map[string]any `json:"inputs"`
		RunID  int64          `json:"run_id"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return mcp.TextResult("参数不对："+err.Error(), true)
		}
	}
	id := in.RunID
	switch name {
	case flowConn + "__list":
		list, err := s.flowTools(ctx, v, 0, false)
		if err != nil {
			return fail(err)
		}
		return jsonText(map[string]any{"workflows": list}, false)
	case flowConn + "__run":
		wf, _, spec, _, err := s.callable(ctx, v, in.ID)
		if err != nil {
			return fail(err)
		}
		if mode := s.writeConfirmMode(ctx); mode != confirmOff && (mode == confirmAlways || !v.isDSHToken()) && s.workflowWrites(ctx, v, spec, 0) {
			if ask := s.askConfirmation(r, v, 0, 0, name+":"+strconv.FormatInt(wf.ID, 10), "工作流「"+wf.Name+"」会修改外部系统的数据，要先由你本人在网页上确认，现在还没有执行。", raw); ask != nil {
				return ask
			}
		}
		run, err := s.startSub(ctx, v, subCall{workflowID: in.ID, inputs: in.Inputs, key: "mcp:" + store.NewUUID()})
		if err != nil {
			return fail(err)
		}
		s.audit(r, "workflow.tool.run", strconv.FormatInt(wf.ID, 10), map[string]any{"run": run.ID})
		id = run.ID
	}
	run, err := s.store.WorkflowRun(ctx, id, v.user.ID)
	if err != nil {
		return fail(err)
	}
	for start := time.Now(); ctx.Err() == nil && (run.Status == store.WorkflowQueued || run.Status == store.WorkflowRunning) && time.Since(start) < flowWait; {
		select {
		case <-ctx.Done():
		case <-time.After(watchEvery):
		}
		if run, err = s.store.WorkflowRun(ctx, id, v.user.ID); err != nil {
			return fail(err)
		}
	}
	out := map[string]any{"run_id": run.ID, "status": run.Status}
	if run.Error != "" {
		out["error"] = run.Error
	}
	if run.Outputs != nil {
		out["outputs"] = run.Outputs
	}
	return jsonText(out, run.Status == store.WorkflowFailed)
}
