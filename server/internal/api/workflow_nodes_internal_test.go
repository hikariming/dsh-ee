package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

func (f *workflowFixture) run(s *Server, spec string) int64 {
	f.t.Helper()
	if _, err := workflow.Parse([]byte(spec)); err != nil {
		f.t.Fatal(err)
	}
	r, err := f.st.CreateWorkflowRun(context.Background(), store.WorkflowRun{OwnerID: f.employee.ID, Spec: json.RawMessage(spec), Inputs: json.RawMessage(`{"q":"我要退款"}`)})
	if err != nil {
		f.t.Fatal(err)
	}
	return r.ID
}

func TestWorkflowServiceNodes(t *testing.T) {
	f := newWorkflowFixture(t)
	t.Parallel()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		status := http.StatusOK
		if r.URL.Path == "/missing" {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"got": r.Method + " " + r.URL.RawQuery + " " + r.Header.Get("X-Key") + " " + string(body)})
	}))
	defer target.Close()
	base := &store.KBase{Slug: "policy", Title: "制度", Scope: store.Scope{All: true}}
	if err := f.st.CreateKBase(ctx, base, f.employee.ID); err != nil {
		t.Fatal(err)
	}
	hidden := &store.KBase{Slug: "hidden", Title: "保密", Scope: store.Scope{}}
	if err := f.st.CreateKBase(ctx, hidden, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.st.CreateKDoc(ctx, &store.KDoc{BaseID: base.ID, Title: "退款制度", SourceName: "a.md"}, "# 退款\n\n退款要在七天内申请。\n", "", f.employee.ID); err != nil {
		t.Fatal(err)
	}
	s := f.server(func(string) {})
	s.opts.WorkflowHTTPHosts = []string{strings.TrimPrefix(target.URL, "http://")}
	go fastWorkflowEngine(s).Work(ctx)

	id := f.run(s, `{"version":1,"nodes":[{"id":"start","type":"start"},
		{"id":"kind","type":"classify","config":{"model":"chat","query":"{{start.q}}","classes":[{"id":"refund","name":"退款"},{"id":"other","name":"其他"}]}},
		{"id":"ext","type":"extract","config":{"model":"chat","query":"{{start.q}}","parameters":[{"name":"city","type":"string","required":true},{"name":"days","type":"number"},{"name":"note","type":"string"}]}},
		{"id":"kb","type":"knowledge","config":{"query":"退款","kb_ids":[`+strconv.FormatInt(base.ID, 10)+`]}},
		{"id":"py","type":"code","config":{"source":"return {text: inputs.city.repeat(2), n: inputs.days + 1}","inputs":{"city":"{{ext.city}}","days":"{{ext.days}}"}}},
		{"id":"post","type":"http","config":{"method":"POST","url":"`+target.URL+`/x","query":{"a":"1&b=2"},"headers":{"X-Key":"k"},"body":{"n":"{{py.n}}"}}},
		{"id":"other","type":"template","config":{"template":"不该走到"}},
		{"id":"end","type":"end","config":{"outputs":{"kind":"{{kind.class_name}}","kb":"{{kb.text}}","py":"{{py.text}}","note":"{{ext.note}}","post":"{{post.json.got}}","other":"{{other.text}}"}}}],
		"edges":[{"from":"start","to":"kind"},{"from":"kind","to":"ext","when":"refund"},{"from":"kind","to":"other","when":"other"},{"from":"ext","to":"kb"},{"from":"kb","to":"py"},
		{"from":"py","to":"post"},{"from":"post","to":"end"},{"from":"other","to":"end"}]}`)
	var out map[string]any
	if err := json.Unmarshal(f.wait(id, store.WorkflowSucceeded).Outputs, &out); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{"kind": "退款", "py": "杭州杭州", "note": nil, "other": nil, "post": `POST a=1%26b%3D2 k {"n":4}`} {
		if out[k] != want {
			t.Errorf("%s = %v，期望 %v", k, out[k], want)
		}
	}
	if text, _ := out["kb"].(string); !strings.Contains(text, "七天内申请") {
		t.Errorf("知识库内容 = %q", text)
	}

	single := func(node string) string {
		return `{"version":1,"nodes":[{"id":"start","type":"start"},` + node + `,{"id":"end","type":"end"}],"edges":[{"from":"start","to":"a"},{"from":"a","to":"end"}]}`
	}
	for name, tc := range map[string][2]string{
		"没有权限的知识库":  {`{"id":"a","type":"knowledge","config":{"query":"x","kb_ids":[` + strconv.FormatInt(hidden.ID, 10) + `]}}`, "没有权限"},
		"HTTP 404":  {`{"id":"a","type":"http","retry":3,"config":{"method":"GET","url":"` + target.URL + `/missing"}}`, "HTTP 404"},
		"本机其他端口":    {`{"id":"a","type":"http","retry":3,"config":{"method":"GET","url":"http://127.0.0.1:1/"}}`, "不允许访问内网"},
		"localhost": {`{"id":"a","type":"http","config":{"method":"GET","url":"http://localhost:1/"}}`, "不允许访问内网"},
		"元数据":       {`{"id":"a","type":"http","config":{"method":"GET","url":"http://169.254.169.254/latest"}}`, "不允许访问内网"},
		"映射地址":      {`{"id":"a","type":"http","config":{"method":"GET","url":"http://[::ffff:10.0.0.1]/"}}`, "不允许访问内网"},
	} {
		run := f.wait(f.run(s, single(tc[0])), store.WorkflowFailed)
		nodes, _ := f.st.WorkflowNodes(ctx, run.ID)
		if !strings.Contains(run.Error, tc[1]) || nodes[0].Attempt != 1 {
			t.Errorf("%s：%s（%d 次）", name, run.Error, nodes[0].Attempt)
		}
	}
}

func TestWorkflowDialControl(t *testing.T) {
	for addr, ok := range map[string]bool{
		"1.1.1.1:443": true, "[2606:4700::1111]:443": true,
		"127.0.0.1:80": false, "[::1]:80": false, "[::127.0.0.1]:80": false, "[::ffff:127.0.0.1]:80": false, "0.0.0.0:80": false, "0.0.0.1:80": false, "[::]:80": false,
		"10.1.2.3:80": false, "172.16.0.1:80": false, "192.168.1.1:80": false, "100.64.0.1:80": false, "[fd00::1]:80": false, "[fe80::1]:80": false,
		"169.254.169.254:80": false, "100.100.100.200:80": false, "[64:ff9b::a00:1]:80": false, "224.0.0.1:80": false,
	} {
		if err := workflowDialControl("tcp", addr, nil); (err == nil) != ok {
			t.Errorf("%s：%v", addr, err)
		}
	}
}

// 模型把输出上限全用在思考上：节点失败并说明原因，不能把空回答当成功。
func TestWorkflowEmptyAnswer(t *testing.T) {
	f := newWorkflowFixture(t)
	s := f.server(func(string) {})
	f.engine(s)
	id := f.run(s, `{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"a","type":"llm","config":{"model":"chat","prompt":"想太久","max_tokens":10}},{"id":"end","type":"end","config":{"outputs":{"r":"{{a.text}}"}}}],"edges":[{"from":"start","to":"a"},{"from":"a","to":"end"}]}`)
	if r := f.wait(id, store.WorkflowFailed); !strings.Contains(r.Error, "输出上限") {
		t.Errorf("没有说明原因：%s", r.Error)
	}
}
