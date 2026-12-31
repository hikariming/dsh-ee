package workflow

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// fakeNode 是测试用的外部节点。
type fakeNode struct {
	replay Replay
	calls  atomic.Int32
	run    func(ctx context.Context, t Task) (any, error)
}

func (f *fakeNode) Replay() Replay { return f.replay }

func (f *fakeNode) Execute(ctx context.Context, t Task) (any, error) {
	f.calls.Add(1)
	return f.run(ctx, t)
}

func ok(context.Context, Task) (any, error) { return map[string]string{"text": "ok"}, nil }

// block 一直等到 ctx 结束，像一个还没返回的外部调用。
func block(ctx context.Context, _ Task) (any, error) {
	<-ctx.Done()
	return nil, context.Cause(ctx)
}

type fixture struct {
	t     *testing.T
	st    *store.Store
	owner int64
	nodes map[string]*fakeNode
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	base := os.Getenv("DSH_EE_TEST_DSN")
	if base == "" {
		t.Skip("未设置 DSH_EE_TEST_DSN，跳过数据库集成测试")
	}
	t.Parallel() // 每个测试独占一个库
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	name := "dsh_ee_test_" + hex.EncodeToString(suffix)
	ctx := context.Background()
	st, err := store.Open(ctx, strings.Replace(base, ")/", ")/"+name, 1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = st.DB().ExecContext(ctx, "DROP DATABASE `"+name+"`")
		st.Close()
	})
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	u := &store.User{Username: "employee", DisplayName: "员工"}
	if err := st.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, st: st, owner: u.ID, nodes: map[string]*fakeNode{
		TypeLLM: {run: ok}, TypeCode: {run: ok}, TypeAgent: {replay: ReplayAttach, run: ok},
	}}
}

func (f *fixture) engine() *Engine {
	ex := map[string]Executor{}
	for typ, n := range f.nodes {
		ex[typ] = n
	}
	e := New(f.st, ex, slog.New(slog.DiscardHandler))
	e.LeaseTTL, e.RenewEvery, e.PollEvery = 2*time.Second, 50*time.Millisecond, 20*time.Millisecond
	e.Backoff = func(int) time.Duration { return time.Millisecond }
	return e
}

// work 在后台跑引擎，返回值让它正常停机。
func (f *fixture) work() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	e := f.engine()
	go func() { defer close(done); e.Work(ctx) }()
	stop = func() { cancel(); <-done }
	f.t.Cleanup(stop)
	return stop
}

func (f *fixture) submit(spec string) *store.WorkflowRun {
	f.t.Helper()
	if _, err := Parse([]byte(spec)); err != nil {
		f.t.Fatal(err)
	}
	r, err := f.st.CreateWorkflowRun(context.Background(), store.WorkflowRun{OwnerID: f.owner, Spec: json.RawMessage(spec), Inputs: json.RawMessage(`{"n":1}`)})
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *fixture) wait(id int64, status string) *store.WorkflowRun {
	f.t.Helper()
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		r, err := f.st.WorkflowRun(context.Background(), id, f.owner)
		if err != nil {
			f.t.Fatal(err)
		}
		if r.Status == status {
			return r
		}
		if r.FinishedAt != nil || time.Now().After(deadline) {
			nodes, _ := f.st.WorkflowNodes(context.Background(), id)
			f.t.Fatalf("运行状态是 %s（%s），期望 %s；节点 %s", r.Status, r.Error, status, nodeStates(nodes))
		}
	}
}

func (f *fixture) node(id int64, node string) store.WorkflowNode {
	f.t.Helper()
	nodes, err := f.st.WorkflowNodes(context.Background(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, n := range nodes {
		if n.NodeID == node {
			return n
		}
	}
	return store.WorkflowNode{}
}

func (f *fixture) until(what string, cond func() bool) {
	f.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			f.t.Fatalf("等不到：%s", what)
		}
	}
}

