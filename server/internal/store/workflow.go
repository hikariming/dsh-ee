package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// 工作流运行和节点的状态，见 docs/workflow-engine.md §4.4。
const (
	WorkflowQueued    = "queued"
	WorkflowPending   = "pending"
	WorkflowRunning   = "running"
	WorkflowWaiting   = "waiting"
	WorkflowUnknown   = "unknown"
	WorkflowSucceeded = "succeeded"
	WorkflowFailed    = "failed"
	WorkflowCanceled  = "canceled"
	WorkflowSkipped   = "skipped"

	// 运行是怎么发起的。
	WorkflowSourceAPI   = "api"
	WorkflowSourceDebug = "debug"
	WorkflowSourceWeb   = "web"
	WorkflowSourceTimer = "schedule"
	WorkflowSourceHook  = "webhook"
	WorkflowSourceKey   = "key"
	WorkflowSourceSite  = "site" // 免登录网页
	WorkflowSourceSub   = "sub"  // 被另一个流程或模型当工具调用

	// WorkflowActiveLimit 是每位员工未结束的运行上限。
	WorkflowActiveLimit = 20
	// WorkflowTriggeredLimit 是由定时、webhook 和 API 发起的未结束运行上限。
	WorkflowTriggeredLimit = 500
)

// workflowTriggered 是不由员工本人当场发起的来源。
var workflowTriggered = []string{WorkflowSourceTimer, WorkflowSourceHook, WorkflowSourceKey, WorkflowSourceSite, WorkflowSourceSub}

// ErrWorkflowSuspended 表示管理员停用了这个工作流。
var ErrWorkflowSuspended = errors.New("workflow suspended")

// ErrWorkflowMoved 表示准备运行的这一刻换了所有者，重新发起就好。
var ErrWorkflowMoved = errors.New("workflow owner changed")

// ErrWorkflowQueueFull 表示这位员工未结束的运行已达上限。
var ErrWorkflowQueueFull = errors.New("workflow run limit reached")

