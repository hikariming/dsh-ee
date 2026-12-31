package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/rbac"
	"github.com/hikariming/dsh-ee/server/internal/runtime"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// 一条含 LLM、分支、代码和 Agent 的流程，走真实的模型网关处理链、runtime_tasks 和真实的 Node.js；
// 只有上游模型和沙箱隔离是替身。
const workflowTestSpec = `{"version":1,"nodes":[
	{"id":"start","type":"start"},
	{"id":"llm","type":"llm","config":{"model":"chat","prompt":"总结：{{start.text}}"}},
	{"id":"check","type":"if","config":{"match":"all","conditions":[{"left":"{{start.amount}}","op":"gt","right":1000}]}},
	{"id":"code","type":"code","config":{"source":"return {total: inputs.amount * 2, text: inputs.text}","inputs":{"amount":"{{start.amount}}","text":"{{llm.text}}"}}},
	{"id":"other","type":"code","config":{"source":"throw new Error('不该走到这里')"}},
	{"id":"agent","type":"agent","timeout_seconds":15,"config":{"prompt":"核查 {{code.total}}"}},
	{"id":"end","type":"end","config":{"outputs":{"text":"{{code.text}}","total":"{{code.total}}","agent":"{{agent.summary}}","other":"{{other.x}}"}}}],
	"edges":[{"from":"start","to":"llm"},{"from":"llm","to":"check"},{"from":"check","to":"code","when":"true"},{"from":"check","to":"other","when":"false"},
	{"from":"code","to":"agent"},{"from":"agent","to":"end"},{"from":"other","to":"end"}]}`

const (
	workflowTestInputs = `{"text":"原文","amount":1500}`
	workflowTestOutput = `{"agent":"核查通过","other":null,"text":"模型回答","total":3000}`
)

// localSandbox 在临时目录里真的运行 node；dsh 命令返回固定的最终回复。
type localSandbox struct {
	dir string
	hit func(node string) // 外部执行真正开始时调用
}

func (p localSandbox) Create(_ context.Context, spec runtime.SandboxSpec) (runtime.Sandbox, error) {
	if spec.AllowedHosts == nil {
		return nil, errors.New("沙箱没有设置网络策略")
	}
	dir, err := os.MkdirTemp(p.dir, "sandbox")
	return localSandbox{dir, p.hit}, err
}

func (p localSandbox) path(name string) string { return filepath.Join(p.dir, name) }

