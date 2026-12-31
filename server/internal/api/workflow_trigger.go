package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// 定时与 webhook 触发（docs/workflow-engine.md §9）。都以所有者的身份运行已发布的版本。

type triggerConfig struct {
	// 定时
	Cron     string `json:"cron,omitempty"`
	Timezone string `json:"timezone,omitempty"`
	// Inputs 是运行的输入；webhook 里可以引用 {{body.x}}、{{query.x}}、{{headers.x}}。
	Inputs map[string]any `json:"inputs,omitempty"`
}

const hookPrefix = "/hooks/workflow/"

func (s *Server) checkTrigger(t *store.WorkflowTrigger) error {
	var c triggerConfig
	if err := workflow.Decode(t.Config, &c); err != nil {
		return workflow.ValidationError{{Field: "config", Message: err.Error()}}
	}
	t.NextRunAt = nil
	if t.Kind != store.TriggerSchedule {
		return nil
	}
	cron, err := workflow.ParseCron(c.Cron, c.Timezone)
	if err != nil {
		return workflow.ValidationError{{Field: "config.cron", Message: err.Error()}}
	}
	if t.Enabled {
		next := cron.Next(time.Now())
		t.NextRunAt = &next
	}
	return nil
}

func (s *Server) handleWorkflowTriggers(w http.ResponseWriter, r *http.Request) {
	wf, ok := s.ownWorkflow(w, r)
	if !ok {
		return
	}
	list, err := s.store.WorkflowTriggers(r.Context(), wf.ID)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"triggers": list})
}

