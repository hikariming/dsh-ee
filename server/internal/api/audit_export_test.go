package api_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/api"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

func rawDo(t *testing.T, c *client, method, path string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, c.base+path, nil)
	if err != nil {
		t.Fatalf("build %s: %v", path, err)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, body
}

func TestAuditExport(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	if _, err := api.Bootstrap(ctx, st, "admin", adminPassword); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, _ := secret.NewBox(key)
	ts := httptest.NewServer(api.New(st, box, api.Options{DataDir: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler())
	defer ts.Close()

	login := func(user, pw string) *client {
		c := newClient(t, ts.URL)
		code, body := c.do("POST", "/api/auth/login", map[string]string{"username": user, "password": pw}, nil)
		expect(t, "登录 "+user, code, 200, body)
		return c
	}
	admin := login("admin", adminPassword)

	base := time.Now().UTC().Truncate(time.Millisecond)
	for i, row := range []struct {
		target string
		detail string
		at     time.Time
	}{
		{"alpha", `{"note":"a,b"}`, base.Add(-3 * time.Hour)},
		{"=SUM(A1)", "", base.Add(-2 * time.Hour)},
		{"中文对象", `{"n":2}`, base.Add(-1 * time.Hour)},
	} {
		var detail any
		if row.detail != "" {
			detail = row.detail
		}
		if _, err := st.DB().ExecContext(ctx,
			`INSERT INTO audit_logs (actor_name, action, target, detail, ip, via, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			"tester", "test.audit", row.target, detail, "127.0.0.1", "web", row.at); err != nil {
			t.Fatalf("insert audit row %d: %v", i, err)
		}
	}

	code, header, body := rawDo(t, admin, "GET", "/api/admin/audit/export?action=test.audit&format=csv")
	expect(t, "导出 CSV", code, 200, body)
	if ct := header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("CSV Content-Type = %q", ct)
	}
	if cd := header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, ".csv") {
		t.Fatalf("CSV Content-Disposition = %q", cd)
	}
	if !bytes.HasPrefix(body, []byte("\xEF\xBB\xBF")) {
		t.Fatal("CSV 应带 UTF-8 BOM")
	}
	rows, err := csv.NewReader(bytes.NewReader(body[3:])).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	if len(rows) != 4 || strings.Join(rows[0][:3], ",") != "id,created_at,actor_id" {
		t.Fatalf("CSV 行数/表头不对：%d %#v", len(rows), rows[0])
	}
	if rows[1][7] != "alpha" || rows[2][7] != "'=SUM(A1)" || rows[3][7] != "中文对象" {
		t.Fatalf("CSV 数据/公式防护不对：%#v %#v %#v", rows[1][7], rows[2][7], rows[3][7])
	}
	if rows[1][12] != `{"note":"a,b"}` {
		t.Fatalf("CSV detail = %q", rows[1][12])
	}

	code, header, body = rawDo(t, admin, "GET", "/api/admin/audit/export?action=test.audit&format=jsonl")
	expect(t, "导出 JSONL", code, 200, body)
	if ct := header.Get("Content-Type"); !strings.HasPrefix(ct, "application/x-ndjson") {
		t.Fatalf("JSONL Content-Type = %q", ct)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) != 3 {
		t.Fatalf("JSONL 行数 = %d，期望 3", len(lines))
	}
	for i, line := range lines {
		var a store.AuditLog
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			t.Fatalf("parse JSONL line %d: %v", i, err)
		}
		if a.Action != "test.audit" {
			t.Fatalf("JSONL line %d action = %q", i, a.Action)
		}
	}
	if !strings.Contains(lines[0], `"target":"alpha"`) || !strings.Contains(lines[2], `"target":"中文对象"`) {
		t.Fatalf("JSONL 顺序/内容不对：%s", body)
	}

	var exportAudits int
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs WHERE action = 'audit.export'`).Scan(&exportAudits); err != nil {
		t.Fatal(err)
	}
	if exportAudits < 2 {
		t.Fatalf("导出动作审计只有 %d 条，期望至少 2 条", exportAudits)
	}
	var detail string
	if err := st.DB().QueryRowContext(ctx, `SELECT detail FROM audit_logs WHERE action = 'audit.export' ORDER BY id DESC LIMIT 1`).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, `"format":"jsonl"`) || !strings.Contains(detail, `"count":3`) {
		t.Fatalf("导出审计 detail = %q", detail)
	}

	code, _, body = rawDo(t, admin, "GET", "/api/admin/audit/export?format=bad")
	expect(t, "非法 format", code, 400, body)
	code, _, body = rawDo(t, admin, "GET", "/api/admin/audit/export?since=not-a-time")
	expect(t, "非法时间", code, 400, body)

	code, body = admin.do("POST", "/api/admin/users", map[string]any{"username": "auditor", "password": "auditor-password-1"}, nil)
	expect(t, "建普通员工", code, 201, body)
	viewer := login("auditor", "auditor-password-1")
	code, _, body = rawDo(t, viewer, "GET", "/api/admin/audit/export?format=csv")
	expect(t, "无审计权限不能导出", code, 403, body)
}
