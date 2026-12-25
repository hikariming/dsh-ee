package api_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/rbac"
)

func TestMonthlyModelBudgetEnforcement(t *testing.T) {
	f := newPrincipalFixture(t)
	ctx := context.Background()

	_, body := f.admin.do("GET", "/api/admin/models", nil, nil)
	var modelID int64
	for _, m := range decodeAs[struct {
		Models []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}](t, body).Models {
		if m.Name == "chat" {
			modelID = m.ID
		}
	}
	if modelID == 0 {
		t.Fatal("找不到测试模型 chat")
	}
	code, body := f.admin.do("PATCH", "/api/admin/models/"+itoa(modelID), map[string]any{
		"input_price": 100000, "output_price": 0, "cached_input_price": 0,
	}, nil)
	expect(t, "设置高价让一次调用产生 1 元费用", code, http.StatusOK, body)

	u := f.user(t, "budget-user", nil)
	f.token(t, u.ID, "ee_at_budget", []string{rbac.ScopeModels}, nil, nil)
	c := newClient(t, f.ts.URL)
	chat := func(header map[string]string) (int, []byte) {
		if header == nil {
			header = bearer("ee_at_budget")
		}
		return c.do("POST", "/v1/chat/completions", map[string]any{
			"model":    "chat",
			"messages": []map[string]string{{"role": "user", "content": "hi"}},
		}, header)
	}

	// 未设预算时放行，并真实记下 1 元费用（fake upstream: prompt 10, completion 5）。
	code, body = chat(nil)
	expect(t, "未设预算时调用", code, http.StatusOK, body)
	if used, err := f.st.MonthModelCost(ctx, time.Now()); err != nil || used != 1 {
		t.Fatalf("本月费用 = %v, %v；期望 1", used, err)
	}

	// 预算 2 元：已用 1 元，下一次仍应放行；再下一次（已用 2 元）应被拦截。
	setBudget := func(budget float64) {
		t.Helper()
		code, body := f.admin.do("PUT", "/api/admin/report/params", map[string]any{
			"minutesPerAppRun": 10, "minutesPerToolCall": 3, "minutesPerKbHit": 5,
			"hourlyCost": 0, "monthlyModelBudget": budget,
		}, nil)
		expect(t, "设置月预算", code, http.StatusOK, body)
	}
	setBudget(2)
	code, body = chat(nil)
	expect(t, "预算内的调用", code, http.StatusOK, body)
	if used, err := f.st.MonthModelCost(ctx, time.Now()); err != nil || used != 2 {
		t.Fatalf("本月费用 = %v, %v；期望 2", used, err)
	}
	code, body = chat(nil)
	if code != http.StatusTooManyRequests || openAIErrorCode(t, body) != "monthly_budget_exceeded" {
		t.Fatalf("超过预算应 429 monthly_budget_exceeded，得到 %d %s", code, body)
	}
	var usageCount int
	if err := f.st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_logs`).Scan(&usageCount); err != nil {
		t.Fatal(err)
	}
	if usageCount != 2 {
		t.Fatalf("被预算拒绝的请求不应记账，usage_logs 行数 = %d", usageCount)
	}

	// DSH 接入插件沿用已有的 400 + 额度码映射，避免把预算拦截当上游限流重试。
	code, body = chat(map[string]string{
		"Authorization":  "Bearer ee_at_budget",
		"X-DshEE-Client": "dsh-connect/1.0.1",
	})
	if code != http.StatusBadRequest || openAIErrorCode(t, body) != "dshee_monthly_limit_reached" {
		t.Fatalf("DSH 预算拦截应映射为 400 dshee_monthly_limit_reached，得到 %d %s", code, body)
	}

	// 预算设回 0 即关闭拦截。
	setBudget(0)
	code, body = chat(nil)
	expect(t, "关闭预算后调用", code, http.StatusOK, body)
}
