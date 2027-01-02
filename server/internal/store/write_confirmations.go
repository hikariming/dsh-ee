package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// 写操作的服务端确认（docs/plugins.md §7.5）。

const (
	ConfirmPending  = "pending"
	ConfirmApproved = "approved"
	ConfirmRejected = "rejected"
	ConfirmUsed     = "used"
)

type WriteConfirmation struct {
	ID       int64  `json:"id"`
	UserID   int64  `json:"user_id"`
	AssetID  int64  `json:"asset_id"`
	Tool     string `json:"tool"`
	ArgsHash string `json:"-"`
	Args     string `json:"args"`
	Status   string `json:"status"`
	Client   string `json:"client"`
	// 发起这次确认的接入令牌；0 表示没有令牌（旧记录）
	TokenID int64 `json:"token_id,omitempty"`
	// 云任务（云端机器人）发起的确认才有：对话页据此把审批卡显示在那一轮里
	RuntimeTaskID int64 `json:"runtime_task_id,omitempty"`
	// Deferred：那一轮已经先结束了，批准后由服务端按存下的参数执行（api/runtime_deferred.go）
	Deferred bool `json:"deferred,omitempty"`
	// Code 是聊天软件里没有按钮时用的文字口令编号；Outcome 是服务端执行的结果
	Code      string     `json:"-"`
	Outcome   *string    `json:"-"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	DecidedAt *time.Time `json:"decided_at"`
}

const confirmCols = "id, user_id, asset_id, tool, args_hash, args, status, client, token_id, runtime_task_id, created_at, expires_at, decided_at, deferred, code, outcome"

func scanConfirm(row interface{ Scan(...any) error }) (*WriteConfirmation, error) {
	var c WriteConfirmation
	var decided sql.NullTime
	var outcome sql.NullString
	var tokenID, taskID sql.NullInt64
	if err := row.Scan(&c.ID, &c.UserID, &c.AssetID, &c.Tool, &c.ArgsHash, &c.Args, &c.Status, &c.Client, &tokenID, &taskID, &c.CreatedAt, &c.ExpiresAt, &decided, &c.Deferred, &c.Code, &outcome); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if tokenID.Valid {
		c.TokenID = tokenID.Int64
	}
	if taskID.Valid {
		c.RuntimeTaskID = taskID.Int64
	}
	if decided.Valid {
		t := decided.Time
		c.DecidedAt = &t
	}
	if outcome.Valid {
		c.Outcome = &outcome.String
	}
	return &c, nil
}

func (s *Store) CreateWriteConfirmation(ctx context.Context, c *WriteConfirmation, tokenHash string, ttl time.Duration) error {
	t := now()
	c.CreatedAt, c.ExpiresAt, c.Status = t, t.Add(ttl), ConfirmPending
	var tokenID, taskID any
	if c.TokenID > 0 {
		tokenID = c.TokenID
	}
	if c.RuntimeTaskID > 0 {
		taskID = c.RuntimeTaskID
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO write_confirmations (token_hash, user_id, asset_id, tool, args_hash, args, status, client, token_id, runtime_task_id, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tokenHash, c.UserID, c.AssetID, c.Tool, c.ArgsHash, c.Args, c.Status, c.Client, tokenID, taskID, c.CreatedAt, c.ExpiresAt)
	if err != nil {
		return err
	}
	c.ID, err = res.LastInsertId()
	return err
}

func (s *Store) GetWriteConfirmation(ctx context.Context, id int64) (*WriteConfirmation, error) {
	return scanConfirm(s.db.QueryRowContext(ctx, "SELECT "+confirmCols+" FROM write_confirmations WHERE id = ?", id))
}

// FindWriteConfirmation 找这个人对同一个工具、同样参数的一条还没过期的确认（状态是 status 的最新一条）。
func (s *Store) FindWriteConfirmation(ctx context.Context, userID, assetID int64, tool, argsHash, status string) (*WriteConfirmation, error) {
	return scanConfirm(s.db.QueryRowContext(ctx,
		"SELECT "+confirmCols+" FROM write_confirmations WHERE user_id = ? AND asset_id = ? AND tool = ? AND args_hash = ? AND status = ? AND deferred = 0 AND expires_at > ? ORDER BY id DESC LIMIT 1",
		userID, assetID, tool, argsHash, status, now()))
}

// DecideWriteConfirmation 把一条待确认的改成同意或拒绝；同意后在 ttl 内可以执行一次。只有还在等、没过期的才改得动。
func (s *Store) DecideWriteConfirmation(ctx context.Context, id, userID int64, approve bool, ttl time.Duration) (bool, error) {
	status := ConfirmRejected
	if approve {
		status = ConfirmApproved
	}
	t := now()
	res, err := s.db.ExecContext(ctx,
		"UPDATE write_confirmations SET status = ?, decided_at = ?, expires_at = ? WHERE id = ? AND user_id = ? AND status = ? AND expires_at > ?",
		status, t, t.Add(ttl), id, userID, ConfirmPending, t)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// UseWriteConfirmation 用掉一条已同意的确认。并发的两次调用只有一次能用掉。
func (s *Store) UseWriteConfirmation(ctx context.Context, id int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE write_confirmations SET status = ? WHERE id = ? AND status = ? AND expires_at > ?", ConfirmUsed, id, ConfirmApproved, now())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ExpireWriteConfirmation 让一条还在等的确认立即过期（云任务不再等它时用），之后再批准也不会执行。
func (s *Store) ExpireWriteConfirmation(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, "UPDATE write_confirmations SET expires_at = ? WHERE id = ? AND status = ?", now(), id, ConfirmPending)
	return err
}

// DeferWriteConfirmation 让一条还在等的确认转为「批准后由服务端执行」。返回 false 表示刚好被处理掉了。
func (s *Store) DeferWriteConfirmation(ctx context.Context, id int64, ttl time.Duration) (bool, error) {
	t := now()
	res, err := s.db.ExecContext(ctx, "UPDATE write_confirmations SET deferred = 1, expires_at = ? WHERE id = ? AND status = ? AND deferred = 0 AND expires_at > ?", t.Add(ttl), id, ConfirmPending, t)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) writeConfirmations(ctx context.Context, where string, args ...any) ([]*WriteConfirmation, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+confirmCols+" FROM write_confirmations WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*WriteConfirmation
	for rows.Next() {
		c, err := scanConfirm(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeferredApproved 是已经批准、等服务端执行的。
func (s *Store) DeferredApproved(ctx context.Context) ([]*WriteConfirmation, error) {
	return s.writeConfirmations(ctx, "deferred = 1 AND followed = 0 AND status = ? AND expires_at > ? ORDER BY id LIMIT 20", ConfirmApproved, now())
}

// DeferredFinished 是执行过、还没把结果告诉员工的。执行中途服务端退出的没有 outcome，过了 stale 也算在内。
func (s *Store) DeferredFinished(ctx context.Context, stale time.Duration) ([]*WriteConfirmation, error) {
	return s.writeConfirmations(ctx, "deferred = 1 AND followed = 0 AND status = ? AND (outcome IS NOT NULL OR decided_at < ?) ORDER BY id LIMIT 20",
		ConfirmUsed, now().Add(-stale))
}

// DeferredLapsed 是批准了、但服务端没赶上执行就过期的（比如停机）：不再执行，只告诉员工。
func (s *Store) DeferredLapsed(ctx context.Context) ([]*WriteConfirmation, error) {
	return s.writeConfirmations(ctx, "deferred = 1 AND followed = 0 AND status = ? AND expires_at <= ? ORDER BY id LIMIT 20", ConfirmApproved, now())
}

// SetConfirmationOutcome 记下执行结果，并多留一天，让后续的告知能重试。
func (s *Store) SetConfirmationOutcome(ctx context.Context, id int64, outcome string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE write_confirmations SET outcome = ?, expires_at = ? WHERE id = ?", outcome, now().Add(24*time.Hour), id)
	return err
}

func (s *Store) MarkConfirmationFollowed(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, "UPDATE write_confirmations SET followed = 1 WHERE id = ?", id)
	return err
}

// PendingConfirmationByCode 按文字口令找这个人还在等的一条。
func (s *Store) PendingConfirmationByCode(ctx context.Context, userID int64, code string) (*WriteConfirmation, error) {
	return scanConfirm(s.db.QueryRowContext(ctx, "SELECT "+confirmCols+" FROM write_confirmations WHERE user_id = ? AND code = ? AND code <> '' AND status = ? AND expires_at > ? ORDER BY id DESC LIMIT 1",
		userID, code, ConfirmPending, now()))
}

// ChannelConfirmations 是聊天软件触发的轮次里、卡片还没发出去的待确认。
func (s *Store) ChannelConfirmations(ctx context.Context) ([]*WriteConfirmation, error) {
	return s.writeConfirmations(ctx, `status = ? AND card_sent = 0 AND asset_id > 0 AND expires_at > ? AND runtime_task_id IN
		(SELECT task_id FROM channel_turns WHERE created_at > ?) ORDER BY id LIMIT 50`, ConfirmPending, now(), now().Add(-24*time.Hour))
}

// MarkConfirmationCard 记下卡片已经进发件箱；code 为空表示不需要口令。
func (s *Store) MarkConfirmationCard(ctx context.Context, id int64, code string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE write_confirmations SET card_sent = 1, code = ? WHERE id = ?", code, id)
	return err
}

// PendingWriteConfirmations 列出这个人还在等确认的。
func (s *Store) PendingWriteConfirmations(ctx context.Context, userID int64) ([]*WriteConfirmation, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+confirmCols+" FROM write_confirmations WHERE user_id = ? AND status = ? AND expires_at > ? ORDER BY id DESC LIMIT 50", userID, ConfirmPending, now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*WriteConfirmation{}
	for rows.Next() {
		c, err := scanConfirm(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// PurgeWriteConfirmations 删掉过期一天以上的记录（决定本身已经记在审计里）。
func (s *Store) PurgeWriteConfirmations(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM write_confirmations WHERE expires_at < ?", now().Add(-24*time.Hour))
	return err
}