// WorkflowRun 是一次运行。Epoch 只在领取时变化，写入时用它证明自己仍是当前执行者。
type WorkflowRun struct {
	ID             int64           `json:"id"`
	OwnerID        int64           `json:"-"`
	WorkflowID     int64           `json:"workflow_id"`
	Version        int             `json:"version"`
	Source         string          `json:"source"`
	Status         string          `json:"status"`
	Spec           json.RawMessage `json:"spec,omitempty"`
	Inputs         json.RawMessage `json:"inputs"`
	Outputs        json.RawMessage `json:"outputs"`
	Error          string          `json:"error"`
	IdempotencyKey string          `json:"-"`
	Epoch          int64           `json:"-"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	FinishedAt     *time.Time      `json:"finished_at,omitempty"`
	Context        json.RawMessage `json:"-"`
	// EndUser 是通过 API 接入时对方系统里的用户标识。
	EndUser string `json:"-"`
	// ParentRunID 是调用它的运行；Depth 是调用的层数。
	ParentRunID int64           `json:"parent_run_id,omitempty"`
	Depth       int             `json:"-"`
	Conv        json.RawMessage `json:"-"`
	// Mocks 只在创建时用：这些节点直接当作已完成，不会执行。
	Mocks map[string]json.RawMessage `json:"-"`
}

// WorkflowNode 是运行里一个节点的当前状态。
type WorkflowNode struct {
	NodeID  string          `json:"node_id"`
	Status  string          `json:"status"`
	Attempt int             `json:"attempt"`
	Input   json.RawMessage `json:"input"`
	Output  json.RawMessage `json:"output"`
	Error   string          `json:"error"`
	// Wait 是等人处理时要展示的内容，Resume 是人的回应；WaitUntil 到了还没人处理就按超时继续。
	Wait      json.RawMessage `json:"wait,omitempty"`
	Resume    json.RawMessage `json:"resume,omitempty"`
	WaitUntil *time.Time      `json:"wait_until,omitempty"`
	// Assignees 只在写入时用：谁能处理。
	Assignees  []int64    `json:"-"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// WorkflowEvent 是一次状态变化；NodeID 为空表示整个运行。
type WorkflowEvent struct {
	ID        int64     `json:"id"`
	NodeID    string    `json:"node_id,omitempty"`
	Status    string    `json:"status"`
	Attempt   int       `json:"attempt"`
	Epoch     int64     `json:"epoch"`
	CreatedAt time.Time `json:"created_at"`
}

const workflowRunColumns = `id, owner_id, workflow_id, version, source, status, spec, inputs, outputs, error, COALESCE(idempotency_key,''), epoch, created_at, updated_at, finished_at, context, conv, end_user, parent_run_id, depth`

func scanWorkflowRun(row interface{ Scan(...any) error }) (*WorkflowRun, error) {
	var r WorkflowRun
	var spec, inputs string
	var outputs, runContext, conv sql.NullString
	err := row.Scan(&r.ID, &r.OwnerID, &r.WorkflowID, &r.Version, &r.Source, &r.Status, &spec, &inputs, &outputs, &r.Error, &r.IdempotencyKey, &r.Epoch, &r.CreatedAt, &r.UpdatedAt, &r.FinishedAt, &runContext, &conv, &r.EndUser, &r.ParentRunID, &r.Depth)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.Context, r.Conv = rawJSON(runContext), rawJSON(conv)
	r.Spec, r.Inputs, r.Outputs = json.RawMessage(spec), json.RawMessage(inputs), rawJSON(outputs)
	return &r, nil
}

func rawJSON(v sql.NullString) json.RawMessage {
	if !v.Valid {
		return nil
	}
	return json.RawMessage(v.String)
}

func jsonParam(v json.RawMessage) any {
	if v == nil {
		return nil
	}
	return string(v)
}

// CreateWorkflowRun 提交一次运行。同一幂等键重复提交同样的内容返回原来那条，内容不同返回 ErrConflict。
func (s *Store) CreateWorkflowRun(ctx context.Context, r WorkflowRun) (*WorkflowRun, error) {
	return s.createWorkflowRun(ctx, r, nil)
}

// createWorkflowRun 的 also 在同一个事务里执行，用来把消息和运行一起建好。
func (s *Store) createWorkflowRun(ctx context.Context, r WorkflowRun, also func(tx *sql.Tx, id int64) error) (*WorkflowRun, error) {
	var id int64
	if r.Source == "" {
		r.Source = WorkflowSourceAPI
	}
	err := s.workflowTx(ctx, func(tx *sql.Tx) error {
		// 锁住员工这一行，让同一个人的并发提交串行，上限和幂等判断才准确。
		var owner int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=? FOR UPDATE`, r.OwnerID).Scan(&owner); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if r.IdempotencyKey != "" {
			old, err := scanWorkflowRun(tx.QueryRowContext(ctx, `SELECT `+workflowRunColumns+` FROM workflow_runs
				WHERE owner_id=? AND idempotency_key=? FOR UPDATE`, r.OwnerID, r.IdempotencyKey))
			if err == nil {
				if old.WorkflowID != r.WorkflowID || string(old.Spec) != string(r.Spec) || string(old.Inputs) != string(r.Inputs) {
					return ErrConflict
				}
				id = old.ID
				return nil
			}
			if !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		// 停用和转让都先锁这一行，所以这里读到的状态在提交前不会变。
		if r.WorkflowID > 0 {
			var suspended bool
			var current int64
			err := tx.QueryRowContext(ctx, `SELECT suspended, owner_id FROM workflows WHERE id=? FOR UPDATE`, r.WorkflowID).Scan(&suspended, &current)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return ErrNotFound
			case err != nil:
				return err
			case suspended:
				return ErrWorkflowSuspended
			case r.Source != WorkflowSourceSub && slices.Contains(workflowTriggered, r.Source) && current != r.OwnerID:
				return ErrWorkflowMoved // 不能再用原来那位的身份运行
			}
		}
		// 人在网页上发起的和系统触发的分开计数：触发积压时，本人仍然能调试。
		var active int
		limit, same := WorkflowActiveLimit, "NOT IN"
		if slices.Contains(workflowTriggered, r.Source) {
			limit, same = WorkflowTriggeredLimit, "IN"
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_runs WHERE owner_id=? AND status IN (?,?,?) AND source `+same+` (?,?,?,?,?)`,
			r.OwnerID, WorkflowQueued, WorkflowRunning, WorkflowWaiting, WorkflowSourceTimer, WorkflowSourceHook, WorkflowSourceKey, WorkflowSourceSite, WorkflowSourceSub).Scan(&active); err != nil {
			return err
		}
		if active >= limit {
			return ErrWorkflowQueueFull
		}
		t := now()
		res, err := tx.ExecContext(ctx, `INSERT INTO workflow_runs (owner_id, workflow_id, version, source, status, spec, inputs, context, end_user, parent_run_id, depth, error, idempotency_key, created_at, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,'',NULLIF(?,''),?,?)`, r.OwnerID, r.WorkflowID, r.Version, r.Source, WorkflowQueued, string(r.Spec), string(r.Inputs), jsonParam(r.Context), r.EndUser, r.ParentRunID, r.Depth, r.IdempotencyKey, t, t)
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		for node, output := range r.Mocks {
			if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_node_runs (run_id, node_id, status, attempt, output, error, finished_at) VALUES (?,?,?,0,?,'',?)`,
				id, node, WorkflowSucceeded, string(output), t); err != nil {
				return err
			}
		}
		if also != nil {
			if err := also(tx, id); err != nil {
				return err
			}
		}
		return appendWorkflowEvent(ctx, tx, id, "", WorkflowQueued, 0, 0)
	})
	if err != nil {
		return nil, err
	}
	return s.WorkflowRun(ctx, id, r.OwnerID)
}

// WorkflowRun 读取自己的一次运行。
func (s *Store) WorkflowRun(ctx context.Context, id, ownerID int64) (*WorkflowRun, error) {
	return scanWorkflowRun(s.db.QueryRowContext(ctx, `SELECT `+workflowRunColumns+` FROM workflow_runs WHERE id=? AND owner_id=?`, id, ownerID))
}

// WorkflowNodes 返回一次运行里已经有状态的节点。
func (s *Store) WorkflowNodes(ctx context.Context, runID int64) ([]WorkflowNode, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT node_id, status, attempt, input, output, error, started_at, finished_at, wait_spec, resume_data, wait_until
		FROM workflow_node_runs WHERE run_id=? ORDER BY node_id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkflowNode{}
	for rows.Next() {
		var n WorkflowNode
		var input, output, wait, resume sql.NullString
		if err := rows.Scan(&n.NodeID, &n.Status, &n.Attempt, &input, &output, &n.Error, &n.StartedAt, &n.FinishedAt, &wait, &resume, &n.WaitUntil); err != nil {
			return nil, err
		}
		n.Input, n.Output, n.Wait, n.Resume = rawJSON(input), rawJSON(output), rawJSON(wait), rawJSON(resume)
		out = append(out, n)
	}
	return out, rows.Err()
}

// WorkflowEvents 按发生顺序返回一次运行的状态变化。
func (s *Store) WorkflowEvents(ctx context.Context, runID int64) ([]WorkflowEvent, error) {
	// TiDB 多实例的自增 ID 不保证全局递增，先按时间排。
	rows, err := s.db.QueryContext(ctx, `SELECT id, node_id, status, attempt, epoch, created_at
		FROM workflow_events WHERE run_id=? ORDER BY created_at, id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkflowEvent{}
	for rows.Next() {
		var e WorkflowEvent
		if err := rows.Scan(&e.ID, &e.NodeID, &e.Status, &e.Attempt, &e.Epoch, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ClaimWorkflowRun 领取一次排队中、或执行者已失联（租约到期）的运行；没有时返回 ErrNotFound。
func (s *Store) ClaimWorkflowRun(ctx context.Context, ttl time.Duration) (*WorkflowRun, error) {
	for {
		t := now()
		r, err := scanWorkflowRun(s.db.QueryRowContext(ctx, `SELECT `+workflowRunColumns+` FROM workflow_runs
			WHERE status=? OR (status=? AND lease_until<=?) ORDER BY id LIMIT 1`, WorkflowQueued, WorkflowRunning, t))
		if err != nil {
			return nil, err
		}
		err = s.workflowTx(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET status=?, epoch=epoch+1, lease_until=?, updated_at=?
				WHERE id=? AND epoch=? AND (status=? OR (status=? AND lease_until<=?))`,
				WorkflowRunning, t.Add(ttl), t, r.ID, r.Epoch, WorkflowQueued, WorkflowRunning, t)
			if err := runtimeAffected(res, err); err != nil {
				return err
			}
			return appendWorkflowEvent(ctx, tx, r.ID, "", WorkflowRunning, 0, r.Epoch+1)
		})
		if errors.Is(err, ErrConflict) {
			continue // 被别的实例抢先，看下一条
		}
		if err != nil {
			return nil, err
		}
		r.Status, r.Epoch, r.UpdatedAt = WorkflowRunning, r.Epoch+1, t
		return r, nil
	}
}

// RenewWorkflowRun 续租；运行已被接管、取消或结束时返回 ErrConflict。
func (s *Store) RenewWorkflowRun(ctx context.Context, r *WorkflowRun, ttl time.Duration) error {
	return s.workflowFenced(ctx, r, func(tx *sql.Tx, t time.Time) error {
		_, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET lease_until=? WHERE id=?`, t.Add(ttl), r.ID)
		return err
	})
}

// ReleaseWorkflowRun 正常停机时让出租约，其他实例可以马上接手。
func (s *Store) ReleaseWorkflowRun(ctx context.Context, r *WorkflowRun) error {
	return s.workflowFenced(ctx, r, func(tx *sql.Tx, t time.Time) error {
		_, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET lease_until=?, updated_at=? WHERE id=?`, t, t, r.ID)
		return err
	})
}

// SaveWorkflowNode 写入节点的新状态并记一条事件。
func (s *Store) SaveWorkflowNode(ctx context.Context, r *WorkflowRun, n *WorkflowNode) error {
	return s.workflowFenced(ctx, r, func(tx *sql.Tx, t time.Time) error {
		if n.Status == WorkflowRunning {
			n.StartedAt, n.FinishedAt = &t, nil
		} else if n.Status != WorkflowWaiting {
			n.FinishedAt = &t
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_node_runs (run_id, node_id, status, attempt, input, output, error, started_at, finished_at, wait_spec, resume_data, wait_until)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE status=VALUES(status), attempt=VALUES(attempt), input=VALUES(input),
			output=VALUES(output), error=VALUES(error), started_at=VALUES(started_at), finished_at=VALUES(finished_at),
			wait_spec=VALUES(wait_spec), resume_data=VALUES(resume_data), wait_until=VALUES(wait_until)`,
			r.ID, n.NodeID, n.Status, n.Attempt, jsonParam(n.Input), jsonParam(n.Output), n.Error, n.StartedAt, n.FinishedAt,
			jsonParam(n.Wait), jsonParam(n.Resume), n.WaitUntil); err != nil {
			return err
		}
		if n.Status == WorkflowWaiting {
			for _, user := range n.Assignees {
				if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_assignees (run_id, node_id, user_id) VALUES (?,?,?)
					ON DUPLICATE KEY UPDATE user_id=user_id`, r.ID, n.NodeID, user); err != nil {
					return err
				}
			}
		}
		return appendWorkflowEvent(ctx, tx, r.ID, n.NodeID, n.Status, n.Attempt, r.Epoch)
	})
}

// FinishWorkflowRun 结束或挂起（waiting）一次运行；失败时还在跑的节点一并标成取消。
func (s *Store) FinishWorkflowRun(ctx context.Context, r *WorkflowRun, status string, outputs json.RawMessage, message string) error {
	return s.workflowFenced(ctx, r, func(tx *sql.Tx, t time.Time) error {
		var finished *time.Time
		if status == WorkflowWaiting {
			// 推进其他分支的这段时间里，可能已经有人处理了某个节点，那就不挂起，接着排队。
			var answered int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_node_runs WHERE run_id=? AND status=? AND resume_data IS NOT NULL`,
				r.ID, WorkflowPending).Scan(&answered); err != nil {
				return err
			}
			if answered > 0 {
				status = WorkflowQueued
			}
		} else {
			finished = &t
			if err := cancelWorkflowNodes(ctx, tx, r.ID, r.Epoch, t); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET status=?, outputs=?, error=?, conv=?, lease_until=NULL, updated_at=?, finished_at=? WHERE id=?`,
			status, jsonParam(outputs), message, jsonParam(r.Conv), t, finished, r.ID); err != nil {
			return err
		}
		if finished != nil {
			if _, err := tx.ExecContext(ctx, `DELETE FROM workflow_deltas WHERE run_id=?`, r.ID); err != nil {
				return err
			}
		}
		return appendWorkflowEvent(ctx, tx, r.ID, "", status, 0, r.Epoch)
	})
}

// CancelWorkflowRun 取消自己的一次未结束的运行；已经结束的返回 ErrConflict。
func (s *Store) CancelWorkflowRun(ctx context.Context, id, ownerID int64) error {
	return s.workflowTx(ctx, func(tx *sql.Tx) error {
		r, err := lockWorkflowRun(ctx, tx, id, ownerID)
		if err != nil {
			return err
		}
		if r.Status != WorkflowQueued && r.Status != WorkflowRunning && r.Status != WorkflowWaiting {
			return ErrConflict
		}
		t := now()
		if err := cancelWorkflowNodes(ctx, tx, id, r.Epoch, t); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET status=?, lease_until=NULL, updated_at=?, finished_at=? WHERE id=?`,
			WorkflowCanceled, t, t, id); err != nil {
			return err
		}
		return appendWorkflowEvent(ctx, tx, id, "", WorkflowCanceled, 0, r.Epoch)
	})
}

// ResolveWorkflowNode 由所有者处理一个结果未知的节点，然后让运行重新排队。
// status 只能是 pending（重试）、succeeded（用 output 当结果）或 failed。
func (s *Store) ResolveWorkflowNode(ctx context.Context, id, ownerID int64, nodeID, status string, output json.RawMessage) error {
	message := ""
	switch status {
	case WorkflowPending, WorkflowSucceeded:
	case WorkflowFailed:
		message = "人工判定失败"
	default:
		return ErrConflict
	}
	return s.workflowTx(ctx, func(tx *sql.Tx) error {
		r, err := lockWorkflowRun(ctx, tx, id, ownerID)
		if err != nil {
			return err
		}
		var current string
		var attempt int
		err = tx.QueryRowContext(ctx, `SELECT status, attempt FROM workflow_node_runs WHERE run_id=? AND node_id=?`, id, nodeID).Scan(&current, &attempt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		// 运行还在推进其他分支时也可能已有 unknown 节点；等它停下来（waiting）再处理，不和执行者抢写。
		// 同时有多个 unknown 时，处理完第一个运行就会排队，其余的等它再次停下。
		if r.Status != WorkflowWaiting || current != WorkflowUnknown {
			return ErrConflict
		}
		t := now()
		if _, err := tx.ExecContext(ctx, `UPDATE workflow_node_runs SET status=?, output=?, error=?, finished_at=? WHERE run_id=? AND node_id=?`,
			status, jsonParam(output), message, t, id, nodeID); err != nil {
			return err
		}
		if err := appendWorkflowEvent(ctx, tx, id, nodeID, status, attempt, r.Epoch); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET status=?, updated_at=? WHERE id=?`, WorkflowQueued, t, id); err != nil {
			return err
		}
		return appendWorkflowEvent(ctx, tx, id, "", WorkflowQueued, 0, r.Epoch)
	})
}

// RuntimeTaskByKey 按幂等键找回自己提交的云任务。
func (s *Store) RuntimeTaskByKey(ctx context.Context, ownerID int64, key string) (*RuntimeTask, error) {
	return scanRuntimeTask(s.db.QueryRowContext(ctx, `SELECT `+runtimeTaskColumns+` FROM runtime_tasks WHERE owner_id=? AND idempotency_key=?`, ownerID, key))
}

// workflowFenced 在事务里确认 r 仍是当前执行者再写；锁住运行这一行，与接管、取消互斥。
func (s *Store) workflowFenced(ctx context.Context, r *WorkflowRun, fn func(*sql.Tx, time.Time) error) error {
	return s.workflowTx(ctx, func(tx *sql.Tx) error {
		current, err := lockWorkflowRun(ctx, tx, r.ID, r.OwnerID)
		if err != nil {
			return err
		}
		if current.Status != WorkflowRunning || current.Epoch != r.Epoch {
			return ErrConflict
		}
		return fn(tx, now())
	})
}

// workflowTx 用读已提交：这些事务都是先锁住运行或流程再查别的行。默认的快照在等锁之前就定下了，
// 等到锁以后查到的仍是旧数据，例如看不到刚提交的人工回应，运行会一直停在等待。
func (s *Store) workflowTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// lockWorkflowRun 只取判断要用的列，不读 spec / inputs。
func lockWorkflowRun(ctx context.Context, tx *sql.Tx, id, ownerID int64) (*WorkflowRun, error) {
	r := WorkflowRun{ID: id, OwnerID: ownerID}
	err := tx.QueryRowContext(ctx, `SELECT status, epoch FROM workflow_runs WHERE id=? AND owner_id=? FOR UPDATE`, id, ownerID).Scan(&r.Status, &r.Epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &r, err
}

func cancelWorkflowNodes(ctx context.Context, tx *sql.Tx, runID, epoch int64, t time.Time) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_events (run_id, node_id, status, attempt, epoch, created_at)
		SELECT run_id, node_id, ?, attempt, ?, ? FROM workflow_node_runs WHERE run_id=? AND status IN (?,?,?,?)`,
		WorkflowCanceled, epoch, t, runID, WorkflowPending, WorkflowRunning, WorkflowUnknown, WorkflowWaiting); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE workflow_node_runs SET status=?, finished_at=? WHERE run_id=? AND status IN (?,?,?,?)`,
		WorkflowCanceled, t, runID, WorkflowPending, WorkflowRunning, WorkflowUnknown, WorkflowWaiting)
	return err
}

func appendWorkflowEvent(ctx context.Context, tx *sql.Tx, runID int64, nodeID, status string, attempt int, epoch int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO workflow_events (run_id, node_id, status, attempt, epoch, created_at) VALUES (?,?,?,?,?,?)`,
		runID, nodeID, status, attempt, epoch, now())
	return err
}

// AppendWorkflowDelta 保存一段流式输出。
func (s *Store) AppendWorkflowDelta(ctx context.Context, runID int64, nodeID string, attempt, seq int, text string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO workflow_deltas (run_id, node_id, attempt, seq, content) VALUES (?,?,?,?,?)
		ON DUPLICATE KEY UPDATE content=VALUES(content)`, runID, nodeID, attempt, seq, text)
	return err
}

// WorkflowDeltas 返回每个节点最近一次尝试已经输出的文本。
func (s *Store) WorkflowDeltas(ctx context.Context, runID int64) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT node_id, attempt, content FROM workflow_deltas WHERE run_id=? ORDER BY node_id, attempt, seq`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out, attempts := map[string]string{}, map[string]int{}
	for rows.Next() {
		var node, text string
		var attempt int
		if err := rows.Scan(&node, &attempt, &text); err != nil {
			return nil, err
		}
		if attempts[node] != attempt {
			attempts[node], out[node] = attempt, ""
		}
		out[node] += text
	}
	return out, rows.Err()
}

// WorkflowTask 是一个等人处理的节点。
type WorkflowTask struct {
	RunID        int64           `json:"run_id"`
	NodeID       string          `json:"node_id"`
	WorkflowName string          `json:"workflow_name"`
	Requester    string          `json:"requester"`
	Prompt       json.RawMessage `json:"prompt"`
	StartedAt    *time.Time      `json:"started_at"`
	Until        *time.Time      `json:"until,omitempty"`
}

// WorkflowTasks 列出等这个人处理的节点，先来的在前。
func (s *Store) WorkflowTasks(ctx context.Context, userID int64) ([]WorkflowTask, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT n.run_id, n.node_id, COALESCE(w.name,''), COALESCE(u.display_name,''), n.wait_spec, n.started_at, n.wait_until
		FROM workflow_assignees a JOIN workflow_node_runs n ON n.run_id=a.run_id AND n.node_id=a.node_id
		JOIN workflow_runs r ON r.id=a.run_id LEFT JOIN workflows w ON w.id=r.workflow_id LEFT JOIN users u ON u.id=r.owner_id
		WHERE a.user_id=? AND n.status=? ORDER BY n.started_at, n.run_id LIMIT 200`, userID, WorkflowWaiting)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkflowTask{}
	for rows.Next() {
		var t WorkflowTask
		var prompt sql.NullString
		if err := rows.Scan(&t.RunID, &t.NodeID, &t.WorkflowName, &t.Requester, &prompt, &t.StartedAt, &t.Until); err != nil {
			return nil, err
		}
		t.Prompt = rawJSON(prompt)
		out = append(out, t)
	}
	return out, rows.Err()
}

// AnswerWorkflowNode 保存人的回应并让运行继续。check 根据表单核对并给出要保存的回应。
// 不是处理人返回 ErrNotFound；已经处理过或运行已结束返回 ErrConflict。userID 为 0 表示超时，不核对处理人。
func (s *Store) AnswerWorkflowNode(ctx context.Context, runID, userID int64, nodeID string, check func(prompt json.RawMessage) (json.RawMessage, error)) error {
	return s.workflowTx(ctx, func(tx *sql.Tx) error {
		var status string
		var epoch int64
		err := tx.QueryRowContext(ctx, `SELECT status, epoch FROM workflow_runs WHERE id=? FOR UPDATE`, runID).Scan(&status, &epoch)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if userID != 0 {
			var allowed int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_assignees WHERE run_id=? AND node_id=? AND user_id=?`, runID, nodeID, userID).Scan(&allowed); err != nil {
				return err
			}
			if allowed == 0 {
				return ErrNotFound
			}
		}
		var nodeStatus string
		var attempt int
		var prompt sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT status, attempt, wait_spec FROM workflow_node_runs WHERE run_id=? AND node_id=?`, runID, nodeID).Scan(&nodeStatus, &attempt, &prompt); err != nil {
			return err
		}
		if nodeStatus != WorkflowWaiting {
			return ErrConflict
		}
		resume, err := check(rawJSON(prompt))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workflow_node_runs SET status=?, resume_data=?, wait_until=NULL WHERE run_id=? AND node_id=?`,
			WorkflowPending, string(resume), runID, nodeID); err != nil {
			return err
		}
		if err := appendWorkflowEvent(ctx, tx, runID, nodeID, WorkflowPending, attempt, epoch); err != nil {
			return err
		}
		// 运行还在推进别的分支时不改它的状态，执行者停下来时会发现这个节点已经有回应（见 FinishWorkflowRun）。
		if status != WorkflowWaiting {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET status=?, updated_at=? WHERE id=?`, WorkflowQueued, now(), runID); err != nil {
			return err
		}
		return appendWorkflowEvent(ctx, tx, runID, "", WorkflowQueued, 0, epoch)
	})
}

// ExpiredWorkflowNodes 返回等到超时还没人处理的节点。
func (s *Store) ExpiredWorkflowNodes(ctx context.Context) ([]WorkflowTask, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT run_id, node_id FROM workflow_node_runs WHERE status=? AND wait_until<=? LIMIT 100`, WorkflowWaiting, now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkflowTask
	for rows.Next() {
		var t WorkflowTask
		if err := rows.Scan(&t.RunID, &t.NodeID); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// WorkflowNodeStates 只读节点状态，不带输入输出，给实时查看轮询用。
func (s *Store) WorkflowNodeStates(ctx context.Context, runID int64) ([]WorkflowNode, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT node_id, status, attempt, error, started_at, finished_at FROM workflow_node_runs WHERE run_id=? ORDER BY started_at, node_id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkflowNode{}
	for rows.Next() {
		var n WorkflowNode
		if err := rows.Scan(&n.NodeID, &n.Status, &n.Attempt, &n.Error, &n.StartedAt, &n.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// WorkflowRunStatus 只读运行状态。
func (s *Store) WorkflowRunStatus(ctx context.Context, id int64) (string, error) {
	var status string
	err := s.db.QueryRowContext(ctx, `SELECT status FROM workflow_runs WHERE id=?`, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return status, err
}
