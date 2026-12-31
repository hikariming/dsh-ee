package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// engine 启动引擎，测试结束时停下。
func (f *workflowFixture) engine(s *Server) {
	f.t.Helper()
	e := fastWorkflowEngine(s)
	s.workflowEngine.Store(e)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.Work(ctx) }()
	f.t.Cleanup(func() { stop(); <-done })
}

// publish 建好并发布一个工作流，返回它的路径。
func (f *workflowFixture) publish(s *Server, u *store.User, mode, draft string) (int64, string) {
	f.t.Helper()
	code, body := f.as(s, u, "POST", "/api/workflows", map[string]any{"name": "测试流程", "mode": mode, "draft": json.RawMessage(draft)})
	wf := parseBody[workflowView](f.t, code, 201, body)
	path := fmt.Sprintf("/api/workflows/%d", wf.ID)
	code, body = f.as(s, u, "POST", path+"/publish", map[string]any{"revision": wf.Revision})
	parseBody[any](f.t, code, 200, body)
	return wf.ID, path
}

func (f *workflowFixture) public(s *Server) *httptest.Server {
	mux := http.NewServeMux()
	for _, r := range s.workflowPublicRoutes() {
		mux.Handle(r.pattern, r.h)
	}
	srv := httptest.NewServer(mux)
	f.t.Cleanup(srv.Close)
	return srv
}

func call(t *testing.T, method, url, key string, body any) (int, string) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, url, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

const chatSpec = `{"version":1,"nodes":[
	{"id":"start","type":"start","config":{"opening":"你好","suggestions":["怎么报销"],"fields":[{"name":"lang","type":"text"}],"conversation":[{"name":"asked","type":"json","default":[]}]}},
	{"id":"ask","type":"llm","config":{"model":"chat","prompt":"{{sys.query}}","memory":5}},
	{"id":"keep","type":"assign","config":{"append":{"asked":"{{sys.query}}"}}},
	{"id":"say","type":"answer","config":{"text":"答：{{ask.text}}"}},
	{"id":"tail","type":"answer","config":{"text":"|{{conv.asked}}"}},
	{"id":"end","type":"end"}],
	"edges":[{"from":"start","to":"ask"},{"from":"ask","to":"say"},{"from":"say","to":"keep"},{"from":"keep","to":"tail"},{"from":"tail","to":"end"}]}`

