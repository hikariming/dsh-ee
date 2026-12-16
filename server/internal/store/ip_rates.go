package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// TakeIPRateLimit 消费一次按 IP 的固定窗口额度，返回是否放行。
// kind + keyHash 对应一行；窗口起点取第一次请求的时间，窗口内所有实例共用同一个计数。
func (s *Store) TakeIPRateLimit(ctx context.Context, kind, keyHash string, now time.Time, window time.Duration, limit int) (bool, error) {
	if limit <= 0 {
		return true, nil
	}
	if window <= 0 {
		window = time.Minute
	}
	now = now.UTC().Truncate(time.Millisecond)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		"INSERT IGNORE INTO ip_rate_limits (kind, key_hash, window_start, count) VALUES (?, ?, ?, 0)",
		kind, keyHash, now); err != nil {
		return false, err
	}
	var start time.Time
	var count int
	if err := tx.QueryRowContext(ctx,
		"SELECT window_start, count FROM ip_rate_limits WHERE kind = ? AND key_hash = ? FOR UPDATE",
		kind, keyHash).Scan(&start, &count); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, ErrNotFound
		}
		return false, err
	}
	if now.Sub(start) >= window {
		start, count = now, 0
	}
	if count >= limit {
		if err := tx.Commit(); err != nil {
			return false, err
		}
		return false, nil
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE ip_rate_limits SET window_start = ?, count = ? WHERE kind = ? AND key_hash = ?",
		start, count+1, kind, keyHash); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// DeleteOldIPRateLimits 回收超过保留时间的窗口行；判定不依赖清理，删晚一点也不会改变语义。
func (s *Store) DeleteOldIPRateLimits(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, "DELETE FROM ip_rate_limits WHERE window_start < ?", before.UTC().Truncate(time.Millisecond))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