func (p localSandbox) Exec(ctx context.Context, c runtime.Command) (runtime.Result, error) {
	switch c.Args[0] {
	case "mkdir":
		return runtime.Result{}, os.MkdirAll(p.path(c.Args[len(c.Args)-1]), 0o755)
	case "dsh":
		p.hit("agent")
		c.OnStdout(`{"type":"final","text":"核查通过"}` + "\n")
		return runtime.Result{}, nil
	}
	p.hit("code")
	cmd := exec.CommandContext(ctx, c.Args[0], c.Args[1:]...)
	cmd.Dir = p.path(c.Dir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if cmd.ProcessState == nil {
		return runtime.Result{}, err
	}
	return runtime.Result{Stderr: stderr.String(), ExitCode: cmd.ProcessState.ExitCode()}, nil
}

func (p localSandbox) WriteFile(_ context.Context, name string, value []byte) error {
	if err := os.MkdirAll(filepath.Dir(p.path(name)), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p.path(name), value, 0o600)
}

func (p localSandbox) ReadFile(_ context.Context, name string) (io.ReadCloser, error) {
	return os.Open(p.path(name))
}

func (localSandbox) ListFiles(context.Context, string) ([]runtime.File, error) { return nil, nil }
func (localSandbox) Destroy(context.Context) error                             { return nil }

type workflowFixture struct {
	t        *testing.T
	dsn      string
	st       *store.Store
	box      *secret.Box
	employee *store.User
	llmCalls atomic.Int32
	onLLM    func(*http.Request)
	// onAsk 可以接管模型的回答；返回空文本时用默认的。
	onAsk func(body []byte) string
	// assistNode 是假助手要替换的节点。
	assistNode string
}

var workflowTestKey = bytes.Repeat([]byte{7}, 32)

func newWorkflowFixture(t *testing.T) *workflowFixture {
	t.Helper()
	base := os.Getenv("DSH_EE_TEST_DSN")
	if base == "" {
		t.Skip("未设置 DSH_EE_TEST_DSN，跳过数据库集成测试")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("没有 node，跳过代码节点测试")
	}
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	name := "dsh_ee_test_" + hex.EncodeToString(suffix)
	f := &workflowFixture{t: t, dsn: strings.Replace(base, ")/", ")/"+name, 1)}
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var err error
	f.st, err = store.Open(ctx, f.dsn)
	must(err)
	t.Cleanup(func() {
		_, _ = f.st.DB().ExecContext(ctx, "DROP DATABASE `"+name+"`")
		f.st.Close()
	})
	must(f.st.Migrate(ctx))
	_, err = Bootstrap(ctx, f.st, "admin", "admin-password-123")
	must(err)
	role, err := f.st.GetRoleByCode(ctx, rbac.RoleMember)
	must(err)
	f.employee = &store.User{Username: "workflow-owner", DisplayName: "员工"}
	must(f.st.CreateUser(ctx, f.employee))
	must(f.st.SetUserRoles(ctx, f.employee.ID, []int64{role.ID}))
	_, err = f.st.DB().ExecContext(ctx, `UPDATE users SET monthly_token_limit=NULL WHERE id=?`, f.employee.ID)
	must(err)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.llmCalls.Add(1)
		if f.onLLM != nil {
			f.onLLM(r)
		}
		if bytes.Contains(body, []byte(`"stream":true`)) {
			// 流式：回答里带上收到的历史条数，用来检查记忆。
			w.Header().Set("Content-Type", "text/event-stream")
			for _, part := range []string{"第", "一", "段", fmt.Sprintf("（历史 %d 条）", bytes.Count(body, []byte(`"role":"assistant"`)))} {
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", part)
				_ = http.NewResponseController(w).Flush()
				time.Sleep(150 * time.Millisecond)
			}
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if bytes.Contains(body, []byte("企业知识库研究员")) && !bytes.Contains(body, []byte(`"role":"tool"`)) {
			writeJSON(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"content": "", "tool_calls": []any{
				map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "kb__search", "arguments": `{"query":"报销"}`}},
				map[string]any{"id": "c2", "type": "function", "function": map[string]any{"name": "kb__read", "arguments": `{"doc":1}`}}}}}}})
			return
		}
		if bytes.Contains(body, []byte("想太久")) { // 推理模型把上限全用在思考上
			writeJSON(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"finish_reason": "length", "message": map[string]any{"content": ""}}}})
			return
		}
		content := "模型回答"
		switch {
		case f.onAsk != nil && f.onAsk(body) != "":
			content = f.onAsk(body)
		case bytes.Contains(body, []byte("你是工作流编辑助手")):
			// 第一次编造一个不存在的工具，被退回后才给出能用的版本。
			node := `{"id":"n_2","type":"tool","config":{"connection":"made-up","tool":"x"}}`
			if bytes.Contains(body, []byte("清单里没有工具 made-up/x")) {
				node = `{"id":"n_2","type":"template","config":{"template":"改好了"}}`
			}
			content = `{"summary":"换掉了占位节点","edits":{"nodes":[` + strings.ReplaceAll(node, "n_2", f.assistNode) + `]}}`
		case bytes.Contains(body, []byte("改写成行为完全相同的 JavaScript")):
			// 第一次的测试用例和代码对不上，被退回后才改对。
			source := "return {even: 0}"
			if bytes.Contains(body, []byte("测试的结果不对")) {
				source = "return {even: inputs.n % 2 === 0 ? 1 : 0}"
			}
			raw, _ := json.Marshal(map[string]any{"source": source, "tests": []any{map[string]any{"inputs": map[string]any{"n": 2}, "output": map[string]any{"even": 1}}, map[string]any{"inputs": map[string]any{"n": 3}, "output": map[string]any{"even": 0}}}})
			content = string(raw)
		case bytes.Contains(body, []byte("你检查一份从 Dify 自动转换过来的工作流")):
			content = `{"findings":[],"edits":{}}`
		case bytes.Contains(body, []byte("文本分类器")):
			content = "```json\n{\"class_id\": \"refund\"}\n```"
		case bytes.Contains(body, []byte("参数提取器")):
			content = `{"city":"杭州","days":3,"extra":"没声明的参数"}`
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": content}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5},
		})
	}))
	t.Cleanup(upstream.Close)
	f.box, err = secret.NewBox(workflowTestKey)
	must(err)
	enc, err := f.box.Seal([]byte("sk-upstream"))
	must(err)
	p := &store.Provider{Name: "fake", Vendor: "openai", BaseURL: upstream.URL, APIKeyEnc: enc, Priority: 100, Enabled: true}
	must(f.st.CreateProvider(ctx, p))
	must(f.st.CreateModel(ctx, &store.Model{ProviderID: p.ID, Name: "chat", UpstreamModel: "chat", DisplayName: "chat", Enabled: true}))
	return f
}

