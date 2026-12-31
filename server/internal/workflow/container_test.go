package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 外层迭代 [1,2]，内层循环累加到不小于 3；每一步都经过外部节点。
const nestedSpec = `{"version":1,"nodes":[{"id":"start","type":"start"},
	{"id":"each","type":"iterate","config":{"items":[1,2],"output":"sum","parallel":%d,"body":{
		"nodes":[{"id":"s1","type":"start"},{"id":"grow","type":"loop","config":{"vars":{"sum":0},"max":9,
			"until":{"match":"all","conditions":[{"left":"{{loop.sum}}","op":"gte","right":3}]},
			"body":{"nodes":[{"id":"s2","type":"start"},{"id":"add","type":"code","config":{"source":"x","inputs":{"a":"{{loop.sum}}","b":"{{iter.item}}"}}},
				{"id":"e2","type":"end","config":{"outputs":{"sum":"{{add.v}}"}}}],"edges":[{"from":"s2","to":"add"},{"from":"add","to":"e2"}]}}},
			{"id":"e1","type":"end","config":{"outputs":{"sum":"{{grow.sum}}"}}}],
		"edges":[{"from":"s1","to":"grow"},{"from":"grow","to":"e1"}]}}},
	{"id":"end","type":"end","config":{"outputs":{"sums":"{{each.items}}"}}}],
	"edges":[{"from":"start","to":"each"},{"from":"each","to":"end"}]}`

const nestedOutput = `{"sums":[3,4]}`

func addNode(_ context.Context, t Task) (any, error) {
	var c struct{ Inputs struct{ A, B int } }
	if err := json.Unmarshal(t.Config, &c); err != nil {
		return nil, err
	}
	return map[string]int{"v": c.Inputs.A + c.Inputs.B}, nil
}

func TestNestedContainers(t *testing.T) {
	f := newFixture(t)
	f.nodes[TypeCode].run = addNode
	f.work()
	run := f.submit(fmt.Sprintf(nestedSpec, 2))
	if got := f.wait(run.ID, store.WorkflowSucceeded); string(got.Outputs) != nestedOutput {
		t.Fatal(string(got.Outputs))
	}
	if n := f.nodes[TypeCode].calls.Load(); n != 5 { // 1+1+1 和 2+2
		t.Fatalf("执行了 %d 次", n)
	}
	if n := f.node(run.ID, "each[1].grow[1].add"); string(n.Output) != `{"v":4}` {
		t.Fatalf("没有按轮次记录：%+v", n)
	}
}

// dyingStore 在第 left 次写入成功后「死掉」：之后的写入全部失败，也不会让出租约。
type dyingStore struct {
	*store.Store
	left atomic.Int32
	dead chan struct{}
	once sync.Once
}

func (d *dyingStore) alive() error {
	if d.left.Load() <= 0 {
		return store.ErrConflict
	}
	return nil
}

func (d *dyingStore) SaveWorkflowNode(ctx context.Context, r *store.WorkflowRun, n *store.WorkflowNode) error {
	if err := d.alive(); err != nil {
		return err
	}
	err := d.Store.SaveWorkflowNode(ctx, r, n)
	if d.left.Add(-1) == 0 {
		d.once.Do(func() { close(d.dead) })
	}
	return err
}

func (d *dyingStore) FinishWorkflowRun(ctx context.Context, r *store.WorkflowRun, status string, outputs json.RawMessage, message string) error {
	if err := d.alive(); err != nil {
		return err
	}
	return d.Store.FinishWorkflowRun(ctx, r, status, outputs, message)
}

func (d *dyingStore) ReleaseWorkflowRun(ctx context.Context, r *store.WorkflowRun) error {
	return d.alive()
}

