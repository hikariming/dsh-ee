package api

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// monthlyCostBudgetReject 校验组织级月度模型费用预算。预算为 0 表示不设；
// 已用费用达到预算后拒绝新的模型调用（按 UTC 自然月，与 token 月度额度同一个重置口径）。
func (s *Server) monthlyCostBudgetReject(ctx context.Context) *llmReject {
	p := defaultReportParams()
	if _, err := s.store.GetSettingJSON(ctx, reportParamsKey, &p); err != nil {
		s.log.Error("read model cost budget", "err", err)
		return llmInternalError
	}
	if p.MonthlyModelBudget <= 0 {
		return nil
	}
	used, err := s.store.MonthModelCost(ctx, time.Now())
	if err != nil {
		s.log.Error("read model cost", "err", err)
		return llmInternalError
	}
	if used < p.MonthlyModelBudget {
		return nil
	}
	return &llmReject{http.StatusTooManyRequests, "insufficient_quota", "monthly_budget_exceeded",
		fmt.Sprintf("本月模型费用预算已用完（已用 %.2f 元 / 预算 %.2f 元），请联系管理员提高预算或等待下月重置", used, p.MonthlyModelBudget)}
}
