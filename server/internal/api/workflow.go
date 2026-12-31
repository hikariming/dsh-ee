package api

import (
	"bytes"
	"context"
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
	case errors.Is(err, errChatBusy):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, errWorkflowOwner):
		writeErr(w, http.StatusForbidden, err.Error())
	case errors.As(err, &invalid):
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "流程无效：" + invalid.Error(), "problems": invalid})
	case notFound(err):
		writeErr(w, http.StatusNotFound, "工作流、运行或节点不存在")
	case errors.Is(err, store.ErrWorkflowSuspended):
		writeErr(w, http.StatusForbidden, suspendedText)
	case errors.Is(err, store.ErrWorkflowMoved):
		writeErr(w, http.StatusConflict, "工作流刚换了所有者，请重试")
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "运行状态已变化，或幂等键已用于其他内容")
	case errors.Is(err, store.ErrWorkflowQueueFull):
		writeErr(w, http.StatusTooManyRequests, "未结束的工作流运行已达上限")
	default:
		s.internalErr(w, r, err)
	}
}

func (s *Server) handleWorkflowSubmit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Spec           json.RawMessage `json:"spec"`
		Inputs         json.RawMessage `json:"inputs"`
		IdempotencyKey string          `json:"idempotency_key"`
	}
	if !readJSONLimit(w, r, &in, 2<<20) {
		return
	}
	if !s.canCreateWorkflow(w, r) {
		return
	}
	s.startWorkflow(w, r, store.WorkflowRun{Spec: in.Spec, Inputs: in.Inputs, IdempotencyKey: in.IdempotencyKey})
}

// startWorkflow 校验流程、输入和提交者，然后以当前用户的身份排队运行。
func (s *Server) startWorkflow(w http.ResponseWriter, r *http.Request, run store.WorkflowRun) {
	run.OwnerID = currentUser(r).ID
	created, err := s.enqueueWorkflow(r.Context(), run)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.run.create", strconv.FormatInt(created.ID, 10), map[string]any{"workflow": run.WorkflowID, "version": run.Version, "source": run.Source})
	created.Spec = nil // 使用者不该从这里看到别人共享的流程内容
	writeJSON(w, http.StatusAccepted, created)
}

const suspendedText = "管理员停用了这个工作流"

var errWorkflowOwner = errors.New("只有拥有模型权限的普通员工账号可以运行工作流")

func (s *Server) enqueueWorkflow(ctx context.Context, run store.WorkflowRun) (*store.WorkflowRun, error) {
	ready, err := s.prepareWorkflow(ctx, run)
	if err != nil {
		return nil, err
	}
	created, err := s.store.CreateWorkflowRun(ctx, *ready)
	if err == nil {
		s.kickWorkflows()
	}
	return created, err
}

// prepareWorkflow 做提交前的全部检查，返回可以直接入库的运行。
func (s *Server) prepareWorkflow(ctx context.Context, run store.WorkflowRun) (*store.WorkflowRun, error) {
	if len(run.IdempotencyKey) > 100 {
		return nil, workflow.ValidationError{{Field: "idempotency_key", Message: "最长 100 字节"}}
	}
	if len(run.Inputs) == 0 {
		run.Inputs = json.RawMessage(`{}`)
	}
	spec, err := workflow.Parse(run.Spec)
	if err != nil {
		return nil, err
	}
	if run.Inputs, err = spec.PrepareInputs(run.Inputs); err != nil {
		return nil, err
	}
	if problems := s.runtimeProblems(spec); problems != nil {
		return nil, problems
	}
	if err := s.checkWorkflowSecrets(ctx, run.WorkflowID, spec); err != nil {
		return nil, err
	}
	// 草稿可以随便改，协作者能把密钥发到任何地址；所以用到密钥的草稿只有所有者能试运行。
	if run.WorkflowID > 0 && run.Source == store.WorkflowSourceDebug && len(spec.Secrets()) > 0 {
		wf, err := s.store.Workflow(ctx, run.WorkflowID)
		if err != nil {
			return nil, err
		}
		if wf.OwnerID != run.OwnerID {
			return nil, workflow.ValidationError{{Field: "secret", Message: "流程用到了所有者的密钥，只有所有者能试运行草稿。不用密钥的节点可以单独调试"}}
		}
	}
	if _, err := s.runtimeEmployee(ctx, run.OwnerID); err != nil {
		if notFound(err) {
			return nil, errWorkflowOwner
		}
		return nil, err
	}
	run.Spec, run.Inputs = compactJSON(run.Spec), compactJSON(run.Inputs)
	return &run, nil
}

// runtimeProblems 指出当前部署跑不了的节点。
func (s *Server) runtimeProblems(spec *workflow.Spec) workflow.ValidationError {
	var problems workflow.ValidationError
	if s.opts.Runtime.Provider == nil {
		spec.Each(func(n *workflow.Node) {
			if n.Type == workflow.TypeAgent {
				problems = append(problems, workflow.Problem{Node: n.ID, Field: "type", Message: "需要先启用云端运行时"})
			}
		})
	}
	// 导入时没有对应关系的地方先写成 todo，处理完之前不能发布。
	spec.Each(func(n *workflow.Node) {
		var c struct{ Model, Connection, Language string }
		_ = json.Unmarshal(n.Config, &c)
		if c.Model == "todo" {
			problems = append(problems, workflow.Problem{Node: n.ID, Field: "config.model", Message: "还没有选模型"})
		}
		if n.Type == workflow.TypeCode && c.Language != "" && c.Language != workflow.LangJavaScript {
			problems = append(problems, workflow.Problem{Node: n.ID, Field: "config.source", Message: "导入的 " + c.Language + " 代码还没有改写成 JavaScript，可以让助手改写"})
		}
		if n.Type == workflow.TypeTool && c.Connection == "todo" {
			problems = append(problems, workflow.Problem{Node: n.ID, Field: "config.tool", Message: "导入后还没有选对应的工具"})
		}
	})
	return problems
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
	if run.WorkflowID > 0 {
		// 运行别人共享的流程时，看得到进度和结果，看不到流程内容。
		wf, err := s.store.Workflow(r.Context(), run.WorkflowID)
		if err != nil && !notFound(err) {
			s.workflowError(w, r, err)
			return
		}
		if err != nil || wf.OwnerID != run.OwnerID && !(run.Source == store.WorkflowSourceDebug && canEditWorkflow(wf, run.OwnerID)) {
			run.Spec = nil
			for i := range nodes {
				nodes[i].Input, nodes[i].Output = nil, nil
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run, "nodes": nodes, "events": events})
}

func (s *Server) handleWorkflowCancel(w http.ResponseWriter, r *http.Request) {
	id := runtimeID(r, "id")
	if err := s.stopWorkflow(r.Context(), id, currentUser(r).ID); err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.run.cancel", strconv.FormatInt(id, 10), nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) stopWorkflow(ctx context.Context, id, owner int64) error {
	if err := s.store.CancelWorkflowRun(ctx, id, owner); err != nil {
		return err
	}
	// 执行它的实例可能刚好崩溃了，所以这里直接取消云任务，不只依赖执行器自己收尾。
	nodes, err := s.store.WorkflowNodes(ctx, id)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if n.Status == store.WorkflowCanceled {
			s.cancelWorkflowTask(ctx, owner, workflow.TaskKey(id, n.NodeID, n.Attempt))
		}
	}
	subs, err := s.store.ActiveSubRuns(ctx, id)
	for _, sub := range subs {
		s.stopQuietly(ctx, sub, owner)
	}
	return err
}

func (s *Server) handleWorkflowResolve(w http.ResponseWriter, r *http.Request) {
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