// handleWorkflowTriggerSave 新建或修改触发器。webhook 的完整地址只在新建时返回一次。
func (s *Server) handleWorkflowTriggerSave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind    string          `json:"kind"`
		Name    string          `json:"name"`
		Config  json.RawMessage `json:"config"`
		Enabled bool            `json:"enabled"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	t := &store.WorkflowTrigger{ID: runtimeID(r, "trigger"), WorkflowID: runtimeID(r, "id"), Kind: in.Kind, Name: strings.TrimSpace(in.Name), Config: orEmpty(in.Config), Enabled: in.Enabled}
	if t.Name == "" || len([]rune(t.Name)) > 128 || !slices.Contains([]string{store.TriggerSchedule, store.TriggerWebhook}, t.Kind) || len(t.Config) > 60000 {
		writeErr(w, http.StatusBadRequest, "名称要在 1–128 个字之间，kind 只能是 schedule 或 webhook")
		return
	}
	err := s.checkTrigger(t)
	token := ""
	if err == nil {
		hash := ""
		if t.ID == 0 && t.Kind == store.TriggerWebhook {
			token = secret.Token()
			hash = secret.Hash(token)
		}
		err = s.store.SaveWorkflowTrigger(r.Context(), currentUser(r).ID, t, hash)
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.trigger.save", r.PathValue("id"), map[string]any{"trigger": t.ID, "kind": t.Kind, "enabled": t.Enabled})
	out := map[string]any{"trigger": t}
	if token != "" {
		out["url"] = strings.TrimSuffix(s.publicBase(r), "/") + hookPrefix + token
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleWorkflowTriggerDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteWorkflowTrigger(r.Context(), runtimeID(r, "id"), currentUser(r).ID, runtimeID(r, "trigger")); err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.trigger.delete", r.PathValue("id"), map[string]any{"trigger": runtimeID(r, "trigger")})
	w.WriteHeader(http.StatusNoContent)
}

// runWorkflowClock 处理到点的定时触发和等人超时。多个实例同时跑也只会触发一次：
// 幂等键由触发器和计划时间决定。
func (s *Server) runWorkflowClock(ctx context.Context) {
	for {
		s.workflowTick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (s *Server) workflowTick(ctx context.Context) {
	due, err := s.store.DueWorkflowTriggers(ctx)
	if err != nil && ctx.Err() == nil {
		s.log.Warn("读取到点的工作流触发器失败", "err", err)
	}
	for _, t := range due {
		if err := s.fireSchedule(ctx, t); err != nil && ctx.Err() == nil {
			s.log.Warn("工作流定时触发失败，稍后重试", "trigger", t.ID, "err", err)
		}
	}
	expired, err := s.store.ExpiredWorkflowNodes(ctx)
	if err != nil && ctx.Err() == nil {
		s.log.Warn("读取超时的工作流节点失败", "err", err)
	}
	for _, n := range expired {
		err := s.answerWorkflow(ctx, n.RunID, 0, n.NodeID, workflow.Response{Action: workflow.HumanTimeout})
		if err != nil && !errors.Is(err, store.ErrConflict) && ctx.Err() == nil {
			s.log.Warn("处理超时的工作流节点失败", "workflow_run", n.RunID, "node", n.NodeID, "err", err)
		}
	}
}

func (s *Server) fireSchedule(ctx context.Context, t *store.WorkflowTrigger) error {
	var c triggerConfig
	if err := workflow.Decode(t.Config, &c); err != nil {
		return err
	}
	cron, err := workflow.ParseCron(c.Cron, c.Timezone)
	if err != nil {
		return err
	}
	inputs, err := json.Marshal(c.Inputs)
	if err != nil {
		return err
	}
	run, err := s.runTriggered(ctx, t, store.WorkflowSourceTimer, orEmpty(inputs), fmt.Sprintf("trigger:%d:%d", t.ID, t.NextRunAt.Unix()))
	id, message := int64(0), ""
	switch {
	case err == nil:
		id = run.ID
	case errors.Is(err, store.ErrConflict):
		// 这个时间点已经触发过，之后又发布了新版本；只推进时间。
	case errors.Is(err, store.ErrWorkflowQueueFull), isUserProblem(err):
		message = cutRunes(err.Error(), 500)
	default:
		return err // 数据库之类的暂时故障：不推进，下一轮再试
	}
	// 错过的多个时间点只补跑一次，从现在起重新计算。
	next := cron.Next(time.Now())
	return s.store.FiredWorkflowTrigger(ctx, t, id, message, &next)
}

// isUserProblem 是重试也没用、要所有者处理的错误。
func isUserProblem(err error) bool {
	var invalid workflow.ValidationError
	return errors.As(err, &invalid) || errors.Is(err, errWorkflowOwner) || errors.Is(err, errNotPublished) || errors.Is(err, store.ErrWorkflowSuspended)
}

var errNotPublished = errors.New("工作流还没有发布过版本")

func (s *Server) runTriggered(ctx context.Context, t *store.WorkflowTrigger, source string, inputs json.RawMessage, key string) (*store.WorkflowRun, error) {
	wf, err := s.store.Workflow(ctx, t.WorkflowID)
	if err != nil {
		return nil, err
	}
	if wf.PublishedVersion == 0 {
		return nil, errNotPublished
	}
	v, err := s.store.WorkflowVersion(ctx, wf.ID, wf.PublishedVersion)
	if err != nil {
		return nil, err
	}
	return s.enqueueWorkflow(ctx, store.WorkflowRun{OwnerID: wf.OwnerID, WorkflowID: wf.ID, Version: v.Version, Source: source, Spec: v.Spec, Inputs: inputs, IdempotencyKey: key})
}

// handleWorkflowHook 接收外部系统的调用。地址里的随机串就是凭据；马上返回运行编号，不等结果。
func (s *Server) handleWorkflowHook(w http.ResponseWriter, r *http.Request) {
	if !s.workflowAvailable(w) {
		return
	}
	t, err := s.store.WebhookTrigger(r.Context(), secret.Hash(r.PathValue("token")))
	if notFound(err) {
		writeErr(w, http.StatusNotFound, "地址不存在或已停用")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	inputs, err := s.hookInputs(w, r, t)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if len(key) > 64 {
		writeErr(w, http.StatusBadRequest, "Idempotency-Key 最长 64 字节")
		return
	}
	if key != "" {
		key = fmt.Sprintf("hook:%d:%s", t.ID, key)
	}
	run, err := s.runTriggered(r.Context(), t, store.WorkflowSourceHook, inputs, key)
	message := ""
	id := int64(0)
	if err != nil {
		message = cutRunes(err.Error(), 500)
	} else {
		id = run.ID
	}
	if ferr := s.store.FiredWorkflowTrigger(r.Context(), t, id, message, nil); ferr != nil {
		s.log.Warn("记录 webhook 触发失败", "trigger", t.ID, "err", ferr)
	}
	switch {
	case errors.Is(err, errWorkflowOwner), errors.Is(err, errNotPublished), errors.Is(err, store.ErrWorkflowSuspended):
		writeErr(w, http.StatusConflict, "工作流当前不能运行")
	case err != nil:
		s.workflowError(w, r, err)
	default:
		writeJSON(w, http.StatusAccepted, map[string]any{"run_id": run.ID, "status": run.Status})
	}
}

func (s *Server) hookInputs(w http.ResponseWriter, r *http.Request, t *store.WorkflowTrigger) (json.RawMessage, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512<<10))
	if err != nil {
		return nil, errors.New("请求体不能超过 512 KiB")
	}
	var body any = string(raw)
	if len(raw) == 0 {
		body = map[string]any{}
	} else if strings.Contains(r.Header.Get("Content-Type"), "json") {
		if err := workflow.Decode(raw, &body); err != nil {
			return nil, errors.New("请求体不是有效的 JSON")
		}
	} else if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
		if err := r.ParseForm(); err != nil {
			return nil, errors.New("表单格式不正确")
		}
		body = flatValues(r.PostForm)
	}
	query, headers := flatValues(r.URL.Query()), map[string]any{}
	for k, v := range r.Header {
		if k != "Authorization" && k != "Cookie" {
			headers[strings.ToLower(k)] = strings.Join(v, ", ")
		}
	}
	var c triggerConfig
	if err := workflow.Decode(t.Config, &c); err != nil {
		return nil, err
	}
	if len(c.Inputs) > 0 {
		vars := map[string]any{"query": workflow.Lenient(query), "headers": workflow.Lenient(headers), "body": body}
		if m, ok := body.(map[string]any); ok {
			vars["body"] = workflow.Lenient(m)
		}
		out, err := workflow.Expand(map[string]any(c.Inputs), vars)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	}
	// 没有配置映射：请求体的字段（没有时用查询参数）直接对应流程声明的输入。
	wf, err := s.store.Workflow(r.Context(), t.WorkflowID)
	if err != nil {
		return nil, errors.New("工作流不存在")
	}
	in := map[string]any{"body": body, "query": query, "headers": headers}
	if v, err := s.store.WorkflowVersion(r.Context(), wf.ID, wf.PublishedVersion); err == nil {
		if spec, err := workflow.Parse(v.Spec); err == nil && len(spec.Fields()) > 0 {
			in = query
			if m, ok := body.(map[string]any); ok {
				for k, v := range m {
					in[k] = v
				}
			}
			in = startedInputs(spec, in)
		}
	}
	return json.Marshal(in)
}

func flatValues(in map[string][]string) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		if len(v) == 1 {
			out[k] = v[0]
		} else {
			list := make([]any, len(v))
			for i := range v {
				list[i] = v[i]
			}
			out[k] = list
		}
	}
	return out
}
