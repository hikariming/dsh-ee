package api_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/api"
	"github.com/hikariming/dsh-ee/server/internal/mfa"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

func TestMFALifecycle(t *testing.T) {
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
	code, body := admin.do("POST", "/api/admin/users", map[string]any{
		"username": "alice", "password": "alice-password-1", "display_name": "Alice",
	}, nil)
	expect(t, "建 alice", code, 201, body)
	var alice store.User
	_ = json.Unmarshal(body, &alice)

	aliceClient := login("alice", "alice-password-1")
	code, body = aliceClient.do("GET", "/api/auth/me", nil, nil)
	expect(t, "me before mfa", code, 200, body)
	var me struct {
		MFAEnabled bool `json:"mfa_enabled"`
	}
	_ = json.Unmarshal(body, &me)
	if me.MFAEnabled {
		t.Fatal("默认不应启用 MFA")
	}

	setup := func(c *client, password string) (string, string) {
		code, body := c.do("POST", "/api/me/mfa/setup", map[string]any{"password": password}, nil)
		expect(t, "开启 MFA 设置", code, 200, body)
		var out struct {
			Secret string `json:"secret"`
			OTPURL string `json:"otpauth_url"`
			QRPNG  string `json:"qr_png"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		if out.Secret == "" || out.OTPURL == "" || out.QRPNG == "" {
			t.Fatalf("MFA 设置响应不完整：%s", body)
		}
		return out.Secret, out.OTPURL
	}
	enable := func(c *client, secret string, at time.Time) {
		code, body := c.do("POST", "/api/me/mfa/enable", map[string]any{"code": mustCode(t, secret, at)}, nil)
		expect(t, "确认 MFA", code, 200, body)
	}

	secret, _ := setup(aliceClient, "alice-password-1")
	// 先用错误密码确认不生成/覆盖待启用密钥？至少设置必须验证密码。
	code, body = aliceClient.do("POST", "/api/me/mfa/setup", map[string]any{"password": "wrong-password"}, nil)
	expect(t, "设置 MFA 密码错误", code, 400, body)
	enable(aliceClient, secret, time.Now())

	code, body = aliceClient.do("GET", "/api/auth/me", nil, nil)
	expect(t, "me after mfa", code, 200, body)
	_ = json.Unmarshal(body, &me)
	if !me.MFAEnabled {
		t.Fatal("启用后 me.mfa_enabled 应为 true")
	}

	// 密码正确但缺少第二步：不能建会话，返回 mfa_required。
	second := newClient(t, ts.URL)
	code, body = second.do("POST", "/api/auth/login", map[string]string{"username": "alice", "password": "alice-password-1"}, nil)
	expect(t, "MFA 密码第一步", code, 200, body)
	var challenge struct {
		MFARequired bool   `json:"mfa_required"`
		MFAToken    string `json:"mfa_token"`
	}
	_ = json.Unmarshal(body, &challenge)
	if !challenge.MFARequired || challenge.MFAToken == "" {
		t.Fatalf("应返回 mfa_required + mfa_token：%s", body)
	}
	code, body = second.do("GET", "/api/auth/me", nil, nil)
	expect(t, "第一步后没有会话", code, 401, body)

	// 启用用掉当前时间步；第二步用一个时间步之后的验证码。
	code, body = second.do("POST", "/api/auth/login/mfa", map[string]any{
		"mfa_token": challenge.MFAToken, "code": mustCode(t, secret, time.Now().Add(30*time.Second)),
	}, nil)
	expect(t, "MFA 第二步", code, 200, body)
	code, body = second.do("GET", "/api/auth/me", nil, nil)
	expect(t, "MFA 登录后有会话", code, 200, body)

	// 同一个时间步的验证码不能重放。
	replay := newClient(t, ts.URL)
	code, body = replay.do("POST", "/api/auth/login/mfa", map[string]any{
		"mfa_token": challenge.MFAToken, "code": mustCode(t, secret, time.Now().Add(30*time.Second)),
	}, nil)
	expect(t, "重放 MFA 验证码", code, 401, body)

	// 管理员重置 MFA。
	code, body = admin.do("DELETE", "/api/admin/users/"+itoa(alice.ID)+"/mfa", nil, nil)
	expect(t, "管理员重置 MFA", code, 204, body)
	code, body = aliceClient.do("GET", "/api/auth/me", nil, nil)
	expect(t, "重置 MFA 后旧会话失效", code, 401, body)
	resetLogin := login("alice", "alice-password-1")
	code, body = resetLogin.do("GET", "/api/auth/me", nil, nil)
	expect(t, "重置后无 MFA 登录", code, 200, body)

	// 另一个用户：启用后立即用下一个时间步的验证码关闭 MFA。
	code, body = admin.do("POST", "/api/admin/users", map[string]any{
		"username": "bob", "password": "bob-password-1", "display_name": "Bob",
	}, nil)
	expect(t, "建 bob", code, 201, body)
	bobClient := login("bob", "bob-password-1")
	bobSecret, _ := setup(bobClient, "bob-password-1")
	enable(bobClient, bobSecret, time.Now())
	code, body = bobClient.do("POST", "/api/me/mfa/disable", map[string]any{
		"password": "bob-password-1", "code": mustCode(t, bobSecret, time.Now().Add(30*time.Second)),
	}, nil)
	expect(t, "关闭 MFA", code, 204, body)
	bobAgain := login("bob", "bob-password-1")
	code, body = bobAgain.do("GET", "/api/auth/me", nil, nil)
	expect(t, "关闭 MFA 后登录", code, 200, body)
}

func mustCode(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	code, err := mfa.Code(secret, at)
	if err != nil {
		t.Fatal(err)
	}
	return code
}