func workflowTestServer(st *store.Store, box *secret.Box, dir string, hit func(string)) *Server {
	return New(st, box, Options{DataDir: dir, Workflow: true, Runtime: runtime.Settings{
		Provider: localSandbox{dir, hit}, Image: "unused", BaseURL: "https://gateway.example", Model: "chat",
		Command: []string{"dsh", "--json", "{prompt}"},
	}}, slog.New(slog.DiscardHandler))
}

func (f *workflowFixture) server(hit func(string)) *Server {
	return workflowTestServer(f.st, f.box, f.t.TempDir(), hit)
}

func fastWorkflowEngine(s *Server) *workflow.Engine {
	e := s.newWorkflowEngine()
	e.LeaseTTL, e.RenewEvery, e.PollEvery = 1500*time.Millisecond, 200*time.Millisecond, 50*time.Millisecond
	e.Executors[workflow.TypeAgent] = workflowAgent{s, 50 * time.Millisecond}
	return e
}

func (f *workflowFixture) submit() int64 {
	f.t.Helper()
	run, err := f.st.CreateWorkflowRun(context.Background(), store.WorkflowRun{
		OwnerID: f.employee.ID, Spec: json.RawMessage(workflowTestSpec), Inputs: json.RawMessage(workflowTestInputs)})
	if err != nil {
		f.t.Fatal(err)
	}
	return run.ID
}

func (f *workflowFixture) wait(id int64, status string) *store.WorkflowRun {
	f.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		r, err := f.st.WorkflowRun(context.Background(), id, f.employee.ID)
		if err != nil {
			f.t.Fatal(err)
		}
		if r.Status == status {
			return r
		}
		if r.FinishedAt != nil || time.Now().After(deadline) {
			nodes, _ := f.st.WorkflowNodes(context.Background(), id)
			f.t.Fatalf("运行状态是 %s（%s），期望 %s；节点 %+v", r.Status, r.Error, status, nodes)
		}
	}
}