func TestContainersSurviveCrashAfterEverySave(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.nodes[TypeCode].run = addNode
	for point := int32(1); ; point++ {
		before := f.nodes[TypeCode].calls.Load()
		run := f.submit(fmt.Sprintf(nestedSpec, 1))
		d := &dyingStore{Store: f.st, dead: make(chan struct{})}
		d.left.Store(point)
		c, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		e := f.engine()
		e.Store = d
		go func() { defer close(done); e.Work(c) }()
		finished := false
		select {
		case <-d.dead:
		case <-func() chan struct{} {
			ch := make(chan struct{})
			go func() {
				for c.Err() == nil {
					if r, err := f.st.WorkflowRun(c, run.ID, f.owner); err == nil && r.FinishedAt != nil {
						close(ch)
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
			}()
			return ch
		}():
			finished = true
		}
		stop()
		<-done
		if finished {
			if point < 20 {
				t.Fatalf("只有 %d 次写入，崩溃点没有覆盖到循环体", point)
			}
			return
		}
		// 租约到期，新实例接手
		if _, err := f.st.DB().Exec(`UPDATE workflow_runs SET lease_until='2000-01-01' WHERE id=?`, run.ID); err != nil {
			t.Fatal(err)
		}
		stopNext := f.work()
		got := f.wait(run.ID, store.WorkflowSucceeded)
		stopNext()
		if string(got.Outputs) != nestedOutput {
			t.Fatalf("第 %d 次写入后崩溃：outputs = %s", point, got.Outputs)
		}
		if n := f.nodes[TypeCode].calls.Load() - before; n > 6 {
			t.Fatalf("第 %d 次写入后崩溃：外部节点执行了 %d 次，最多只该多 1 次", point, n)
		}
	}
}

func iterate(options, node string) string {
	return `{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"each","type":"iterate",` + options + `"body":{
		"nodes":[{"id":"s1","type":"start"},` + node + `,{"id":"e1","type":"end","config":{"outputs":{"text":"{{a.text}}"}}}],
		"edges":[{"from":"s1","to":"a"},{"from":"a","to":"e1"}]}}},
		{"id":"end","type":"end","config":{"outputs":{"r":"{{each.items}}","failed":"{{each.failed}}"}}}],
		"edges":[{"from":"start","to":"each"},{"from":"each","to":"end"}]}`
}

const promptNode = `{"id":"a","type":"agent","config":{"prompt":"{{iter.index}}:{{iter.item}}"}}`

func TestIterateErrorModes(t *testing.T) {
	f := newFixture(t)
	var broken atomic.Bool
	broken.Store(true)
	f.nodes[TypeAgent].run = func(_ context.Context, t Task) (any, error) {
		var c AgentConfig
		_ = json.Unmarshal(t.Config, &c)
		if c.Prompt == "1:b" && broken.Load() {
			return nil, errors.New("坏了")
		}
		return map[string]string{"text": c.Prompt}, nil
	}
	f.work()
	const items = `"config":{"items":["a","b","c"],"parallel":3,"output":"text",`
	for mode, want := range map[string]string{"null": `{"failed":1,"r":["0:a",null,"2:c"]}`, "skip": `{"failed":1,"r":["0:a","2:c"]}`} {
		run := f.submit(iterate(items+`"on_item_error":"`+mode+`",`, promptNode))
		if got := f.wait(run.ID, store.WorkflowSucceeded); string(got.Outputs) != want {
			t.Errorf("%s：%s", mode, got.Outputs)
		}
	}
	run := f.submit(iterate(items, promptNode))
	if got := f.wait(run.ID, store.WorkflowFailed); !strings.Contains(got.Error, "节点 each[1].a 失败：坏了") {
		t.Fatal(got.Error)
	}

	// 容器重试：只重跑失败的那一项，成功的不动
	f.nodes[TypeAgent].calls.Store(0)
	inner := f.nodes[TypeAgent].run
	f.nodes[TypeAgent].run = func(ctx context.Context, t Task) (any, error) {
		out, err := inner(ctx, t)
		if err != nil {
			broken.Store(false)
		}
		return out, err
	}
	run = f.submit(iterate(`"retry":1,"config":{"items":["a","b","c"],"output":"text",`, promptNode))
	if got := f.wait(run.ID, store.WorkflowSucceeded); string(got.Outputs) != `{"failed":0,"r":["0:a","1:b","2:c"]}` {
		t.Fatal(string(got.Outputs))
	}
	if n := f.nodes[TypeAgent].calls.Load(); n != 4 {
		t.Fatalf("重试后共执行 %d 次，期望 4", n)
	}

	run = f.submit(iterate(`"config":{"items":"{{start.n}}",`, promptNode))
	if got := f.wait(run.ID, store.WorkflowFailed); !strings.Contains(got.Error, "必须是数组") {
		t.Fatal(got.Error)
	}
}

// 循环体里的节点需要人工处理时，整个运行挂起；处理完只继续那一项。
func TestManualInsideContainer(t *testing.T) {
	f := newFixture(t)
	run := f.submit(iterate(`"config":{"items":["a","b"],"output":"text",`, `{"id":"a","type":"llm","on_crash":"manual","config":{"model":"m","prompt":"{{iter.item}}"}}`))
	f.crash(run, started,
		store.WorkflowNode{NodeID: "each", Status: store.WorkflowRunning, Attempt: 1, Input: json.RawMessage(`{"items":["a","b"],"output":"text"}`)},
		store.WorkflowNode{NodeID: "each[0].s1", Status: store.WorkflowSucceeded, Attempt: 1, Output: json.RawMessage(`{}`)},
		store.WorkflowNode{NodeID: "each[0].a", Status: store.WorkflowRunning, Attempt: 1, Input: json.RawMessage(`{}`)})
	f.work()
	f.wait(run.ID, store.WorkflowWaiting)
	if err := f.st.ResolveWorkflowNode(context.Background(), run.ID, f.owner, "each[0].a", store.WorkflowSucceeded, json.RawMessage(`{"text":"人工"}`)); err != nil {
		t.Fatal(err)
	}
	if got := f.wait(run.ID, store.WorkflowSucceeded); string(got.Outputs) != `{"failed":0,"r":["人工","ok"]}` || f.nodes[TypeLLM].calls.Load() != 1 {
		t.Fatalf("%s，执行 %d 次", got.Outputs, f.nodes[TypeLLM].calls.Load())
	}
}

func TestCancelReachesContainers(t *testing.T) {
	f := newFixture(t)
	f.nodes[TypeAgent].run = block
	f.work()
	run := f.submit(iterate(`"config":{"items":["a","b"],"parallel":2,`, promptNode))
	f.until("两项都在执行", func() bool { return f.nodes[TypeAgent].calls.Load() == 2 })
	if err := f.st.CancelWorkflowRun(context.Background(), run.ID, f.owner); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"each", "each[0].a", "each[1].a"} {
		if n := f.node(run.ID, id); n.Status != store.WorkflowCanceled {
			t.Errorf("%s 是 %s", id, n.Status)
		}
	}
}

func TestParseContainers(t *testing.T) {
	const ok = `"config":{"items":["a"],`
	for _, tc := range []struct{ name, spec, want string }{
		{"正常", iterate(ok, promptNode), ""},
		{"循环体引用外层上游", iterate(ok, `{"id":"a","type":"llm","config":{"model":"m","prompt":"{{start.n}}"}}`), ""},
		{"循环体引用容器自己", iterate(ok, `{"id":"a","type":"llm","config":{"model":"m","prompt":"{{each.items}}"}}`), "a.config"},
		{"迭代体不能用 loop", iterate(ok, `{"id":"a","type":"llm","config":{"model":"m","prompt":"{{loop.x}}"}}`), "a.config"},
		{"内外重名", iterate(ok, `{"id":"start","type":"template","config":{"template":"x"}}`), "start.id"},
		{"外层引用循环体", strings.Replace(iterate(ok, promptNode), "{{each.items}}", "{{a.text}}", 1), "end.config"},
		{"保留名", strings.ReplaceAll(iterate(ok, promptNode), `"each"`, `"iter"`), "iter.id"},
		{"容器不能设超时", iterate(`"timeout_seconds":20,`+ok, promptNode), "each.timeout_seconds"},
		{"轮数上限", strings.Replace(strings.Replace(fmt.Sprintf(nestedSpec, 1), `"max":9`, `"max":101`, 1), `"parallel":1`, `"parallel":11`, 1), "grow.config.max"},
		{"退出条件引用未知节点", strings.Replace(fmt.Sprintf(nestedSpec, 1), "{{loop.sum}}\",\"op", "{{add.v}}\",\"op", 1), "grow.config"},
	} {
		_, err := Parse([]byte(tc.spec))
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s：%v", tc.name, err)
		}
	}
	key := TaskKey(1<<62, strings.Repeat("a", 64)+"[499]."+strings.Repeat("b", 64), 99)
	if len(key) > 128 {
		t.Errorf("幂等键 %d 字节，超过数据库上限", len(key))
	}
}
