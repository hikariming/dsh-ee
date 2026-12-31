package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// 工作流的两种用法。
const (
	WorkflowModeFlow = "workflow"
	WorkflowModeChat = "chat"
)

// Workflow 是一个工作流定义。Draft 可以是没写完的流程，只有发布的版本保证有效。
type Workflow struct {
	ID               int64           `json:"id"`
	OwnerID          int64           `json:"owner_id"`
	OwnerName        string          `json:"owner_name"`
	Mode             string          `json:"mode"`
	Name             string          `json:"name"`
	Description      string          `json:"description"`
	Draft            json.RawMessage `json:"draft,omitempty"`
	Layout           json.RawMessage `json:"layout,omitempty"`
	Revision         int64           `json:"revision"`
	PublishedVersion int             `json:"published_version"`
	Scope            Scope           `json:"scope"`
	SharedVersion    int             `json:"shared_version"`
	PendingScope     *Scope          `json:"pending_scope,omitempty"`
	PendingVersion   int             `json:"pending_version,omitempty"`
	ShareNote        string          `json:"share_note,omitempty"`
	// Editors 是协作者；DraftEditor 是上次发布之后改过草稿的那位协作者。
	Editors     []int64 `json:"-"`
	DraftEditor string  `json:"draft_editor,omitempty"`
	// PendingOwner 是等对方接受的转让，0 表示没有。
	PendingOwner int64     `json:"-"`
	Suspended    bool      `json:"suspended"`
	SuspendNote  string    `json:"suspend_note,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// WorkflowVersion 是一次发布，写入后不再修改。
type WorkflowVersion struct {
	Version   int             `json:"version"`
	Spec      json.RawMessage `json:"spec,omitempty"`
	Layout    json.RawMessage `json:"layout,omitempty"`
	Note      string          `json:"note"`
	CreatedBy int64           `json:"created_by"`
	CreatedAt time.Time       `json:"created_at"`
}

// WorkflowSecret 是流程里用的一个密钥；明文只写不读。
type WorkflowSecret struct {
	Name      string    `json:"name"`
	ValueEnc  []byte    `json:"-"`
	Hint      string    `json:"hint"`
	UpdatedAt time.Time `json:"updated_at"`
}

const workflowColumns = `w.id, w.owner_id, COALESCE(u.display_name,''), w.mode, w.name, w.description, w.draft, w.layout, w.revision, w.published_version,
	w.scope, w.shared_version, w.pending_scope, w.pending_version, w.share_note, w.created_at, w.updated_at,
	COALESCE((SELECT GROUP_CONCAT(c.user_id) FROM workflow_collaborators c WHERE c.workflow_id=w.id),''),
	COALESCE((SELECT e.display_name FROM users e WHERE e.id=w.draft_editor),''), w.pending_owner, w.suspended, w.suspend_note`

const workflowFrom = ` FROM workflows w LEFT JOIN users u ON u.id=w.owner_id `

func scanWorkflow(row interface{ Scan(...any) error }) (*Workflow, error) {
	var w Workflow
	var draft, layout, scope, editors string
	var pending sql.NullString
	err := row.Scan(&w.ID, &w.OwnerID, &w.OwnerName, &w.Mode, &w.Name, &w.Description, &draft, &layout, &w.Revision, &w.PublishedVersion,
		&scope, &w.SharedVersion, &pending, &w.PendingVersion, &w.ShareNote, &w.CreatedAt, &w.UpdatedAt,
		&editors, &w.DraftEditor, &w.PendingOwner, &w.Suspended, &w.SuspendNote)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	w.Draft, w.Layout, w.Scope = json.RawMessage(draft), json.RawMessage(layout), parseScope(scope)
	for _, id := range strings.Split(editors, ",") {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			w.Editors = append(w.Editors, n)
		}
	}
	if pending.Valid && w.PendingVersion > 0 {
		s := parseScope(pending.String)
		w.PendingScope = &s
	}
	return &w, nil
}

func (s *Store) CreateWorkflow(ctx context.Context, w Workflow) (*Workflow, error) {
	scope, err := scopeText(Scope{})
	if err != nil {
		return nil, err
	}
	t := now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO workflows (owner_id, mode, name, description, draft, layout, scope, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)`, w.OwnerID, w.Mode, w.Name, w.Description, string(w.Draft), string(w.Layout), scope, t, t)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.Workflow(ctx, id)
}

// Workflow 不判断权限，由调用方按所有者和共享范围检查。
func (s *Store) Workflow(ctx context.Context, id int64) (*Workflow, error) {
	return scanWorkflow(s.db.QueryRowContext(ctx, `SELECT `+workflowColumns+workflowFrom+`WHERE w.id=?`, id))
}