// TestWorkflowChat 覆盖多轮记忆、会话变量、并发发送、隔离和反馈。
func TestWorkflowChat(t *testing.T) {
	f := newWorkflowFixture(t)
	s := f.server(func(string) {})
	f.engine(s)
	_, path := f.publish(s, f.employee, "chat", chatSpec)
	type sent struct {
		Conversation store.WorkflowConversation `json:"conversation"`
		Message      store.WorkflowMessage      `json:"message"`
	}
	code, body := f.as(s, f.employee, "POST", path+"/chat", map[string]any{"query": "一"})
	first := parseBody[sent](t, code, 202, body)
	if code, body = f.as(s, f.employee, "POST", path+"/chat", map[string]any{"query": "抢答", "conversation_id": first.Conversation.PublicID}); code != 409 {
		t.Errorf("没答完又发：HTTP %d %s", code, body)
	}
	code, body = f.as(s, f.employee, "GET", fmt.Sprintf("/api/workflow/runs/%d/events", first.Message.RunID), nil)
	var streamed string
	pieces := 0
	for _, block := range strings.Split(body, "\n\n") {
		if data, ok := strings.CutPrefix(block, "event: answer\ndata: "); ok {
			var a struct {
				Text    string
				Replace bool
			}
			_ = json.Unmarshal([]byte(data), &a)
			if a.Replace {
				t.Errorf("没有重试时不该整段替换：%s", data)
			}
			streamed += a.Text
			pieces++
		}
	}
	want := "答：第一段（历史 0 条）\n\n|[\"一\"]"
	if code != 200 || streamed != want || pieces < 2 || !strings.Contains(body, "event: done") {
		t.Errorf("流式回答 = %q（%d 段）\n%s", streamed, pieces, body)
	}
	code, body = f.as(s, f.employee, "POST", path+"/chat", map[string]any{"query": "二", "conversation_id": first.Conversation.PublicID})
	second := parseBody[sent](t, code, 202, body)
	f.wait(second.Message.RunID, store.WorkflowSucceeded)
	conversation := path + "/conversations/" + first.Conversation.PublicID
	code, body = f.as(s, f.employee, "GET", conversation, nil)
	list := parseBody[struct{ Messages []store.WorkflowMessage }](t, code, 200, body).Messages
	if len(list) != 2 || list[0].Answer != want || list[1].Answer != "答：第一段（历史 1 条）\n\n|[\"一\",\"二\"]" {
		t.Errorf("消息 = %s", body)
	}
	other := f.member("chat-other")
	if code, _ = f.as(s, other, "GET", conversation, nil); code != 404 {
		t.Errorf("别人读对话：HTTP %d", code)
	}
	if code, body = f.as(s, f.employee, "POST", conversation+"/messages/"+first.Message.PublicID+"/feedback", map[string]any{"rating": "like"}); code != 204 {
		t.Errorf("反馈：HTTP %d %s", code, body)
	}
	if code, body = f.as(s, f.employee, "POST", path+"/chat", map[string]any{"query": "x", "inputs": map[string]any{"没声明": 1}}); code != 400 {
		t.Errorf("没声明的输入：HTTP %d %s", code, body)
	}
	code, body = f.as(s, f.employee, "GET", path+"/conversations", nil)
	if n := len(parseBody[struct{ Conversations []any }](t, code, 200, body).Conversations); n != 1 {
		t.Errorf("发送失败留下了空对话：%d 段", n)
	}
	if code, _ = f.as(s, f.employee, "DELETE", conversation, nil); code != 204 {
		t.Errorf("删除：HTTP %d", code)
	}
}

