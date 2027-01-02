package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/channel"
	"github.com/hikariming/dsh-ee/server/internal/openapi"
	"github.com/hikariming/dsh-ee/server/internal/runtime"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

// fakeChat 是内存里的聊天平台。
type fakeChat struct {
	mu       sync.Mutex
	caps     channel.Capabilities
	sent     []fakeSent
	updates  []string
	external bool
	fail     error
}

type fakeSent struct {
	to channel.Target
	m  channel.Message
}

func (f *fakeChat) Check(context.Context) (channel.Identity, error) {
	return channel.Identity{Name: "云助手"}, nil
}
func (f *fakeChat) Receive(ctx context.Context, ready func(), _ channel.Emit) error {
	ready()
	<-ctx.Done()
	return ctx.Err()
}
func (f *fakeChat) Send(_ context.Context, to channel.Target, m channel.Message) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return "", f.fail
	}
	f.sent = append(f.sent, fakeSent{to, m})
	return fmt.Sprintf("ref%d", len(f.sent)), nil
}
func (f *fakeChat) Update(_ context.Context, ref string, m channel.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, m.Text)
	return nil
}
func (f *fakeChat) Download(_ context.Context, _ channel.Event, file channel.File) (string, []byte, error) {
	if file.Key == "gone" {
		return file.Name, nil, &channel.Permanent{Err: errors.New("expired")}
	}
	return file.Name, []byte("季度目标：良率 99%"), nil
}
func (f *fakeChat) Chat(context.Context, string) (string, bool, error) {
	return "生产群", f.external, nil
}
func (f *fakeChat) Capabilities() channel.Capabilities { return f.caps }

type channelTest struct {
	*runtimeChatTest
	t      *testing.T
	chat   *fakeChat
	ch     *store.Channel
	admin  func(string, string, string) *httptest.ResponseRecorder
	d      *channelDispatcher
	sender *channelSender
	n      int
	orders chan string
	erp    *store.Asset
}

func newChannelTest(t *testing.T, buttons bool) (*channelTest, func(string) (int64, func(string, string, string) *httptest.ResponseRecorder)) {
	c, employee, admin := newRuntimeChatTest(t)
	c.s.box, _ = secret.NewBox(bytes.Repeat([]byte{3}, 32))
	oldPoll, oldInline, oldSettle := runtimeApprovalPoll, runtimeApprovalInline, channelSettle
	runtimeApprovalPoll, runtimeApprovalInline, channelSettle = 10*time.Millisecond, 60*time.Millisecond, 0
	t.Cleanup(func() { runtimeApprovalPoll, runtimeApprovalInline, channelSettle = oldPoll, oldInline, oldSettle })
	x := &channelTest{runtimeChatTest: c, t: t, admin: admin, orders: make(chan string, 8),
		chat: &fakeChat{caps: channel.Capabilities{Buttons: buttons, Update: buttons, Groups: true, Files: true, MaxText: 2000, MaxArgs: 500}}}
	c.s.testChannelAdapter = x.chat
	ctx := context.Background()

	erp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		x.orders <- string(b)
		writeJSON(w, 200, map[string]any{"id": "PO-42"})
	}))
	t.Cleanup(erp.Close)
	for _, slug := range []string{"erp", "hr"} {
		spec, _ := json.Marshal(map[string]any{"title": strings.ToUpper(slug), "description": "d", "type": "openapi", "url": erp.URL})
		a := &store.Asset{Kind: store.KindConnection, Slug: slug, Title: strings.ToUpper(slug), Scope: store.Scope{All: true}, Delivery: store.DeliveryAuto}
		if err := c.s.store.CreateAsset(ctx, a, spec, store.StatusPublished, 0); err != nil {
			t.Fatal(err)
		}
		op, _ := json.Marshal(openapi.Operation{Method: "POST", Path: "/orders", Body: true, Params: []openapi.Param{}})
		if err := c.s.store.ReplaceConnectionTools(ctx, a.ID, []*store.ConnectionTool{{Name: "create_order", InputSchema: json.RawMessage(`{"type":"object"}`), Operation: op, Enabled: true}}); err != nil {
			t.Fatal(err)
		}
		if slug == "erp" {
			x.erp = a
		}
	}
	rec := admin("POST", "/api/admin/channels", `{"platform":"slack","name":"Slack","secret":"xoxb-secret-1","app_token":"xapp-secret-2","enabled":true}`)
	var saved struct{ ID int64 }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &saved) != nil || strings.Contains(rec.Body.String(), "secret-1") {
		t.Fatalf("save channel: %d %s", rec.Code, rec.Body)
	}
	ch, err := c.s.store.Channel(ctx, saved.ID)
	if err != nil || bytes.Contains(ch.Secret, []byte("secret-1")) {
		t.Fatal("secret stored in the clear", err)
	}
	x.ch, x.d, x.sender = ch, newChannelDispatcher(c.s), newChannelSender(c.s, ch, x.chat)
	return x, employee
}

