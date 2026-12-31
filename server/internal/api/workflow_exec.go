package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/rbac"
	"github.com/hikariming/dsh-ee/server/internal/runtime"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// 工作流引擎的真实执行器（docs/workflow-engine.md §5）。都以提交者本人的身份执行。

func (s *Server) workflowEnabled() bool { return s.opts.Workflow && s.opts.DemoSite == nil }

func (s *Server) runWorkflows(ctx context.Context) {
	defer close(s.workflowsDone)
	e := s.newWorkflowEngine()
	s.workflowEngine.Store(e)
	go s.runWorkflowClock(ctx)
	e.Work(ctx)
}

func (s *Server) newWorkflowEngine() *workflow.Engine {
	e := workflow.New(s.store, map[string]workflow.Executor{
		workflow.TypeLLM:   workflowLLM{s, s.Handler()},
		workflow.TypeCode:  workflowCode{s},
		workflow.TypeAgent: workflowAgent{s, time.Second},

		workflow.TypeClassify:  workflowClassify{workflowLLM{s, s.Handler()}},
		workflow.TypeExtract:   workflowExtract{workflowLLM{s, s.Handler()}},
		workflow.TypeKnowledge: workflowKnowledge{s},
		workflow.TypeTool:      workflowTool{s},
		workflow.TypeResearch:  workflowResearch{workflowLLM{s, s.Handler()}},
		workflow.TypeDocument:  workflowDocument{s},
		workflow.TypeHTTP:      newWorkflowHTTP(s.opts.WorkflowHTTPHosts),
	}, s.log)
	e.Secrets = s.workflowSecretValues
	return e
}

// WaitWorkflows 停机时等工作流让出租约，其他实例可以马上接手；最多等到 ctx 结束。
func (s *Server) WaitWorkflows(ctx context.Context) {
	if !s.workflowEnabled() {
		return
	}
	select {
	case <-s.workflowsDone:
	case <-ctx.Done():
	}
}

// workflowOwner 每次执行都重新确认提交者仍有资格，停用或调整权限后立即生效。
func (s *Server) workflowOwner(ctx context.Context, id int64) error {
	_, err := s.runtimeEmployee(ctx, id)
	if notFound(err) {
		return workflow.Permanent(errors.New("提交者的账号已停用或没有模型权限"))
	}
	return err
}

type workflowLLM struct {
	s       *Server
	gateway http.Handler
}

func (workflowLLM) Replay() workflow.Replay { return workflow.ReplayRerun }

func (e workflowLLM) Execute(ctx context.Context, t workflow.Task) (any, error) {
	var c workflow.LLMConfig
	if err := workflow.Decode(t.Config, &c); err != nil {
		return nil, workflow.Permanent(err)
	}
	system := c.System
	var schema any
	if c.Schema != nil {
		if err := workflow.Decode(c.Schema, &schema); err != nil {
			return nil, workflow.Permanent(err)
		}
		system = strings.TrimSpace(system + "\n\n只返回一个 JSON 对象，不要有其他文字，必须符合这个 JSON Schema：\n" + string(c.Schema))
	}
	messages := []any{}
	if system != "" {
		messages = append(messages, map[string]any{"role": "system", "content": system})
	}
	if c.Memory > 0 && t.Context != nil {
		h := t.Context.History
		for _, turn := range h[max(len(h)-c.Memory, 0):] {
			messages = append(messages, map[string]any{"role": "user", "content": turn.Query}, map[string]any{"role": "assistant", "content": turn.Answer})
		}
	}
	var content any = c.Prompt
	if c.Images != nil {
		parts, err := e.s.imageParts(ctx, t.OwnerID, c.Images)
		if err != nil {
			return nil, err
		}
		if len(parts) > 0 {
			content = append([]any{map[string]any{"type": "text", "text": c.Prompt}}, parts...)
		}
	}
	body := map[string]any{"model": c.Model, "messages": append(messages, map[string]any{"role": "user", "content": content})}
	if c.MaxTokens > 0 {
		body["max_tokens"] = c.MaxTokens
	}
	if c.Temperature != nil {
		body["temperature"] = *c.Temperature
	}
	if c.TopP != nil {
		body["top_p"] = *c.TopP
	}
	r, err := e.chat(ctx, t, c.Model, body, t.Emit != nil && schema == nil)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"text": r.text, "finish_reason": r.finish, "usage": r.usage}
	if schema != nil {
		value, err := jsonIn(r.text)
		if err == nil {
			err = workflow.CheckSchema(schema, value, "$")
		}
		if err != nil {
			return nil, fmt.Errorf("模型的回答不符合要求的格式：%w", err)
		}
		out["json"] = value
	}
	return out, nil
}

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type llmReply struct {
	text, finish string
	usage        json.RawMessage
	tools        []toolCall
}