// Workflows 返回自己的、协作的、等自己接手的和已经共享出来的工作流；共享范围由调用方再过滤。
func (s *Store) Workflows(ctx context.Context, userID int64) ([]*Workflow, error) {
	return s.listWorkflows(ctx, `WHERE w.owner_id=? OR w.pending_owner=? OR w.shared_version>0 OR w.id IN (SELECT workflow_id FROM workflow_collaborators WHERE user_id=?)
		ORDER BY w.updated_at DESC, w.id DESC`, userID, userID, userID)
}

// PendingWorkflowShares 返回等管理员处理的共享申请。
func (s *Store) PendingWorkflowShares(ctx context.Context) ([]*Workflow, error) {
	return s.listWorkflows(ctx, `WHERE w.pending_version>0 ORDER BY w.updated_at, w.id`)
}

func (s *Store) listWorkflows(ctx context.Context, where string, args ...any) ([]*Workflow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+workflowColumns+workflowFrom+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Workflow{}
	for rows.Next() {
		w, err := scanWorkflow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// SaveWorkflow 保存草稿；revision 不是最新时返回 ErrConflict，避免两个窗口互相覆盖。editor 是保存的人，由调用方确认能编辑。
func (s *Store) SaveWorkflow(ctx context.Context, w *Workflow, editor int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE workflows SET name=?, description=?, draft=?, layout=?, revision=revision+1, updated_at=?, draft_editor=IF(owner_id=?, draft_editor, ?)
		WHERE id=? AND owner_id=? AND revision=?`, w.Name, w.Description, string(w.Draft), string(w.Layout), now(), editor, editor, w.ID, w.OwnerID, w.Revision)
	return runtimeAffected(res, err)
}

// PublishWorkflow 把 revision 对应的草稿发布成新版本，返回版本号。
func (s *Store) PublishWorkflow(ctx context.Context, id, ownerID, revision int64, note string) (int, error) {
	version := 0
	err := s.lockedWorkflow(ctx, id, ownerID, func(tx *sql.Tx) error {
		var current int64
		if err := tx.QueryRowContext(ctx, `SELECT revision, published_version FROM workflows WHERE id=?`, id).Scan(&current, &version); err != nil {
			return err
		}
		if current != revision {
			return ErrConflict
		}
		version++
		t := now()
		if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_versions (workflow_id, version, spec, layout, note, created_by, created_at)
			SELECT id, ?, draft, layout, ?, ?, ? FROM workflows WHERE id=?`, version, note, ownerID, t, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE workflows SET published_version=?, draft_editor=0, updated_at=? WHERE id=?`, version, t, id)
		return err
	})
	return version, err
}

func (s *Store) WorkflowVersion(ctx context.Context, id int64, version int) (*WorkflowVersion, error) {
	var v WorkflowVersion
	var spec, layout string
	err := s.db.QueryRowContext(ctx, `SELECT version, spec, layout, note, created_by, created_at FROM workflow_versions WHERE workflow_id=? AND version=?`,
		id, version).Scan(&v.Version, &spec, &layout, &v.Note, &v.CreatedBy, &v.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	v.Spec, v.Layout = json.RawMessage(spec), json.RawMessage(layout)
	return &v, err
}

// WorkflowVersions 从新到旧列出版本，不带流程内容。
func (s *Store) WorkflowVersions(ctx context.Context, id int64) ([]WorkflowVersion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT version, note, created_by, created_at FROM workflow_versions WHERE workflow_id=? ORDER BY version DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkflowVersion{}
	for rows.Next() {
		var v WorkflowVersion
		if err := rows.Scan(&v.Version, &v.Note, &v.CreatedBy, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// RequestWorkflowShare 申请把某个已发布版本共享到 scope。
func (s *Store) RequestWorkflowShare(ctx context.Context, id, ownerID int64, version int, scope Scope) error {
	text, err := scopeText(scope)
	if err != nil {
		return err
	}
	return s.lockedWorkflow(ctx, id, ownerID, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_versions WHERE workflow_id=? AND version=?`, id, version).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		_, err := tx.ExecContext(ctx, `UPDATE workflows SET pending_scope=?, pending_version=?, share_note='', updated_at=? WHERE id=?`, text, version, now(), id)
		return err
	})
}

// ResolveWorkflowShare 批准或驳回申请。version 和 scope 必须与管理员看到的一致，否则返回 ErrConflict。
func (s *Store) ResolveWorkflowShare(ctx context.Context, id int64, version int, scope Scope, approve bool, note string) error {
	text, err := scopeText(scope)
	if err != nil {
		return err
	}
	set := `share_note=?`
	if approve {
		set += `, scope=pending_scope, shared_version=pending_version`
	}
	res, err := s.db.ExecContext(ctx, `UPDATE workflows SET `+set+`, pending_scope=NULL, pending_version=0, updated_at=?
		WHERE id=? AND pending_version=? AND pending_scope=?`, note, now(), id, version, text)
	return runtimeAffected(res, err)
}

