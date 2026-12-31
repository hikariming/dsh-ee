package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// 对话流程与实时查看（docs/workflow-engine.md §10）。一条消息就是一次运行；
// 历史和会话变量在提交时定下来，运行结束后写回。

var errChatBusy = errors.New("上一条消息还没有回答完，或对话已在别处继续，请刷新")

// workflowCaller 是发起对话的一方：网页上的员工，或带密钥的外部系统。
type workflowCaller struct {
	wf      *store.Workflow
	owner   int64
	endUser string
	source  string
	// draft 表示用草稿对话，只有所有者和协作者能用。
	draft   bool
	version int
}

type chatInput struct {
	Query        string
	Inputs       json.RawMessage
	Files        []workflow.File
	Conversation string
}

func (s *Server) callerSpec(ctx context.Context, c workflowCaller) (json.RawMessage, *workflow.Spec, error) {
	raw := c.wf.Draft
	if !c.draft {
		v, err := s.store.WorkflowVersion(ctx, c.wf.ID, c.version)
		if err != nil {
			return nil, nil, err
		}
		raw = v.Spec
	}
	spec, err := workflow.Parse(raw)
	return raw, spec, err
}

// sendChat 发一条消息；没有给对话时新建一段。
func (s *Server) sendChat(ctx context.Context, c workflowCaller, in chatInput) (*store.WorkflowConversation, *store.WorkflowMessage, error) {
	if c.wf.Mode != store.WorkflowModeChat {
		return nil, nil, workflow.ValidationError{{Field: "mode", Message: "这个工作流不是对话流程"}}
	}
	if strings.TrimSpace(in.Query) == "" || len(in.Query) > 100_000 {
		return nil, nil, workflow.ValidationError{{Field: "query", Message: "不能为空，最长 100000 字节"}}
	}
	raw, spec, err := s.callerSpec(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	var conv *store.WorkflowConversation
	sent := false
	history, last := []workflow.Turn{}, int64(0)
	if in.Conversation == "" {
		var inputs json.RawMessage
		if inputs, err = spec.PrepareInputs(orEmpty(in.Inputs)); err != nil {
			return nil, nil, err
		}
		conv = &store.WorkflowConversation{WorkflowID: c.wf.ID, OwnerID: c.owner, EndUser: c.endUser, Title: cutRunes(strings.TrimSpace(in.Query), 40), Inputs: inputs, Draft: c.draft}
		if err := s.store.CreateWorkflowConversation(ctx, conv); err != nil {
			return nil, nil, err
		}
		defer func() {
			// 第一条消息没发出去时不留空对话。
			if !sent {
				_ = s.store.DeleteWorkflowConversation(context.WithoutCancel(ctx), conv.ID)
			}
		}()
	} else {
		if conv, err = s.store.WorkflowConversation(ctx, in.Conversation, c.wf.ID, c.owner, c.endUser); err != nil {
			return nil, nil, err
		}
		messages, err := s.conversationMessages(ctx, conv, 0, workflow.MaxMemory)
		if err != nil {
			return nil, nil, err
		}
		for _, m := range messages {
			last = m.ID
			if m.Status == store.WorkflowSucceeded {
				history = append(history, workflow.Turn{Query: m.Query, Answer: m.Answer})
			}
		}
		// messages 里可能刚写回过会话变量，重新读一次。
		if conv, err = s.store.WorkflowConversation(ctx, in.Conversation, c.wf.ID, c.owner, c.endUser); err != nil {
			return nil, nil, err
		}
	}
	history = trimHistory(history, 256<<10)
	vars := map[string]any{}
	if err := workflow.Decode(conv.Vars, &vars); err != nil {
		return nil, nil, err
	}
	if in.Files == nil {
		in.Files = []workflow.File{}
	}
	files, err := json.Marshal(in.Files)
	if err != nil {
		return nil, nil, err
	}
	m := &store.WorkflowMessage{PublicID: store.NewUUID(), Query: in.Query, Files: files}
	runContext, err := json.Marshal(workflow.RunContext{Conv: vars, History: history, Stream: true, Sys: map[string]any{
		"query": in.Query, "files": in.Files, "conversation_id": conv.PublicID, "message_id": m.PublicID, "turn": len(history) + 1, "dialogue_count": len(history), // 和 Dify 一样从 0 计
		"user": s.callerName(ctx, c),
	}})
	if err != nil {
		return nil, nil, err
	}
	run, err := s.prepareWorkflow(ctx, store.WorkflowRun{
		OwnerID: c.owner, WorkflowID: c.wf.ID, Version: c.version, Source: c.source, EndUser: c.endUser, Spec: raw, Inputs: conv.Inputs, Context: runContext,
	})
	if err == nil {
		err = s.store.CreateWorkflowMessage(ctx, conv, last, m, *run)
	}
	if errors.Is(err, store.ErrConflict) {
		err = errChatBusy
	}
	if err != nil {
		return nil, nil, err
	}
	sent = true
	s.kickWorkflows()
	return conv, m, nil
}

// trimHistory 从最近的开始保留，总量不超过 limit 字节。
func trimHistory(h []workflow.Turn, limit int) []workflow.Turn {
	for i := len(h) - 1; i >= 0; i-- {
		if limit -= len(h[i].Query) + len(h[i].Answer); limit < 0 {
			return h[i+1:]
		}
	}
	return h
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func orEmpty(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`{}`)
	}
	return raw
}

