package api

import (
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 月底导入示例时，模拟的用量不能把演示员工的额度用完。
func TestDemoCapMonthUsage(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.Local)
	var logs []store.UsageLogRow
	for i := range 30 {
		logs = append(logs, store.UsageLogRow{UserID: 1, Tokens: demoMonthlyTokens / 10, At: now.AddDate(0, 0, -i)},
			store.UsageLogRow{UserID: 2, Tokens: 10, At: now.AddDate(0, 0, -i)})
	}
	logs = append(logs, store.UsageLogRow{UserID: 1, Tokens: demoMonthlyTokens, At: time.Date(2026, 11, 20, 12, 0, 0, 0, time.Local)})
	demoCapMonthUsage(logs, now)
	sum := map[int64]int{}
	for _, l := range logs[:len(logs)-1] {
		sum[l.UserID] += l.Tokens
	}
	if sum[1] > demoMonthlyTokens*4/10 || sum[1] < demoMonthlyTokens*3/10 {
		t.Fatalf("应压到额度的四成：%d", sum[1])
	}
	if sum[2] != 300 || logs[len(logs)-1].Tokens != demoMonthlyTokens {
		t.Fatalf("用得少的人和上个月的不该动：%d %d", sum[2], logs[len(logs)-1].Tokens)
	}
}
