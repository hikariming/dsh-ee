package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

func TestAuditWebhookForwarding(t *testing.T) {
	st := openAuthenticateTestStore(t)
	ctx := context.Background()
	var mu sync.Mutex
	var bodies [][]byte
	var signatures []string
	fail := atomic.Bool{}
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, body)
		signatures = append(signatures, r.Header.Get("X-DshEE-Signature"))
		mu.Unlock()
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer webhook.Close()

	const secret = "audit-webhook-secret"
	s := New(st, nil, Options{DataDir: t.TempDir(), AuditWebhookURL: webhook.URL, AuditWebhookSecret: secret},
		slog.New(slog.NewTextHandler(io.Discard, nil)))

	// 首次启用且未打开 backfill：先记录当前最大 id，历史日志不补发。
	if err := st.InsertAudit(ctx, &store.AuditLog{Action: "test.old", Target: "old"}); err != nil {
		t.Fatal(err)
	}
	if err := s.forwardAuditWebhook(ctx); err != nil {
		t.Fatal(err)
	}
	if got := len(bodies); got != 0 {
		t.Fatalf("默认不应补发历史日志，收到 %d 个请求", got)
	}

	if err := st.InsertAudit(ctx, &store.AuditLog{Action: "test.one", Target: "one", Detail: map[string]any{"n": 1}}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertAudit(ctx, &store.AuditLog{Action: "test.two", Target: "two"}); err != nil {
		t.Fatal(err)
	}
	if err := s.forwardAuditWebhook(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(bodies) != 1 {
		t.Fatalf("新日志应合并成一批投递，得到一个 %d 个请求", len(bodies))
	}
	body := bodies[0]
	sig := signatures[0]
	mu.Unlock()

	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if sig != wantSig {
		t.Fatalf("HMAC 签名不对：got %q want %q", sig, wantSig)
	}
	var payload auditWebhookPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Type != "dsh-ee.audit.batch" || payload.Version != 1 || len(payload.Events) != 2 {
		t.Fatalf("webhook 批次格式不对：%+v", payload)
	}
	if payload.Events[0].Action != "test.one" || payload.Events[1].Action != "test.two" || payload.Events[0].Detail["n"].(float64) != 1 {
		t.Fatalf("事件内容不对：%+v", payload.Events)
	}
	cursor, exists, err := st.AuditForwardCursor(ctx, auditWebhookState)
	if err != nil || !exists || cursor != payload.Events[1].ID {
		t.Fatalf("游标应推进到 %d，exists=%v err=%v", payload.Events[1].ID, exists, err)
	}

	// 没有新日志时不重复投递。
	if err := s.forwardAuditWebhook(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(bodies) != 1 {
		t.Fatalf("没有新日志时不应再次投递，收到 %d 个请求", len(bodies))
	}
	mu.Unlock()

	// 投递失败不推进游标；恢复后重试同一批。
	fail.Store(true)
	if err := st.InsertAudit(ctx, &store.AuditLog{Action: "test.three", Target: "three"}); err != nil {
		t.Fatal(err)
	}
	if err := s.forwardAuditWebhook(ctx); err == nil {
		t.Fatal("webhook 返回 500 时应投递失败")
	}
	cursor, _, err = st.AuditForwardCursor(ctx, auditWebhookState)
	if err != nil || cursor != payload.Events[1].ID {
		t.Fatalf("失败后游标不应推进，得到 %d err=%v", cursor, err)
	}
	fail.Store(false)
	if err := s.forwardAuditWebhook(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(bodies) != 3 {
		t.Fatalf("恢复后应重试失败批次，累计请求 %d", len(bodies))
	}
	var retry auditWebhookPayload
	if err := json.Unmarshal(bodies[2], &retry); err != nil {
		t.Fatal(err)
	}
	if len(retry.Events) != 1 || retry.Events[0].Action != "test.three" {
		t.Fatalf("恢复后投递的事件不对：%+v", retry.Events)
	}
	mu.Unlock()

	// 清空游标并启用 backfill：从现有最早一条开始补发。
	if _, err := st.DB().ExecContext(ctx, "DELETE FROM audit_forward_state WHERE name = ?", auditWebhookState); err != nil {
		t.Fatal(err)
	}
	backfill := New(st, nil, Options{DataDir: t.TempDir(), AuditWebhookURL: webhook.URL, AuditWebhookSecret: secret, AuditWebhookBackfill: true},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := backfill.forwardAuditWebhook(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 4 {
		t.Fatalf("backfill 应补发全部日志，累计请求 %d", len(bodies))
	}
	var all auditWebhookPayload
	if err := json.Unmarshal(bodies[3], &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Events) < 4 || all.Events[0].Action != "test.old" {
		t.Fatalf("backfill 应从最早日志开始：%+v", all.Events)
	}
}
