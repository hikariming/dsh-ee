package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// 与 Dify Service API 兼容的接口（docs/workflow-engine.md §11）。只兼容请求和响应的格式，
// 让已经接了 Dify 的系统换个地址就能用；密钥可以沿用原来的。以工作流所有者的身份执行。

type difyCall struct {
	*Server
	wf   *store.Workflow
	spec *workflow.Spec
	raw  json.RawMessage
}

func (c *difyCall) caller(user string) workflowCaller {
	return workflowCaller{wf: c.wf, owner: c.wf.OwnerID, endUser: user, source: store.WorkflowSourceKey, version: c.wf.PublishedVersion}
}

func writeDify(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"code": code, "message": message, "status": status})
}

func (s *Server) difyError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid workflow.ValidationError
	switch {
	case errors.As(err, &invalid):
		writeDify(w, http.StatusBadRequest, "invalid_param", invalid.Error())
	case notFound(err):
		writeDify(w, http.StatusNotFound, "not_found", "对话、消息或运行不存在")
	case errors.Is(err, store.ErrWorkflowSuspended):
		writeDify(w, http.StatusForbidden, "app_unavailable", suspendedText)
	case errors.Is(err, errChatBusy), errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrWorkflowMoved):
		writeDify(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, store.ErrWorkflowQueueFull):
		writeDify(w, http.StatusTooManyRequests, "too_many_requests", "未结束的运行已达上限")
	case errors.Is(err, errWorkflowOwner):
		writeDify(w, http.StatusForbidden, "app_unavailable", "工作流所有者的账号不能运行工作流")
	default:
		s.log.Error("工作流兼容接口出错", "path", r.URL.Path, "err", err)
		writeDify(w, http.StatusInternalServerError, "internal_server_error", "服务内部错误")
	}
}

// dify 验证密钥并载入已发布的版本。
func (s *Server) dify(h func(*difyCall, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.workflowEnabled() {
			writeDify(w, http.StatusNotFound, "not_found", "工作流未启用")
			return
		}
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || strings.TrimSpace(key) == "" {
			writeDify(w, http.StatusUnauthorized, "unauthorized", "Authorization 要写成 Bearer 加密钥")
			return
		}
		k, err := s.store.WorkflowKeyByHash(r.Context(), secret.Hash(strings.TrimSpace(key)))
		if notFound(err) || err == nil && k.ExpiresAt != nil && !time.Now().Before(*k.ExpiresAt) {
			writeDify(w, http.StatusUnauthorized, "unauthorized", "密钥无效或已过期")
			return
		}
		var wf *store.Workflow
		if err == nil {
			wf, err = s.store.Workflow(r.Context(), k.WorkflowID)
		}
		if err != nil {
			s.difyError(w, r, err)
			return
		}
		if !s.keyAllowed(w, r, k) {
			return
		}
		if wf.Suspended {
			s.difyError(w, r, store.ErrWorkflowSuspended)
			return
		}
		if wf.PublishedVersion == 0 {
			writeDify(w, http.StatusBadRequest, "app_unavailable", "工作流还没有发布")
			return
		}
		c := &difyCall{Server: s, wf: wf}
		if c.raw, c.spec, err = s.callerSpec(r.Context(), c.caller("")); err != nil {
			s.difyError(w, r, err)
			return
		}
		h(c, w, r)
	}
}

// keyAllowed 检查全公司开关、来源地址和频率，并记下使用时间。
func (s *Server) keyAllowed(w http.ResponseWriter, r *http.Request, k *store.WorkflowKey) bool {
	p, err := s.workflowPolicy(r.Context())
	if err != nil {
		s.difyError(w, r, err)
		return false
	}
	if !p.APIKeys {
		writeDify(w, http.StatusForbidden, "app_unavailable", "管理员关闭了 API 调用")
		return false
	}
	if !ipAllowed(k.AllowIPs, s.clientIP(r)) {
		writeDify(w, http.StatusForbidden, "forbidden", "这个来源地址不能使用该密钥")
		return false
	}
	if k.PerMinute > 0 {
		got, err := s.store.TakeSharedRateLimit(r.Context(), "workflow-key:"+formatID(k.ID), time.Now().UTC().Truncate(time.Minute), time.Minute, k.PerMinute)
		if err != nil {
			s.difyError(w, r, err)
			return false
		}
		if !got.Allowed {
			w.Header().Set("Retry-After", "60")
			writeDify(w, http.StatusTooManyRequests, "too_many_requests", "超过了这个密钥每分钟的次数")
			return false
		}
	}
	if err := s.store.UseWorkflowKey(r.Context(), k.ID); err != nil {
		s.difyError(w, r, err)
		return false
	}
	return true
}

