package store

import (
	"context"
	"database/sql"
)

// UserMFA 是一个用户的多因素认证配置。SecretEnc 由 API 层用主密钥加密，
// store 不接触明文密钥。
type UserMFA struct {
	UserID       int64
	SecretEnc    []byte
	Confirmed    bool
	LastUsedStep int64
}

// GetUserMFA 读取用户的多因素认证配置；没有配置时返回 ErrNotFound。
func (s *Store) GetUserMFA(ctx context.Context, userID int64) (*UserMFA, error) {
	var m UserMFA
	var confirmed int
	err := s.db.QueryRowContext(ctx,
		`SELECT user_id, secret_enc, confirmed, last_used_step FROM user_mfa WHERE user_id = ?`, userID).
		Scan(&m.UserID, &m.SecretEnc, &confirmed, &m.LastUsedStep)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	m.Confirmed = confirmed != 0
	return &m, nil
}

// SavePendingUserMFA 保存（或覆盖）一个尚未确认的 TOTP 密钥。
func (s *Store) SavePendingUserMFA(ctx context.Context, userID int64, secretEnc []byte) error {
	now := now()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO user_mfa (user_id, secret_enc, confirmed, last_used_step, created_at, confirmed_at)
		 VALUES (?, ?, 0, 0, ?, NULL)
		 ON DUPLICATE KEY UPDATE secret_enc = VALUES(secret_enc), confirmed = 0, last_used_step = 0,
		                         created_at = VALUES(created_at), confirmed_at = NULL`,
		userID, secretEnc, now)
	return err
}

// ConfirmUserMFA 把待启用密钥变成已启用，并记下这次验证码所在的时间步。
// 已经确认过的用户不允许重复确认，返回 false。
func (s *Store) ConfirmUserMFA(ctx context.Context, userID, step int64) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE user_mfa SET confirmed = 1, last_used_step = ?, confirmed_at = ?
		 WHERE user_id = ? AND confirmed = 0`,
		step, now(), userID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ConsumeUserMFAStep 原子地消费一个验证码时间步；同一时间步的验证码只能用一次。
func (s *Store) ConsumeUserMFAStep(ctx context.Context, userID, step int64) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE user_mfa SET last_used_step = ?
		 WHERE user_id = ? AND confirmed = 1 AND last_used_step < ?`,
		step, userID, step)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ReplaceMFARecoveryCodes 用一组新的恢复码哈希替换用户原有的恢复码。旧码一次性作废。
func (s *Store) ReplaceMFARecoveryCodes(ctx context.Context, userID int64, hashes [][]byte) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_mfa_recovery_codes WHERE user_id = ?`, userID); err != nil {
		return err
	}
	created := now()
	for _, hash := range hashes {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO user_mfa_recovery_codes (user_id, code_hash, used_at, created_at) VALUES (?, ?, NULL, ?)`,
			userID, hash, created); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ConsumeMFARecoveryCode 原子地消费一个恢复码；已用过、未知或不属于该用户的码都返回 false。
func (s *Store) ConsumeMFARecoveryCode(ctx context.Context, userID int64, hash []byte) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE user_mfa_recovery_codes SET used_at = ?
		 WHERE user_id = ? AND code_hash = ? AND used_at IS NULL`,
		now(), userID, hash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// CountMFARecoveryCodes 返回用户尚未使用的恢复码数量。
func (s *Store) CountMFARecoveryCodes(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_mfa_recovery_codes WHERE user_id = ? AND used_at IS NULL`, userID).Scan(&n)
	return n, err
}

// DeleteUserMFA 删除用户的多因素认证配置（用户关闭 MFA 或管理员重置）。
func (s *Store) DeleteUserMFA(ctx context.Context, userID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_mfa_recovery_codes WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_mfa WHERE user_id = ?`, userID); err != nil {
		return err
	}
	return tx.Commit()
}