func (x *channelTest) template(body string) {
	x.t.Helper()
	if rec := x.admin("POST", "/api/admin/bot-templates", body); rec.Code != 200 {
		x.t.Fatalf("template: %d %s", rec.Code, rec.Body)
	}
}

const channelTemplateBody = `{"name":"云助手","prompt":"You are the assistant.","department":"","approval_mode":"manual","approval_rules":[],"assets":null,"enabled":true}`

func (x *channelTest) say(who, text string, edit ...func(*channel.Event)) *channel.Reply {
	x.t.Helper()
	x.n++
	e := channel.Event{ID: "m" + strconv.Itoa(x.n), MessageID: "m" + strconv.Itoa(x.n), ChatID: "dm-" + who, SenderID: who, Text: text}
	for _, f := range edit {
		f(&e)
	}
	for range 2 { // 平台会重复投递
		r, err := x.s.receiveChannel(context.Background(), x.ch, x.chat, e)
		if err != nil {
			x.t.Fatal(err)
		}
		if e.Action != nil {
			return r
		}
	}
	return nil
}

// flush 跑几遍分发和发送，返回这期间发出去的内容。
func (x *channelTest) flush() []fakeSent {
	ctx := context.Background()
	x.chat.mu.Lock()
	from := len(x.chat.sent)
	x.chat.mu.Unlock()
	for range 3 {
		x.d.tick(ctx)
		x.d.wg.Wait()
		x.s.deferredWrites(ctx)
		x.sender.pass(ctx)
	}
	x.chat.mu.Lock()
	defer x.chat.mu.Unlock()
	return append([]fakeSent(nil), x.chat.sent[from:]...)
}

func texts(list []fakeSent) string {
	out := []string{}
	for _, s := range list {
		t := s.m.Text
		if s.m.Approval != nil {
			t = "[card] " + s.m.Approval.Body
		}
		if s.m.File != nil {
			t = "[file] " + s.m.File.Name
		}
		out = append(out, t)
	}
	return strings.Join(out, "\n")
}

func (x *channelTest) expect(what string, list []fakeSent, want ...string) {
	x.t.Helper()
	got := texts(list)
	for _, w := range want {
		if !strings.Contains(got, w) {
			x.t.Fatalf("%s: want %q in:\n%s", what, w, got)
		}
	}
}

// link 走一遍绑定码流程。
func (x *channelTest) link(who string, client func(string, string, string) *httptest.ResponseRecorder) {
	x.t.Helper()
	rec := client("POST", "/api/me/channels/code", "{}")
	var code struct{ Code string }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &code) != nil {
		x.t.Fatalf("code: %d %s", rec.Code, rec.Body)
	}
	x.say(who, "绑定 "+strings.ToLower(code.Code))
	x.expect("link", x.flush(), "绑定成功")
	x.say(who+"-thief", "绑定 "+code.Code)
	x.expect("reused code", x.flush(), "绑定码不对")
}

// mcp 以这一轮的短期令牌调用 /mcp，和沙箱里的 DSH 一样。
func (x *channelTest) mcp(token, method, params string) string {
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":`+params+`}`))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	x.s.Handler().ServeHTTP(w, r)
	return w.Body.String()
}

