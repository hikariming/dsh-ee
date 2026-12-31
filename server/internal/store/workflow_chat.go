package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// WorkflowConversation 是一段对话。OwnerID 是执行时用谁的权限，EndUser 是外部系统里的用户标识。
type WorkflowConversation struct {
	ID         int64           `json:"-"`
	PublicID   string          `json:"id"`
	WorkflowID int64           `json:"workflow_id"`
	OwnerID    int64           `json:"-"`
	EndUser    string          `json:"-"`
	Title      string          `json:"title"`
	Vars       json.RawMessage `json:"-"`
	Inputs     json.RawMessage `json:"inputs"`
	Draft      bool            `json:"draft"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

// WorkflowMessage 是一问一答，对应一次运行。
type WorkflowMessage struct {
	ID        int64           `json:"-"`
	PublicID  string          `json:"id"`
	RunID     int64           `json:"run_id"`
	Query     string          `json:"query"`
	Files     json.RawMessage `json:"files"`
	Answer    string          `json:"answer"`
	Status    string          `json:"status"`
	Error     string          `json:"error"`
	Settled   bool            `json:"-"`
	Feedback  string          `json:"feedback"`
	CreatedAt time.Time       `json:"created_at"`
}

// NewUUID 生成随机的 v4 UUID；对话和消息的对外标识不能让人猜到。
func NewUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

const workflowConversationColumns = `id, public_id, workflow_id, owner_id, end_user, title, vars, inputs, draft, created_at, updated_at`

func scanWorkflowConversation(row interface{ Scan(...any) error }) (*WorkflowConversation, error) {
	var c WorkflowConversation
	var vars, inputs string
	err := row.Scan(&c.ID, &c.PublicID, &c.WorkflowID, &c.OwnerID, &c.EndUser, &c.Title, &vars, &inputs, &c.Draft, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	c.Vars, c.Inputs = json.RawMessage(vars), json.RawMessage(inputs)
	return &c, err
}

func (s *Store) CreateWorkflowConversation(ctx context.Context, c *WorkflowConversation) error {
	c.PublicID, c.CreatedAt = NewUUID(), now()
	c.UpdatedAt, c.Vars = c.CreatedAt, json.RawMessage(`{}`)
	res, err := s.db.ExecContext(ctx, `INSERT INTO workflow_conversations (public_id, workflow_id, owner_id, end_user, title, vars, inputs, draft, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, c.PublicID, c.WorkflowID, c.OwnerID, c.EndUser, c.Title, string(c.Vars), string(c.Inputs), c.Draft, c.CreatedAt, c.UpdatedAt)
	if err != nil {
		return err
	}
	c.ID, err = res.LastInsertId()
	return err
}

// WorkflowConversation 读取一段对话；工作流、执行身份和外部用户都要对得上。
func (s *Store) WorkflowConversation(ctx context.Context, publicID string, workflowID, ownerID int64, endUser string) (*WorkflowConversation, error) {
	return scanWorkflowConversation(s.db.QueryRowContext(ctx, `SELECT `+workflowConversationColumns+` FROM workflow_conversations
		WHERE public_id=? AND workflow_id=? AND owner_id=? AND end_user=?`, publicID, workflowID, ownerID, endUser))
}