// crash 模拟执行者在节点执行中消失：状态停在 running，租约立刻到期。
func (f *fixture) crash(run *store.WorkflowRun, nodes ...store.WorkflowNode) *store.WorkflowRun {
	f.t.Helper()
	ctx := context.Background()
	claimed, err := f.st.ClaimWorkflowRun(ctx, time.Minute)
	if err != nil || claimed.ID != run.ID {
		f.t.Fatalf("领取 %+v: %v", claimed, err)
	}
	for i := range nodes {
		if err := f.st.SaveWorkflowNode(ctx, claimed, &nodes[i]); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := f.st.ReleaseWorkflowRun(ctx, claimed); err != nil {
		f.t.Fatal(err)
	}
	return claimed
}

func one(node string) string {
	return `{"version":1,"nodes":[{"id":"start","type":"start"},` + node + `,{"id":"end","type":"end","config":{"outputs":{"text":"{{a.text}}"}}}],
		"edges":[{"from":"start","to":"a"},{"from":"a","to":"end"}]}`
}

var started = store.WorkflowNode{NodeID: "start", Status: store.WorkflowSucceeded, Attempt: 1, Output: json.RawMessage(`{"n":1}`)}

func TestBranchesJoinAndSkip(t *testing.T) {
	f := newFixture(t)
	run := f.submit(`{"version":1,"nodes":[{"id":"start","type":"start"},
		{"id":"check","type":"if","config":{"match":"all","conditions":[{"left":"{{start.n}}","op":"gt","right":5}]}},
		{"id":"yes","type":"code","config":{"source":"x"}},{"id":"yes2","type":"code","config":{"source":"x"}},
		{"id":"no","type":"llm","config":{"model":"m","prompt":"p"}},{"id":"side","type":"agent","config":{"prompt":"p"}},
		{"id":"end","type":"end","config":{"outputs":{"yes":"{{yes2.text}}","no":"{{no.text}}","side":"{{side.text}}"}}}],
		"edges":[{"from":"start","to":"check"},{"from":"start","to":"side"},{"from":"check","to":"yes","when":"true"},{"from":"yes","to":"yes2"},
		{"from":"check","to":"no","when":"false"},{"from":"yes2","to":"end"},{"from":"no","to":"end"},{"from":"side","to":"end"}]}`)
	f.work()
	got := f.wait(run.ID, store.WorkflowSucceeded)
	if string(got.Outputs) != `{"no":"ok","side":"ok","yes":null}` {
		t.Fatalf("outputs = %s", got.Outputs)
	}
	if f.nodes[TypeCode].calls.Load() != 0 || f.node(run.ID, "yes2").Status != store.WorkflowSkipped {
		t.Fatal("没走到的分支被执行了")
	}
}

func TestRetryAndFailure(t *testing.T) {
	f := newFixture(t)
	f.nodes[TypeLLM].run = func(_ context.Context, t Task) (any, error) {
		if t.Attempt < 3 {
			return nil, errors.New("上游 503")
		}
		return map[string]string{"text": t.Key}, nil
	}
	f.nodes[TypeCode].run = func(context.Context, Task) (any, error) { return nil, Permanent(errors.New("语法错误")) }
	var cause atomic.Value
	f.nodes[TypeAgent].run = func(ctx context.Context, t Task) (any, error) {
		_, err := block(ctx, t)
		cause.Store(err)
		return nil, err
	}
	f.work()
	run := f.submit(one(`{"id":"a","type":"llm","retry":2,"config":{"model":"m","prompt":"p"}}`))
	if got := f.wait(run.ID, store.WorkflowSucceeded); !strings.HasSuffix(string(got.Outputs), `:a:3"}`) {
		t.Fatalf("outputs = %s", got.Outputs)
	}
	run = f.submit(one(`{"id":"a","type":"llm","retry":1,"config":{"model":"m","prompt":"p"}}`))
	if got := f.wait(run.ID, store.WorkflowFailed); !strings.Contains(got.Error, "a 失败：上游 503") {
		t.Fatalf("error = %s", got.Error)
	}
	// 永久错误不重试，并且取消同时在跑的兄弟节点
	run = f.submit(`{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"bad","type":"code","retry":3,"config":{"source":"x"}},
		{"id":"slow","type":"agent","config":{"prompt":"p"}},{"id":"end","type":"end"}],
		"edges":[{"from":"start","to":"bad"},{"from":"start","to":"slow"},{"from":"bad","to":"end"},{"from":"slow","to":"end"}]}`)
	f.wait(run.ID, store.WorkflowFailed)
	if n := f.nodes[TypeCode].calls.Load(); n != 1 {
		t.Fatalf("永久错误执行了 %d 次", n)
	}
	if n := f.node(run.ID, "slow"); n.Status != store.WorkflowCanceled || !errors.Is(cause.Load().(error), ErrAborted) {
		t.Fatalf("兄弟节点 %s，原因 %v", n.Status, cause.Load())
	}
}

func TestBadOutputAndPanicFailTheNode(t *testing.T) {
	f := newFixture(t)
	f.nodes[TypeLLM].run = func(context.Context, Task) (any, error) { return []int{1}, nil }
	f.nodes[TypeCode].run = func(context.Context, Task) (any, error) { panic("boom") }
	f.work()
	run := f.submit(one(`{"id":"a","type":"llm","config":{"model":"m","prompt":"p"}}`))
	if got := f.wait(run.ID, store.WorkflowFailed); !strings.Contains(got.Error, "必须是 JSON 对象") {
		t.Fatal(got.Error)
	}
	run = f.submit(one(`{"id":"a","type":"code","config":{"source":"x"}}`))
	if got := f.wait(run.ID, store.WorkflowFailed); strings.Contains(got.Error, "boom") {
		t.Fatalf("内部错误泄露给用户：%s", got.Error)
	}
}

func TestCrashPolicies(t *testing.T) {
	f := newFixture(t)
	var key atomic.Value
	f.nodes[TypeAgent].run = func(_ context.Context, t Task) (any, error) {
		key.Store(t.Key)
		return map[string]string{"text": string(t.Config)}, nil
	}
	interrupted := func(attempt int) store.WorkflowNode {
		return store.WorkflowNode{NodeID: "a", Status: store.WorkflowRunning, Attempt: attempt, Input: json.RawMessage(`{"prompt":"p"}`)}
	}

	rerun := f.submit(one(`{"id":"a","type":"llm","config":{"model":"m","prompt":"p"}}`))
	f.crash(rerun, started, interrupted(1))
	stop := f.work()
	f.wait(rerun.ID, store.WorkflowSucceeded)
	stop()
	if n := f.node(rerun.ID, "a"); n.Attempt != 2 {
		t.Fatalf("重跑后的尝试次数 = %d", n.Attempt)
	}

	attach := f.submit(one(`{"id":"a","type":"agent","config":{"prompt":"p"}}`))
	f.crash(attach, started, interrupted(1))
	stop = f.work()
	f.wait(attach.ID, store.WorkflowSucceeded)
	stop()
	if n := f.node(attach.ID, "a"); n.Attempt != 1 || key.Load() != TaskKey(attach.ID, "a", 1) {
		t.Fatalf("没有接上原任务：attempt=%d key=%v", n.Attempt, key.Load())
	}

	before := f.nodes[TypeLLM].calls.Load()
	poison := f.submit(one(`{"id":"a","type":"llm","config":{"model":"m","prompt":"p"}}`))
	f.crash(poison, started, interrupted(crashBudget))
	stop = f.work()
	f.wait(poison.ID, store.WorkflowFailed)
	stop()
	if f.nodes[TypeLLM].calls.Load() != before {
		t.Fatal("反复崩溃的节点又被执行了")
	}

	// manual：不自动重跑，等人处理
	ctx := context.Background()
	spec := one(`{"id":"a","type":"llm","on_crash":"manual","config":{"model":"m","prompt":"p"}}`)
	for _, tc := range []struct {
		status, final, output string
		calls                 int32
	}{
		{store.WorkflowSucceeded, store.WorkflowSucceeded, `{"text":"人工填写"}`, 0},
		{store.WorkflowPending, store.WorkflowSucceeded, "", 1},
		{store.WorkflowFailed, store.WorkflowFailed, "", 0},
	} {
		before = f.nodes[TypeLLM].calls.Load()
		run := f.submit(spec)
		f.crash(run, started, interrupted(1))
		stop = f.work()
		f.wait(run.ID, store.WorkflowWaiting)
		if err := f.st.ResolveWorkflowNode(ctx, run.ID, f.owner+1, "a", tc.status, nil); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("别人处理了我的节点：%v", err)
		}
		var output json.RawMessage
		if tc.output != "" {
			output = json.RawMessage(tc.output)
		}
		if err := f.st.ResolveWorkflowNode(ctx, run.ID, f.owner, "a", tc.status, output); err != nil {
			t.Fatal(err)
		}
		got := f.wait(run.ID, tc.final)
		stop()
		if n := f.nodes[TypeLLM].calls.Load() - before; n != tc.calls {
			t.Fatalf("处理为 %s 后执行了 %d 次", tc.status, n)
		}
		if tc.output != "" && string(got.Outputs) != tc.output {
			t.Fatalf("outputs = %s", got.Outputs)
		}
		if err := f.st.ResolveWorkflowNode(ctx, run.ID, f.owner, "a", tc.status, output); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("重复处理：%v", err)
		}
	}
}

