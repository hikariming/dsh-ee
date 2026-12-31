package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// TestParallelAppend：并行分支同时往一个数组追加，一个都不能丢。
func TestParallelAppend(t *testing.T) {
	f := newFixture(t)
	f.work()
	nodes, edges := "", ""
	for _, id := range []string{"a", "b", "c", "d"} {
		nodes += `{"id":"` + id + `","type":"assign","config":{"append":{"log":"` + id + `"}}},`
		edges += `{"from":"start","to":"` + id + `"},{"from":"` + id + `","to":"end"},`
	}
	r := f.submit(`{"version":1,"nodes":[{"id":"start","type":"start","config":{"conversation":[{"name":"log","type":"json","default":[]}]}},` + nodes +
		`{"id":"end","type":"end","config":{"outputs":{"log":"{{conv.log}}"}}}],"edges":[` + strings.TrimSuffix(edges, ",") + `]}`)
	var out struct{ Log []string }
	if err := json.Unmarshal(f.wait(r.ID, store.WorkflowSucceeded).Outputs, &out); err != nil || len(out.Log) != 4 {
		t.Errorf("追加后 %v %v", out.Log, err)
	}
}

// TestAssignOrderSurvivesRestart：连续两次赋值挨得再近，恢复后也以后一次为准。节点名故意让字母序和先后相反。
func TestAssignOrderSurvivesRestart(t *testing.T) {
	f := newFixture(t)
	f.work()
	r := f.submit(`{"version":1,"nodes":[{"id":"start","type":"start","config":{"conversation":[{"name":"v","type":"number","default":0}]}},
		{"id":"z","type":"assign","config":{"set":{"v":1}}},{"id":"a","type":"assign","config":{"set":{"v":2}}},{"id":"end","type":"end"}],
		"edges":[{"from":"start","to":"z"},{"from":"z","to":"a"},{"from":"a","to":"end"}]}`)
	f.wait(r.ID, store.WorkflowSucceeded)
	if z, a := f.node(r.ID, "z"), f.node(r.ID, "a"); !a.FinishedAt.After(*z.FinishedAt) {
		t.Errorf("完成时间没有先后：%v %v", z.FinishedAt, a.FinishedAt)
	}
}

// TestContainerRecoversWithLaterListedUpstream：上游节点列在容器后面时，恢复后容器仍能取到它的输出。
func TestContainerRecoversWithLaterListedUpstream(t *testing.T) {
	f := newFixture(t)
	r := f.submit(`{"version":1,"nodes":[{"id":"start","type":"start"},
		{"id":"each","type":"iterate","config":{"items":[1],"output":"text","body":{"nodes":[{"id":"s1","type":"start"},{"id":"t","type":"template","config":{"template":"{{src.text}}"}},{"id":"e1","type":"end","config":{"outputs":{"text":"{{t.text}}"}}}],"edges":[{"from":"s1","to":"t"},{"from":"t","to":"e1"}]}}},
		{"id":"src","type":"llm","config":{"model":"m","prompt":"p"}},{"id":"end","type":"end","config":{"outputs":{"r":"{{each.items}}"}}}],
		"edges":[{"from":"start","to":"src"},{"from":"src","to":"each"},{"from":"each","to":"end"}]}`)
	f.crash(r, store.WorkflowNode{NodeID: "start", Status: store.WorkflowSucceeded, Attempt: 1, Output: json.RawMessage(`{}`)},
		store.WorkflowNode{NodeID: "src", Status: store.WorkflowSucceeded, Attempt: 1, Output: json.RawMessage(`{"text":"上游"}`)},
		store.WorkflowNode{NodeID: "each", Status: store.WorkflowRunning, Attempt: 1, Input: json.RawMessage(`{"items":[1]}`)})
	f.work()
	if out := string(f.wait(r.ID, store.WorkflowSucceeded).Outputs); !strings.Contains(out, "上游") {
		t.Errorf("输出 %s", out)
	}
}

// TestPermanentSurvivesTimeout：写操作超时后结果未知，设了重试也不能再做一次。
func TestPermanentSurvivesTimeout(t *testing.T) {
	f := newFixture(t)
	f.nodes[TypeLLM].run = func(ctx context.Context, _ Task) (any, error) {
		<-ctx.Done()
		return nil, Permanent(errors.New("可能已经生效"))
	}
	f.work()
	r := f.submit(one(`{"id":"a","type":"llm","retry":2,"timeout_seconds":15,"config":{"model":"m","prompt":"p"}}`))
	f.until("超时", func() bool { return f.nodes[TypeLLM].calls.Load() > 0 })
	time.Sleep(14 * time.Second) // 最短的超时是 15 秒
	f.wait(r.ID, store.WorkflowFailed)
	if n := f.nodes[TypeLLM].calls.Load(); n != 1 {
		t.Errorf("执行了 %d 次", n)
	}
}

// TestCronEdges：过大的步长不能让服务崩溃；零点拨表的时区里每天的定时不能断。
func TestCronEdges(t *testing.T) {
	if _, err := ParseCron("1/9223372036854775807 * * * *", "UTC"); err == nil {
		t.Error("应拒绝过大的步长")
	}
	c, err := ParseCron("0 9 * * *", "America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2027, 9, 1, 18, 0, 0, 0, time.UTC)
	for range 6 {
		next := c.Next(at)
		if next.IsZero() || next.Sub(at) > 25*time.Hour {
			t.Fatalf("%v 之后是 %v", at, next)
		}
		at = next
	}
}