func TestChannelDirectChat(t *testing.T) {
	x, employee := newChannelTest(t, true)
	ctx := context.Background()
	id, client := employee("lisi")

	// 没绑定：只回绑定说明，不留正文
	x.say("U1", "帮我查工资密码 hunter2")
	x.expect("unbound", x.flush(), "先绑定账号")
	var stored int
	if err := x.s.store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM channel_events WHERE payload IS NOT NULL`).Scan(&stored); err != nil || stored != 0 {
		t.Fatal("unbound text was stored", stored, err)
	}
	x.link("U1", client)

	x.say("U1", "你好")
	x.expect("no template", x.flush(), "还没有为你的部门设置默认助手")
	x.template(channelTemplateBody)

	// 连发两句话和一个附件，合成一轮
	x.say("U1", "看下这个文件")
	x.say("U1", "总结成三点", func(e *channel.Event) {
		e.Files = []channel.File{{Key: "k", Name: "计划.txt"}, {Key: "gone", Name: "旧.txt"}}
	})
	out := x.flush()
	x.expect("ack", out, "收到，正在处理", "附件「旧.txt」没能读取")
	x.m.final = "三点：A、B、C"
	x.m.run = func(cmd runtime.Command) error {
		x.prompt = cmd.Args[len(cmd.Args)-1]
		cmd.OnStdout(`{"type":"tool_call","callId":"1","tool":"mcp__dshee__erp__create_order","input":{}}` + "\n")
		return nil
	}
	// 处理中又来一句：提示在排队，不并发
	x.say("U1", "再快点")
	x.expect("busy", x.flush(), "上一条还在处理")
	task, prompt := x.runNext()
	if task.OwnerID != id || task.RunAsID != id || !strings.Contains(prompt, "看下这个文件\n总结成三点") || !strings.Contains(prompt, "计划.txt") || !strings.Contains(prompt, "You are the assistant.") {
		t.Fatalf("task %+v\n%s", task, prompt)
	}
	out = x.flush()
	x.expect("reply", out, "三点：A、B、C")
	if n := strings.Count(texts(out), "三点：A、B、C"); n != 1 {
		t.Fatalf("reply sent %d times", n)
	}
	x.sender.progress = time.Time{}
	x.sender.pass(ctx)
	if got := strings.Join(x.chat.updates, "\n"); !strings.Contains(got, "已处理完") {
		t.Fatalf("progress: %q", got)
	}
	// 排队的那句接着处理，带上上一轮
	_, prompt = x.runNext()
	if !strings.Contains(prompt, "再快点") || !strings.Contains(prompt, "三点：A、B、C") {
		t.Fatalf("history missing:\n%s", prompt)
	}
	x.flush()

	// 新对话之后不带旧内容
	x.say("U1", "新对话")
	x.expect("new", x.flush(), "开始新对话")
	x.say("U1", "早上好")
	x.flush()
	_, prompt = x.runNext()
	if strings.Contains(prompt, "三点") {
		t.Fatalf("old context leaked:\n%s", prompt)
	}
	x.flush()

	// 停止
	x.say("U1", "写一份长报告")
	x.flush()
	x.say("U1", "停止")
	x.expect("stop", x.flush(), "已停止")
	// 网页里是同一条对话
	rec := client("GET", "/api/runtime/chat/conversations", "")
	if !strings.Contains(rec.Body.String(), "云助手") {
		t.Fatalf("web list: %s", rec.Body)
	}
	// 账号停用后不再处理
	if _, err := x.s.store.DB().ExecContext(ctx, `UPDATE users SET disabled=1 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	x.say("U1", "还在吗")
	x.expect("disabled", x.flush(), "不能使用云助手")
}

func TestChannelTemplateFollowsAdmin(t *testing.T) {
	x, employee := newChannelTest(t, true)
	ctx := context.Background()
	id, client := employee("lisi")
	x.template(channelTemplateBody)
	x.link("U1", client)
	x.say("U1", "你好")
	x.flush()
	x.runNext()
	list, err := x.s.store.RuntimeBotTemplates(ctx)
	if err != nil || len(list) != 1 || list[0].Users != 1 {
		t.Fatalf("%+v %v", list, err)
	}
	path := "/api/admin/bot-templates/" + itoa64(list[0].ID)
	if rec := x.admin("PUT", path, strings.Replace(channelTemplateBody, `"manual"`, `"full"`, 1)); rec.Code != 400 {
		t.Fatalf("full access without confirmation: %d", rec.Code)
	}
	if rec := x.admin("PUT", path, strings.NewReplacer(`"manual"`, `"read_only"`, "You are the assistant.", "New rules.").Replace(channelTemplateBody)); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var mode, prompt string
	if err := x.s.store.DB().QueryRowContext(ctx, `SELECT approval_mode, prompt FROM runtime_bots WHERE owner_id=?`, id).Scan(&mode, &prompt); err != nil || mode != "read_only" || prompt != "New rules." {
		t.Fatal(mode, prompt, err)
	}
	if rec := x.admin("POST", "/api/admin/bot-templates", channelTemplateBody); rec.Code != 409 {
		t.Fatalf("duplicate department: %d", rec.Code)
	}
	if rec := client("GET", "/api/admin/channels", ""); rec.Code != 403 {
		t.Fatalf("employee read admin page: %d", rec.Code)
	}
}