func TestShutdownHandsOver(t *testing.T) {
	f := newFixture(t)
	f.nodes[TypeLLM].run = block
	run := f.submit(one(`{"id":"a","type":"llm","config":{"model":"m","prompt":"p"}}`))
	stop := f.work()
	f.until("节点开始执行", func() bool { return f.nodes[TypeLLM].calls.Load() == 1 })
	stop()
	if n := f.node(run.ID, "a"); n.Status != store.WorkflowRunning {
		t.Fatalf("停机把节点记成了 %s", n.Status)
	}
	// 租约已让出：立刻就能领到，不用等到期
	next, err := f.st.ClaimWorkflowRun(context.Background(), time.Minute)
	if err != nil || next.ID != run.ID || next.Epoch != 2 {
		t.Fatalf("接手 %+v: %v", next, err)
	}
}

func TestStaleWorkerCannotWrite(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	run := f.submit(one(`{"id":"a","type":"llm","config":{"model":"m","prompt":"p"}}`))
	stale := f.crash(run, started)
	current, err := f.st.ClaimWorkflowRun(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	node := store.WorkflowNode{NodeID: "a", Status: store.WorkflowSucceeded, Attempt: 1, Output: json.RawMessage(`{"text":"旧"}`)}
	for name, err := range map[string]error{
		"save":    f.st.SaveWorkflowNode(ctx, stale, &node),
		"renew":   f.st.RenewWorkflowRun(ctx, stale, time.Minute),
		"release": f.st.ReleaseWorkflowRun(ctx, stale),
		"finish":  f.st.FinishWorkflowRun(ctx, stale, store.WorkflowSucceeded, nil, ""),
	} {
		if !errors.Is(err, store.ErrConflict) {
			t.Errorf("旧实例的 %s 没被拒绝：%v", name, err)
		}
	}
	if f.node(run.ID, "a").Status != "" {
		t.Fatal("旧实例写进了结果")
	}
	if err := f.st.RenewWorkflowRun(ctx, current, time.Minute); err != nil {
		t.Fatalf("当前实例续租失败：%v", err)
	}
	if _, err := f.st.ClaimWorkflowRun(ctx, time.Minute); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("租约有效时被别人领走：%v", err)
	}
}