func (s *Server) workflowPublicRoutes() []route {
	pub := func(pattern string, h http.HandlerFunc) route { return route{pattern: pattern, h: h} }
	return []route{
		// webhook 地址里的随机串就是凭据
		pub("POST /hooks/workflow/{token}", s.handleWorkflowHook),
		pub("POST /v1/workflows/run", s.dify((*difyCall).runWorkflow)),
		pub("GET /v1/workflows/run/{id}", s.dify((*difyCall).getRun)),
		pub("GET /v1/workflow/{id}/events", s.dify((*difyCall).resumeEvents)),
		pub("POST /v1/workflows/tasks/{id}/stop", s.dify((*difyCall).stop)),
		pub("POST /v1/chat-messages", s.dify((*difyCall).chat)),
		pub("POST /v1/chat-messages/{id}/stop", s.dify((*difyCall).stop)),
		pub("GET /v1/messages", s.dify((*difyCall).messages)),
		pub("POST /v1/messages/{id}/feedbacks", s.dify((*difyCall).feedback)),
		pub("GET /v1/messages/{id}/suggested", s.dify((*difyCall).suggested)),
		pub("GET /v1/conversations", s.dify((*difyCall).conversations)),
		pub("DELETE /v1/conversations/{id}", s.dify((*difyCall).deleteConversation)),
		pub("POST /v1/conversations/{id}/name", s.dify((*difyCall).renameConversation)),
		pub("GET /v1/conversations/{id}/variables", s.dify((*difyCall).variables)),
		pub("POST /v1/files/upload", s.dify((*difyCall).upload)),
		pub("GET /v1/parameters", s.dify((*difyCall).parameters)),
		pub("GET /v1/info", s.dify((*difyCall).info)),
		pub("GET /v1/meta", s.dify(func(_ *difyCall, w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"tool_icons": map[string]any{}})
		})),
		pub("GET /v1/site", s.dify((*difyCall).site)),
	}
}

func init() {
	for _, r := range (&Server{}).workflowPublicRoutes() {
		agentExcluded[r.pattern] = "给外部系统用的工作流接口，凭工作流自己的密钥访问"
		demoSiteBlocked[r.pattern] = true
	}
}

type difyRequest struct {
	Inputs         map[string]any `json:"inputs"`
	Query          string         `json:"query"`
	ResponseMode   string         `json:"response_mode"`
	User           string         `json:"user"`
	ConversationID string         `json:"conversation_id"`
	Files          []any          `json:"files"`
}

// read 解析请求体。多余的字段忽略：各版本的客户端会带不同的附加字段。
func (c *difyCall) read(w http.ResponseWriter, r *http.Request) (*difyRequest, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	var in difyRequest
	if err == nil {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		err = dec.Decode(&in)
	}
	if err != nil {
		writeDify(w, http.StatusBadRequest, "invalid_param", "请求体不是有效的 JSON，或超过 2 MiB")
		return nil, false
	}
	if !validEndUser(in.User) {
		writeDify(w, http.StatusBadRequest, "invalid_param", "user 必填，最长 255 字节")
		return nil, false
	}
	if in.ResponseMode == "" {
		in.ResponseMode = "blocking"
	}
	if in.ResponseMode != "blocking" && in.ResponseMode != "streaming" {
		writeDify(w, http.StatusBadRequest, "invalid_param", "response_mode 只能是 blocking 或 streaming")
		return nil, false
	}
	return &in, true
}

func validEndUser(u string) bool { return u != "" && len(u) <= 255 }

