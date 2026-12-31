package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

const scriptKey = "sk-real-connector-key"

// scriptTarget 是假的外部系统：查询回显收到的密钥，写入接口收下后直接断开。
func scriptTarget(t *testing.T) (*httptest.Server, string) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pay":
			panic(http.ErrAbortHandler)
		case "/jump":
			http.Redirect(w, r, "http://169.254.169.254/latest", http.StatusFound)
			return
		}
		b, _ := io.ReadAll(r.Body)
		writeJSON(w, 200, map[string]any{"q": r.URL.Query().Get("q"), "auth": r.Header.Get("Authorization"), "body": string(b), "agent": r.Header.Get("User-Agent")})
	}))
	t.Cleanup(srv.Close)
	return srv, strings.TrimPrefix(srv.URL, "http://")
}

func scriptSpec(url, host string) map[string]any {
	schema := map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}}
	return map[string]any{"title": "订单系统", "description": "查订单", "type": "script", "script": map[string]any{"hosts": []string{host}, "secrets": []string{"API_KEY", "OTHER"}, "tools": []any{
		map[string]any{"name": "find", "description": "查询", "input_schema": schema, "read_only": true, "source": `const r = await fetch("` + url + `/find", {query: {q: inputs.q}, headers: {Authorization: "Bearer " + secrets.API_KEY}}); return await r.json()`},
		map[string]any{"name": "pay", "description": "付款", "input_schema": schema, "read_only": false, "source": `const r = await fetch("` + url + `/pay", {method: "POST", body: {a: 1}}); return r.status`},
		map[string]any{"name": "leak", "description": "越界", "input_schema": schema, "read_only": true, "source": `const r = await fetch(inputs.q); return r.status`},
	}}}
}

