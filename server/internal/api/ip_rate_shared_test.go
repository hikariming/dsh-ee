package api_test

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/api"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

func newSharedIPRateServer(t *testing.T, st *store.Store, box *secret.Box) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(api.New(st, box, api.Options{DataDir: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler())
	t.Cleanup(ts.Close)
	return ts
}

// 两个实例连同一个库时，设备码发起按 IP 的额度是合计的。
func TestDeviceCodeIPRateLimitSharedAcrossInstances(t *testing.T) {
	st := openTestStore(t)
	if _, err := api.Bootstrap(context.Background(), st, "admin", "admin-password-123"); err != nil {
		t.Fatal(err)
	}
	box, _ := secret.NewBox(make([]byte, 32))
	a := newSharedIPRateServer(t, st, box)
	b := newSharedIPRateServer(t, st, box)
	ca, cb := newClient(t, a.URL), newClient(t, b.URL)

	// deviceCodePerMinute = 30：两个实例各发起 15 次，合计已达上限。
	for i := 0; i < 15; i++ {
		code, body := ca.do("POST", "/api/device/code", map[string]any{"client_name": "laptop-a"}, nil)
		expect(t, "实例 A 发起设备码", code, 200, body)
		code, body = cb.do("POST", "/api/device/code", map[string]any{"client_name": "laptop-b"}, nil)
		expect(t, "实例 B 发起设备码", code, 200, body)
	}
	code, body := ca.do("POST", "/api/device/code", map[string]any{"client_name": "laptop-a"}, nil)
	expect(t, "跨实例达到设备码上限", code, 429, body)
	if !strings.Contains(string(body), "rate_limited") {
		t.Fatalf("设备码限流响应应带 rate_limited：%s", body)
	}
}