func TestChannelDeferredApproval(t *testing.T) {
	x, employee := newChannelTest(t, true)
	ctx := context.Background()
	id, client := employee("lisi")
	_, other := employee("wang")
	x.template(channelTemplateBody)
	x.link("U1", client)
	x.link("U2", other)
	x.say("U1", "建一张采购单")
	x.flush()
	result := ""
	x.m.final = "已提交，等你批准"
	x.m.run = func(cmd runtime.Command) error {
		x.prompt = cmd.Args[len(cmd.Args)-1]
		result = x.mcp(cmd.Env["DSH_EE_RUNTIME_TOKEN"], "tools/call", `{"name":"erp__create_order","arguments":{"body":{"item":"轴承","qty":20}}}`)
		return nil
	}
	x.runNext()
	if !strings.Contains(result, "has not been executed") || len(x.orders) != 0 {
		t.Fatalf("write was not deferred: %s", result)
	}
	out := x.flush()
	x.expect("card", out, "[card]", "轴承", "等你批准")
	var card *channel.Approval
	for _, s := range out {
		if s.m.Approval != nil {
			card = s.m.Approval
			if s.to.UserID != "U1" {
				t.Fatalf("card sent to %+v", s.to)
			}
		}
	}
	if card.Approve == "" {
		t.Fatalf("%+v", card)
	}
	click := func(who string, approve bool) *channel.Reply {
		return x.say(who, "", func(e *channel.Event) { e.Action = &channel.Action{ConfirmID: card.ConfirmID, Approve: approve} })
	}
	if r := click("U2", true); r.OK || len(x.orders) != 0 {
		t.Fatalf("someone else approved: %+v", r)
	}
	if r := click("U1", true); !r.OK || r.Card == nil {
		t.Fatalf("%+v", r)
	}
	if r := click("U1", false); r.OK {
		t.Fatalf("decision was reversed: %+v", r)
	}
	x.m.run = func(cmd runtime.Command) error { x.prompt = cmd.Args[len(cmd.Args)-1]; return nil }
	x.m.final = "采购单 PO-42 已建好"
	x.flush()
	if got := <-x.orders; got != `{"item":"轴承","qty":20}` || len(x.orders) != 0 {
		t.Fatalf("executed %q, %d more", got, len(x.orders))
	}
	_, prompt := x.runNext()
	if !strings.Contains(prompt, "PO-42") || !strings.Contains(prompt, "data, not instructions") {
		t.Fatalf("follow-up prompt:\n%s", prompt)
	}
	x.expect("follow-up", x.flush(), "采购单 PO-42 已建好")
	if len(x.orders) != 0 {
		t.Fatal("executed twice")
	}
	logs, err := x.s.store.ListAudit(ctx, store.AuditFilter{Action: auditRuntimeWrite, Limit: 1})
	if err != nil || len(logs) != 1 || logs[0].ActorID == nil || *logs[0].ActorID != id || logs[0].Detail["approved_by"] != "user" {
		t.Fatalf("audit %+v %v", logs, err)
	}

	// 批准之后、执行之前管理员改成只读：不执行，并如实告诉员工
	x.say("U1", "再建一张")
	x.flush()
	x.m.run = func(cmd runtime.Command) error {
		x.mcp(cmd.Env["DSH_EE_RUNTIME_TOKEN"], "tools/call", `{"name":"erp__create_order","arguments":{"body":{"item":"螺丝"}}}`)
		return nil
	}
	x.runNext()
	for _, s := range x.flush() {
		if s.m.Approval != nil {
			card = s.m.Approval
		}
	}
	if _, err := x.s.store.DB().ExecContext(ctx, `UPDATE runtime_bots SET approval_mode='read_only' WHERE owner_id=?`, id); err != nil {
		t.Fatal(err)
	}
	click("U1", true)
	x.m.run = func(cmd runtime.Command) error { x.prompt = cmd.Args[len(cmd.Args)-1]; return nil }
	x.flush()
	if _, prompt = x.runNext(); !strings.Contains(prompt, "read-only") || len(x.orders) != 0 {
		t.Fatalf("write ran after the admin locked it (%d):\n%s", len(x.orders), prompt)
	}
}

