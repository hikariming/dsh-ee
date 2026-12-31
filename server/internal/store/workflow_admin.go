package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ErrWorkflowBusy 表示还有外部调用没结束，现在不能换所有者。
var ErrWorkflowBusy = errors.New("workflow has active external runs")

// WorkflowMember 是协作者或转让对象，只带界面要显示的内容。
type WorkflowMember struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
}

func (s *Store) WorkflowCollaborators(ctx context.Context, id int64) ([]WorkflowMember, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT u.id, u.display_name, u.username FROM workflow_collaborators c JOIN users u ON u.id=c.user_id WHERE c.workflow_id=? ORDER BY c.created_at, u.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkflowMember{}
	for rows.Next() {
		var m WorkflowMember
		if err := rows.Scan(&m.ID, &m.Name, &m.Username); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// AddWorkflowCollaborator 重复添加没有影响；已经有 limit 个时返回 ErrConflict。
func (s *Store) AddWorkflowCollaborator(ctx context.Context, id, ownerID, userID int64, limit int) error {
	return s.lockedWorkflow(ctx, id, ownerID, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_collaborators WHERE workflow_id=? AND user_id<>?`, id, userID).Scan(&n); err != nil {
			return err
		}
		if n >= limit {
			return ErrConflict
		}
		_, err := tx.ExecContext(ctx, `INSERT IGNORE INTO workflow_collaborators (workflow_id, user_id, created_at) VALUES (?,?,?)`, id, userID, now())
		return err
	})
}

func (s *Store) RemoveWorkflowCollaborator(ctx context.Context, id, ownerID, userID int64) error {
	return s.lockedWorkflow(ctx, id, ownerID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM workflow_collaborators WHERE workflow_id=? AND user_id=?`, id, userID)
		return err
	})
}

// OfferWorkflow 提出把工作流转给 to，等对方接受；to 为 0 表示撤回。
func (s *Store) OfferWorkflow(ctx context.Context, id, ownerID, to int64) error {
	return s.lockedWorkflow(ctx, id, ownerID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE workflows SET pending_owner=? WHERE id=?`, to, id)
		return err
	})
}

// DeclineWorkflow 拒绝接手。
func (s *Store) DeclineWorkflow(ctx context.Context, id, userID int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE workflows SET pending_owner=0 WHERE id=? AND pending_owner=?`, id, userID)
	return runtimeAffected(res, err)
}

// AcceptWorkflow 接手工作流。published 和 site 是接手的人看到的版本，和现在不一致时返回 ErrConflict。
// 外部调用的对话和已结束的运行一起转过去，调用方能接着查；员工自己的运行仍归各人。
func (s *Store) AcceptWorkflow(ctx context.Context, id, userID int64, published, site int) error {
	return s.workflowTx(ctx, func(tx *sql.Tx) error {
		var owner, pending int64
		var version int
		err := tx.QueryRowContext(ctx, `SELECT owner_id, pending_owner, published_version FROM workflows WHERE id=? FOR UPDATE`, id).Scan(&owner, &pending, &version)
		if errors.Is(err, sql.ErrNoRows) || err == nil && pending != userID {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var live int
		if err := tx.QueryRowContext(ctx, `SELECT version FROM workflow_sites WHERE workflow_id=? FOR UPDATE`, id).Scan(&live); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if version != published || live != site {
			return ErrConflict
		}
		var active int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_runs WHERE workflow_id=? AND owner_id=? AND source IN (?,?) AND status IN (?,?,?)`,
			id, owner, WorkflowSourceKey, WorkflowSourceSite, WorkflowQueued, WorkflowRunning, WorkflowWaiting).Scan(&active); err != nil {
			return err
		}
		if active > 0 {
			return ErrWorkflowBusy
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET owner_id=?, idempotency_key=NULL WHERE workflow_id=? AND owner_id=? AND source IN (?,?)`,
			userID, id, owner, WorkflowSourceKey, WorkflowSourceSite); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workflow_conversations SET owner_id=? WHERE workflow_id=? AND owner_id=? AND end_user<>''`, userID, id, owner); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM workflow_collaborators WHERE workflow_id=? AND user_id=?`, id, userID); err != nil {
			return err
		}
		// 原所有者还没批下来的网页申请作废：接手的人没有看过那个版本。
		if _, err := tx.ExecContext(ctx, `UPDATE workflow_sites SET pending_version=0, updated_at=? WHERE workflow_id=? AND pending_version>0`, now(), id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE workflows SET owner_id=?, pending_owner=0, updated_at=? WHERE id=?`, userID, now(), id)
		return err
	})
}

// SuspendWorkflow 停用或恢复，返回停用时还没结束的运行，由调用方逐个取消。
func (s *Store) SuspendWorkflow(ctx context.Context, id int64, suspended bool, note string) ([]WorkflowRun, error) {
	active := []WorkflowRun{}
	err := s.workflowTx(ctx, func(tx *sql.Tx) error {
		active = active[:0]
		var got int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM workflows WHERE id=? FOR UPDATE`, id).Scan(&got)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workflows SET suspended=?, suspend_note=? WHERE id=?`, suspended, note, id); err != nil || !suspended {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, owner_id FROM workflow_runs WHERE workflow_id=? AND status IN (?,?,?)`, id, WorkflowQueued, WorkflowRunning, WorkflowWaiting)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r WorkflowRun
			if err := rows.Scan(&r.ID, &r.OwnerID); err != nil {
				return err
			}
			active = append(active, r)
		}
		return rows.Err()
	})
	return active, err
}