// files 把 Dify 的文件写法（local_file / remote_url）换成这里的文件引用。
func (c *difyCall) files(ctx context.Context, v any) (any, error) {
	if list, ok := v.([]any); ok {
		out := make([]any, len(list))
		for i, item := range list {
			next, err := c.files(ctx, item)
			if err != nil {
				return nil, err
			}
			out[i] = next
		}
		return out, nil
	}
	m, _ := v.(map[string]any)
	bad := func(msg string) error { return workflow.ValidationError{{Field: "files", Message: msg}} }
	switch m["transfer_method"] {
	case "local_file":
		text, _ := m["upload_file_id"].(string)
		// 用随机标识而不是自增编号：拿着密钥的外部系统不能靠猜编号读到所有者的其他文件。
		f, err := c.store.WorkflowFileByKey(ctx, text, c.wf.OwnerID)
		if notFound(err) {
			return nil, bad("没有上传过文件 " + text)
		}
		if err != nil {
			return nil, err
		}
		return workflowFileRef(f), nil
	case "remote_url":
		address, _ := m["url"].(string)
		req, err := workflowRequest(ctx, workflow.HTTPConfig{Method: http.MethodGet, URL: address}, nil, "")
		if err != nil {
			return nil, bad(err.Error())
		}
		client := newWorkflowHTTP(c.Server, c.opts.WorkflowHTTPHosts).client
		client.Timeout = 30 * time.Second
		resp, err := client.Do(req)
		if err != nil {
			return nil, bad("下载文件失败")
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.ContentLength > workflowMaxFile {
			return nil, bad("下载文件失败，或文件超过 20 MB")
		}
		body := &capped{r: resp.Body, left: workflowMaxFile}
		f, err := c.saveWorkflowFile(ctx, c.wf.OwnerID, path.Base(req.URL.Path), body)
		if errors.Is(err, errTooLarge) {
			return nil, bad("文件超过 20 MB")
		}
		if err != nil {
			return nil, err
		}
		return workflowFileRef(f), nil
	}
	return nil, bad("transfer_method 只能是 local_file 或 remote_url")
}

var errTooLarge = errors.New("file too large")

type capped struct {
	r    io.Reader
	left int64
}

func (c *capped) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if c.left -= int64(n); c.left < 0 {
		return n, errTooLarge
	}
	return n, err
}

func (c *difyCall) inputs(ctx context.Context, in map[string]any) (json.RawMessage, error) {
	in = startedInputs(c.spec, in)
	for _, f := range c.spec.Fields() {
		if v := in[f.Name]; v != nil && (f.Type == "file" || f.Type == "files") {
			next, err := c.files(ctx, v)
			if err != nil {
				return nil, err
			}
			in[f.Name] = next
		} else if err := rejectFileRefs(f.Name, v); err != nil {
			return nil, err
		}
	}
	if in == nil {
		in = map[string]any{}
	}
	return json.Marshal(in)
}

func (c *difyCall) runWorkflow(w http.ResponseWriter, r *http.Request) {
	if c.wf.Mode != store.WorkflowModeFlow {
		writeDify(w, http.StatusBadRequest, "not_workflow_app", "这是对话流程，请用 /chat-messages")
		return
	}
	in, ok := c.read(w, r)
	if !ok {
		return
	}
	inputs, err := c.inputs(r.Context(), in.Inputs)
	var runContext json.RawMessage
	if err == nil {
		runContext, err = json.Marshal(workflow.RunContext{Sys: map[string]any{"user": in.User}})
	}
	var run *store.WorkflowRun
	if err == nil {
		run, err = c.enqueueWorkflow(r.Context(), store.WorkflowRun{OwnerID: c.wf.OwnerID, WorkflowID: c.wf.ID, Version: c.wf.PublishedVersion,
			Source: store.WorkflowSourceKey, EndUser: in.User, Spec: c.raw, Inputs: inputs, Context: runContext})
	}
	if err != nil {
		c.difyError(w, r, err)
		return
	}
	if in.ResponseMode == "streaming" {
		c.stream(w, r, run, nil, nil)
		return
	}
	run = c.wait(r.Context(), run)
	if run == nil {
		return // 调用方已断开，运行继续
	}
	data := c.runData(r.Context(), run)
	writeJSON(w, http.StatusOK, map[string]any{"task_id": formatID(run.ID), "workflow_run_id": formatID(run.ID), "data": data})
}

