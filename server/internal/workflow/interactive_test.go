package workflow

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

const waitingSpec = `{"version":1,"nodes":[
	{"id":"start","type":"start","config":{"conversation":[{"name":"log","type":"json","default":[]}]}},
	{"id":"each","type":"iterate","config":{"items":"{{start.items}}","body":{
		"nodes":[{"id":"s1","type":"start"},{"id":"ask","type":"human","config":{"title":"{{iter.item}}？","actions":[{"id":"ok","label":"好"}]}},
			{"id":"keep","type":"assign","config":{"append":{"log":"{{iter.item}}"}}},{"id":"e1","type":"end"}],
		"edges":[{"from":"s1","to":"ask"},{"from":"ask","to":"keep","when":"ok"},{"from":"keep","to":"e1"}]}}},
	{"id":"say","type":"answer","config":{"text":"{{conv.log}}"}},
	{"id":"end","type":"end","config":{"outputs":{"log":"{{conv.log}}","said":"{{say.text}}"}}}],
	"edges":[{"from":"start","to":"each"},{"from":"each","to":"say"},{"from":"say","to":"end"}]}`

// answerAll 把等着的节点都答掉，直到 ctx 结束。
func (f *fixture) answerAll(ctx context.Context, run int64) {
	for ; ctx.Err() == nil; time.Sleep(20 * time.Millisecond) {
		nodes, _ := f.st.WorkflowNodes(ctx, run)
		for _, n := range nodes {
			if n.Status == store.WorkflowWaiting {
				_ = f.st.AnswerWorkflowNode(ctx, run, f.owner, n.NodeID, func(json.RawMessage) (json.RawMessage, error) { return json.RawMessage(`{"action":"ok"}`), nil })
			}
		}
	}
}

// TestWaitingSurvivesCrashAfterEverySave：等人处理和改会话变量的每一步之后崩溃，都不丢回应，数组也不会多加一次。
func TestWaitingSurvivesCrashAfterEverySave(t *testing.T) {
	f := newFixture(t)
	const want = `{"log":["a","b"],"said":"[\"a\",\"b\"]"}`
	for point := int32(1); ; point++ {
		run, err := f.st.CreateWorkflowRun(context.Background(), store.WorkflowRun{OwnerID: f.owner, Spec: json.RawMessage(waitingSpec), Inputs: json.RawMessage(`{"items":["a","b"]}`)})
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(context.Background())
		go f.answerAll(ctx, run.ID)
		d := &dyingStore{Store: f.st, dead: make(chan struct{})}
		d.left.Store(point)
		done := make(chan struct{})
		e := f.engine()
		e.Store = d
		c, kill := context.WithCancel(context.Background())
		go func() { defer close(done); e.Work(c) }()
		finished := false
		for deadline := time.Now().Add(20 * time.Second); !finished; time.Sleep(10 * time.Millisecond) {
			select {
			case <-d.dead:
			default:
				r, err := f.st.WorkflowRun(ctx, run.ID, f.owner)
				if err != nil || time.Now().After(deadline) {
					t.Fatalf("第 %d 次写入：%v %+v", point, err, r)
				}
				finished = r.FinishedAt != nil
				continue
			}
			break
		}
		kill()
		<-done
		if !finished {
			if _, err := f.st.DB().Exec(`UPDATE workflow_runs SET lease_until='2000-01-01' WHERE id=? AND status='running'`, run.ID); err != nil {
				t.Fatal(err)
			}
			next := f.work()
			f.wait(run.ID, store.WorkflowSucceeded)
			next()
		}
		got := f.wait(run.ID, store.WorkflowSucceeded)
		stop()
		if string(got.Outputs) != want {
			t.Fatalf("第 %d 次写入后崩溃：%s", point, got.Outputs)
		}
		if finished {
			if point < 10 {
				t.Fatalf("只有 %d 次写入", point)
			}
			return
		}
	}
}

func TestCron(t *testing.T) {
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	for _, c := range []struct{ expr, zone, from, want string }{
		{"0 9 * * *", "Asia/Shanghai", "2026-12-30T01:00:00Z", "2026-12-31T01:00:00Z"},
		{"*/15 * * * *", "UTC", "2026-12-30T01:07:30Z", "2026-12-30T01:15:00Z"},
		{"30 14 * * 1,5", "UTC", "2026-12-30T00:00:00Z", "2027-01-01T14:30:00Z"},
		{"0 0 29 2 *", "UTC", "2026-12-30T00:00:00Z", "2028-02-29T00:00:00Z"},
		{"0 0 13 * 5", "UTC", "2026-12-30T00:00:00Z", "2027-01-01T00:00:00Z"}, // 日和星期都写时，满足一个就触发
	} {
		cron, err := ParseCron(c.expr, c.zone)
		if err != nil {
			t.Fatal(c.expr, err)
		}
		if got := cron.Next(at(c.from)); !got.Equal(at(c.want)) {
			t.Errorf("%s 从 %s 起：%s，期望 %s", c.expr, c.from, got.UTC(), c.want)
		}
	}
	for _, bad := range []string{"", "* * * *", "60 * * * *", "* * * * mon-", "*/0 * * * *", "0 0 31 2 *"} {
		if _, err := ParseCron(bad, "UTC"); err == nil {
			t.Errorf("%q 应该被拒绝", bad)
		}
	}
}