func (f *workflowFixture) agentTasks() (n int) {
	f.t.Helper()
	if err := f.st.DB().QueryRow(`SELECT COUNT(*) FROM runtime_tasks`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// TestWorkflowSurvivesKill 对每个节点的三个时刻真的 SIGKILL 执行它的进程，再启动新进程，检查：
// 能跑完；结果已提交的节点不重跑；Agent 任务只建一条。
func TestWorkflowSurvivesKill(t *testing.T) {
	const (
		during = "during" // 外部执行已经开始，还没返回
		before = "before" // 执行完，结果还没提交
		after  = "after"  // 结果已提交，还没推进下一步
	)
	for _, phase := range []string{during, before, after} {
		for _, nodes := range [][]string{{"start", "llm", "check"}, {"code", "agent", "end"}} {
			t.Run(phase+"/"+nodes[0], func(t *testing.T) {
				f := newWorkflowFixture(t)
				t.Parallel()
				for _, node := range nodes {
					f.killAt(t, node, phase)
				}
			})
		}
	}
}

func (f *workflowFixture) killAt(t *testing.T, node, phase string) {
	t.Helper()
	ledger := filepath.Join(t.TempDir(), "ledger")
	reached := make(chan struct{}, 1)
	llmBefore, tasksBefore := f.llmCalls.Load(), f.agentTasks()
	f.onLLM = nil
	if node == "llm" && phase == "during" {
		first := true
		f.onLLM = func(r *http.Request) {
			if first {
				first = false
				reached <- struct{}{}
				<-r.Context().Done()
			}
		}
	}
	id := f.submit()

	worker := f.spawn(t, ledger, node+":"+phase, reached)
	select {
	case <-reached:
	case <-time.After(30 * time.Second):
		t.Fatalf("%s/%s：没有走到要强杀的位置", node, phase)
	}
	if err := worker.Process.Kill(); err != nil { // SIGKILL，没有任何收尾机会
		t.Fatal(err)
	}
	_ = worker.Wait()
	if node == "agent" && phase == "during" {
		// 云任务自己的租约是「超时 + 45 秒」。测试不真等一分钟，直接让它到期。
		if _, err := f.st.DB().Exec(`UPDATE runtime_tasks SET lease_until='2000-01-01' WHERE status='running'`); err != nil {
			t.Fatal(err)
		}
	}

	next := f.spawn(t, ledger, "", nil)
	run := f.wait(id, store.WorkflowSucceeded)
	_ = next.Process.Kill()
	_ = next.Wait()

	if string(run.Outputs) != workflowTestOutput {
		t.Errorf("%s/%s：outputs = %s", node, phase, run.Outputs)
	}
	calls := map[string]int{"llm": int(f.llmCalls.Load() - llmBefore)}
	b, _ := os.ReadFile(ledger)
	for _, line := range strings.Fields(string(b)) {
		calls[line]++
	}
	for _, n := range []string{"start", "llm", "check", "code", "agent", "end"} {
		want := 1
		if n == node && (phase == "during" || phase == "before" && n != "agent") {
			want = 2 // 只有结果没提交的那个节点会重跑；Agent 执行完后重启，接上的是已完成的任务
		}
		if calls[n] != want {
			t.Errorf("%s/%s：%s 执行了 %d 次，期望 %d", node, phase, n, calls[n], want)
		}
	}
	if n := f.agentTasks() - tasksBefore; n != 1 {
		t.Errorf("%s/%s：建了 %d 条云任务", node, phase, n)
	}
}

// spawn 启动一个真正的子进程当服务端实例；它走到 stopAt 时停住并通知 reached。
func (f *workflowFixture) spawn(t *testing.T, ledger, stopAt string, reached chan<- struct{}) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestWorkflowWorkerProcess$")
	cmd.Env = append(os.Environ(), "WORKFLOW_WORKER_DSN="+f.dsn, "WORKFLOW_WORKER_LEDGER="+ledger, "WORKFLOW_WORKER_STOP="+stopAt, "WORKFLOW_WORKER_DIR="+t.TempDir())
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	go func() {
		for sc := bufio.NewScanner(out); sc.Scan(); {
			if sc.Text() == "REACHED" && reached != nil {
				reached <- struct{}{}
			}
		}
	}()
	return cmd
}

// TestWorkflowWorkerProcess 不是测试，是 spawn 启动的子进程入口。
func TestWorkflowWorkerProcess(t *testing.T) {
	dsn := os.Getenv("WORKFLOW_WORKER_DSN")
	if dsn == "" {
		t.Skip("只由 TestWorkflowSurvivesKill 启动")
	}
	st, err := store.OpenExisting(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := os.OpenFile(os.Getenv("WORKFLOW_WORKER_LEDGER"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	reach := func(point string) {
		if point == os.Getenv("WORKFLOW_WORKER_STOP") {
			fmt.Println("REACHED")
			select {}
		}
	}
	hit := func(node string) {
		_, _ = ledger.WriteString(node + "\n")
		reach(node + ":during")
	}
	box, err := secret.NewBox(workflowTestKey)
	if err != nil {
		t.Fatal(err)
	}
	s := workflowTestServer(st, box, os.Getenv("WORKFLOW_WORKER_DIR"), hit)
	e := fastWorkflowEngine(s)
	e.Store = stoppingStore{st, reach}
	for _, typ := range []string{workflow.TypeStart, workflow.TypeIf, workflow.TypeCode, workflow.TypeEnd} {
		e.Executors[typ] = countingNode{e.Executors[typ], hit}
	}
	go s.runCloudWorker(context.Background())
	e.Work(context.Background())
}

type stoppingStore struct {
	*store.Store
	reach func(string)
}

func (s stoppingStore) SaveWorkflowNode(ctx context.Context, r *store.WorkflowRun, n *store.WorkflowNode) error {
	if n.Status != store.WorkflowSucceeded {
		return s.Store.SaveWorkflowNode(ctx, r, n)
	}
	s.reach(n.NodeID + ":before")
	err := s.Store.SaveWorkflowNode(ctx, r, n)
	s.reach(n.NodeID + ":after")
	return err
}

type countingNode struct {
	workflow.Executor
	hit func(string)
}

func (c countingNode) Execute(ctx context.Context, t workflow.Task) (any, error) {
	c.hit(t.NodeID)
	return c.Executor.Execute(ctx, t)
}

func TestWorkflowAPI(t *testing.T) {
	f := newWorkflowFixture(t)
	t.Parallel()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	release := make(chan struct{})
	s := f.server(func(node string) {
		if node == "agent" {
			<-release
		}
	})
	request := runtimeTestClient(t, s, f.employee.ID)
	submit := `{"spec":` + workflowTestSpec + `,"inputs":` + workflowTestInputs + `,"idempotency_key":"k"}`
	post := func(body string, want int) (run store.WorkflowRun) {
		t.Helper()
		rec := request("POST", "/api/workflow/runs", body)
		if rec.Code != want {
			t.Fatalf("提交：HTTP %d %s", rec.Code, rec.Body)
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &run)
		return run
	}
	run := post(submit, http.StatusAccepted)
	if again := post(submit, http.StatusAccepted); again.ID != run.ID {
		t.Fatal("幂等键没有生效")
	}
	rec := request("POST", "/api/workflow/runs", `{"spec":{"version":1,"nodes":[{"id":"a","type":"llm","config":{"prompt":"x"}}],"edges":[]}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `{"node":"a","field":"config.model","message":"不能为空"}`) {
		t.Fatalf("无效流程：HTTP %d %s", rec.Code, rec.Body)
	}

	path := "/api/workflow/runs/" + strconv.FormatInt(run.ID, 10)
	admin, err := f.st.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	asAdmin := runtimeTestClient(t, s, admin.ID)
	for _, p := range [][2]string{{"GET", path}, {"POST", path + "/cancel"}} {
		if rec := asAdmin(p[0], p[1], ""); rec.Code != http.StatusNotFound {
			t.Fatalf("管理员访问别人的运行 %v：HTTP %d", p, rec.Code)
		}
	}
	if rec := asAdmin("POST", "/api/workflow/runs", submit); rec.Code != http.StatusForbidden {
		t.Fatalf("管理员账号提交：HTTP %d", rec.Code)
	}

	go s.runCloudWorker(ctx)
	go fastWorkflowEngine(s).Work(ctx)
	close(release)
	f.wait(run.ID, store.WorkflowSucceeded)
	rec = request("GET", path, "")
	var got struct {
		Run    store.WorkflowRun
		Nodes  []store.WorkflowNode
		Events []store.WorkflowEvent
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || string(got.Run.Outputs) != workflowTestOutput || len(got.Nodes) != 7 || len(got.Events) < 14 {
		t.Fatalf("查询结果：%v %s", err, rec.Body)
	}
	// 用量记在员工账上，短期令牌都已吊销
	if used, err := f.st.MonthTokensByUser(ctx, f.employee.ID); err != nil || used != 5 {
		t.Fatalf("记账 %d: %v", used, err)
	}
	var live int
	if err := f.st.DB().QueryRow(`SELECT COUNT(*) FROM access_tokens WHERE name='workflow' AND revoked_at IS NULL`).Scan(&live); err != nil || live != 0 {
		t.Fatalf("还有 %d 张有效令牌: %v", live, err)
	}

	// 权限在执行时重新检查：令牌不能用没有授权的模型
	rec = request("POST", "/api/workflow/runs", strings.Replace(`{"spec":`+workflowTestSpec+`,"inputs":`+workflowTestInputs+`}`, `"model":"chat"`, `"model":"secret-model"`, 1))
	if rec.Code != http.StatusAccepted {
		t.Fatal(rec.Body)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &run)
	if failed := f.wait(run.ID, store.WorkflowFailed); !strings.Contains(failed.Error, "节点 llm 失败") {
		t.Fatal(failed.Error)
	}
}

func TestWorkflowCancelStopsAgentTask(t *testing.T) {
	f := newWorkflowFixture(t)
	t.Parallel()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	s := f.server(func(string) {})
	id := f.submit()
	// 不启动云任务 worker：Agent 任务会一直排队
	done := make(chan struct{})
	engineCtx, stopEngine := context.WithCancel(ctx)
	go func() { defer close(done); fastWorkflowEngine(s).Work(engineCtx) }()
	for deadline := time.Now().Add(20 * time.Second); f.agentTasks() == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("没有提交云任务")
		}
	}
	key := workflow.TaskKey(id, "agent", 1)
	// 停机不能取消云任务：接手的实例还要接着等
	stopEngine()
	<-done
	if task, err := f.st.RuntimeTaskByKey(ctx, f.employee.ID, key); err != nil || task.Status != store.RuntimeQueued {
		t.Fatalf("停机后云任务 %+v: %v", task, err)
	}
	// 此时没有实例在执行；取消仍要把云任务一起取消
	rec := runtimeTestClient(t, s, f.employee.ID)("POST", "/api/workflow/runs/"+strconv.FormatInt(id, 10)+"/cancel", "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("取消：HTTP %d %s", rec.Code, rec.Body)
	}
	if task, err := f.st.RuntimeTaskByKey(ctx, f.employee.ID, key); err != nil || task.Status != store.RuntimeCanceled {
		t.Fatalf("取消后云任务 %+v: %v", task, err)
	}
}

func TestWorkflowDisabledByDefault(t *testing.T) {
	s, employee, _ := newRuntimeBotTest(t)
	request := runtimeTestClient(t, s, employee.ID)
	for _, p := range [][2]string{{"POST", "/api/workflow/runs"}, {"GET", "/api/workflow/runs/1"}, {"POST", "/api/workflow/runs/1/cancel"}, {"POST", "/api/workflow/runs/1/nodes/a/resolve"}} {
		if rec := request(p[0], p[1], `{}`); rec.Code != http.StatusNotFound {
			t.Errorf("%v：HTTP %d", p, rec.Code)
		}
	}
}