// WorkflowSummary 是管理员看到的一条：只有用量和开放情况，没有流程内容和运行数据。
type WorkflowSummary struct {
	ID               int64      `json:"id"`
	Name             string     `json:"name"`
	Mode             string     `json:"mode"`
	OwnerName        string     `json:"owner_name"`
	OwnerActive      bool       `json:"owner_active"`
	PendingOwner     string     `json:"pending_owner,omitempty"`
	PublishedVersion int        `json:"published_version"`
	SharedVersion    int        `json:"shared_version"`
	SiteAccess       string     `json:"site_access,omitempty"`
	Keys             int        `json:"keys"`
	Triggers         int        `json:"triggers"`
	Runs             int        `json:"runs"`
	Failed           int        `json:"failed"`
	LastRunAt        *time.Time `json:"last_run_at"`
	Suspended        bool       `json:"suspended"`
	SuspendNote      string     `json:"suspend_note,omitempty"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// WorkflowSummaries 按编号从新到旧分页；search 匹配名称和所有者，用量从 since 开始算。
func (s *Store) WorkflowSummaries(ctx context.Context, search string, before int64, since time.Time, limit int) ([]WorkflowSummary, error) {
	where, args := `WHERE 1=1`, []any{}
	if before > 0 {
		where, args = where+` AND w.id<?`, append(args, before)
	}
	if search != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(search) + "%"
		where, args = where+` AND (w.name LIKE ? OR u.display_name LIKE ? OR u.username LIKE ?)`, append(args, like, like, like)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT w.id, w.name, w.mode, COALESCE(u.display_name,''), COALESCE(u.disabled=0,0), COALESCE(p.display_name,''), w.published_version, w.shared_version,
		COALESCE((SELECT access FROM workflow_sites x WHERE x.workflow_id=w.id AND x.version>0),''),
		(SELECT COUNT(*) FROM workflow_api_keys k WHERE k.workflow_id=w.id),
		(SELECT COUNT(*) FROM workflow_triggers t WHERE t.workflow_id=w.id AND t.enabled=1),
		w.suspended, w.suspend_note, w.updated_at
		FROM workflows w LEFT JOIN users u ON u.id=w.owner_id LEFT JOIN users p ON p.id=w.pending_owner `+where+` ORDER BY w.id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out, at := []WorkflowSummary{}, map[int64]int{}
	for rows.Next() {
		var v WorkflowSummary
		if err := rows.Scan(&v.ID, &v.Name, &v.Mode, &v.OwnerName, &v.OwnerActive, &v.PendingOwner, &v.PublishedVersion, &v.SharedVersion, &v.SiteAccess,
			&v.Keys, &v.Triggers, &v.Suspended, &v.SuspendNote, &v.UpdatedAt); err != nil {
			return nil, err
		}
		at[v.ID] = len(out)
		out = append(out, v)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	ids := []any{WorkflowFailed, since}
	for _, v := range out {
		ids = append(ids, v.ID)
	}
	stats, err := s.db.QueryContext(ctx, `SELECT workflow_id, COUNT(*), COALESCE(SUM(status=?),0), MAX(created_at) FROM workflow_runs
		WHERE created_at>=? AND workflow_id IN (?`+strings.Repeat(",?", len(out)-1)+`) GROUP BY workflow_id`, ids...)
	if err != nil {
		return nil, err
	}
	defer stats.Close()
	for stats.Next() {
		var id int64
		var runs, failed int
		var last time.Time
		if err := stats.Scan(&id, &runs, &failed, &last); err != nil {
			return nil, err
		}
		v := &out[at[id]]
		v.Runs, v.Failed, v.LastRunAt = runs, failed, &last
	}
	return out, stats.Err()
}