// complete 用一段系统提示和一段用户内容调用模型。
func (e workflowLLM) complete(ctx context.Context, t workflow.Task, c workflow.LLMConfig) (*llmReply, error) {
	return e.chat(ctx, t, c.Model, map[string]any{"model": c.Model, "messages": []any{
		map[string]any{"role": "system", "content": c.System}, map[string]any{"role": "user", "content": c.Prompt},
	}}, false)
}

// chat 以提交者的身份调用一次模型。
func (e workflowLLM) chat(ctx context.Context, t workflow.Task, model string, body map[string]any, stream bool) (*llmReply, error) {
	if err := e.s.workflowOwner(ctx, t.OwnerID); err != nil {
		return nil, err
	}
	token, revoke, err := e.s.workflowToken(ctx, t, model)
	if err != nil {
		return nil, err
	}
	defer revoke()
	if stream {
		body["stream"] = true
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, workflow.Permanent(err)
	}
	// 在进程内走完整的网关处理链：模型权限、额度、故障转移和用量统计与员工自己调用一致。
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.RemoteAddr = "127.0.0.1:0"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := &responseBuffer{header: http.Header{}, status: http.StatusOK}
	if stream {
		rec.stream = &chatStream{emit: t.Emit}
	}
	e.gateway.ServeHTTP(rec, req)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rec.overflow {
		return nil, workflow.Permanent(errors.New("模型响应过大"))
	}
	if rec.streaming() && rec.status == http.StatusOK {
		return rec.stream.reply()
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content   string     `json:"content"`
				ToolCalls []toolCall `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage json.RawMessage `json:"usage"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	parseErr := json.Unmarshal(rec.body.Bytes(), &resp)
	if rec.status != http.StatusOK {
		err := fmt.Errorf("模型网关返回 HTTP %d：%s", rec.status, resp.Error.Message)
		if rec.status < 500 && rec.status != http.StatusTooManyRequests && rec.status != http.StatusRequestTimeout {
			return nil, workflow.Permanent(err)
		}
		return nil, err
	}
	if parseErr != nil || len(resp.Choices) == 0 {
		return nil, errors.New("模型响应格式不正确")
	}
	m := resp.Choices[0]
	return &llmReply{text: m.Message.Content, finish: m.FinishReason, usage: resp.Usage, tools: m.Message.ToolCalls}, nil
}

// chatStream 边收边解析模型的 SSE 流，攒够一小段就推出去。
type chatStream struct {
	emit    func(string)
	line    []byte
	text    strings.Builder
	pending strings.Builder
	last    time.Time
	finish  string
	usage   json.RawMessage
	done    bool
	failed  string
}

const streamFlushEvery = 250 * time.Millisecond

func (s *chatStream) Write(p []byte) {
	s.line = append(s.line, p...)
	for {
		i := bytes.IndexByte(s.line, '\n')
		if i < 0 {
			break
		}
		s.handle(bytes.TrimSpace(s.line[:i]))
		s.line = s.line[i+1:]
	}
	if s.pending.Len() > 0 && time.Since(s.last) >= streamFlushEvery {
		s.flush()
	}
}

func (s *chatStream) handle(line []byte) {
	data, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok {
		return
	}
	data = bytes.TrimSpace(data)
	if string(data) == "[DONE]" {
		s.done = true
		return
	}
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content string `json:"content"`
			} `json:"delta"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage json.RawMessage `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &chunk) != nil {
		return
	}
	if chunk.Error != nil {
		s.failed = chunk.Error.Message
	}
	if len(chunk.Usage) > 0 && string(chunk.Usage) != "null" {
		s.usage = chunk.Usage
	}
	for _, c := range chunk.Choices {
		s.text.WriteString(c.Delta.Content)
		s.pending.WriteString(c.Delta.Content)
		if c.FinishReason != "" {
			s.finish = c.FinishReason
		}
	}
}