// WorkflowConversations 从最近更新的开始列出；before 不为零时只要更早的。
func (s *Store) WorkflowConversations(ctx context.Context, workflowID, ownerID int64, endUser string, before time.Time, limit int) ([]*WorkflowConversation, error) {
	q, args := `SELECT `+workflowConversationColumns+` FROM workflow_conversations WHERE workflow_id=? AND owner_id=? AND end_user=?`, []any{workflowID, ownerID, endUser}
	if !before.IsZero() {
		q, args = q+` AND updated_at<?`, append(args, before)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY updated_at DESC, id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*WorkflowConversation{}
	for rows.Next() {
		c, err := scanWorkflowConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) RenameWorkflowConversation(ctx context.Context, id int64, title string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE workflow_conversations SET title=? WHERE id=?`, title, id)
	return err
}

func (s *Store) DeleteWorkflowConversation(ctx context.Context, id int64) error {
	return s.workflowTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM workflow_messages WHERE conversation_id=?`, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM workflow_conversations WHERE id=?`, id)
		return err
	})
}

const workflowMessageColumns = `id, public_id, run_id, query, files, answer, status, error, settled, feedback, created_at`

func scanWorkflowMessage(row interface{ Scan(...any) error }) (*WorkflowMessage, error) {
	var m WorkflowMessage
	var files string
	err := row.Scan(&m.ID, &m.PublicID, &m.RunID, &m.Query, &files, &m.Answer, &m.Status, &m.Error, &m.Settled, &m.Feedback, &m.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	m.Files = json.RawMessage(files)
	return &m, err
}

// WorkflowMessages 返回最近 limit 条，按时间从早到晚；before 是更早一页的界限。
func (s *Store) WorkflowMessages(ctx context.Context, conversationID, before int64, limit int) ([]*WorkflowMessage, error) {
	q, args := `SELECT `+workflowMessageColumns+` FROM workflow_messages WHERE conversation_id=?`, []any{conversationID}
	if before > 0 {
		q, args = q+` AND id<?`, append(args, before)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*WorkflowMessage{}
	for rows.Next() {
		m, err := scanWorkflowMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append([]*WorkflowMessage{m}, out...)
	}
	return out, rows.Err()
}

func (s *Store) WorkflowMessage(ctx context.Context, publicID string) (*WorkflowMessage, int64, error) {
	m, err := scanWorkflowMessage(s.db.QueryRowContext(ctx, `SELECT `+workflowMessageColumns+` FROM workflow_messages WHERE public_id=?`, publicID))
	if err != nil {
		return nil, 0, err
	}
	var conversation int64
	err = s.db.QueryRowContext(ctx, `SELECT conversation_id FROM workflow_messages WHERE id=?`, m.ID).Scan(&conversation)
	return m, conversation, err
}

func (s *Store) SetWorkflowFeedback(ctx context.Context, id int64, rating string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE workflow_messages SET feedback=? WHERE id=?`, rating, id)
	return err
}

// CreateWorkflowMessage 在一个事务里建好消息和它的运行。last 是提交时看到的最后一条消息；
// 上一条还没答完，或期间别人又发了一条，都返回 ErrConflict。
func (s *Store) CreateWorkflowMessage(ctx context.Context, c *WorkflowConversation, last int64, m *WorkflowMessage, run WorkflowRun) error {
	m.CreatedAt, m.Status = now(), WorkflowQueued
	created, err := s.createWorkflowRun(ctx, run, func(tx *sql.Tx, runID int64) error {
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM workflow_conversations WHERE id=? FOR UPDATE`, c.ID).Scan(&id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		var latest sql.NullInt64
		var open int
		if err := tx.QueryRowContext(ctx, `SELECT MAX(id), COALESCE(SUM(settled=0),0) FROM workflow_messages WHERE conversation_id=?`, c.ID).Scan(&latest, &open); err != nil {
			return err
		}
		if open > 0 || latest.Int64 != last {
			return ErrConflict
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO workflow_messages (public_id, conversation_id, run_id, query, files, answer, status, error, created_at) VALUES (?,?,?,?,?,'',?,'',?)`,
			m.PublicID, c.ID, runID, m.Query, string(m.Files), m.Status, m.CreatedAt)
		if err != nil {
			return err
		}
		if m.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE workflow_conversations SET updated_at=? WHERE id=?`, m.CreatedAt, c.ID)
		return err
	})
	if err != nil {
		return err
	}
	m.RunID = created.ID
	return nil
}

// SettleWorkflowMessage 把已结束的运行写回消息；vars 不为 nil 时同时更新会话变量。重复调用没有影响。
func (s *Store) SettleWorkflowMessage(ctx context.Context, conversationID int64, m *WorkflowMessage, vars json.RawMessage) error {
	return s.workflowTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE workflow_messages SET answer=?, status=?, error=?, settled=1 WHERE id=? AND settled=0`, m.Answer, m.Status, m.Error, m.ID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err // 别处已经写回
		}
		m.Settled = true
		if vars == nil {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE workflow_conversations SET vars=? WHERE id=?`, string(vars), conversationID)
		return err
	})
}

// ---- API 密钥 ----

type WorkflowKey struct {
	ID         int64      `json:"id"`
	WorkflowID int64      `json:"workflow_id"`
	Name       string     `json:"name"`
	Hint       string     `json:"hint"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	// PerMinute 是每分钟最多请求数，0 表示不限；AllowIPs 为空表示不限来源。
	PerMinute int      `json:"per_minute"`
	AllowIPs  []string `json:"allow_ips"`
}

// CreateWorkflowKey 保存密钥摘要；同一个密钥已经用在别处时返回 ErrConflict。
func (s *Store) CreateWorkflowKey(ctx context.Context, ownerID int64, k *WorkflowKey, hash string) error {
	return s.lockedWorkflow(ctx, k.WorkflowID, ownerID, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_api_keys WHERE key_hash=?`, hash).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrConflict
		}
		k.CreatedAt = now()
		res, err := tx.ExecContext(ctx, `INSERT INTO workflow_api_keys (workflow_id, name, hint, key_hash, created_at, expires_at, per_minute, allow_ips) VALUES (?,?,?,?,?,?,?,?)`,
			k.WorkflowID, k.Name, k.Hint, hash, k.CreatedAt, k.ExpiresAt, k.PerMinute, strings.Join(k.AllowIPs, ","))
		if err != nil {
			return err
		}
		k.ID, err = res.LastInsertId()
		return err
	})
}

const workflowKeyColumns = `id, workflow_id, name, hint, created_at, last_used_at, expires_at, per_minute, allow_ips`

func scanWorkflowKey(row interface{ Scan(...any) error }) (*WorkflowKey, error) {
	k, ips := WorkflowKey{AllowIPs: []string{}}, ""
	err := row.Scan(&k.ID, &k.WorkflowID, &k.Name, &k.Hint, &k.CreatedAt, &k.LastUsedAt, &k.ExpiresAt, &k.PerMinute, &ips)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if ips != "" {
		k.AllowIPs = strings.Split(ips, ",")
	}
	return &k, err
}

func (s *Store) WorkflowKeys(ctx context.Context, workflowID int64) ([]WorkflowKey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+workflowKeyColumns+` FROM workflow_api_keys WHERE workflow_id=? ORDER BY id`, workflowID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkflowKey{}
	for rows.Next() {
		k, err := scanWorkflowKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *k)
	}
	return out, rows.Err()
}

func (s *Store) DeleteWorkflowKey(ctx context.Context, workflowID, ownerID, id int64) error {
	return s.lockedWorkflow(ctx, workflowID, ownerID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM workflow_api_keys WHERE id=? AND workflow_id=?`, id, workflowID)
		return err
	})
}

