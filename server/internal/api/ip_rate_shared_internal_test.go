package api

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// 设备码 / API 客户端按 IP 的额度跨实例共享；不同 kind 独立计数，窗口到期重置；
// 共享表不可用时退回进程内计数，仍然限流。
func TestSharedIPRateLimitAndFallback(t *testing.T) {
	st := openExtTestStore(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return t0 }
	l1 := newSharedIPRate(2, "device_code", st, nil)
	l2 := newSharedIPRate(2, "device_code", st, nil)
	l1.now, l2.now = clock, clock

	if !l1.allow("203.0.113.10") || !l2.allow("203.0.113.10") {
		t.Fatal("跨实例的前两次应放行")
	}
	if l1.allow("203.0.113.10") {
		t.Fatal("跨实例合计达到上限后应限流")
	}
	other := newSharedIPRate(1, "device_token", st, nil)
	other.now = clock
	if !other.allow("203.0.113.10") {
		t.Fatal("不同 kind 应独立计数")
	}

	// 窗口到期后重新计数。
	later := t0.Add(time.Minute)
	l1.now = func() time.Time { return later }
	if !l1.allow("203.0.113.10") {
		t.Fatal("窗口到期后应重新放行")
	}
	if n, err := st.DeleteOldIPRateLimits(ctx, t0.Add(20*time.Minute)); err != nil {
		t.Fatalf("清理窗口失败：%v", err)
	} else if n == 0 {
		t.Fatal("过期窗口应被清理")
	}

	if _, err := st.DB().ExecContext(ctx, "DROP TABLE ip_rate_limits"); err != nil {
		t.Fatalf("drop ip_rate_limits: %v", err)
	}
	var warns atomic.Int64
	fallback := newSharedIPRate(2, "device_code", st, func(error) { warns.Add(1) })
	if !fallback.allow("203.0.113.11") || !fallback.allow("203.0.113.11") {
		t.Fatal("共享表不可用时前两次应退回内存放行")
	}
	if fallback.allow("203.0.113.11") {
		t.Fatal("共享表不可用时内存回退仍应限流")
	}
	if warns.Load() == 0 {
		t.Fatal("共享表不可用时应记录错误")
	}
}
