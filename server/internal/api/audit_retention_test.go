package api_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/api"
	"github.com/hikariming/dsh-ee/server/internal/secret"
)

func TestAuditRetentionSettings(t *testing.T) {
	st := openTestStore(t)
	if _, err := api.Bootstrap(context.Background(), st, "admin", adminPassword); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, _ := secret.NewBox(key)
	ts := httptest.NewServer(api.New(st, box, api.Options{DataDir: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler())
	defer ts.Close()

	admin := newClient(t, ts.URL)
	code, body := admin.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": adminPassword}, nil)
	expect(t, "管理员登录", code, 200, body)

	code, body = admin.do("GET", "/api/settings", nil, nil)
	expect(t, "读取设置", code, 200, body)
	var got struct {
		Audit struct {
			RetentionDays int `json:"retentionDays"`
		} `json:"audit"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("解析设置: %v", err)
	}
	if got.Audit.RetentionDays != 0 {
		t.Fatalf("默认保留天数 = %d，期望 0", got.Audit.RetentionDays)
	}

	for _, days := range []int{30, 3650} {
		code, body = admin.do("PUT", "/api/admin/settings", map[string]any{"audit": map[string]any{"retentionDays": days}}, nil)
		expect(t, "设置保留天数", code, 200, body)
		code, body = admin.do("GET", "/api/settings", nil, nil)
		expect(t, "读取保留天数", code, 200, body)
		_ = json.Unmarshal(body, &got)
		if got.Audit.RetentionDays != days {
			t.Fatalf("保留天数 = %d，期望 %d", got.Audit.RetentionDays, days)
		}
	}
	for _, days := range []int{1, 29, 3651, -1} {
		code, body = admin.do("PUT", "/api/admin/settings", map[string]any{"audit": map[string]any{"retentionDays": days}}, nil)
		expect(t, "非法保留天数", code, 400, body)
	}
	code, body = admin.do("PUT", "/api/admin/settings", map[string]any{"audit": map[string]any{"retentionDays": 0}}, nil)
	expect(t, "关闭保留期", code, 200, body)
}
