package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPersistentCreationKeyFitsOpenSandboxLabel(t *testing.T) {
	label := regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,61}[A-Za-z0-9]$`)
	for _, token := range []string{"-" + strings.Repeat("A", 42), "_" + strings.Repeat("A", 42)} {
		if key := persistentCreationKey(token); !label.MatchString(key) {
			t.Errorf("creation key %q is not a valid label value", key)
		}
	}
}

// fakeLifecycle 模拟 OpenSandbox 生命周期 API 的暂停 / 恢复状态机：pause 和 resume 都是异步的，
// 先进入 Pausing / Resuming，下一次 GET 才落到 Paused / Running。
type fakeLifecycle struct {
	mu      sync.Mutex
	state   string
	created map[string]any
	calls   []string
}

func (f *fakeLifecycle) handler(t *testing.T, execd string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/sandboxes":
			if err := json.NewDecoder(r.Body).Decode(&f.created); err != nil {
				t.Error(err)
			}
			f.state = "Running"
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"id":"bot-box","status":{"state":"Pending"}}`)
		case "GET /v1/sandboxes/bot-box":
			if f.state == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			current := f.state
			switch f.state {
			case "Pausing":
				f.state = "Paused"
			case "Resuming":
				f.state = "Running"
			}
			metadata, _ := json.Marshal(f.created["metadata"])
			_, _ = fmt.Fprintf(w, `{"id":"bot-box","metadata":%s,"status":{"state":%q}}`, metadata, current)
		case "POST /v1/sandboxes/bot-box/pause":
			if f.state != "Running" {
				w.WriteHeader(http.StatusConflict)
				return
			}
			f.state = "Pausing"
			w.WriteHeader(http.StatusAccepted)
		case "POST /v1/sandboxes/bot-box/resume":
			if f.state != "Paused" {
				w.WriteHeader(http.StatusConflict)
				return
			}
			f.state = "Resuming"
			w.WriteHeader(http.StatusAccepted)
		case "GET /v1/sandboxes/bot-box/endpoints/44772":
			if f.state != "Running" {
				t.Errorf("endpoint requested while %s", f.state)
			}
			_, _ = fmt.Fprintf(w, `{"endpoint":"%s/sandbox"}`, strings.TrimPrefix(execd, "http://"))
		case "DELETE /v1/sandboxes/bot-box":
			f.state = ""
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func TestOpenSandboxHibernateAndWake(t *testing.T) {
	f := &fakeLifecycle{}
	// 和真实的 execd 一样：没有带对令牌一律 401。
	execd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env, _ := f.created["env"].(map[string]any)
		if token, _ := env[execdTokenEnv].(string); token == "" || r.Header.Get(execdTokenHeader) != token {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer execd.Close()
	server := httptest.NewServer(f.handler(t, execd.URL))
	defer server.Close()
	p, err := NewOpenSandbox(server.URL, "key")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	box, err := p.CreatePersistent(ctx, SandboxSpec{Image: "img", DiskQuotaBytes: 2 << 30,
		Volumes: []Volume{{Name: "vol-work", MountPath: "/work"}}})
	if err != nil {
		t.Fatal(err)
	}
	if box.ID() != "bot-box" {
		t.Fatalf("id = %q", box.ID())
	}
	if _, ok := f.created["timeout"]; ok {
		t.Fatal("a persistent sandbox must not carry an OpenSandbox TTL")
	}
	if env, _ := f.created["env"].(map[string]any); len(env) != 1 || env[execdTokenEnv] == "" {
		t.Fatalf("a persistent sandbox must only carry its own execd token: %v", f.created["env"])
	}
	if got := fmt.Sprint(f.created["volumes"]); got != "[map[mountPath:/work name:v0 pvc:map[claimName:vol-work]]]" {
		t.Fatalf("volumes = %s", got)
	}
	limits, ok := f.created["resourceLimits"].(map[string]any)
	if !ok || limits["disk"] != "2147483648" {
		t.Fatalf("provider must request the native disk quota in bytes: %v", limits)
	}
	if err := p.Hibernate(ctx, "bot-box"); err != nil {
		t.Fatal(err)
	}
	if f.state != "Paused" {
		t.Fatalf("state after hibernate = %s", f.state)
	}
	// 已经休眠时再休眠是空操作。
	if err := p.Hibernate(ctx, "bot-box"); err != nil {
		t.Fatal(err)
	}
	woke, err := p.Wake(ctx, "bot-box")
	if err != nil {
		t.Fatal(err)
	}
	if f.state != "Running" || woke.ID() != "bot-box" {
		t.Fatalf("state after wake = %s", f.state)
	}
	// 运行中的电脑直接连上，不发 resume。
	before := len(f.calls)
	if _, err := p.Wake(ctx, "bot-box"); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls[before:] {
		if strings.HasSuffix(c, "/resume") {
			t.Fatal("resume sent to a running sandbox")
		}
	}
	if err := p.Remove(ctx, "bot-box"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Wake(ctx, "bot-box"); !errors.Is(err, ErrSandboxGone) {
		t.Fatalf("wake after removal = %v, want ErrSandboxGone", err)
	}
	if err := p.Hibernate(ctx, "bot-box"); !errors.Is(err, ErrSandboxGone) {
		t.Fatalf("hibernate after removal = %v, want ErrSandboxGone", err)
	}
	if err := p.Remove(ctx, "bot-box"); err != nil {
		t.Fatalf("removing a missing sandbox: %v", err)
	}
}

func TestOpenSandboxWakeTerminated(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"id":"bot-box","status":{"state":"Terminated"}}`)
	}))
	defer server.Close()
	p, _ := NewOpenSandbox(server.URL, "key")
	if _, err := p.Wake(context.Background(), "bot-box"); !errors.Is(err, ErrSandboxGone) {
		t.Fatalf("wake terminated = %v", err)
	}
}

// 与 OpenSandbox 1.3.2 一致：没有 PUT；PATCH 收规则数组，DELETE 收目标数组。
func TestOpenSandboxReplaceAllowedHosts(t *testing.T) {
	type rule struct {
		Action string `json:"action"`
		Target string `json:"target"`
	}
	rules := []rule{{"allow", "old.example"}}
	ignoreDelete := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/networkpolicy") {
			_, _ = io.WriteString(w, `{"id":"box","metadata":{"dsh-ee-execd-access":"tok"},"status":{"state":"Running"}}`)
			return
		}
		if r.Header.Get(execdTokenHeader) != "tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"policy": map[string]any{"defaultAction": "deny", "egress": rules}})
		case http.MethodPatch:
			var add []rule
			if err := json.NewDecoder(r.Body).Decode(&add); err != nil {
				t.Error(err)
			}
			rules = append(rules, add...)
		case http.MethodDelete:
			var targets []string
			if err := json.NewDecoder(r.Body).Decode(&targets); err != nil {
				t.Error(err)
			}
			if !ignoreDelete {
				rules = slices.DeleteFunc(rules, func(x rule) bool { return slices.Contains(targets, x.Target) })
			}
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	p, _ := NewOpenSandbox(server.URL, "key")
	if err := p.ReplaceAllowedHosts(context.Background(), "box", []string{"new.example"}); err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0].Target != "new.example" {
		t.Fatalf("rules = %v", rules)
	}
	// 旧地址没删掉时必须报错，不能带着旧放行继续跑。
	ignoreDelete = true
	if err := p.ReplaceAllowedHosts(context.Background(), "box", []string{"third.example"}); err == nil {
		t.Fatal("a policy that still allows the old host was accepted")
	}
}