func (s *Server) callerName(ctx context.Context, c workflowCaller) string {
	if c.source == store.WorkflowSourceKey {
		return c.endUser
	}
	if c.source == store.WorkflowSourceSite {
		return "访客"
	}
	if u, err := s.store.GetUser(ctx, c.owner); err == nil {
		return u.DisplayName
	}
	return ""
}

// conversationMessages 读消息，并把已经结束的运行写回去。
func (s *Server) conversationMessages(ctx context.Context, conv *store.WorkflowConversation, before int64, limit int) ([]*store.WorkflowMessage, error) {
	list, err := s.store.WorkflowMessages(ctx, conv.ID, before, limit)
	if err != nil {
		return nil, err
	}
	for _, m := range list {
		if err := s.settleMessage(ctx, conv, m); err != nil {
			return nil, err
		}
	}
	return list, nil
}

// settleMessage 在运行结束后算出回答并写回；还没结束时只更新 m，不写回。
func (s *Server) settleMessage(ctx context.Context, conv *store.WorkflowConversation, m *store.WorkflowMessage) error {
	if m.Settled {
		return nil
	}
	run, err := s.store.WorkflowRun(ctx, m.RunID, conv.OwnerID)
	if err != nil {
		return err
	}
	m.Status, m.Error = run.Status, run.Error
	nodes, err := s.store.WorkflowNodes(ctx, run.ID)
	if err != nil {
		return err
	}
	spec, err := workflow.Parse(run.Spec)
	if err != nil {
		return err
	}
	if run.FinishedAt == nil {
		// 等人处理时可能停很久，已经说出的部分要看得到。
		m.Answer = spec.Answer(nodes, nil, true)
		return nil
	}
	m.Answer = spec.Answer(nodes, nil, false)
	var vars json.RawMessage
	if run.Status == store.WorkflowSucceeded {
		vars = run.Conv
	}
	return s.store.SettleWorkflowMessage(ctx, conv.ID, m, vars)
}

// ---- 实时查看 ----

const watchEvery = 300 * time.Millisecond

// runUpdate 是一次变化：节点状态、回答新增的部分，或运行结束。
type runUpdate struct {
	node *store.WorkflowNode
	// text 是回答新增的部分；replace 为真时是整段新的回答（前面的内容变了）。
	text    string
	replace bool
	idle    bool
	run     *store.WorkflowRun
}

