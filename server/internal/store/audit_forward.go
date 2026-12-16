package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

// MaxAuditID 返回当前最大的审计日志 id；没有日志时返回 0。
func (s *Store) MaxAuditID(ctx context.Context) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(id), 0) FROM audit_logs").Scan(&id)
	return id, err
}

// AuditForwardCursor 读取外发游标；还没有记录时 exists=false。
func (s *Store) AuditForwardCursor(ctx context.Context, name string) (lastID int64, exists bool, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT last_id FROM audit_forward_state WHERE name = ?", name).Scan(&lastID)
	if err == sql.ErrNoRows {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return lastID, true, nil
}

// InitAuditForwardCursor 只在游标不存在时写入初始值，保留已有进度。
func (s *Store) InitAuditForwardCursor(ctx context.Context, name string, lastID int64) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT IGNORE INTO audit_forward_state (name, last_id, updated_at) VALUES (?, ?, ?)",
		name, lastID, now())
	return err
}

// AdvanceAuditForwardCursor 记录一批已成功投递的最后 id。
func (s *Store) AdvanceAuditForwardCursor(ctx context.Context, name string, lastID int64) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO audit_forward_state (name, last_id, updated_at) VALUES (?, ?, ?)
		 ON DUPLICATE KEY UPDATE last_id = VALUES(last_id), updated_at = VALUES(updated_at)`,
		name, lastID, now())
	return err
}

// AuditEventsAfter 按 id 升序取游标之后的审计日志，供增量外发逐批读取。
// 这里直接读原始表，不应用网页审计页的筛选条件，也不裁剪 detail。
func (s *Store) AuditEventsAfter(ctx context.Context, afterID int64, limit int) ([]*AuditLog, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT a.id, a.actor_id, a.actor_name, a.action, a.target, a.detail, a.ip, a.via, a.token_id, a.client, a.created_at,
		        COALESCE(u.display_name, ''), COALESCE(u.department, '')
		 FROM audit_logs a LEFT JOIN users u ON u.id = a.actor_id
		 WHERE a.id > ? ORDER BY a.id ASC LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AuditLog{}
	for rows.Next() {
		var a AuditLog
		var actor, tokenID sql.NullInt64
		var detail sql.NullString
		if err := rows.Scan(&a.ID, &actor, &a.ActorName, &a.Action, &a.Target, &detail, &a.IP, &a.Via, &tokenID, &a.Client, &a.CreatedAt,
			&a.ActorDisplayName, &a.ActorDepartment); err != nil {
			return nil, err
		}
		if actor.Valid {
			v := actor.Int64
			a.ActorID = &v
		}
		if tokenID.Valid {
			v := tokenID.Int64
			a.TokenID = &v
		}
		if detail.Valid && detail.String != "" {
			_ = json.Unmarshal([]byte(detail.String), &a.Detail)
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}