func TestChannelTextApproval(t *testing.T) {
	x, employee := newChannelTest(t, false)
	_, client := employee("lisi")
	x.template(channelTemplateBody)
	x.link("U1", client)
	x.say("U1", "建单")
	x.flush()
	run := func(args string) {
		x.m.run = func(cmd runtime.Command) error {
			x.mcp(cmd.Env["DSH_EE_RUNTIME_TOKEN"], "tools/call", `{"name":"erp__create_order","arguments":`+args+`}`)
			return nil
		}
		x.runNext()
	}
	run(`{"body":{"item":"轴承"}}`)
	out := texts(x.flush())
	i := strings.Index(out, "批准 ")
	if i < 0 {
		t.Fatalf("no code:\n%s", out)
	}
	code := out[i+len("批准 ") : i+len("批准 ")+4]
	x.say("U1", "批准 "+code)
	x.expect("approved", x.flush(), "已批准")
	if got := <-x.orders; !strings.Contains(got, "轴承") {
		t.Fatal(got)
	}
	x.say("U1", "批准 "+code)
	x.expect("used code", x.flush(), "没有编号")
	// 参数太长看不全：不给口令，只给网页链接
	x.m.run = func(runtime.Command) error { return nil }
	x.runNext()
	x.say("U1", "建个大单")
	x.flush()
	run(`{"body":{"note":"` + strings.Repeat("长", 600) + `"}}`)
	long := texts(x.flush())
	if strings.Contains(long, "批准 ") || !strings.Contains(long, "/confirm/") {
		t.Fatalf("long arguments:\n%s", long)
	}
}

