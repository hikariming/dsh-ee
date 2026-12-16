package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 登录失败状态的数据库共享实现。数据库不可用时退回进程内计数（每实例一份）并记录警告：
// 仍然会限流，不会 fail open；代价是数据库故障期间多实例的登录额度会按实例数量放大。
const loginLimitDBTimeout = 2 * time.Second

// 登录限流条目保留 24 小时；比最长的登录 IP 窗口和锁定时间都长，清理不会影响仍在生效的窗口。
const loginLimitRetention = 24 * time.Hour

func newLoginLimiterWithStore(st *store.Store, onErr func(error)) *loginLimiter {
	return &loginLimiter{fails: map[string]*failState{}, now: time.Now, store: st, onErr: onErr}
}

func newLoginIPLimiterWithStore(limit int, window time.Duration, st *store.Store, onErr func(error)) *loginIPLimiter {
	l := newLoginIPLimiter(limit, window)
	l.store, l.onErr = st, onErr
	return l
}

// warnLoginLimitFallback 在共享限流数据库不可用、退回实例内存计数时告警，每分钟最多一条。
func (s *Server) warnLoginLimitFallback(err error) {
	const interval = time.Minute
	now := time.Now().UnixNano()
	last := s.loginLimitWarnedAt.Load()
	if last != 0 && now-last < int64(interval) {
		return
	}
	if !s.loginLimitWarnedAt.CompareAndSwap(last, now) {
		return
	}
	s.log.Warn("登录失败限流共享状态读写失败，已退回单实例内存计数", "err", err)
}

// loginLimitHash 只把不可逆摘要写进 login_limits，避免限流表保存 IP / 用户名原文。
func loginLimitHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func (l *loginLimiter) reportErr(err error) {
	if err != nil && l.onErr != nil {
		l.onErr(err)
	}
}

func (l *loginLimiter) sharedLockRemaining(key string) (time.Duration, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), loginLimitDBTimeout)
	defer cancel()
	remaining, err := l.store.LoginLockRemaining(ctx, loginLimitHash(key), l.now())
	if err != nil {
		l.reportErr(err)
		return 0, false
	}
	return remaining, true
}

func (l *loginLimiter) sharedLockFailure(key string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), loginLimitDBTimeout)
	defer cancel()
	err := l.store.LoginLockFailure(ctx, loginLimitHash(key), l.now(), maxFails, failWindow, lockFor)
	if err != nil {
		l.reportErr(err)
		return false
	}
	return true
}

func (l *loginLimiter) sharedLockReset(key string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), loginLimitDBTimeout)
	defer cancel()
	err := l.store.LoginLockReset(ctx, loginLimitHash(key))
	if err != nil {
		l.reportErr(err)
		return false
	}
	return true
}

func (l *loginIPLimiter) reportErr(err error) {
	if err != nil && l.onErr != nil {
		l.onErr(err)
	}
}

func (l *loginIPLimiter) sharedIPBlocked(ip string) (time.Duration, bool, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), loginLimitDBTimeout)
	defer cancel()
	retry, blocked, err := l.store.LoginIPBlocked(ctx, loginLimitHash(ip), l.now(), l.window, l.limit)
	if err != nil {
		l.reportErr(err)
		return 0, false, false
	}
	return retry, blocked, true
}

func (l *loginIPLimiter) sharedIPFailure(ip string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), loginLimitDBTimeout)
	defer cancel()
	err := l.store.LoginIPFailure(ctx, loginLimitHash(ip), l.now(), l.window)
	if err != nil {
		l.reportErr(err)
		return false
	}
	return true
}

// runLoginLimitPurge 每小时清理一次过期的登录限流条目，防止 IP / 用户名摘要无限积累。
func (s *Server) runLoginLimitPurge(ctx context.Context) {
	for {
		s.runLeased(ctx, leaseLoginLimitPurge, func(ctx context.Context) {
			if n, err := s.store.PurgeExpiredLoginLimits(ctx, time.Now(), loginLimitRetention); err != nil {
				s.log.Warn("清理登录限流状态失败", "err", err)
			} else if n > 0 {
				s.log.Info("清理了过期的登录限流状态", "rows", n)
			}
		})
		timer := time.NewTimer(time.Hour)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