// StopWorkflowShare 立即停止共享并撤回申请。
func (s *Store) StopWorkflowShare(ctx context.Context, id, ownerID int64) error {
	text, err := scopeText(Scope{})
	if err != nil {
		return err
	}
	return s.lockedWorkflow(ctx, id, ownerID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE workflows SET scope=?, shared_version=0, pending_scope=NULL, pending_version=0, updated_at=? WHERE id=?`, text, now(), id)
		return err
	})
}

// DeleteWorkflow 删除定义、版本和密钥。运行记录自带流程快照，仍然保留；有未结束的运行时返回 ErrConflict。
func (s *Store) DeleteWorkflow(ctx context.Context, id, ownerID int64) error {
	return s.lockedWorkflow(ctx, id, ownerID, func(tx *sql.Tx) error {
		var active int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_runs WHERE workflow_id=? AND status IN (?,?,?)`,
			id, WorkflowQueued, WorkflowRunning, WorkflowWaiting).Scan(&active); err != nil {
			return err
		}
		if active > 0 {
			return ErrConflict
		}
		for _, q := range []string{
			`DELETE FROM workflow_secrets WHERE workflow_id=?`,
			`DELETE FROM workflow_versions WHERE workflow_id=?`,
			`DELETE FROM workflow_triggers WHERE workflow_id=?`,
			`DELETE FROM workflow_api_keys WHERE workflow_id=?`,
			`DELETE FROM workflow_sites WHERE workflow_id=?`,
			`DELETE FROM workflow_collaborators WHERE workflow_id=?`,
			`DELETE FROM workflow_messages WHERE conversation_id IN (SELECT id FROM workflow_conversations WHERE workflow_id=?)`,
			`DELETE FROM workflow_conversations WHERE workflow_id=?`,
			`DELETE FROM workflows WHERE id=?`,
		} {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// lockedWorkflow 锁住自己的工作流再执行 fn；不是自己的返回 ErrNotFound。
func (s *Store) lockedWorkflow(ctx context.Context, id, ownerID int64, fn func(*sql.Tx) error) error {
	return s.workflowTx(ctx, func(tx *sql.Tx) error {
		var got int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM workflows WHERE id=? AND owner_id=? FOR UPDATE`, id, ownerID).Scan(&got)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return fn(tx)
	})
}

func (s *Store) SaveWorkflowSecret(ctx context.Context, id, ownerID int64, v WorkflowSecret) error {
	return s.lockedWorkflow(ctx, id, ownerID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO workflow_secrets (workflow_id, name, value_enc, hint, updated_at) VALUES (?,?,?,?,?)
			ON DUPLICATE KEY UPDATE value_enc=VALUES(value_enc), hint=VALUES(hint), updated_at=VALUES(updated_at)`, id, v.Name, v.ValueEnc, v.Hint, now())
		return err
	})
}

func (s *Store) DeleteWorkflowSecret(ctx context.Context, id, ownerID int64, name string) error {
	return s.lockedWorkflow(ctx, id, ownerID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM workflow_secrets WHERE workflow_id=? AND name=?`, id, name)
		return err
	})
}

func (s *Store) WorkflowSecrets(ctx context.Context, id int64) ([]WorkflowSecret, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, value_enc, hint, updated_at FROM workflow_secrets WHERE workflow_id=? ORDER BY name`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkflowSecret{}
	for rows.Next() {
		var v WorkflowSecret
		if err := rows.Scan(&v.Name, &v.ValueEnc, &v.Hint, &v.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// WorkflowRunSummary 是运行列表里的一行，不带流程、输入和输出。
type WorkflowRunSummary struct {
	ID         int64      `json:"id"`
	WorkflowID int64      `json:"workflow_id"`
	Version    int        `json:"version"`
	Source     string     `json:"source"`
	Status     string     `json:"status"`
	Error      string     `json:"error"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// WorkflowRuns 从新到旧列出自己的运行；before 是上一页最后一条的 id，workflowID、status 为空值时不限。
func (s *Store) WorkflowRuns(ctx context.Context, ownerID, workflowID int64, status string, before int64, limit int) ([]WorkflowRunSummary, error) {
	q, args := `SELECT id, workflow_id, version, source, status, error, created_at, finished_at FROM workflow_runs WHERE owner_id=?`, []any{ownerID}
	if workflowID > 0 {
		q, args = q+` AND workflow_id=?`, append(args, workflowID)
	}
	if status != "" {
		q, args = q+` AND status=?`, append(args, status)
	}
	if before > 0 {
		q, args = q+` AND id<?`, append(args, before)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkflowRunSummary{}
	for rows.Next() {
		var r WorkflowRunSummary
		if err := rows.Scan(&r.ID, &r.WorkflowID, &r.Version, &r.Source, &r.Status, &r.Error, &r.CreatedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