// watchRun 跟着一次运行，直到它结束、挂起或 ctx 结束。状态都从数据库读，由哪个实例执行都一样。
func (s *Server) watchRun(ctx context.Context, id, owner int64, send func(runUpdate) error) error {
	run, err := s.store.WorkflowRun(ctx, id, owner)
	if err != nil {
		return err
	}
	spec, err := workflow.Parse(run.Spec)
	if err != nil {
		return err
	}
	answers := false
	spec.Each(func(n *workflow.Node) { answers = answers || n.Type == workflow.TypeAnswer })
	seen, sent, beat := map[string]string{}, "", time.Now()
	var nodes []store.WorkflowNode
	for {
		// 先读运行状态再读节点：看到「已结束」时，节点的变化一定已经都在了。
		status, err := s.store.WorkflowRunStatus(ctx, id)
		if err != nil {
			return err
		}
		states, err := s.store.WorkflowNodeStates(ctx, id)
		if err != nil {
			return err
		}
		changed, streaming := false, false
		for i := range states {
			n := &states[i]
			streaming = streaming || n.Status == store.WorkflowRunning
			if mark := fmt.Sprintf("%s/%d", n.Status, n.Attempt); seen[n.NodeID] != mark {
				seen[n.NodeID], changed = mark, true
				if err := send(runUpdate{node: n}); err != nil {
					return err
				}
			}
		}
		if answers && (changed || streaming) {
			if changed {
				if nodes, err = s.store.WorkflowNodes(ctx, id); err != nil {
					return err
				}
			}
			deltas, err := s.store.WorkflowDeltas(ctx, id)
			if err != nil {
				return err
			}
			text := spec.Answer(nodes, deltas, true)
			if rest, ok := strings.CutPrefix(text, sent); !ok {
				// 模型重试时内容会变；只是暂时变短（节点刚完成、输出还没读到）就等下一轮。
				if !strings.HasPrefix(sent, text) {
					if err := send(runUpdate{text: text, replace: true}); err != nil {
						return err
					}
					sent = text
				}
			} else if rest != "" {
				if err := send(runUpdate{text: rest}); err != nil {
					return err
				}
				sent = text
			}
		}
		if status != store.WorkflowQueued && status != store.WorkflowRunning {
			if run, err = s.store.WorkflowRun(ctx, id, owner); err != nil {
				return err
			}
			if run.Status == status {
				return send(runUpdate{run: run})
			}
			continue
		}
		if time.Since(beat) > 10*time.Second {
			beat = time.Now()
			if err := send(runUpdate{idle: true}); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.streamsDone:
			return errors.New("服务正在重启，请重新连接")
		case <-time.After(watchEvery):
		}
	}
}

// eventStream 写 SSE；name 为空时只写 data 行（Dify 的格式）。
type eventStream struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func newEventStream(w http.ResponseWriter) *eventStream {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	return &eventStream{w, http.NewResponseController(w)}
}

func (e *eventStream) send(name string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if name != "" {
		if _, err := fmt.Fprintf(e.w, "event: %s\n", name); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(e.w, "data: %s\n\n", raw); err != nil {
		return err
	}
	return e.rc.Flush()
}

func (s *Server) handleWorkflowEvents(w http.ResponseWriter, r *http.Request) {
	id, owner := runtimeID(r, "id"), currentUser(r).ID
	if _, err := s.store.WorkflowRun(r.Context(), id, owner); err != nil {
		s.workflowError(w, r, err)
		return
	}
	out := newEventStream(w)
	err := s.watchRun(r.Context(), id, owner, func(u runUpdate) error {
		switch {
		case u.node != nil:
			return out.send("node", u.node)
		case u.run != nil:
			return out.send("done", map[string]any{"status": u.run.Status, "error": u.run.Error, "outputs": u.run.Outputs})
		case u.idle:
			return out.send("ping", struct{}{})
		}
		return out.send("answer", map[string]any{"text": u.text, "replace": u.replace})
	})
	if err != nil && r.Context().Err() == nil {
		_ = out.send("error", map[string]string{"error": "连接中断，请刷新"})
		s.log.Info("工作流实时查看中断", "workflow_run", id, "err", err)
	}
}

// ---- 网页上的对话 ----

// webCaller 确认当前用户能用这个对话流程。
func (s *Server) webCaller(w http.ResponseWriter, r *http.Request, draft bool) (workflowCaller, bool) {
	wf, err := s.store.Workflow(r.Context(), runtimeID(r, "id"))
	if err != nil {
		s.workflowError(w, r, err)
		return workflowCaller{}, false
	}
	v := viewerOf(r)
	c := workflowCaller{wf: wf, owner: v.user.ID, source: store.WorkflowSourceWeb, version: usableVersion(v, wf)}
	if draft && canEditWorkflow(wf, v.user.ID) {
		c.draft, c.version, c.source = true, 0, store.WorkflowSourceDebug
	} else if c.version == 0 {
		s.workflowError(w, r, store.ErrNotFound)
		return workflowCaller{}, false
	}
	return c, true
}

func (s *Server) handleWorkflowChat(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Conversation string          `json:"conversation_id"`
		Query        string          `json:"query"`
		Inputs       json.RawMessage `json:"inputs"`
		Files        []int64         `json:"files"`
		Draft        bool            `json:"draft"`
	}
	if !readJSONLimit(w, r, &in, 1<<20) {
		return
	}
	c, ok := s.webCaller(w, r, in.Draft)
	if !ok {
		return
	}
	files := []workflow.File{}
	for _, id := range in.Files {
		f, err := s.store.WorkflowFile(r.Context(), id, c.owner)
		if err != nil {
			s.workflowError(w, r, err)
			return
		}
		files = append(files, workflowFileRef(f))
	}
	conv, m, err := s.sendChat(r.Context(), c, chatInput{Query: in.Query, Inputs: in.Inputs, Files: files, Conversation: in.Conversation})
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"conversation": conv, "message": m})
}

