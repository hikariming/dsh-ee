package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// WorkflowSite 是一个流程的网页。Version 为 0 表示还没有批准。
type WorkflowSite struct {
	WorkflowID     int64     `json:"workflow_id"`
	Token          string    `json:"token"`
	Version        int       `json:"version"`
	Origins        []string  `json:"origins"`
	DailyLimit     int       `json:"daily_limit"`
	PendingVersion int       `json:"pending_version"`
	PendingOrigins []string  `json:"pending_origins"`
	PendingLimit   int       `json:"pending_limit"`
	Note           string    `json:"note"`
	UpdatedAt      time.Time `json:"updated_at"`
	// Access 是谁能打开；Scope 只在 SiteScope 时有意义。
	Access        string `json:"access"`
	Scope         Scope  `json:"scope"`
	PendingAccess string `json:"pending_access"`
	PendingScope  Scope  `json:"pending_scope"`
}

// 网页的可见范围。
const (
	SitePublic = "public" // 拿到网址就能用，不用登录
	SiteOrg    = "org"    // 登录的员工
	SiteScope  = "scope"  // 指定的部门、角色或人
)

const workflowSiteColumns = `workflow_id, token, version, origins, daily_limit, pending_version, pending_origins, pending_limit, note, updated_at, access, scope, pending_access, pending_scope`

func scanWorkflowSite(row interface{ Scan(...any) error }) (*WorkflowSite, error) {
	var v WorkflowSite
	var origins, pending string
	var scope, pendingScope sql.NullString
	err := row.Scan(&v.WorkflowID, &v.Token, &v.Version, &origins, &v.DailyLimit, &v.PendingVersion, &pending, &v.PendingLimit, &v.Note, &v.UpdatedAt,
		&v.Access, &scope, &v.PendingAccess, &pendingScope)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	v.Scope, v.PendingScope = parseScope(scope.String), parseScope(pendingScope.String)
	if err == nil {
		err = json.Unmarshal([]byte(origins), &v.Origins)
	}
	if err == nil {
		err = json.Unmarshal([]byte(pending), &v.PendingOrigins)
	}
	return &v, err
}

func (s *Store) WorkflowSite(ctx context.Context, workflowID int64) (*WorkflowSite, error) {
	return scanWorkflowSite(s.db.QueryRowContext(ctx, `SELECT `+workflowSiteColumns+` FROM workflow_sites WHERE workflow_id=?`, workflowID))
}

// WorkflowSiteByToken 只返回已经批准的。
func (s *Store) WorkflowSiteByToken(ctx context.Context, token string) (*WorkflowSite, error) {
	return scanWorkflowSite(s.db.QueryRowContext(ctx, `SELECT `+workflowSiteColumns+` FROM workflow_sites WHERE token=? AND version>0`, token))
}

func (s *Store) PendingWorkflowSites(ctx context.Context) ([]*WorkflowSite, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+workflowSiteColumns+` FROM workflow_sites WHERE pending_version>0 ORDER BY updated_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*WorkflowSite{}
	for rows.Next() {
		v, err := scanWorkflowSite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// RequestWorkflowSite 提交开通或变更申请；已经开通的在批准前照旧。token 只在第一次用。
func (s *Store) RequestWorkflowSite(ctx context.Context, ownerID int64, v WorkflowSite) error {
	origins, err := json.Marshal(v.PendingOrigins)
	if err != nil {
		return err
	}
	scope, err := scopeText(v.PendingScope)
	if err != nil {
		return err
	}
	return s.lockedWorkflow(ctx, v.WorkflowID, ownerID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO workflow_sites (workflow_id, token, origins, pending_version, pending_origins, pending_limit, pending_access, pending_scope, updated_at) VALUES (?,?,'[]',?,?,?,?,?,?)
			ON DUPLICATE KEY UPDATE pending_version=VALUES(pending_version), pending_origins=VALUES(pending_origins), pending_limit=VALUES(pending_limit), pending_access=VALUES(pending_access), pending_scope=VALUES(pending_scope), note='', updated_at=VALUES(updated_at)`,
			v.WorkflowID, v.Token, v.PendingVersion, string(origins), v.PendingLimit, v.PendingAccess, scope, now())
		return err
	})
}

// ResolveWorkflowSite 批准或拒绝。seen 是管理员看到的那份申请，期间改过就返回 ErrConflict。
func (s *Store) ResolveWorkflowSite(ctx context.Context, seen *WorkflowSite, approve bool, note string) error {
	set := `pending_version=0`
	if approve {
		set = `version=pending_version, origins=pending_origins, daily_limit=pending_limit, access=pending_access, scope=pending_scope, pending_version=0`
	}
	res, err := s.db.ExecContext(ctx, `UPDATE workflow_sites SET `+set+`, note=?, updated_at=? WHERE workflow_id=? AND pending_version=? AND updated_at=?`,
		note, now(), seen.WorkflowID, seen.PendingVersion, seen.UpdatedAt)
	return runtimeAffected(res, err)
}

// DeleteWorkflowSite 立即关闭，原来的地址作废。
func (s *Store) DeleteWorkflowSite(ctx context.Context, workflowID, ownerID int64) error {
	return s.lockedWorkflow(ctx, workflowID, ownerID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM workflow_sites WHERE workflow_id=?`, workflowID)
		return err
	})
}

// WorkflowSuggested 返回已经生成过的推荐问题；没有生成过是 nil。
func (s *Store) WorkflowSuggested(ctx context.Context, messageID int64) ([]string, error) {
	var raw sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT suggested FROM workflow_messages WHERE id=?`, messageID).Scan(&raw); err != nil || !raw.Valid {
		return nil, err
	}
	out := []string{}
	return out, json.Unmarshal([]byte(raw.String), &out)
}

func (s *Store) SetWorkflowSuggested(ctx context.Context, messageID int64, list []string) error {
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE workflow_messages SET suggested=? WHERE id=?`, string(raw), messageID)
	return err
}

// WorkflowRunByKey 按幂等键找自己的运行。
func (s *Store) WorkflowRunByKey(ctx context.Context, ownerID int64, key string) (*WorkflowRun, error) {
	return scanWorkflowRun(s.db.QueryRowContext(ctx, `SELECT `+workflowRunColumns+` FROM workflow_runs WHERE owner_id=? AND idempotency_key=?`, ownerID, key))
}

// ActiveSubRuns 返回一次运行调用的、还没结束的子工作流运行。
func (s *Store) ActiveSubRuns(ctx context.Context, parent int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM workflow_runs WHERE parent_run_id=? AND status IN (?,?,?)`, parent, WorkflowQueued, WorkflowRunning, WorkflowWaiting)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// WorkflowSiteRuns 是免登录网页从 since 起发起的运行数。
func (s *Store) WorkflowSiteRuns(ctx context.Context, workflowID, ownerID int64, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_runs WHERE workflow_id=? AND owner_id=? AND source=? AND created_at>=?`,
		workflowID, ownerID, WorkflowSourceSite, since).Scan(&n)
	return n, err
}
