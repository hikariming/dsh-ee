package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type ScimGroupFilter struct {
	ID          int64
	DisplayName string
	ExternalID  string
}

type ScimGroupMember struct {
	UserID       int64
	SCIMUsername string
	DisplayName  string
	Disabled     bool
}

type ScimGroup struct {
	ID          int64
	DisplayName string
	ExternalID  string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Members     []ScimGroupMember
}

func (s *Store) ListScimGroups(ctx context.Context, f ScimGroupFilter, start, count int) ([]*ScimGroup, int, error) {
	where := "1=1"
	var args []any
	if f.ID > 0 {
		where += " AND id = ?"
		args = append(args, f.ID)
	}
	if f.DisplayName != "" {
		where += " AND display_name = ?"
		args = append(args, f.DisplayName)
	}
	if f.ExternalID != "" {
		where += " AND external_id = ?"
		args = append(args, f.ExternalID)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM scim_groups WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if count <= 0 {
		return nil, total, nil
	}
	if start < 1 {
		start = 1
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, display_name, COALESCE(external_id, ''), created_at, updated_at
		 FROM scim_groups WHERE `+where+` ORDER BY id LIMIT ? OFFSET ?`, append(args, count, start-1)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*ScimGroup{}
	for rows.Next() {
		var g ScimGroup
		if err := rows.Scan(&g.ID, &g.DisplayName, &g.ExternalID, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, &g)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	for _, g := range out {
		members, err := s.scimGroupMembers(ctx, g.ID)
		if err != nil {
			return nil, 0, err
		}
		g.Members = members
	}
	return out, total, nil
}

func (s *Store) GetScimGroup(ctx context.Context, id int64) (*ScimGroup, error) {
	var g ScimGroup
	err := s.db.QueryRowContext(ctx,
		`SELECT id, display_name, COALESCE(external_id, ''), created_at, updated_at FROM scim_groups WHERE id = ?`, id).
		Scan(&g.ID, &g.DisplayName, &g.ExternalID, &g.CreatedAt, &g.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if g.Members, err = s.scimGroupMembers(ctx, id); err != nil {
		return nil, err
	}
	return &g, nil
}

func (s *Store) scimGroupMembers(ctx context.Context, groupID int64) ([]ScimGroupMember, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT m.user_id, COALESCE(l.scim_username, u.username), u.display_name, u.disabled
		 FROM scim_group_members m
		 JOIN users u ON u.id = m.user_id
		 LEFT JOIN scim_user_links l ON l.user_id = m.user_id
		 WHERE m.group_id = ? ORDER BY m.user_id`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScimGroupMember{}
	for rows.Next() {
		var m ScimGroupMember
		if err := rows.Scan(&m.UserID, &m.SCIMUsername, &m.DisplayName, &m.Disabled); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) CreateScimGroup(ctx context.Context, displayName, externalID string, memberIDs []int64) (*ScimGroup, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var external any
	if externalID != "" {
		external = externalID
	}
	t := now()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO scim_groups (display_name, external_id, created_at, updated_at) VALUES (?, ?, ?, ?)`,
		displayName, external, t, t)
	if err != nil {
		if isDuplicate(err) {
			return nil, ErrDuplicate
		}
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	for _, userID := range memberIDs {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO scim_group_members (group_id, user_id, created_at) VALUES (?, ?, ?)`,
			id, userID, t); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetScimGroup(ctx, id)
}

func (s *Store) UpdateScimGroup(ctx context.Context, id int64, displayName, externalID string, memberIDs []int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var existing int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM scim_groups WHERE id = ?`, id).Scan(&existing); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var external any
	if externalID != "" {
		external = externalID
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE scim_groups SET display_name = ?, external_id = ?, updated_at = ? WHERE id = ?`,
		displayName, external, now(), id); err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM scim_group_members WHERE group_id = ?`, id); err != nil {
		return err
	}
	t := now()
	for _, userID := range memberIDs {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO scim_group_members (group_id, user_id, created_at) VALUES (?, ?, ?)`,
			id, userID, t); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteScimGroup(ctx context.Context, id int64) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM scim_group_members WHERE group_id = ?`, id); err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM scim_groups WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return n > 0, nil
}

// ScimGroupNamesByUser 返回用户当前所在的 SCIM 组名，用于登录 / 组变更时按 OIDC 组映射重算角色。
func (s *Store) ScimGroupNamesByUser(ctx context.Context, userID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT g.display_name FROM scim_group_members m JOIN scim_groups g ON g.id = m.group_id
		 WHERE m.user_id = ? ORDER BY g.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// ReplaceUserOIDCGroups 保存最近一次 OIDC 登录声明里的组名，供 SCIM 组变更时与 SCIM 组合并映射角色。
func (s *Store) ReplaceUserOIDCGroups(ctx context.Context, userID int64, groups []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_oidc_groups WHERE user_id = ?`, userID); err != nil {
		return err
	}
	seen := map[string]bool{}
	t := now()
	for _, group := range groups {
		if group == "" || seen[group] {
			continue
		}
		seen[group] = true
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO user_oidc_groups (user_id, group_name, updated_at) VALUES (?, ?, ?)`,
			userID, group, t); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListUserOIDCGroups(ctx context.Context, userID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT group_name FROM user_oidc_groups WHERE user_id = ? ORDER BY group_name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}
