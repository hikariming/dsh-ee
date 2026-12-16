package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	loginLimitKindIP   = "ip"
	loginLimitKindLock = "lock"
)

// LoginLockRemaining 返回（用户名, IP）锁还剩多久；没有锁或已过期时返回 0。
func (s *Store) LoginLockRemaining(ctx context.Context, keyHash string, now time.Time) (time.Duration, error) {
	now = now.UTC().Truncate(time.Millisecond)
	var until sql.NullTime
	err := s.db.QueryRowContext(ctx,
		"SELECT lock_until FROM login_limits WHERE kind = ? AND key_hash = ?", loginLimitKindLock, keyHash).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !until.Valid || !until.Time.After(now) {
		return 0, nil
	}
	return until.Time.Sub(now), nil
}

// LoginLockFailure 记录一次密码错误。窗口内达到 maxFails 后写入 lockFor 的锁定；
// 锁定期间不累加、不续期；窗口或锁定到期后从新的失败窗口重新计数。
func (s *Store) LoginLockFailure(ctx context.Context, keyHash string, now time.Time, maxFails int, window, lockFor time.Duration) error {
	if maxFails <= 0 || window <= 0 || lockFor <= 0 {
		return nil
	}
	now = now.UTC().Truncate(time.Millisecond)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		"INSERT IGNORE INTO login_limits (kind, key_hash, window_start, fail_count) VALUES (?, ?, ?, 0)",
		loginLimitKindLock, keyHash, now); err != nil {
		return err
	}
	var start time.Time
	var count int
	var until sql.NullTime
	if err := tx.QueryRowContext(ctx,
		"SELECT window_start, fail_count, lock_until FROM login_limits WHERE kind = ? AND key_hash = ? FOR UPDATE",
		loginLimitKindLock, keyHash).Scan(&start, &count, &until); err != nil {
		return err
	}
	if until.Valid && until.Time.After(now) {
		// 锁定期内不累加、不续期；提交只是退出事务。
		return tx.Commit()
	}
	if now.Sub(start) >= window || (until.Valid && !until.Time.After(now)) {
		start, count, until = now, 0, sql.NullTime{}
	}
	count++
	if count >= maxFails {
		until = sql.NullTime{Time: now.Add(lockFor), Valid: true}
	}
	var lockUntil any
	if until.Valid {
		lockUntil = until.Time
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE login_limits SET window_start = ?, fail_count = ?, lock_until = ? WHERE kind = ? AND key_hash = ?",
		start, count, lockUntil, loginLimitKindLock, keyHash); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) LoginLockReset(ctx context.Context, keyHash string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM login_limits WHERE kind = ? AND key_hash = ?", loginLimitKindLock, keyHash)
	return err
}

// LoginIPBlocked 判断来源 IP 在当前固定窗口里是否已经用满失败次数。
func (s *Store) LoginIPBlocked(ctx context.Context, keyHash string, now time.Time, window time.Duration, limit int) (time.Duration, bool, error) {
	if limit <= 0 || window <= 0 {
		return 0, false, nil
	}
	now = now.UTC().Truncate(time.Millisecond)
	var start time.Time
	var count int
	err := s.db.QueryRowContext(ctx,
		"SELECT window_start, fail_count FROM login_limits WHERE kind = ? AND key_hash = ?",
		loginLimitKindIP, keyHash).Scan(&start, &count)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	elapsed := now.Sub(start)
	if elapsed >= window || count < limit {
		return 0, false, nil
	}
	return window - elapsed, true, nil
}

// LoginIPFailure 在固定窗口里记一次来源 IP 的登录失败。
func (s *Store) LoginIPFailure(ctx context.Context, keyHash string, now time.Time, window time.Duration) error {
	if window <= 0 {
		return nil
	}
	now = now.UTC().Truncate(time.Millisecond)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		"INSERT IGNORE INTO login_limits (kind, key_hash, window_start, fail_count) VALUES (?, ?, ?, 0)",
		loginLimitKindIP, keyHash, now); err != nil {
		return err
	}
	var start time.Time
	var count int
	if err := tx.QueryRowContext(ctx,
		"SELECT window_start, fail_count FROM login_limits WHERE kind = ? AND key_hash = ? FOR UPDATE",
		loginLimitKindIP, keyHash).Scan(&start, &count); err != nil {
		return err
	}
	if now.Sub(start) >= window {
		start, count = now, 0
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE login_limits SET window_start = ?, fail_count = ?, lock_until = NULL WHERE kind = ? AND key_hash = ?",
		start, count+1, loginLimitKindIP, keyHash); err != nil {
		return err
	}
	return tx.Commit()
}

// PurgeExpiredLoginLimits 清掉超过 maxAge 且已无有效锁定的条目。
func (s *Store) PurgeExpiredLoginLimits(ctx context.Context, now time.Time, maxAge time.Duration) (int64, error) {
	if maxAge <= 0 {
		return 0, nil
	}
	now = now.UTC().Truncate(time.Millisecond)
	cutoff := now.Add(-maxAge)
	res, err := s.db.ExecContext(ctx,
		"DELETE FROM login_limits WHERE window_start < ? AND (lock_until IS NULL OR lock_until < ?)", cutoff, now)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