// WorkflowKeyByHash 不判断过期和来源，由调用方检查。
func (s *Store) WorkflowKeyByHash(ctx context.Context, hash string) (*WorkflowKey, error) {
	return scanWorkflowKey(s.db.QueryRowContext(ctx, `SELECT `+workflowKeyColumns+` FROM workflow_api_keys WHERE key_hash=?`, hash))
}

// UseWorkflowKey 记下使用时间（最多每分钟写一次）。
func (s *Store) UseWorkflowKey(ctx context.Context, id int64) error {
	t := now()
	_, err := s.db.ExecContext(ctx, `UPDATE workflow_api_keys SET last_used_at=? WHERE id=? AND (last_used_at IS NULL OR last_used_at<?)`, t, id, t.Add(-time.Minute))
	return err
}

// ---- 触发器 ----

const (
	TriggerSchedule = "schedule"
	TriggerWebhook  = "webhook"
)

type WorkflowTrigger struct {
	ID         int64           `json:"id"`
	WorkflowID int64           `json:"workflow_id"`
	Kind       string          `json:"kind"`
	Name       string          `json:"name"`
	Config     json.RawMessage `json:"config"`
	Enabled    bool            `json:"enabled"`
	NextRunAt  *time.Time      `json:"next_run_at"`
	LastRunAt  *time.Time      `json:"last_run_at"`
	LastRunID  int64           `json:"last_run_id"`
	LastError  string          `json:"last_error"`
	CreatedAt  time.Time       `json:"created_at"`
}

const workflowTriggerColumns = `id, workflow_id, kind, name, config, enabled, next_run_at, last_run_at, last_run_id, last_error, created_at`

func (s *Store) queryTriggers(ctx context.Context, where string, args ...any) ([]*WorkflowTrigger, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+workflowTriggerColumns+` FROM workflow_triggers `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*WorkflowTrigger{}
	for rows.Next() {
		var t WorkflowTrigger
		var config string
		if err := rows.Scan(&t.ID, &t.WorkflowID, &t.Kind, &t.Name, &config, &t.Enabled, &t.NextRunAt, &t.LastRunAt, &t.LastRunID, &t.LastError, &t.CreatedAt); err != nil {
			return nil, err
		}
		t.Config = json.RawMessage(config)
		out = append(out, &t)
	}
	return out, rows.Err()
}

