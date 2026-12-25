package store

import (
	"context"
	"testing"
	"time"
)

func TestRecordUsageMonthlyCost(t *testing.T) {
	st := openTokenTestStore(t)
	ctx := context.Background()
	u := tokenTestUser(t, st, false)
	for _, cost := range []float64{0.25, 0.5} {
		if err := st.RecordUsage(ctx, Usage{UserID: u.ID, Model: "deepseek-chat", TotalTokens: 10, StatusCode: 200, Cost: cost}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RecordUsage(ctx, Usage{UserID: u.ID, Model: "deepseek-chat", TotalTokens: 10, StatusCode: 200}); err != nil {
		t.Fatal(err)
	}
	if got, err := st.MonthModelCost(ctx, time.Now()); err != nil || got != 0.75 {
		t.Fatalf("本月模型费用 = %v, %v；期望 0.75", got, err)
	}
	if got, err := st.MonthModelCost(ctx, time.Now().AddDate(0, -1, 0)); err != nil || got != 0 {
		t.Fatalf("上月不应计入本月预算：%v, %v", got, err)
	}
}
