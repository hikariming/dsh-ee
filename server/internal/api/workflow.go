package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// AI 工作流接口（docs/workflow-engine.md §7）。只能操作自己的运行，管理员也看不到别人的内容。

func (s *Server) workflowAvailable(w http.ResponseWriter) bool {
	if !s.workflowEnabled() {
		writeErr(w, http.StatusNotFound, "工作流未启用")
		return false
	}
	return true
}

func (s *Server) workflowError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid workflow.ValidationError
	switch {
	case errors.As(err, &invalid):
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "流程无效：" + invalid.Error(), "problems": invalid})
	case notFound(err):
		writeErr(w, http.StatusNotFound, "运行或节点不存在")
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "运行状态已变化，或幂等键已用于其他内容")
	case errors.Is(err, store.ErrWorkflowQueueFull):
		writeErr(w, http.StatusTooManyRequests, "未结束的工作流运行已达上限")
	default:
		s.internalErr(w, r, err)
	}
}

func (s *Server) handleWorkflowSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.workflowAvailable(w) {
		return
	}
	var in struct {
		Spec           json.RawMessage `json:"spec"`
		Inputs         json.RawMessage `json:"inputs"`
		IdempotencyKey string          `json:"idempotency_key"`
	}
	if !readJSONLimit(w, r, &in, 2<<20) {
		return
	}
	if len(in.IdempotencyKey) > 100 {
		writeErr(w, http.StatusBadRequest, "幂等键最长 100 字节")
		return
	}
	if len(in.Inputs) == 0 {
		in.Inputs = json.RawMessage(`{}`)
	}
	spec, err := workflow.Parse(in.Spec)
	if err == nil {
		err = workflow.CheckInputs(in.Inputs)
	}
	if err == nil && s.opts.Runtime.Provider == nil {
		var problems workflow.ValidationError
		spec.Each(func(n *workflow.Node) {
			if n.Type == workflow.TypeCode || n.Type == workflow.TypeAgent {
				problems = append(problems, workflow.Problem{Node: n.ID, Field: "type", Message: "需要先启用云端运行时"})
			}
		})
		if problems != nil {
			err = problems
		}
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	u, err := s.runtimeEmployee(r.Context(), currentUser(r).ID)
	if notFound(err) {
		writeErr(w, http.StatusForbidden, "只有拥有模型权限的普通员工账号可以运行工作流")
		return
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	run, err := s.store.CreateWorkflowRun(r.Context(), store.WorkflowRun{
		OwnerID: u.ID, Spec: compactJSON(in.Spec), Inputs: compactJSON(in.Inputs), IdempotencyKey: in.IdempotencyKey,
	})
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.run.create", strconv.FormatInt(run.ID, 10), map[string]any{"nodes": len(spec.Nodes)})
	writeJSON(w, http.StatusAccepted, run)
}

// compactJSON 去掉空白，让幂等比较不受排版影响；raw 已经校验过。
func compactJSON(raw json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return raw
	}
	return b.Bytes()
}

func (s *Server) handleWorkflowRun(w http.ResponseWriter, r *http.Request) {
	if !s.workflowAvailable(w) {
		return
	}
	run, err := s.store.WorkflowRun(r.Context(), runtimeID(r, "id"), currentUser(r).ID)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	nodes, err := s.store.WorkflowNodes(r.Context(), run.ID)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	events, err := s.store.WorkflowEvents(r.Context(), run.ID)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run, "nodes": nodes, "events": events})
}

func (s *Server) handleWorkflowCancel(w http.ResponseWriter, r *http.Request) {
	if !s.workflowAvailable(w) {
		return
	}
	id, owner := runtimeID(r, "id"), currentUser(r).ID
	if err := s.store.CancelWorkflowRun(r.Context(), id, owner); err != nil {
		s.workflowError(w, r, err)
		return
	}
	// 执行它的实例可能刚好崩溃了，所以这里直接取消云任务，不只依赖执行器自己收尾。
	nodes, err := s.store.WorkflowNodes(r.Context(), id)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	for _, n := range nodes {
		if n.Status == store.WorkflowCanceled {
			s.cancelWorkflowTask(r.Context(), owner, workflow.TaskKey(id, n.NodeID, n.Attempt))
		}
	}
	s.audit(r, "workflow.run.cancel", strconv.FormatInt(id, 10), nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleWorkflowResolve(w http.ResponseWriter, r *http.Request) {
	if !s.workflowAvailable(w) {
		return
	}
	var in struct {
		Action string          `json:"action"`
		Output json.RawMessage `json:"output"`
	}
	if !readJSONLimit(w, r, &in, workflow.MaxDataBytes+1024) {
		return
	}
	status := map[string]string{"retry": store.WorkflowPending, "complete": store.WorkflowSucceeded, "fail": store.WorkflowFailed}[in.Action]
	if status == "" {
		writeErr(w, http.StatusBadRequest, "action 只能是 retry、complete 或 fail")
		return
	}
	if (in.Action == "complete") != (len(in.Output) > 0) || in.Output != nil && workflow.CheckInputs(in.Output) != nil {
		writeErr(w, http.StatusBadRequest, "complete 必须带 output（JSON 对象，不超过 1 MiB），其他操作不能带")
		return
	}
	id, node := runtimeID(r, "id"), r.PathValue("node")
	if err := s.store.ResolveWorkflowNode(r.Context(), id, currentUser(r).ID, node, status, in.Output); err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.node.resolve", strconv.FormatInt(id, 10), map[string]any{"node": node, "action": in.Action})
	w.WriteHeader(http.StatusNoContent)
}
