package api

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// 共享限流表不可用时退回进程内计数：仍然锁、仍然限流，并记录错误。
func TestLoginLimitersFallBackToMemoryWhenSharedTableUnavailable(t *testing.T) {
	st := openExtTestStore(t)
	if _, err := st.DB().ExecContext(context.Background(), "DROP TABLE login_limits"); err != nil {
		t.Fatalf("drop login_limits: %v", err)
	}
	var warns atomic.Int64
	onErr := func(error) { warns.Add(1) }

	locks := newLoginLimiterWithStore(st, onErr)
	key := loginLockKey("admin", "203.0.113.9")
	for range maxFails {
		locks.fail(key)
	}
	if !locks.locked(key) {
		t.Fatal("共享表不可用时用户名锁应退回实例内存")
	}
	if warns.Load() == 0 {
		t.Fatal("共享表不可用时应记录错误")
	}
	locks.reset(key)
	if locks.locked(key) {
		t.Fatal("退回内存后 reset 应清掉本地锁定")
	}

	ips := newLoginIPLimiterWithStore(1, time.Minute, st, onErr)
	ips.fail("203.0.113.9")
	if _, blocked := ips.blocked("203.0.113.9"); !blocked {
		t.Fatal("共享表不可用时 IP 限流应退回实例内存")
	}
}
