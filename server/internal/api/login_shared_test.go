package api_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/api"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

func newSharedLoginServer(t *testing.T, st *store.Store, opts api.Options) *httptest.Server {
	t.Helper()
	if opts.DataDir == "" {
		opts.DataDir = t.TempDir()
	}
	box, _ := secret.NewBox(make([]byte, 32))
	ts := httptest.NewServer(api.New(st, box, opts, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler())
	t.Cleanup(ts.Close)
	return ts
}

// 两个实例共享同一个数据库时，登录失败锁和 IP 限流必须合并计数。
func TestSharedLoginLimitsAcrossInstances(t *testing.T) {
	st := openTestStore(t)
	if _, err := api.Bootstrap(context.Background(), st, "admin", "admin-password-123"); err != nil {
		t.Fatal(err)
	}
	high := []*httptest.Server{
		newSharedLoginServer(t, st, api.Options{LoginIPLimit: 50, LoginIPWindow: 15 * time.Minute}),
		newSharedLoginServer(t, st, api.Options{LoginIPLimit: 50, LoginIPWindow: 15 * time.Minute}),
	}
	low := []*httptest.Server{
		newSharedLoginServer(t, st, api.Options{LoginIPLimit: 2, LoginIPWindow: 15 * time.Minute}),
		newSharedLoginServer(t, st, api.Options{LoginIPLimit: 2, LoginIPWindow: 15 * time.Minute}),
	}
	errorCode := func(body []byte) string {
		t.Helper()
		var e struct{ Code string }
		if err := json.Unmarshal(body, &e); err != nil {
			t.Fatalf("登录错误响应不是 JSON：%s", body)
		}
		return e.Code
	}

	// 用户名锁：3 次失败落在实例 A、2 次落在实例 B，合起来达到 5 次后两边一起锁。
	lockIP := "198.51.100.71"
	for i := range 3 {
		code, body, _ := loginAttempt(t, high[0].URL, lockIP, "admin", "wrong-password")
		if code != http.StatusUnauthorized {
			t.Fatalf("实例 A 第 %d 次失败应 401，得到 %d：%s", i+1, code, body)
		}
	}
	for i := range 2 {
		code, body, _ := loginAttempt(t, high[1].URL, lockIP, "admin", "wrong-password")
		if code != http.StatusUnauthorized {
			t.Fatalf("实例 B 第 %d 次失败应 401，得到 %d：%s", i+1, code, body)
		}
	}
	code, body, _ := loginAttempt(t, high[0].URL, lockIP, "admin", "admin-password-123")
	if code != http.StatusTooManyRequests || errorCode(body) != "auth.too_many_attempts" {
		t.Fatalf("跨实例失败次数应合并触发用户名锁，得到 %d：%s", code, body)
	}

	// IP 限流：两个实例各记 1 次失败，达到上限后在另一个实例上正确密码也被 IP 限流。
	ip := "198.51.100.72"
	for _, ts := range low {
		code, body, _ := loginAttempt(t, ts.URL, ip, "shared-ip-user", "wrong-password")
		if code != http.StatusUnauthorized {
			t.Fatalf("每个实例的失败应 401，得到 %d：%s", code, body)
		}
	}
	code, body, _ = loginAttempt(t, low[1].URL, ip, "admin", "admin-password-123")
	if code != http.StatusTooManyRequests || errorCode(body) != "auth.ip_rate_limited" {
		t.Fatalf("跨实例 IP 失败应合并限流，得到 %d：%s", code, body)
	}

	// 清理已过期条目：把时间推到 48 小时后，所有限流行都应可删。
	if n, err := st.PurgeExpiredLoginLimits(context.Background(), time.Now().Add(48*time.Hour), 24*time.Hour); err != nil {
		t.Fatalf("清理登录限流失败：%v", err)
	} else if n == 0 {
		t.Fatal("过期登录限流条目应被清理")
	}
}