func (s *chatStream) flush() {
	if s.pending.Len() > 0 {
		s.emit(s.pending.String())
		s.pending.Reset()
	}
	s.last = time.Now()
}

func (s *chatStream) reply() (*llmReply, error) {
	s.handle(bytes.TrimSpace(s.line))
	s.flush()
	if s.failed != "" {
		return nil, errors.New("模型中途返回错误：" + s.failed)
	}
	if !s.done && s.finish == "" {
		return nil, errors.New("模型的回答中途断开")
	}
	return &llmReply{text: s.text.String(), finish: s.finish, usage: s.usage}, nil
}

// workflowToken 签一张只能调用这个模型的短期令牌，节点结束就吊销。
func (s *Server) workflowToken(ctx context.Context, t workflow.Task, model string) (string, func(), error) {
	raw := runtimeTokenPrefix + secret.Token()
	expires := time.Now().UTC().Add(t.Timeout)
	at := &store.AccessToken{
		UserID: t.OwnerID, Name: "workflow", Prefix: raw[:12], Source: "runtime", ClientKind: store.ClientKindThirdParty,
		Scopes: []string{rbac.ScopeModels}, AllowedModels: []string{model}, ExpiresAt: &expires, CreatedBy: t.OwnerID,
	}
	if err := s.store.CreateAccessToken(ctx, at, secret.Hash(raw)); err != nil {
		return "", nil, fmt.Errorf("创建工作流令牌: %w", err)
	}
	return raw, func() {
		c, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		if err := s.store.RevokeToken(c, at.ID); err != nil && !notFound(err) {
			s.log.Warn("吊销工作流令牌失败", "workflow_run", t.RunID, "node", t.NodeID, "err", err)
		}
	}, nil
}

// responseBuffer 在内存里接住进程内请求的响应。
type responseBuffer struct {
	header   http.Header
	status   int
	wrote    bool
	overflow bool
	body     bytes.Buffer
	stream   *chatStream
}

// streaming 表示上游真的按流返回；不支持流式的上游会直接给完整 JSON。
func (b *responseBuffer) streaming() bool {
	return b.stream != nil && strings.HasPrefix(b.header.Get("Content-Type"), "text/event-stream")
}

// Flush 让网关能按流转发。
func (b *responseBuffer) Flush() {}

const workflowMaxResponse = 4 << 20

func (b *responseBuffer) Header() http.Header { return b.header }

func (b *responseBuffer) WriteHeader(status int) {
	if !b.wrote {
		b.status, b.wrote = status, true
	}
}

func (b *responseBuffer) Write(p []byte) (int, error) {
	b.wrote = true
	if b.body.Len()+len(p) > workflowMaxResponse {
		b.overflow = true
		return 0, errors.New("response too large")
	}
	if b.streaming() {
		b.stream.Write(p)
	}
	return b.body.Write(p)
}

type workflowCode struct{ s *Server }