func (s *Server) handleWorkflowConversations(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.WorkflowConversations(r.Context(), runtimeID(r, "id"), currentUser(r).ID, "", time.Time{}, 100)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": list})
}

func (s *Server) webConversation(w http.ResponseWriter, r *http.Request) (*store.WorkflowConversation, bool) {
	c, err := s.store.WorkflowConversation(r.Context(), r.PathValue("conversation"), runtimeID(r, "id"), currentUser(r).ID, "")
	if err != nil {
		s.workflowError(w, r, err)
		return nil, false
	}
	return c, true
}

func (s *Server) handleWorkflowMessages(w http.ResponseWriter, r *http.Request) {
	c, ok := s.webConversation(w, r)
	if !ok {
		return
	}
	list, err := s.conversationMessages(r.Context(), c, 0, 200)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversation": c, "messages": list})
}

func (s *Server) handleWorkflowConversationDelete(w http.ResponseWriter, r *http.Request) {
	c, ok := s.webConversation(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteWorkflowConversation(r.Context(), c.ID); err != nil {
		s.workflowError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleWorkflowFeedback(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Rating string `json:"rating"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	c, ok := s.webConversation(w, r)
	if !ok {
		return
	}
	m, conversation, err := s.store.WorkflowMessage(r.Context(), r.PathValue("message"))
	if err == nil && conversation != c.ID {
		err = store.ErrNotFound
	}
	if err == nil && !slices.Contains([]string{"", "like", "dislike"}, in.Rating) {
		writeErr(w, http.StatusBadRequest, "rating 只能是 like、dislike 或空")
		return
	}
	if err == nil {
		err = s.store.SetWorkflowFeedback(r.Context(), m.ID, in.Rating)
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- 等人处理 ----

func (s *Server) handleWorkflowTasks(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.WorkflowTasks(r.Context(), currentUser(r).ID)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": list})
}

func (s *Server) handleWorkflowRespond(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string         `json:"action"`
		Values map[string]any `json:"values"`
	}
	raw := json.RawMessage{}
	if !readJSONLimit(w, r, &raw, workflow.MaxDataBytes) {
		return
	}
	if err := workflow.Decode(raw, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体格式错误："+err.Error())
		return
	}
	u := currentUser(r)
	err := s.answerWorkflow(r.Context(), runtimeID(r, "id"), u.ID, r.PathValue("node"), workflow.Response{Action: in.Action, Values: in.Values, ByID: u.ID, By: u.DisplayName})
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "已经处理过，或运行已结束")
		return
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.node.respond", r.PathValue("id"), map[string]any{"node": r.PathValue("node"), "action": in.Action})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) answerWorkflow(ctx context.Context, run, user int64, node string, resp workflow.Response) error {
	err := s.store.AnswerWorkflowNode(ctx, run, user, node, func(raw json.RawMessage) (json.RawMessage, error) {
		var p workflow.Prompt
		if err := workflow.Decode(raw, &p); err != nil {
			return nil, err
		}
		if user != 0 { // 超时没有表单可核对
			if err := p.Check(&resp); err != nil {
				return nil, err
			}
		}
		return json.Marshal(resp)
	})
	if err == nil {
		s.kickWorkflows()
	}
	return err
}

func (s *Server) kickWorkflows() {
	if e := s.workflowEngine.Load(); e != nil {
		e.Kick()
	}
}

// startedInputs 去掉流程没有声明的输入，并把数字文本转成数字；外部系统常这样传。
func startedInputs(spec *workflow.Spec, in map[string]any) map[string]any {
	fields := spec.Fields()
	if len(fields) == 0 {
		return in
	}
	out := maps.Clone(in)
	for name, v := range in {
		i := slices.IndexFunc(fields, func(f workflow.Field) bool { return f.Name == name })
		if i < 0 {
			delete(out, name)
			continue
		}
		if text, ok := v.(string); ok && fields[i].Type == "number" && text != "" {
			var n json.Number
			if json.Unmarshal([]byte(text), &n) == nil {
				out[name] = n
			}
		}
	}
	return out
}