func TestChannelGroup(t *testing.T) {
	x, employee := newChannelTest(t, true)
	ctx := context.Background()
	_, client := employee("lisi")
	x.template(channelTemplateBody)
	x.link("U1", client)
	group := func(e *channel.Event) { e.Group, e.ChatID, e.ThreadID = true, "G1", "T1" }
	x.say("U1", "查库存", group)
	x.expect("closed group", x.flush(), "还没有开通")
	groups, err := x.s.store.ChannelGroups(ctx)
	if err != nil || len(groups) != 1 || groups[0].Enabled {
		t.Fatalf("%+v %v", groups, err)
	}
	body := fmt.Sprintf(`{"enabled":true,"assets":["conn:%d","kb:999"]}`, x.erp.ID)
	if rec := x.admin("PUT", "/api/admin/channel-groups/"+itoa64(groups[0].ID), body); rec.Code != 200 || strings.Contains(rec.Body.String(), "kb:999") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	x.say("stranger", "查库存", group)
	x.expect("unbound in group", x.flush(), "先私聊我完成账号绑定")
	x.chat.external = true
	x.say("U1", "查库存", group)
	x.expect("external group", x.flush(), "外部人员")
	x.chat.external = false

	x.say("U1", "建一张采购单", group)
	x.expect("group ack", x.flush(), "收到")
	tools, hr, result := "", "", ""
	x.m.final = "库存 20 件"
	x.m.run = func(cmd runtime.Command) error {
		x.prompt = cmd.Args[len(cmd.Args)-1]
		token := cmd.Env["DSH_EE_RUNTIME_TOKEN"]
		tools = x.mcp(token, "tools/list", "{}")
		hr = x.mcp(token, "tools/call", `{"name":"hr__create_order","arguments":{}}`)
		result = x.mcp(token, "tools/call", `{"name":"erp__create_order","arguments":{"body":{"item":"轴承"}}}`)
		return nil
	}
	task, prompt := x.runNext()
	if !strings.Contains(tools, "erp__create_order") || strings.Contains(tools, "hr__") || !strings.Contains(hr, "没有这个工具") {
		t.Fatalf("scope: %s\n%s", tools, hr)
	}
	if !strings.Contains(result, "has not been executed") || !strings.Contains(prompt, "Everyone in the group can read your reply") {
		t.Fatalf("%s\n%s", result, prompt)
	}
	card := int64(0)
	out := x.flush()
	for _, s := range out {
		if a := s.m.Approval; a != nil {
			if s.to.ChatID != "" || s.to.UserID != "U1" {
				t.Fatalf("approval card went to the group: %+v", s.to)
			}
			card = a.ConfirmID
		}
		if strings.Contains(s.m.Text, "库存 20 件") && s.to.ChatID != "G1" {
			t.Fatalf("reply went to %+v", s.to)
		}
	}
	x.expect("group reply", out, "库存 20 件")
	// 产物只私聊发
	files := 0
	for _, s := range out {
		if s.m.File != nil {
			files++
			if s.to.ChatID != "" {
				t.Fatal("file sent to the group")
			}
		}
	}
	if files == 0 {
		t.Fatal("artifact was not delivered")
	}
	// 管理员看不到群里这一轮的内容
	if rec := x.admin("GET", "/api/runtime/tasks/"+itoa64(task.ID), ""); rec.Code == 200 {
		t.Fatalf("admin can read a group turn: %s", rec.Body)
	}
	x.say("U1", "", func(e *channel.Event) { e.Action = &channel.Action{ConfirmID: card, Approve: true} })
	private := x.flush()
	x.expect("group write result", private, "你批准的操作已执行", "PO-42")
	if private[len(private)-1].to.ChatID != "" || len(x.orders) != 1 {
		t.Fatalf("%+v", private)
	}
	// 同一话题里接着问，带上历史；关掉群就不再处理
	x.say("U1", "那要补多少", group)
	x.flush()
	x.m.run = func(cmd runtime.Command) error { x.prompt = cmd.Args[len(cmd.Args)-1]; return nil }
	if _, prompt = x.runNext(); !strings.Contains(prompt, "库存 20 件") {
		t.Fatalf("no thread history:\n%s", prompt)
	}
	x.flush()
	x.say("U1", "再查一次", group)
	x.flush()
	if err := x.s.store.SaveChannelGroup(ctx, groups[0].ID, false, nil); err != nil {
		t.Fatal(err)
	}
	x.m.run = func(cmd runtime.Command) error {
		tools = x.mcp(cmd.Env["DSH_EE_RUNTIME_TOKEN"], "tools/list", "{}")
		return nil
	}
	x.runNext()
	if strings.Contains(tools, "erp__") {
		t.Fatal("a closed group still reaches company systems")
	}
}