const (
	workflowCodeDir = "/tmp/dsh-ee-code"
	// 源码作为函数体执行，参数是 inputs，返回值写回文件。stdout 只用于调试，不影响结果。
	workflowCodeRunner = `import { readFileSync, writeFileSync } from 'node:fs';
const AsyncFunction = (async () => {}).constructor;
const run = new AsyncFunction('inputs', readFileSync('source.js', 'utf8'));
const output = await run(JSON.parse(readFileSync('inputs.json', 'utf8')));
writeFileSync('output.json', JSON.stringify(output ?? null) ?? 'null');
process.exit(0);
`
	workflowPythonRunner = `import json
scope = {"__name__": "workflow_code"}
with open("source.py", encoding="utf-8") as f:
    exec(compile(f.read(), "source.py", "exec"), scope)
with open("inputs.json", encoding="utf-8") as f:
    inputs = json.load(f)
output = scope["main"](**inputs)
with open("output.json", "w", encoding="utf-8") as f:
    json.dump(output, f, ensure_ascii=False, allow_nan=False)
`
)

// Replay：沙箱断网且用完即毁，重跑不会影响外部。
func (workflowCode) Replay() workflow.Replay { return workflow.ReplayRerun }

func (e workflowCode) Execute(ctx context.Context, t workflow.Task) (any, error) {
	opts := e.s.opts.Runtime
	if opts.Provider == nil {
		return nil, workflow.Permanent(errors.New("云端运行时未启用"))
	}
	var c struct {
		Language string          `json:"language"`
		Source   string          `json:"source"`
		Inputs   json.RawMessage `json:"inputs"`
	}
	if err := json.Unmarshal(t.Config, &c); err != nil {
		return nil, workflow.Permanent(err)
	}
	if len(c.Inputs) == 0 {
		c.Inputs = json.RawMessage(`{}`)
	}
	if err := e.s.workflowOwner(ctx, t.OwnerID); err != nil {
		return nil, err
	}
	// AllowedHosts 必须是空切片而不是 nil：nil 表示不设网络策略。
	spec := runtime.SandboxSpec{Image: opts.Image, Timeout: t.Timeout + 30*time.Second, AllowedHosts: []string{}}
	if opts.Computer.NativeDiskQuota {
		spec.DiskQuotaBytes = opts.Computer.DiskLimitBytes
	}
	sandbox, err := opts.Provider.Create(ctx, spec)
	if err != nil {
		return nil, fmt.Errorf("创建沙箱失败: %w", err)
	}
	defer func() {
		c, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		if err := sandbox.Destroy(c); err != nil {
			e.s.log.Warn("销毁工作流沙箱失败，等它自己到期", "workflow_run", t.RunID, "node", t.NodeID, "err", err)
		}
	}()
	setup, err := sandbox.Exec(ctx, runtime.Command{Args: []string{"mkdir", "-p", workflowCodeDir}, Timeout: 10 * time.Second})
	if err != nil || setup.ExitCode != 0 {
		return nil, errors.New("准备沙箱失败")
	}
	command, files := []string{"node", "run.mjs"}, map[string][]byte{"run.mjs": []byte(workflowCodeRunner), "source.js": []byte(c.Source)}
	if c.Language == workflow.LangPython {
		command, files = []string{"python3", "-I", "run.py"}, map[string][]byte{"run.py": []byte(workflowPythonRunner), "source.py": []byte(c.Source)}
	}
	files["inputs.json"] = c.Inputs
	for name, content := range files {
		if err := sandbox.WriteFile(ctx, workflowCodeDir+"/"+name, content); err != nil {
			return nil, fmt.Errorf("写入沙箱失败: %w", err)
		}
	}
	res, err := sandbox.Exec(ctx, runtime.Command{Args: command, Dir: workflowCodeDir, Timeout: t.Timeout})
	if err != nil {
		return nil, fmt.Errorf("执行代码失败: %w", err)
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("代码退出码 %d：%s", res.ExitCode, res.Stderr)
	}
	f, err := sandbox.ReadFile(ctx, workflowCodeDir+"/output.json")
	if err != nil {
		return nil, fmt.Errorf("读取代码结果失败: %w", err)
	}
	defer f.Close()
	out, err := io.ReadAll(io.LimitReader(f, workflow.MaxDataBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取代码结果失败: %w", err)
	}
	if len(out) > workflow.MaxDataBytes {
		return nil, workflow.Permanent(errors.New("代码结果超过 1 MiB"))
	}
	return json.RawMessage(out), nil
}

type workflowAgent struct {
	s    *Server
	poll time.Duration
}

// Replay：云任务有自己的租约和重试，崩溃后按幂等键接上原来那条，不会再建一个。
func (workflowAgent) Replay() workflow.Replay { return workflow.ReplayAttach }

func (e workflowAgent) Execute(ctx context.Context, t workflow.Task) (any, error) {
	if e.s.opts.Runtime.Provider == nil {
		return nil, workflow.Permanent(errors.New("云端运行时未启用"))
	}
	var c workflow.AgentConfig
	if err := json.Unmarshal(t.Config, &c); err != nil {
		return nil, workflow.Permanent(err)
	}
	if len(c.Prompt) > 8000 {
		return nil, workflow.Permanent(errors.New("Agent 提示词超过 8000 字节"))
	}
	if err := e.s.workflowOwner(ctx, t.OwnerID); err != nil {
		return nil, err
	}
	var task *store.RuntimeTask
	for {
		var err error
		if task == nil {
			// 已经提交过时，这里返回的就是原来那条。
			task, err = e.s.store.EnqueueRuntimeTask(ctx, store.RuntimeTask{
				OwnerID: t.OwnerID, RunAsID: t.OwnerID, Prompt: c.Prompt, IdempotencyKey: t.Key, TimeoutSeconds: int(t.Timeout.Seconds()),
			})
		} else {
			task, err = e.s.store.RuntimeTask(ctx, task.ID, t.OwnerID)
		}
		switch {
		case ctx.Err() != nil:
			e.abandon(ctx, t)
			return nil, context.Cause(ctx)
		case errors.Is(err, store.ErrRuntimeQueueFull):
			// 员工的云任务队列满了：等前面的跑完，不算失败。
			task = nil
		case errors.Is(err, store.ErrConflict), notFound(err):
			return nil, workflow.Permanent(errors.New("云任务不存在或与已提交的内容不一致"))
		case err != nil:
			return nil, fmt.Errorf("提交或查询云任务: %w", err)
		case task.Status == store.RuntimeSucceeded:
			return map[string]any{"summary": task.Summary, "task_id": task.ID}, nil
		case task.Status == store.RuntimeFailed:
			return nil, fmt.Errorf("云任务 %d 失败：%s", task.ID, task.Error)
		case task.Status == store.RuntimeCanceled:
			return nil, workflow.Permanent(fmt.Errorf("云任务 %d 已被取消", task.ID))
		}
		select {
		case <-ctx.Done():
			e.abandon(ctx, t)
			return nil, context.Cause(ctx)
		case <-time.After(e.poll):
		}
	}
}

// abandon 在运行失败或取消时取消云任务；停机或换实例时不动它，接手的一方还要接着等。
func (e workflowAgent) abandon(ctx context.Context, t workflow.Task) {
	c, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	if !errors.Is(context.Cause(ctx), workflow.ErrAborted) {
		run, err := e.s.store.WorkflowRun(c, t.RunID, t.OwnerID)
		if err != nil || run.Status != store.WorkflowCanceled && run.Status != store.WorkflowFailed {
			return
		}
	}
	e.s.cancelWorkflowTask(c, t.OwnerID, t.Key)
}

func (s *Server) cancelWorkflowTask(ctx context.Context, ownerID int64, key string) {
	task, err := s.store.RuntimeTaskByKey(ctx, ownerID, key)
	if err == nil && (task.Status == store.RuntimeQueued || task.Status == store.RuntimeRunning) {
		err = s.store.CancelRuntimeTask(ctx, task.ID, ownerID)
	}
	if err != nil && !notFound(err) && !errors.Is(err, store.ErrConflict) {
		s.log.Warn("取消工作流的云任务失败", "key", key, "err", err)
	}
}
