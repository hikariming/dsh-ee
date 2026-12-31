package api

import (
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

	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// TestWorkflowSite 走一遍申请、批准和访客使用，重点是访客之间、访客和所有者之间的隔离。
func TestWorkflowSite(t *testing.T) {
	f := newWorkflowFixture(t)
	s := f.server(func(string) {})
	f.engine(s)
	boss, err := f.st.GetUserByUsername(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	for _, r := range s.workflowSiteRoutes() {
		mux.Handle(r.pattern, r.h)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	alice, bob := strings.Repeat("a", 32), strings.Repeat("b", 32)
	visit := func(who, method, url string, body any) (int, string) {
		t.Helper()
		var rd io.Reader
		kind := "application/json"
		if b, ok := body.(*bytes.Buffer); ok {
			rd = b
			kind = "multipart/form-data; boundary=xx"
		} else if body != nil {
			raw, _ := json.Marshal(body)
			rd = bytes.NewReader(raw)
		}
		req, _ := http.NewRequest(method, url, rd)
		req.Header.Set("Content-Type", kind)
		req.Header.Set("X-Visitor", who)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	open := func(mode, draft string, limit int) (string, int64) {
		t.Helper()
		id, path := f.publish(s, f.employee, mode, draft)
		code, body := f.as(s, f.employee, "POST", path+"/site", map[string]any{"version": 1, "origins": []string{"https://www.example.com"}, "daily_limit": limit})
		site := parseBody[struct {
			Site store.WorkflowSite
			URL  string
		}](t, code, 200, body)
		base := srv.URL + "/api/public/workflow/" + site.Site.Token
		if code, _ := visit(alice, "GET", base, nil); code != 404 {
			t.Errorf("没批准就能打开：HTTP %d", code)
		}
		admin := fmt.Sprintf("/api/admin/workflow-sites/%d", id)
		ok := map[string]any{"pending_version": 1, "updated_at": site.Site.UpdatedAt, "approve": true}
		if code, _ := f.as(s, f.employee, "POST", admin, ok); code != 403 {
			t.Errorf("员工自己批准：HTTP %d", code)
		}
		code, body = f.as(s, boss, "POST", admin, ok)
		parseBody[any](t, code, 204, body)
		return base, id
	}

	base, _ := open("chat", chatSpec, 3)
	code, body := visit(alice, "GET", base, nil)
	if code != 200 || strings.Contains(body, `"model"`) || !strings.Contains(body, "怎么报销") {
		t.Errorf("页面信息：HTTP %d %s", code, body)
	}
	if code, _ := visit("短", "POST", base+"/chat", map[string]any{"query": "x"}); code != 400 {
		t.Errorf("无效的访客标识：HTTP %d", code)
	}
	code, body = visit(alice, "POST", base+"/chat", map[string]any{"query": "一"})
	sent := parseBody[struct {
		Conversation struct{ ID string }
		Message      struct {
			ID    string
			RunID int64 `json:"run_id"`
		}
	}](t, code, 202, body)
	f.wait(sent.Message.RunID, store.WorkflowSucceeded)
	code, body = visit(alice, "GET", fmt.Sprintf("%s/runs/%d/events", base, sent.Message.RunID), nil)
	if code != 200 || !strings.Contains(body, "event: done") || strings.Contains(body, "event: node") {
		t.Errorf("实时回答：HTTP %d %s", code, body)
	}
	for _, url := range []string{fmt.Sprintf("/runs/%d/events", sent.Message.RunID), "/conversations/" + sent.Conversation.ID, "/conversations/" + sent.Conversation.ID + "/messages/" + sent.Message.ID + "/suggested"} {
		if code, _ := visit(bob, "GET", base+url, nil); code != 404 {
			t.Errorf("别的访客能看 %s：HTTP %d", url, code)
		}
	}
	// 所有者自己的运行也不能被访客看到
	own := f.submit()
	if code, _ := visit(alice, "GET", fmt.Sprintf("%s/runs/%d/events", base, own), nil); code != 404 {
		t.Errorf("访客能看所有者的运行：HTTP %d", code)
	}
	for _, want := range []int{202, 202, 429} { // 每日上限是 3
		code, body = visit(bob, "POST", base+"/chat", map[string]any{"query": "二"})
		if code != want {
			t.Errorf("每日上限：HTTP %d，应为 %d：%s", code, want, body)
		}
	}

	// 文件只能用随机标识，报错不泄露细节。
	base, id := open("workflow", `{"version":1,"nodes":[{"id":"start","type":"start","config":{"fields":[{"name":"f","type":"file"},{"name":"bad","type":"text"},{"name":"raw","type":"json"}]}},
		{"id":"code","type":"code","config":{"language":"javascript","source":"if (inputs.bad) throw new Error('内部地址 10.0.0.1'); return {ok: 1}","inputs":{"bad":"{{start.bad}}"}}},
		{"id":"end","type":"end","config":{"outputs":{"file":"{{start.f}}","raw":"{{start.raw}}"}}}],"edges":[{"from":"start","to":"code"},{"from":"code","to":"end"}]}`, 100)
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	_ = mw.SetBoundary("xx")
	part, _ := mw.CreateFormFile("file", "说明.txt")
	_, _ = part.Write([]byte("内容"))
	_ = mw.Close()
	code, body = visit(alice, "POST", base+"/files", &form)
	file := parseBody[struct{ Key string }](t, code, 201, body)
	if code, body := visit(alice, "POST", base+"/run", map[string]any{"inputs": map[string]any{"f": map[string]any{"key": file.Key}, "raw": map[string]any{"x": []any{map[string]any{"file_id": 1}}}}}); code != 400 {
		t.Errorf("JSON 字段里夹带文件编号：HTTP %d %s", code, body)
	}
	if strings.Contains(body, "file_id") {
		t.Errorf("泄露内部编号：%s", body)
	}
	secret, err := s.saveWorkflowFile(context.Background(), f.employee.ID, "工资.txt", strings.NewReader("机密"))
	if err != nil {
		t.Fatal(err)
	}
	if code, body = visit(alice, "POST", base+"/run", map[string]any{"inputs": map[string]any{"f": workflowFileRef(secret)}}); code != 400 {
		t.Errorf("用内部编号读所有者的文件：HTTP %d %s", code, body)
	}
	run := func(inputs map[string]any, status string) string {
		t.Helper()
		code, body := visit(alice, "POST", base+"/run", map[string]any{"inputs": inputs})
		id := parseBody[struct{ ID int64 }](t, code, 202, body).ID
		f.wait(id, status)
		_, body = visit(alice, "GET", fmt.Sprintf("%s/runs/%d/events", base, id), nil)
		return body
	}
	if out := run(map[string]any{"f": map[string]any{"key": file.Key}}, store.WorkflowSucceeded); !strings.Contains(out, file.Key) || strings.Contains(out, "file_id") {
		t.Errorf("结果里的文件：%s", out)
	}
	if code, body = visit(alice, "GET", base+"/files/"+file.Key, nil); code != 200 || body != "内容" {
		t.Errorf("下载：HTTP %d %s", code, body)
	}
	if out := run(map[string]any{"bad": "1"}, store.WorkflowFailed); strings.Contains(out, "10.0.0.1") || !strings.Contains(out, siteFailed) {
		t.Errorf("报错泄露了细节：%s", out)
	}
	// 只有批准过的网站能嵌入这一个页面
	token := base[strings.LastIndex(base, "/")+1:]
	if got := s.siteAncestors(httptest.NewRequest("GET", "/w/"+token, nil)); len(got) != 1 || got[0] != "https://www.example.com" {
		t.Errorf("允许嵌入的网站：%v", got)
	}
	if got := s.siteAncestors(httptest.NewRequest("GET", "/workflows", nil)); got != nil {
		t.Errorf("其他页面也被放开：%v", got)
	}
	if code, _ = f.as(s, f.employee, "DELETE", fmt.Sprintf("/api/workflows/%d/site", id), nil); code != 204 {
		t.Errorf("关闭：HTTP %d", code)
	}
	if code, _ = visit(alice, "GET", base, nil); code != 404 {
		t.Errorf("关闭后还能打开：HTTP %d", code)
	}
	// 子流程以后还会变，不能绕过批准
	_, path := f.publish(s, f.employee, "workflow", fmt.Sprintf(`{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"sub","type":"workflow","config":{"workflow_id":%d}},{"id":"end","type":"end","config":{"outputs":{}}}],"edges":[{"from":"start","to":"sub"},{"from":"sub","to":"end"}]}`, id))
	if code, body = f.as(s, f.employee, "POST", path+"/site", map[string]any{"version": 1}); code != 400 || !strings.Contains(body, "合并") {
		t.Errorf("带子流程的公开页：HTTP %d %s", code, body)
	}
}

// TestWorkflowFollowUps：回答不合格时重答一次，最多三条，存下来以后不再问模型。
func TestWorkflowFollowUps(t *testing.T) {
	f := newWorkflowFixture(t)
	asked := 0
	f.onAsk = func(b []byte) string {
		if !bytes.Contains(b, []byte("猜用户接下来最可能问")) {
			return ""
		}
		if asked++; asked <= 2 { // 每次调用会问两遍这个函数；第一次回答不合格，要它重答
			return "好的"
		}
		return `{"questions":["能报多少","要什么票据","多久到账","第四个"]}`
	}
	s := f.server(func(string) {})
	f.engine(s)
	_, path := f.publish(s, f.employee, "chat", strings.Replace(chatSpec, `"opening":"你好"`, `"opening":"你好","follow_up":{"model":"chat"}`, 1))
	code, body := f.as(s, f.employee, "POST", path+"/chat", map[string]any{"query": "怎么报销"})
	m := parseBody[struct {
		Conversation store.WorkflowConversation
		Message      store.WorkflowMessage
	}](t, code, 202, body)
	f.wait(m.Message.RunID, store.WorkflowSucceeded)
	url := path + "/conversations/" + m.Conversation.PublicID + "/messages/" + m.Message.PublicID + "/suggested"
	for range 2 {
		code, body = f.as(s, f.employee, "GET", url, nil)
		if got := parseBody[struct{ Questions []string }](t, code, 200, body).Questions; strings.Join(got, "|") != "能报多少|要什么票据|多久到账" {
			t.Fatalf("追问 = %v", got)
		}
	}
	if asked != 4 {
		t.Errorf("第二次查看又问了模型：%d", asked)
	}
}

// TestWorkflowHTTPFiles 用真实的请求检查上传表单、以文件作请求体和把响应存成文件。
func TestWorkflowHTTPFiles(t *testing.T) {
	f := newWorkflowFixture(t)
	var got []string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/raw" {
			b, _ := io.ReadAll(r.Body)
			got = append(got, "raw:"+string(b))
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte{0x89, 'P', 'N', 'G', 0xff})
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			got = append(got, err.Error())
			return
		}
		fh := r.MultipartForm.File["doc"][0]
		file, _ := fh.Open()
		b, _ := io.ReadAll(file)
		got = append(got, "form:"+r.FormValue("kind")+":"+fh.Filename+":"+string(b))
	}))
	defer target.Close()
	s := f.server(func(string) {})
	s.opts.WorkflowHTTPHosts = []string{"127.0.0.1"}
	f.engine(s)
	s.workflowEngine.Load().Executors["http"] = workflowHTTP{s, target.Client()}
	file, err := s.saveWorkflowFile(context.Background(), f.employee.ID, "说明.txt", strings.NewReader("内容"))
	if err != nil {
		t.Fatal(err)
	}
	spec := strings.ReplaceAll(`{"version":1,"nodes":[{"id":"start","type":"start"},
		{"id":"form","type":"http","config":{"method":"POST","url":"URL/form","multipart":[{"name":"kind","value":"合同"},{"name":"doc","file":"{{start.f}}"}]}},
		{"id":"raw","type":"http","config":{"method":"POST","url":"URL/raw","body_file":"{{start.f}}"}},
		{"id":"end","type":"end","config":{"outputs":{"file":"{{raw.files}}"}}}],"edges":[{"from":"start","to":"form"},{"from":"form","to":"raw"},{"from":"raw","to":"end"}]}`, "URL", target.URL)
	inputs, _ := json.Marshal(map[string]any{"f": workflowFileRef(file)})
	r, err := f.st.CreateWorkflowRun(context.Background(), store.WorkflowRun{OwnerID: f.employee.ID, Spec: json.RawMessage(spec), Inputs: inputs})
	if err != nil {
		t.Fatal(err)
	}
	run := f.wait(r.ID, store.WorkflowSucceeded)
	if strings.Join(got, "|") != "form:合同:说明.txt:内容|raw:内容" {
		t.Errorf("对方收到 %q", got)
	}
	var out struct{ File any }
	if err := workflow.Decode(run.Outputs, &out); err != nil {
		t.Fatal(err)
	}
	ids, err := workflow.Files(out.File)
	if err != nil || len(ids) != 1 {
		t.Fatalf("响应没有存成文件：%s（%v）", run.Outputs, err)
	}
	// 别人的文件不能拿来发送
	other := f.member("file-other")
	r, err = f.st.CreateWorkflowRun(context.Background(), store.WorkflowRun{OwnerID: other.ID, Spec: json.RawMessage(spec), Inputs: inputs})
	if err != nil {
		t.Fatal(err)
	}
	f.employee = other
	f.wait(r.ID, store.WorkflowFailed)
	if len(got) != 2 {
		t.Errorf("别人的文件被发出去了：%q", got)
	}
}