// TestWorkflowDifyAPI 用 Dify 客户端的请求格式走一遍兼容接口。
func TestWorkflowDifyAPI(t *testing.T) {
	f := newWorkflowFixture(t)
	s := f.server(func(string) {})
	f.engine(s)
	pub := f.public(s)
	const old = "app-abcdefghijklmnopqrstuvwx"
	_, chat := f.publish(s, f.employee, "chat", chatSpec)
	code, body := f.as(s, f.employee, "POST", chat+"/keys", map[string]any{"name": "沿用", "existing": old})
	parseBody[any](t, code, 201, body)
	if code, body = f.as(s, f.employee, "GET", chat+"/keys", nil); code != 200 || strings.Contains(body, old) {
		t.Errorf("密钥列表：HTTP %d %s", code, body)
	}

	type reply struct {
		Answer       string `json:"answer"`
		Conversation string `json:"conversation_id"`
		Message      string `json:"message_id"`
		Metadata     struct {
			Usage struct {
				Total int `json:"total_tokens"`
			} `json:"usage"`
		} `json:"metadata"`
	}
	code, body = call(t, "POST", pub.URL+"/v1/chat-messages", old, map[string]any{"inputs": map[string]any{"多余": 1}, "query": "一", "user": "u1", "response_mode": "blocking", "auto_generate_name": true})
	first := parseBody[reply](t, code, 200, body)
	if first.Answer != "答：第一段（历史 0 条）\n\n|[\"一\"]" || first.Metadata.Usage.Total != 5 {
		t.Errorf("阻塞回答：%s", body)
	}
	code, body = call(t, "POST", pub.URL+"/v1/chat-messages", old, map[string]any{"inputs": map[string]any{}, "query": "二", "user": "u1", "response_mode": "streaming", "conversation_id": first.Conversation})
	events, answer := []string{}, ""
	for sc := bufio.NewScanner(strings.NewReader(body)); sc.Scan(); {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var e struct{ Event, Answer string }
		_ = json.Unmarshal([]byte(data), &e)
		if e.Event == "message" {
			answer += e.Answer
		}
		if len(events) == 0 || events[len(events)-1] != e.Event {
			events = append(events, e.Event)
		}
	}
	if code != 200 || answer != "答：第一段（历史 1 条）\n\n|[\"一\",\"二\"]" || events[0] != "workflow_started" || events[len(events)-2] != "workflow_finished" || events[len(events)-1] != "message_end" {
		t.Errorf("流式：%q %v", answer, events)
	}
	for name, c := range map[string]struct {
		method, path string
		body         any
		want         int
	}{
		"密钥错":     {"GET", "/v1/info", nil, 401},
		"别的用户":    {"GET", "/v1/messages?user=u2&conversation_id=" + first.Conversation, nil, 404},
		"没有 user": {"POST", "/v1/chat-messages", map[string]any{"query": "x"}, 400},
		"用错接口":    {"POST", "/v1/workflows/run", map[string]any{"user": "u1"}, 400},
		"猜文件编号":   {"POST", "/v1/chat-messages", map[string]any{"query": "x", "user": "u1", "files": []any{map[string]any{"type": "document", "transfer_method": "local_file", "upload_file_id": "1"}}}, 400},
	} {
		key := old
		if name == "密钥错" {
			key = "app-wrong"
		}
		if code, body := call(t, c.method, pub.URL+c.path, key, c.body); code != c.want {
			t.Errorf("%s：HTTP %d %s", name, code, body)
		}
	}
	if code, body = call(t, "GET", pub.URL+"/v1/messages?user=u1&limit=1&conversation_id="+first.Conversation, old, nil); code != 200 || !strings.Contains(body, `"has_more":true`) || !strings.Contains(body, `"query":"二"`) {
		t.Errorf("消息分页：HTTP %d %s", code, body)
	}
	if code, body = call(t, "GET", pub.URL+"/v1/parameters", old, nil); code != 200 || !strings.Contains(body, `"opening_statement":"你好"`) || !strings.Contains(body, `{"text-input":`) {
		t.Errorf("参数：HTTP %d %s", code, body)
	}
	if code, body = call(t, "GET", pub.URL+"/v1/conversations?user=u1", old, nil); code != 200 || !strings.Contains(body, first.Conversation) {
		t.Errorf("对话列表：HTTP %d %s", code, body)
	}

	// 工作流：上传文件、数字文本、停止。
	_, flow := f.publish(s, f.employee, "workflow", `{"version":1,"nodes":[
		{"id":"start","type":"start","config":{"fields":[{"name":"n","type":"number","required":true},{"name":"doc","type":"file"}]}},
		{"id":"read","type":"document","config":{"files":"{{start.doc}}"}},
		{"id":"end","type":"end","config":{"outputs":{"n":"{{start.n}}","text":"{{read.text}}"}}}],
		"edges":[{"from":"start","to":"read"},{"from":"read","to":"end"}]}`)
	code, body = f.as(s, f.employee, "POST", flow+"/keys", map[string]any{"name": "新"})
	key := parseBody[struct{ Secret string }](t, code, 201, body).Secret
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	part, _ := mw.CreateFormFile("file", "说明.txt")
	_, _ = part.Write([]byte("文件里的内容"))
	_ = mw.WriteField("user", "u1")
	_ = mw.Close()
	req, _ := http.NewRequest("POST", pub.URL+"/v1/files/upload", &form)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	file := parseBody[struct{ ID string }](t, resp.StatusCode, 201, string(raw))
	code, body = call(t, "POST", pub.URL+"/v1/workflows/run", key, map[string]any{"user": "u1", "response_mode": "blocking", "inputs": map[string]any{
		"n": "42", "doc": map[string]any{"type": "document", "transfer_method": "local_file", "upload_file_id": file.ID}}})
	run := parseBody[struct {
		ID   string `json:"workflow_run_id"`
		Data struct {
			Status  string
			Outputs map[string]any
		}
	}](t, code, 200, body)
	if text, _ := run.Data.Outputs["text"].(string); run.Data.Status != "succeeded" || run.Data.Outputs["n"] != 42.0 || !strings.Contains(text, "文件里的内容") {
		t.Errorf("运行结果：%s", body)
	}
	if code, body = call(t, "GET", pub.URL+"/v1/workflows/run/"+run.ID, key, nil); code != 200 || !strings.Contains(body, `"status":"succeeded"`) {
		t.Errorf("查询运行：HTTP %d %s", code, body)
	}
	if code, _ = call(t, "GET", pub.URL+"/v1/workflows/run/"+run.ID, old, nil); code != 404 {
		t.Errorf("用别的工作流的密钥查运行：HTTP %d", code)
	}
}