func (s *Store) WorkflowTriggers(ctx context.Context, workflowID int64) ([]*WorkflowTrigger, error) {
	return s.queryTriggers(ctx, `WHERE workflow_id=? ORDER BY id`, workflowID)
}

// DueWorkflowTriggers 返回到点的定时触发器。
func (s *Store) DueWorkflowTriggers(ctx context.Context) ([]*WorkflowTrigger, error) {
	return s.queryTriggers(ctx, `WHERE enabled=1 AND next_run_at<=? ORDER BY next_run_at LIMIT 100`, now())
}

// WebhookTrigger 按地址里的随机串找触发器；停用的当作不存在。
func (s *Store) WebhookTrigger(ctx context.Context, tokenHash string) (*WorkflowTrigger, error) {
	list, err := s.queryTriggers(ctx, `WHERE token_hash=? AND enabled=1`, tokenHash)
	if err == nil && len(list) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return list[0], nil
}

// SaveWorkflowTrigger 新建（ID 为 0）或修改触发器。tokenHash 只在新建 webhook 时用。
func (s *Store) SaveWorkflowTrigger(ctx context.Context, ownerID int64, t *WorkflowTrigger, tokenHash string) error {
	return s.lockedWorkflow(ctx, t.WorkflowID, ownerID, func(tx *sql.Tx) error {
		if t.ID == 0 {
			t.CreatedAt = now()
			res, err := tx.ExecContext(ctx, `INSERT INTO workflow_triggers (workflow_id, kind, name, config, token_hash, enabled, next_run_at, created_at)
				VALUES (?,?,?,?,NULLIF(?,''),?,?,?)`, t.WorkflowID, t.Kind, t.Name, string(t.Config), tokenHash, t.Enabled, t.NextRunAt, t.CreatedAt)
			if err != nil {
				return err
			}
			t.ID, err = res.LastInsertId()
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE workflow_triggers SET name=?, config=?, enabled=?, next_run_at=?, last_error='' WHERE id=? AND workflow_id=? AND kind=?`,
			t.Name, string(t.Config), t.Enabled, t.NextRunAt, t.ID, t.WorkflowID, t.Kind)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n > 0 {
			return err
		}
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_triggers WHERE id=? AND workflow_id=? AND kind=?`, t.ID, t.WorkflowID, t.Kind).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *Store) DeleteWorkflowTrigger(ctx context.Context, workflowID, ownerID, id int64) error {
	return s.lockedWorkflow(ctx, workflowID, ownerID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM workflow_triggers WHERE id=? AND workflow_id=?`, id, workflowID)
		return err
	})
}

// FiredWorkflowTrigger 记录一次触发的结果。定时触发同时推进到 next；due 不再是原来的值说明已有别的实例处理过。
func (s *Store) FiredWorkflowTrigger(ctx context.Context, t *WorkflowTrigger, runID int64, message string, next *time.Time) error {
	q, args := `UPDATE workflow_triggers SET last_run_at=?, last_run_id=IF(?>0,?,last_run_id), last_error=?, next_run_at=? WHERE id=?`, []any{now(), runID, runID, message, next, t.ID}
	if t.NextRunAt != nil {
		q, args = q+` AND next_run_at=?`, append(args, *t.NextRunAt)
	}
	_, err := s.db.ExecContext(ctx, q, args...)
	return err
}

func (s *Store) WorkflowConversationByID(ctx context.Context, id int64) (*WorkflowConversation, error) {
	return scanWorkflowConversation(s.db.QueryRowContext(ctx, `SELECT `+workflowConversationColumns+` FROM workflow_conversations WHERE id=?`, id))
}

// WorkflowNode 读取一个节点的输出和错误。
func (s *Store) WorkflowNode(ctx context.Context, runID int64, nodeID string) (*WorkflowNode, error) {
	n := WorkflowNode{NodeID: nodeID}
	var output sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT status, attempt, output, error FROM workflow_node_runs WHERE run_id=? AND node_id=?`, runID, nodeID).Scan(&n.Status, &n.Attempt, &output, &n.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	n.Output = rawJSON(output)
	return &n, err
}