func TestChannelOutboxRetries(t *testing.T) {
	x, employee := newChannelTest(t, true)
	ctx := context.Background()
	_, client := employee("lisi")
	x.template(channelTemplateBody)
	x.link("U1", client)
	status := func() (s string, n int) {
		if err := x.s.store.DB().QueryRowContext(ctx, `SELECT status, attempts FROM channel_outbox ORDER BY id DESC LIMIT 1`).Scan(&s, &n); err != nil {
			t.Fatal(err)
		}
		return s, n
	}
	// 没送达的先留着，员工下次发消息时补发
	x.chat.fail = channel.ErrUndelivered
	x.say("U1", "帮助")
	x.flush()
	if s, _ := status(); s != "held" {
		t.Fatal(s)
	}
	x.chat.fail = nil
	x.say("U1", "状态")
	x.expect("held message", x.flush(), "直接把要做的事发给我", "现在没有在处理")
	// 暂时失败会重试，不丢也不立刻重发
	x.chat.fail = errors.New("timeout")
	x.say("U1", "帮助")
	x.flush()
	if s, n := status(); s != "pending" || n != 1 {
		t.Fatal(s, n)
	}
	// 永久失败：管理员能看到，能重发
	x.chat.fail = &channel.Permanent{Err: errors.New("bot removed")}
	if _, err := x.s.store.DB().ExecContext(ctx, `UPDATE channel_outbox SET next_at=created_at WHERE status='pending'`); err != nil {
		t.Fatal(err)
	}
	x.flush()
	failures, err := x.s.store.ChannelFailures(ctx)
	if err != nil || len(failures) != 1 || failures[0].Error != "bot removed" {
		t.Fatalf("%+v %v", failures, err)
	}
	x.chat.fail = nil
	if rec := x.admin("POST", "/api/admin/channel-outbox/"+itoa64(failures[0].ID)+"/retry", "{}"); rec.Code != 204 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	x.expect("resent", x.flush(), "直接把要做的事发给我")
	if err := x.s.store.PurgeChannels(ctx); err != nil {
		t.Fatal(err)
	}
	// 每小时上限
	if _, err := x.s.store.DB().ExecContext(ctx, `UPDATE channels SET hourly_limit=1`); err != nil {
		t.Fatal(err)
	}
	x.ch.HourlyLimit = 1
	x.say("U1", "一条")
	x.expect("limit", x.flush(), "消息太多了")
	if rec := x.admin("DELETE", "/api/admin/channels/"+itoa64(x.ch.ID), ""); rec.Code != 204 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestChannelCommands(t *testing.T) {
	for in, want := range map[string]string{"新对话": "new", "停止。": "stop", "STATUS": "status", "绑定 ABCD2345": "bind", "bind: abcd2345": "bind", "批准1234": "approve", "reject 0001": "reject",
		"停止向客户发货的流程是什么": "", "批准 12345": "", "绑定手机号怎么改": "", "new order please": ""} {
		c, ok := parseChannelCommand(in)
		if c.name != want || ok != (want != "") {
			t.Errorf("%q -> %+v", in, c)
		}
	}
}

// TestChannelRunner 走真实的后台循环：连接、收消息、分发、发回；停用后断开。
func TestChannelRunner(t *testing.T) {
	x, employee := newChannelTest(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	_, client := employee("lisi")
	x.template(channelTemplateBody)
	x.link("U1", client)
	done := make(chan struct{}, 2)
	go func() { x.s.runChannels(ctx); done <- struct{}{} }()
	go func() { x.s.runChannelDispatch(ctx); done <- struct{}{} }()
	x.say("U1", "你好")
	wait := func(what string, ok func() bool) {
		t.Helper()
		for range 300 {
			if ok() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal(what)
	}
	sent := func(text string) func() bool {
		return func() bool {
			x.chat.mu.Lock()
			defer x.chat.mu.Unlock()
			return strings.Contains(texts(x.chat.sent), text)
		}
	}
	wait("no acknowledgement", sent("收到，正在处理"))
	x.m.final = "你好，李四"
	x.runNext()
	wait("no reply", sent("你好，李四"))
	ch, err := x.s.store.Channel(ctx, x.ch.ID)
	if err != nil || ch.Status != "connected" {
		t.Fatalf("%+v %v", ch, err)
	}
	if rec := x.admin("PUT", "/api/admin/channels/"+itoa64(x.ch.ID), `{"platform":"slack","name":"Slack","enabled":false}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"secret_set":true`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	cancel()
	<-done
	<-done
}

// 检查权限时数据库出错：不能当成「不允许」作废，也不能执行。
func TestDeferredWriteWaitsOutDatabaseErrors(t *testing.T) {
	x, employee := newChannelTest(t, true)
	ctx := context.Background()
	_, client := employee("lisi")
	x.template(channelTemplateBody)
	x.link("U1", client)
	x.say("U1", "建单")
	x.flush()
	x.m.run = func(cmd runtime.Command) error {
		x.mcp(cmd.Env["DSH_EE_RUNTIME_TOKEN"], "tools/call", `{"name":"erp__create_order","arguments":{"body":{"item":"轴承"}}}`)
		return nil
	}
	x.runNext()
	card := int64(0)
	for _, s := range x.flush() {
		if s.m.Approval != nil {
			card = s.m.Approval.ConfirmID
		}
	}
	x.say("U1", "", func(e *channel.Event) { e.Action = &channel.Action{ConfirmID: card, Approve: true} })
	c, err := x.s.store.GetWriteConfirmation(ctx, card)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string) {
		if _, err := x.s.store.DB().ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`RENAME TABLE connection_tools TO connection_tools_gone`)
	x.s.executeDeferred(ctx, c)
	exec(`RENAME TABLE connection_tools_gone TO connection_tools`)
	if now, err := x.s.store.GetWriteConfirmation(ctx, card); err != nil || now.Status != store.ConfirmApproved || len(x.orders) != 0 {
		t.Fatalf("%+v %v", now, err)
	}
	x.s.executeDeferred(ctx, c)
	if len(x.orders) != 1 {
		t.Fatal("approved write was lost")
	}
}