func TestCancelStopsWork(t *testing.T) {
	f := newFixture(t)
	var cause atomic.Value
	f.nodes[TypeLLM].run = func(ctx context.Context, t Task) (any, error) {
		_, err := block(ctx, t)
		cause.Store(err)
		return nil, err
	}
	run := f.submit(one(`{"id":"a","type":"llm","config":{"model":"m","prompt":"p"}}`))
	f.work()
	f.until("节点开始执行", func() bool { return f.nodes[TypeLLM].calls.Load() == 1 })
	ctx := context.Background()
	if err := f.st.CancelWorkflowRun(ctx, run.ID, f.owner+1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("别人取消了我的运行：%v", err)
	}
	if err := f.st.CancelWorkflowRun(ctx, run.ID, f.owner); err != nil {
		t.Fatal(err)
	}
	f.until("执行器收到取消", func() bool { return cause.Load() != nil })
	if !errors.Is(cause.Load().(error), ErrLost) || f.node(run.ID, "a").Status != store.WorkflowCanceled {
		t.Fatalf("原因 %v，节点 %s", cause.Load(), f.node(run.ID, "a").Status)
	}
	if err := f.st.CancelWorkflowRun(ctx, run.ID, f.owner); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("重复取消：%v", err)
	}
}

func TestSubmitIdempotencyAndLimit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r := store.WorkflowRun{OwnerID: f.owner, Spec: json.RawMessage(`{}`), Inputs: json.RawMessage(`{}`), IdempotencyKey: "k"}
	first, err := f.st.CreateWorkflowRun(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := f.st.CreateWorkflowRun(ctx, r); err != nil || again.ID != first.ID {
		t.Fatalf("重复提交 %+v: %v", again, err)
	}
	r.Inputs = json.RawMessage(`{"x":1}`)
	if _, err := f.st.CreateWorkflowRun(ctx, r); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("同键不同内容：%v", err)
	}
	r.IdempotencyKey = ""
	for range store.WorkflowActiveLimit - 1 {
		if _, err := f.st.CreateWorkflowRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.st.CreateWorkflowRun(ctx, r); !errors.Is(err, store.ErrWorkflowQueueFull) {
		t.Fatalf("超过上限：%v", err)
	}
}

func nodeStates(nodes []store.WorkflowNode) string {
	out := []string{}
	for _, n := range nodes {
		out = append(out, fmt.Sprintf("%s=%s 回应=%t", n.NodeID, n.Status, len(n.Resume) > 0))
	}
	return strings.Join(out, "，")
}