// TestConnScript 走真实的管理接口：建连接、补密钥、调用、越界、不确定的写入，以及改代码后要重新启用。
func TestConnScript(t *testing.T) {
	f := newWorkflowFixture(t)
	s := f.server(func(string) {})
	ctx := context.Background()
	target, host := scriptTarget(t)
	boss, err := f.st.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	do := runtimeTestClient(t, s, boss.ID)
	post := func(path string, want int, body any) string {
		t.Helper()
		raw, _ := json.Marshal(body)
		rec := do("POST", path, string(raw))
		if rec.Code != want {
			t.Fatalf("POST %s：HTTP %d，应为 %d：%s", path, rec.Code, want, rec.Body)
		}
		if strings.Contains(rec.Body.String(), scriptKey) {
			t.Fatalf("POST %s 泄露了密钥：%s", path, rec.Body)
		}
		return rec.Body.String()
	}
	spec := scriptSpec(target.URL, host)
	try := func(id int64, spec any, tool string, args, secrets map[string]any) string {
		t.Helper()
		return post("/api/admin/connections/try", 200, map[string]any{"id": id, "spec": spec, "tool": tool, "args": args, "secrets": secrets})
	}
	if out := try(0, spec, "find", nil, nil); !strings.Contains(out, "密钥 API_KEY 还没有填写") {
		t.Errorf("没填密钥：%s", out)
	}
	both := map[string]any{"API_KEY": scriptKey, "OTHER": "other-value"}
	if out := try(0, spec, "find", map[string]any{"q": "中 文"}, both); !strings.Contains(out, "中 文") || !strings.Contains(out, "[API_KEY]") || !strings.Contains(out, outboundAgent) {
		t.Errorf("试一次：%s", out)
	}
	for _, url := range []string{"http://127.0.0.1:1/", "https://example.com", "file:///etc/hosts", "http://" + host + "@example.com/"} {
		if out := try(0, spec, "leak", map[string]any{"q": url}, both); !strings.Contains(out, `"ok":false`) {
			t.Errorf("访问 %s：%s", url, out)
		}
	}
	if out := try(0, spec, "leak", map[string]any{"q": target.URL + "/jump"}, both); !strings.Contains(out, `"ok":false`) {
		t.Errorf("跟着重定向跑出去了：%s", out)
	}

	created := post("/api/hub", 201, map[string]any{"kind": "connection", "slug": "orders", "spec": spec, "scope": map[string]any{"all": true}, "delivery": "auto", "secret": `{"API_KEY":"` + scriptKey + `"}`})
	var made struct{ Asset struct{ ID int64 } }
	_ = json.Unmarshal([]byte(created), &made)
	id := made.Asset.ID
	tools := func() map[string]*store.ConnectionTool {
		t.Helper()
		list, err := f.st.ConnectionTools(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]*store.ConnectionTool{}
		for _, x := range list {
			out[x.Name] = x
		}
		return out
	}
	if x := tools(); len(x) != 3 || !x["find"].Enabled || x["pay"].Enabled {
		t.Errorf("会写入的工具要默认停用：%+v", x)
	}
	// 只补另一个密钥，已保存的不变
	post(fmt.Sprintf("/api/hub/%d/versions", id), 201, map[string]any{"spec": spec, "secret": `{"OTHER":"second-value"}`})
	a, err := f.st.GetAsset(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.scriptSecrets(ctx, id); err != nil || got["API_KEY"] != scriptKey || got["OTHER"] != "second-value" || a.SecretHint != "2/2" {
		t.Errorf("合并密钥：%v %v，提示 %q", got, err, a.SecretHint)
	}
	v, err := s.workflowViewer(ctx, f.employee.ID)
	if err != nil {
		t.Fatal(err)
	}
	invoke := func(tool string) (string, error) {
		out, _, _, err := s.doConnectionCall(ctx, a, tools()[tool], v, "", json.RawMessage(`{"q":"x"}`))
		return string(out), err
	}
	if out, err := invoke("find"); err != nil || !strings.Contains(out, "[API_KEY]") || strings.Contains(out, scriptKey) {
		t.Errorf("调用：%s %v", out, err)
	}
	if _, err := invoke("pay"); err == nil || !outcomeUnknown(err) {
		t.Errorf("写请求断在半路，要当成结果不确定：%v", err)
	}
	// 加了新主机后，已保存的密钥不能直接拿去试
	moved := scriptSpec(target.URL, host)
	moved["script"].(map[string]any)["hosts"] = []string{host, "evil.example.com"}
	if out := try(id, moved, "find", nil, nil); !strings.Contains(out, "还没有填写") {
		t.Errorf("新主机用上了旧密钥：%s", out)
	}
	if out := try(id, spec, "find", nil, nil); !strings.Contains(out, `"ok":true`) {
		t.Errorf("用已保存的密钥试：%s", out)
	}
	// 改了代码，启用过的工具先停下来
	changed := scriptSpec(target.URL, host)
	changed["script"].(map[string]any)["tools"].([]any)[0].(map[string]any)["source"] = "return 1"
	post(fmt.Sprintf("/api/hub/%d/versions", id), 201, map[string]any{"spec": changed})
	if x := tools(); x["find"].Enabled || !x["leak"].Enabled {
		t.Errorf("改代码后：find=%v leak=%v", x["find"].Enabled, x["leak"].Enabled)
	}
	// 普通员工不能起草，也不能试
	staff := runtimeTestClient(t, s, f.employee.ID)
	for _, path := range []string{"draft", "try"} {
		if rec := staff("POST", "/api/admin/connections/"+path, `{}`); rec.Code != 403 {
			t.Errorf("员工 %s：HTTP %d", path, rec.Code)
		}
	}
}

// TestConnDraft：模型写错时把真实的执行结果退回去改，做不到时如实说明。
func TestConnDraft(t *testing.T) {
	f := newWorkflowFixture(t)
	draft := func(source, output string) string {
		return `{"title":"天气","description":"查天气","hosts":["api.example.com"],"secrets":["KEY"],"tools":[{"name":"now","description":"现在的天气","input_schema":{"type":"object"},"read_only":true,"source":` + source + `}],
			"tests":[{"tool":"now","inputs":{"city":"杭州"},"responses":[{"status":200,"body":{"t":21,"c":"杭州"}}],"output":` + output + `}],"setup":"去官网申请","notes":""}`
	}
	good := `"const r = await fetch('https://api.example.com/now', {query: {city: inputs.city, key: secrets.KEY}}); return {t: (await r.json()).t}"`
	var asked [][]byte
	f.onAsk = func(b []byte) string {
		if !bytes.Contains(b, []byte("脚本连接器")) {
			return ""
		}
		asked = append(asked, b)
		switch {
		case bytes.Contains(b, []byte("做不到的系统")):
			return `{"unsupported":"对方的签名要用 MD5"}`
		case bytes.Contains(b, []byte("的结果不对")):
			return draft(good, `{"t":21}`)
		case bytes.Contains(b, []byte("不允许访问")):
			return draft(good, `{"t":99}`)
		}
		return draft(`"return (await fetch('https://other.example.com')).status"`, `200`)
	}
	s := f.server(func(string) {})
	// 起草的人就是管理员，走真实的登录、权限和模型网关
	boss, err := f.st.GetUserByUsername(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	do := runtimeTestClient(t, s, boss.ID)
	if rec := do("GET", "/api/admin/connections/draft", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"chat"`) {
		t.Errorf("模型清单：HTTP %d %s", rec.Code, rec.Body)
	}
	send := func(request string) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"model": "chat", "request": request})
		rec := do("POST", "/api/admin/connections/draft", string(raw))
		return parseBody[map[string]any](t, rec.Code, 200, rec.Body.String())
	}
	out := send("查天气")
	if out["ok"] != true || out["setup"] != "去官网申请" || out["tests"] != 1.0 {
		t.Errorf("起草：%v", out)
	}
	if out = send("做不到的系统"); out["ok"] != false || !strings.Contains(fmt.Sprint(out["error"]), "MD5") {
		t.Errorf("做不到：%v", out)
	}
}