// wait 等运行结束或挂起；ctx 结束时返回 nil。
func (c *difyCall) wait(ctx context.Context, run *store.WorkflowRun) *store.WorkflowRun {
	var final *store.WorkflowRun
	err := c.watchRun(ctx, run.ID, run.OwnerID, func(u runUpdate) error {
		if u.run != nil {
			final = u.run
		}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		c.log.Warn("等待工作流运行失败", "workflow_run", run.ID, "err", err)
	}
	return final
}

func difyStatus(status string) string {
	switch status {
	case store.WorkflowCanceled:
		return "stopped"
	case store.WorkflowWaiting:
		return "paused"
	case store.WorkflowQueued:
		return "running"
	}
	return status
}

func (c *difyCall) runData(ctx context.Context, run *store.WorkflowRun) map[string]any {
	nodes, err := c.store.WorkflowNodes(ctx, run.ID)
	if err != nil {
		c.log.Warn("读取工作流节点失败", "workflow_run", run.ID, "err", err)
	}
	outputs := run.Outputs
	if outputs == nil {
		outputs = json.RawMessage(`{}`)
	}
	var finished any
	elapsed := time.Since(run.CreatedAt).Seconds()
	if run.FinishedAt != nil {
		finished, elapsed = run.FinishedAt.Unix(), run.FinishedAt.Sub(run.CreatedAt).Seconds()
	}
	var message any
	if run.Error != "" {
		message = run.Error
	}
	return map[string]any{"id": formatID(run.ID), "workflow_id": formatID(run.WorkflowID), "status": difyStatus(run.Status), "outputs": outputs, "error": message,
		"elapsed_time": elapsed, "total_tokens": totalTokens(nodes), "total_steps": len(nodes), "created_at": run.CreatedAt.Unix(), "finished_at": finished}
}

func totalTokens(nodes []store.WorkflowNode) int64 {
	var total int64
	for _, n := range nodes {
		var out struct {
			Usage struct {
				Total int64 `json:"total_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(n.Output, &out) == nil {
			total += out.Usage.Total
		}
	}
	return total
}

// stream 按 Dify 的事件格式输出。m 不为 nil 时是对话。
func (c *difyCall) stream(w http.ResponseWriter, r *http.Request, run *store.WorkflowRun, conv *store.WorkflowConversation, m *store.WorkflowMessage) {
	ctx := r.Context()
	out := newEventStream(w)
	id := formatID(run.ID)
	base := func(event string) map[string]any {
		e := map[string]any{"event": event, "task_id": id, "workflow_run_id": id}
		if m != nil {
			e["conversation_id"], e["message_id"], e["created_at"] = conv.PublicID, m.PublicID, m.CreatedAt.Unix()
		}
		return e
	}
	types := map[string]string{}
	c.spec.Each(func(n *workflow.Node) { types[n.ID] = n.Type })
	index := map[string]int{}
	started := base("workflow_started")
	started["data"] = map[string]any{"id": id, "workflow_id": formatID(c.wf.ID), "inputs": run.Inputs, "created_at": run.CreatedAt.Unix(), "reason": "initial"}
	if out.send("", started) != nil {
		return
	}
	err := c.watchRun(ctx, run.ID, run.OwnerID, func(u runUpdate) error {
		switch {
		case u.idle:
			return out.send("ping", struct{}{})
		case u.node != nil:
			return c.streamNode(ctx, out, base, types, index, run, u.node)
		case u.run != nil:
			return c.streamEnd(ctx, out, base, u.run, conv, m)
		case m == nil:
			e := base("text_chunk")
			e["data"] = map[string]any{"text": u.text, "from_variable_selector": []string{}}
			return out.send("", e)
		}
		e := base("message")
		if u.replace {
			e = base("message_replace")
			e["reason"] = "retry"
		}
		e["id"], e["answer"] = m.PublicID, u.text
		return out.send("", e)
	})
	if err != nil && ctx.Err() == nil {
		e := base("error")
		e["status"], e["code"], e["message"] = 500, "internal_server_error", "连接中断，请用 GET /workflows/run/"+id+" 查询结果"
		_ = out.send("", e)
	}
}

func (c *difyCall) streamNode(ctx context.Context, out *eventStream, base func(string) map[string]any, types map[string]string, index map[string]int, run *store.WorkflowRun, n *store.WorkflowNode) error {
	if n.StartedAt == nil { // 跳过的节点在 Dify 里没有事件
		return nil
	}
	name := n.NodeID[strings.LastIndexByte(n.NodeID, '.')+1:]
	key := fmt.Sprintf("%d:%s", run.ID, n.NodeID)
	i, begun := index[key]
	if !begun {
		i = len(index) + 1
		index[key] = i
	}
	data := map[string]any{"id": key, "node_id": name, "node_type": types[name], "title": name, "index": i, "predecessor_node_id": nil, "inputs": nil, "created_at": n.StartedAt.Unix()}
	event := "node_started"
	switch n.Status {
	case store.WorkflowRunning:
	case store.WorkflowSucceeded, store.WorkflowFailed, store.WorkflowCanceled:
		if !begun { // 太快的节点两次查询之间就结束了；客户端按成对的事件处理，补上开始
			e := base(event)
			e["data"] = maps.Clone(data)
			if err := out.send("", e); err != nil {
				return err
			}
		}
		event = "node_finished"
		full, err := c.store.WorkflowNode(ctx, run.ID, n.NodeID)
		if err != nil {
			return err
		}
		finished := time.Now()
		if n.FinishedAt != nil {
			finished = *n.FinishedAt
		}
		data["status"], data["outputs"], data["process_data"], data["execution_metadata"] = n.Status, full.Output, nil, map[string]any{"total_tokens": totalTokens([]store.WorkflowNode{*full})}
		data["error"], data["elapsed_time"], data["finished_at"], data["files"] = nil, finished.Sub(*n.StartedAt).Seconds(), finished.Unix(), []any{}
		if n.Error != "" {
			data["error"] = n.Error
		}
	default:
		return nil
	}
	e := base(event)
	e["data"] = data
	return out.send("", e)
}

func (c *difyCall) streamEnd(ctx context.Context, out *eventStream, base func(string) map[string]any, run *store.WorkflowRun, conv *store.WorkflowConversation, m *store.WorkflowMessage) error {
	data := c.runData(ctx, run)
	if run.Status == store.WorkflowWaiting {
		e := base("workflow_paused")
		data["workflow_run_id"], data["paused_nodes"], data["reasons"] = data["id"], []string{}, []any{}
		e["data"] = data
		return out.send("", e)
	}
	e := base("workflow_finished")
	e["data"] = data
	if err := out.send("", e); err != nil || m == nil {
		return err
	}
	if err := c.settleMessage(ctx, conv, m); err != nil {
		return err
	}
	if run.Status == store.WorkflowFailed {
		e := base("error")
		e["status"], e["code"], e["message"] = 400, "completion_request_error", run.Error
		return out.send("", e)
	}
	end := base("message_end")
	end["id"], end["files"], end["metadata"] = m.PublicID, []any{}, map[string]any{"usage": map[string]any{"total_tokens": data["total_tokens"]}, "retriever_resources": []any{}}
	return out.send("", end)
}

func (c *difyCall) chat(w http.ResponseWriter, r *http.Request) {
	if c.wf.Mode != store.WorkflowModeChat {
		writeDify(w, http.StatusBadRequest, "not_chat_app", "这不是对话流程，请用 /workflows/run")
		return
	}
	in, ok := c.read(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	inputs, err := c.inputs(ctx, in.Inputs)
	files := []workflow.File{}
	for _, item := range in.Files {
		if err != nil {
			break
		}
		var f any
		if f, err = c.files(ctx, item); err == nil {
			ref, ok := f.(workflow.File)
			if !ok {
				err = workflow.ValidationError{{Field: "files", Message: "transfer_method 只能是 local_file 或 remote_url"}}
			}
			files = append(files, ref)
		}
	}
	var conv *store.WorkflowConversation
	var m *store.WorkflowMessage
	if err == nil {
		conv, m, err = c.sendChat(ctx, c.caller(in.User), chatInput{Query: in.Query, Inputs: inputs, Files: files, Conversation: in.ConversationID})
	}
	var run *store.WorkflowRun
	if err == nil {
		run, err = c.store.WorkflowRun(ctx, m.RunID, c.wf.OwnerID)
	}
	if err != nil {
		c.difyError(w, r, err)
		return
	}
	if in.ResponseMode == "streaming" {
		c.stream(w, r, run, conv, m)
		return
	}
	if run = c.wait(ctx, run); run == nil {
		return
	}
	if err := c.settleMessage(ctx, conv, m); err != nil {
		c.difyError(w, r, err)
		return
	}
	if run.Status == store.WorkflowFailed {
		writeDify(w, http.StatusBadRequest, "completion_request_error", run.Error)
		return
	}
	data := c.runData(ctx, run)
	writeJSON(w, http.StatusOK, map[string]any{"event": "message", "task_id": formatID(run.ID), "id": m.PublicID, "message_id": m.PublicID, "conversation_id": conv.PublicID,
		"mode": "advanced-chat", "answer": m.Answer, "created_at": m.CreatedAt.Unix(),
		"metadata": map[string]any{"usage": map[string]any{"total_tokens": data["total_tokens"]}, "retriever_resources": []any{}}})
}

// ownRun 只能看用这个工作流的密钥发起的运行。
func (c *difyCall) ownRun(r *http.Request) (*store.WorkflowRun, error) {
	run, err := c.store.WorkflowRun(r.Context(), runtimeID(r, "id"), c.wf.OwnerID)
	if err == nil && (run.WorkflowID != c.wf.ID || run.Source != store.WorkflowSourceKey) {
		err = store.ErrNotFound
	}
	return run, err
}

func (c *difyCall) getRun(w http.ResponseWriter, r *http.Request) {
	run, err := c.ownRun(r)
	if err != nil {
		c.difyError(w, r, err)
		return
	}
	data := c.runData(r.Context(), run)
	data["inputs"] = run.Inputs
	writeJSON(w, http.StatusOK, data)
}

func (c *difyCall) resumeEvents(w http.ResponseWriter, r *http.Request) {
	run, err := c.ownRun(r)
	if err == nil && run.EndUser != r.URL.Query().Get("user") {
		err = store.ErrNotFound
	}
	if err != nil {
		c.difyError(w, r, err)
		return
	}
	c.stream(w, r, run, nil, nil)
}

func (c *difyCall) stop(w http.ResponseWriter, r *http.Request) {
	in, ok := c.readUser(w, r, nil)
	if !ok {
		return
	}
	run, err := c.ownRun(r)
	if err == nil && run.EndUser != in {
		err = store.ErrNotFound
	}
	if err == nil {
		err = c.stopWorkflow(r.Context(), run.ID, run.OwnerID)
	}
	if err != nil && !errors.Is(err, store.ErrConflict) { // 已经结束的也算成功
		c.difyError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "success"})
}

// readUser 读只带 user（和少量附加字段）的请求体。
func (c *difyCall) readUser(w http.ResponseWriter, r *http.Request, extra any) (string, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	var in struct {
		User string `json:"user"`
	}
	if err == nil {
		err = json.Unmarshal(raw, &in)
	}
	if err == nil && extra != nil {
		err = json.Unmarshal(raw, extra)
	}
	if err != nil || !validEndUser(in.User) {
		writeDify(w, http.StatusBadRequest, "invalid_param", "user 必填，最长 255 字节")
		return "", false
	}
	return in.User, true
}

func (c *difyCall) conversation(r *http.Request, id, user string) (*store.WorkflowConversation, error) {
	return c.store.WorkflowConversation(r.Context(), id, c.wf.ID, c.wf.OwnerID, user)
}

func queryLimit(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n < 1 || n > 100 {
		return 20
	}
	return n
}

func (c *difyCall) messages(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	conv, err := c.conversation(r, q.Get("conversation_id"), q.Get("user"))
	before := int64(0)
	if first := q.Get("first_id"); err == nil && first != "" {
		m, conversation, merr := c.store.WorkflowMessage(r.Context(), first)
		if err = merr; err == nil && conversation != conv.ID {
			err = store.ErrNotFound
		}
		if err == nil {
			before = m.ID
		}
	}
	limit := queryLimit(r)
	var list []*store.WorkflowMessage
	if err == nil {
		list, err = c.conversationMessages(r.Context(), conv, before, limit+1)
	}
	if err != nil {
		c.difyError(w, r, err)
		return
	}
	more := len(list) > limit
	if more {
		list = list[1:]
	}
	data := []map[string]any{}
	for _, m := range list {
		var feedback, message any
		if m.Feedback != "" {
			feedback = map[string]string{"rating": m.Feedback}
		}
		status := "normal"
		if m.Error != "" {
			message, status = m.Error, "error"
		}
		data = append(data, map[string]any{"id": m.PublicID, "conversation_id": conv.PublicID, "parent_message_id": nil, "inputs": conv.Inputs, "query": m.Query, "answer": m.Answer,
			"feedback": feedback, "retriever_resources": []any{}, "agent_thoughts": []any{}, "message_files": []any{}, "created_at": m.CreatedAt.Unix(), "status": status, "error": message})
	}
	writeJSON(w, http.StatusOK, map[string]any{"limit": limit, "has_more": more, "data": data})
}

func (c *difyCall) feedback(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Rating *string `json:"rating"`
	}
	user, ok := c.readUser(w, r, &in)
	if !ok {
		return
	}
	rating := ""
	if in.Rating != nil {
		rating = *in.Rating
	}
	if !slices.Contains([]string{"", "like", "dislike"}, rating) {
		writeDify(w, http.StatusBadRequest, "invalid_param", "rating 只能是 like、dislike 或 null")
		return
	}
	m, conversation, err := c.store.WorkflowMessage(r.Context(), r.PathValue("id"))
	if err == nil {
		err = c.ownsConversation(r, conversation, user)
	}
	if err == nil {
		err = c.store.SetWorkflowFeedback(r.Context(), m.ID, rating)
	}
	if err != nil {
		c.difyError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "success"})
}

func (c *difyCall) ownsConversation(r *http.Request, id int64, user string) error {
	conv, err := c.store.WorkflowConversationByID(r.Context(), id)
	if err == nil && (conv.WorkflowID != c.wf.ID || conv.OwnerID != c.wf.OwnerID || conv.EndUser != user) {
		err = store.ErrNotFound
	}
	return err
}

func (c *difyCall) suggested(w http.ResponseWriter, r *http.Request) {
	m, id, err := c.store.WorkflowMessage(r.Context(), r.PathValue("id"))
	if err == nil {
		err = c.ownsConversation(r, id, r.URL.Query().Get("user"))
	}
	var conv *store.WorkflowConversation
	if err == nil {
		conv, err = c.store.WorkflowConversationByID(r.Context(), id)
	}
	if err != nil {
		c.difyError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": "success", "data": c.suggest(r.Context(), conv, m)})
}

func difyConversation(conv *store.WorkflowConversation) map[string]any {
	return map[string]any{"id": conv.PublicID, "name": conv.Title, "inputs": conv.Inputs, "status": "normal", "introduction": "",
		"created_at": conv.CreatedAt.Unix(), "updated_at": conv.UpdatedAt.Unix()}
}

func (c *difyCall) conversations(w http.ResponseWriter, r *http.Request) {
	q, limit := r.URL.Query(), queryLimit(r)
	if !validEndUser(q.Get("user")) {
		writeDify(w, http.StatusBadRequest, "invalid_param", "user 必填，最长 255 字节")
		return
	}
	var before time.Time
	var err error
	if last := q.Get("last_id"); last != "" {
		var conv *store.WorkflowConversation
		if conv, err = c.conversation(r, last, q.Get("user")); err == nil {
			before = conv.UpdatedAt
		}
	}
	var list []*store.WorkflowConversation
	if err == nil {
		list, err = c.store.WorkflowConversations(r.Context(), c.wf.ID, c.wf.OwnerID, q.Get("user"), before, limit+1)
	}
	if err != nil {
		c.difyError(w, r, err)
		return
	}
	more := len(list) > limit
	if more {
		list = list[:limit]
	}
	data := []map[string]any{}
	for _, conv := range list {
		data = append(data, difyConversation(conv))
	}
	writeJSON(w, http.StatusOK, map[string]any{"limit": limit, "has_more": more, "data": data})
}

func (c *difyCall) deleteConversation(w http.ResponseWriter, r *http.Request) {
	user, ok := c.readUser(w, r, nil)
	if !ok {
		return
	}
	conv, err := c.conversation(r, r.PathValue("id"), user)
	if err == nil {
		err = c.store.DeleteWorkflowConversation(r.Context(), conv.ID)
	}
	if err != nil {
		c.difyError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *difyCall) renameConversation(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
		Auto bool   `json:"auto_generate"`
	}
	user, ok := c.readUser(w, r, &in)
	if !ok {
		return
	}
	conv, err := c.conversation(r, r.PathValue("id"), user)
	if err == nil && !in.Auto { // 自动命名时保留按第一句话取的名字
		conv.Title = cutRunes(strings.TrimSpace(in.Name), 200)
		err = c.store.RenameWorkflowConversation(r.Context(), conv.ID, conv.Title)
	}
	if err != nil {
		c.difyError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, difyConversation(conv))
}

func (c *difyCall) variables(w http.ResponseWriter, r *http.Request) {
	conv, err := c.conversation(r, r.PathValue("id"), r.URL.Query().Get("user"))
	values := map[string]any{}
	if err == nil {
		err = workflow.Decode(conv.Vars, &values)
	}
	if err != nil {
		c.difyError(w, r, err)
		return
	}
	data := []map[string]any{}
	for _, f := range c.spec.Start().Conversation {
		value, ok := values[f.Name]
		if !ok {
			value = f.Default
		}
		data = append(data, map[string]any{"id": f.Name, "name": f.Name, "value_type": f.Type, "value": value, "description": f.Hint,
			"created_at": conv.CreatedAt.Unix(), "updated_at": conv.UpdatedAt.Unix()})
	}
	writeJSON(w, http.StatusOK, map[string]any{"limit": 100, "has_more": false, "data": data})
}

func (c *difyCall) upload(w http.ResponseWriter, r *http.Request) {
	f, ok := c.readUploadedFile(w, r, c.wf.OwnerID)
	if !ok {
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": f.Key, "name": f.Name, "size": f.Size, "extension": strings.TrimPrefix(path.Ext(f.Name), "."),
		"mime_type": f.Mime, "created_by": formatID(c.wf.OwnerID), "created_at": f.CreatedAt.Unix()})
}

var difyFieldTypes = map[string]string{"text": "text-input", "paragraph": "paragraph", "number": "number", "boolean": "checkbox", "select": "select", "json": "json_object", "file": "file", "files": "file-list"}

func (c *difyCall) parameters(w http.ResponseWriter, _ *http.Request) {
	start, form := c.spec.Start(), []any{}
	for _, f := range start.Fields {
		label := f.Label
		if label == "" {
			label = f.Name
		}
		item := map[string]any{"label": label, "variable": f.Name, "required": f.Required, "default": f.Default, "hint": f.Hint}
		if f.MaxLength > 0 {
			item["max_length"] = f.MaxLength
		}
		if f.Options != nil {
			item["options"] = f.Options
		}
		form = append(form, map[string]any{difyFieldTypes[f.Type]: item})
	}
	off := map[string]bool{"enabled": false}
	suggestions := start.Suggestions
	if suggestions == nil {
		suggestions = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"opening_statement": start.Opening, "suggested_questions": suggestions, "suggested_questions_after_answer": map[string]bool{"enabled": start.FollowUp != nil},
		"speech_to_text": off, "text_to_speech": off, "retriever_resource": off, "annotation_reply": off, "more_like_this": off, "sensitive_word_avoidance": off,
		"user_input_form": form, "file_upload": map[string]any{"enabled": c.wf.Mode == store.WorkflowModeChat, "number_limits": 10, "allowed_file_upload_methods": []string{"local_file", "remote_url"}},
		"system_parameters": map[string]int{"file_size_limit": 20, "image_file_size_limit": 20, "audio_file_size_limit": 20, "video_file_size_limit": 20, "workflow_file_upload_limit": 10}})
}

func (c *difyCall) info(w http.ResponseWriter, _ *http.Request) {
	mode := "workflow"
	if c.wf.Mode == store.WorkflowModeChat {
		mode = "advanced-chat"
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": c.wf.Name, "description": c.wf.Description, "tags": []string{}, "mode": mode, "author_name": c.wf.OwnerName})
}

func (c *difyCall) site(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"title": c.wf.Name, "description": c.wf.Description, "icon_type": nil, "icon": nil, "chat_color_theme": nil, "chat_color_theme_inverted": false,
		"default_language": "zh-Hans", "show_workflow_steps": true, "use_icon_as_answer_icon": false})
}

// ---- 密钥管理 ----

// workflowKeyFormat 限制可以带进来的旧密钥：太短的容易被猜到。
var workflowKeyFormat = regexp.MustCompile(`^[A-Za-z0-9_-]{20,200}$`)

func (s *Server) handleWorkflowKeys(w http.ResponseWriter, r *http.Request) {
	wf, ok := s.ownWorkflow(w, r)
	if !ok {
		return
	}
	list, err := s.store.WorkflowKeys(r.Context(), wf.ID)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": list})
}

// handleWorkflowKeyCreate 新建密钥，或把原来在 Dify 用的密钥登记进来，调用方就不用改。明文只返回这一次。
func (s *Server) handleWorkflowKeyCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name      string   `json:"name"`
		Existing  string   `json:"existing"`
		Days      int      `json:"days"`
		PerMinute int      `json:"per_minute"`
		AllowIPs  []string `json:"allow_ips"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 128 {
		writeErr(w, http.StatusBadRequest, "名称要在 1–128 个字之间")
		return
	}
	key := strings.TrimSpace(in.Existing)
	if key == "" {
		key = "app-" + secret.Token()
	} else if !workflowKeyFormat.MatchString(key) {
		writeErr(w, http.StatusBadRequest, "沿用的密钥至少 20 个字符，只含字母、数字、下划线和连字符")
		return
	}
	k := &store.WorkflowKey{WorkflowID: runtimeID(r, "id"), Name: in.Name, Hint: secret.Hint(key), PerMinute: in.PerMinute}
	if err := s.keyLimits(r.Context(), k, in.Days, in.AllowIPs); err != nil {
		var invalid workflow.ValidationError
		if errors.As(err, &invalid) {
			writeErr(w, http.StatusBadRequest, invalid[0].Message)
			return
		}
		s.workflowError(w, r, err)
		return
	}
	err := s.store.CreateWorkflowKey(r.Context(), currentUser(r).ID, k, secret.Hash(key))
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "这个密钥已经登记过")
		return
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.key.create", r.PathValue("id"), map[string]any{"key": k.ID, "existing": in.Existing != "", "expires_at": k.ExpiresAt, "per_minute": k.PerMinute, "allow_ips": k.AllowIPs})
	writeJSON(w, http.StatusCreated, map[string]any{"key": k, "secret": key})
}

func (s *Server) handleWorkflowKeyDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteWorkflowKey(r.Context(), runtimeID(r, "id"), currentUser(r).ID, runtimeID(r, "key")); err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.key.delete", r.PathValue("id"), map[string]any{"key": runtimeID(r, "key")})
	w.WriteHeader(http.StatusNoContent)
}