// TestWorkflowHumanAndTriggers 覆盖人工节点、超时、定时和 webhook。
func TestWorkflowHumanAndTriggers(t *testing.T) {
	f := newWorkflowFixture(t)
	s := f.server(func(string) {})
	f.engine(s)
	ctx := context.Background()
	boss := f.member("approver")
	spec := func(extra string) string {
		return `{"version":1,"nodes":[
		{"id":"start","type":"start","config":{"fields":[{"name":"amount","type":"number"}]}},
		{"id":"ok","type":"human","config":{"title":"批准 {{start.amount}} 元？","fields":[{"name":"note","type":"text","required":true}],"actions":[{"id":"yes","label":"同意"},{"id":"no","label":"拒绝"}]` + extra + `}},
		{"id":"yes","type":"template","config":{"template":"同意：{{ok.values.note}}"}},
		{"id":"no","type":"template","config":{"template":"没同意"}},
		{"id":"end","type":"end","config":{"outputs":{"yes":"{{yes.text}}","no":"{{no.text}}"}}}],
		"edges":[{"from":"start","to":"ok"},{"from":"ok","to":"yes","when":"yes"},{"from":"ok","to":"no","when":"no"},{"from":"yes","to":"end"},{"from":"no","to":"end"}` +
			map[bool]string{true: `,{"from":"ok","to":"no","when":"timeout"}`}[strings.Contains(extra, "expires")] + `]}`
	}
	_, path := f.publish(s, f.employee, "workflow", spec(fmt.Sprintf(`,"assignees":[%d]`, boss.ID)))
	start := func(path string) int64 {
		code, body := f.as(s, f.employee, "POST", path+"/run", map[string]any{"inputs": map[string]any{"amount": 9}})
		id := parseBody[store.WorkflowRun](t, code, 202, body).ID
		f.wait(id, store.WorkflowWaiting)
		return id
	}
	id := start(path)
	respond := fmt.Sprintf("/api/workflow/runs/%d/nodes/ok/respond", id)
	yes := map[string]any{"action": "yes", "values": map[string]any{"note": "可以"}}
	if code, body := f.as(s, f.employee, "POST", respond, yes); code == 204 {
		t.Errorf("指定了处理人，运行者不能自己批：%s", body)
	}
	code, body := f.as(s, boss, "GET", "/api/workflow/tasks", nil)
	if code != 200 || !strings.Contains(body, "批准 9 元？") {
		t.Errorf("待办：HTTP %d %s", code, body)
	}
	if code, _ = f.as(s, boss, "POST", respond, map[string]any{"action": "yes"}); code != 400 {
		t.Errorf("缺必填项：HTTP %d", code)
	}
	if code, body = f.as(s, boss, "POST", respond, yes); code != 204 {
		t.Fatalf("处理：HTTP %d %s", code, body)
	}
	if code, _ = f.as(s, boss, "POST", respond, yes); code == 204 {
		t.Error("同一个节点处理了两次")
	}
	if out := string(f.wait(id, store.WorkflowSucceeded).Outputs); !strings.Contains(out, "同意：可以") {
		t.Errorf("输出 %s", out)
	}

	// 超时走 timeout 出口。
	_, path = f.publish(s, f.employee, "workflow", spec(`,"expires_hours":1`))
	id = start(path)
	if _, err := f.st.DB().Exec(`UPDATE workflow_node_runs SET wait_until=? WHERE run_id=? AND node_id='ok'`, time.Now().UTC().Add(-time.Minute), id); err != nil {
		t.Fatal(err)
	}
	s.workflowTick(ctx)
	if out := string(f.wait(id, store.WorkflowSucceeded).Outputs); !strings.Contains(out, "没同意") {
		t.Errorf("超时后的输出 %s", out)
	}

	wfID, path := f.publish(s, f.employee, "workflow", `{"version":1,"nodes":[{"id":"start","type":"start","config":{"fields":[{"name":"who","type":"text"}]}},
		{"id":"end","type":"end","config":{"outputs":{"who":"{{start.who}}"}}}],"edges":[{"from":"start","to":"end"}]}`)
	count := func() (n int) {
		if err := f.st.DB().QueryRow(`SELECT COUNT(*) FROM workflow_runs WHERE workflow_id=?`, wfID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if code, _ = f.as(s, f.employee, "POST", path+"/triggers", map[string]any{"kind": "schedule", "name": "坏", "enabled": true, "config": map[string]any{"cron": "61 * * * *"}}); code != 400 {
		t.Errorf("无效的 cron：HTTP %d", code)
	}
	code, body = f.as(s, f.employee, "POST", path+"/triggers", map[string]any{"kind": "schedule", "name": "每天", "enabled": true, "config": map[string]any{"cron": "0 9 * * *", "timezone": "Asia/Shanghai", "inputs": map[string]any{"who": "定时"}}})
	parseBody[any](t, code, 200, body)
	if _, err := f.st.DB().Exec(`UPDATE workflow_triggers SET next_run_at=? WHERE workflow_id=?`, time.Now().UTC().Add(-3*24*time.Hour).Truncate(time.Second), wfID); err != nil {
		t.Fatal(err)
	}
	// 两个实例同时到点，只触发一次；错过三天也只补一次。
	done := make(chan struct{})
	go func() { defer close(done); s.workflowTick(ctx) }()
	s.workflowTick(ctx)
	<-done
	s.workflowTick(ctx)
	if n := count(); n != 1 {
		t.Errorf("定时触发了 %d 次", n)
	}
	list, _ := f.st.WorkflowTriggers(ctx, wfID)
	if list[0].NextRunAt == nil || !list[0].NextRunAt.After(time.Now()) || list[0].LastRunID == 0 {
		t.Errorf("触发器 %+v", list[0])
	}

	code, body = f.as(s, f.employee, "POST", path+"/triggers", map[string]any{"kind": "webhook", "name": "外部", "enabled": true, "config": map[string]any{"inputs": map[string]any{"who": "{{body.user.name}}"}}})
	hook := parseBody[struct{ URL string }](t, code, 200, body).URL
	target := f.public(s).URL + hook[strings.Index(hook, "/hooks/"):]
	send := func() (int, string) {
		req, _ := http.NewRequest("POST", target, strings.NewReader(`{"user":{"name":"小明"}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "k1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	code, body = send()
	run := parseBody[struct {
		ID int64 `json:"run_id"`
	}](t, code, 202, body)
	if code, body = send(); code != 202 || count() != 2 {
		t.Errorf("重复推送：HTTP %d %s，共 %d 次运行", code, body, count())
	}
	if out := string(f.wait(run.ID, store.WorkflowSucceeded).Outputs); !strings.Contains(out, "小明") {
		t.Errorf("webhook 输出 %s", out)
	}
	if code, _ = call(t, "POST", target+"x", "", nil); code != 404 {
		t.Errorf("错误的地址：HTTP %d", code)
	}
}
