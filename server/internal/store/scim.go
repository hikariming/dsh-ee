package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type ScimToken struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

func (s *Store) CreateScimToken(ctx context.Context, name, tokenHash string, createdBy int64) (*ScimToken, error) {
	t := now()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO scim_tokens (name, token_hash, created_by, created_at) VALUES (?, ?, ?, ?)`,
		name, tokenHash, createdBy, t)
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
	return &ScimToken{ID: id, Name: name, CreatedAt: t}, nil
}

// ListScimTokens 只列未撤销的令牌。
func (s *Store) ListScimTokens(ctx context.Context) ([]*ScimToken, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, created_at, last_used_at FROM scim_tokens WHERE revoked_at IS NULL ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ScimToken
	for rows.Next() {
		var t ScimToken
		var last sql.NullTime
		if err := rows.Scan(&t.ID, &t.Name, &t.CreatedAt, &last); err != nil {
			return nil, err
		}
		if last.Valid {
			v := last.Time
			t.LastUsedAt = &v
		}
		out = append(out, &t)
	}
	return out, rows.Err()
}

func (s *Store) RevokeScimToken(ctx context.Context, id int64) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE scim_tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, now(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// AuthenticateScimToken 校验未撤销的令牌并更新最后使用时间。
func (s *Store) AuthenticateScimToken(ctx context.Context, tokenHash string) (bool, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM scim_tokens WHERE token_hash = ? AND revoked_at IS NULL`, tokenHash).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE scim_tokens SET last_used_at = ? WHERE id = ?`, now(), id); err != nil {
		return true, err
	}
	return true, nil
}

type ScimUserLink struct {
	UserID       int64
	SCIMUsername string
	ExternalID   string
	DeletedAt    *time.Time
}

func (s *Store) GetScimUserLink(ctx context.Context, userID int64) (*ScimUserLink, error) {
	var l ScimUserLink
	var external sql.NullString
	var deleted sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT user_id, scim_username, external_id, deleted_at FROM scim_user_links WHERE user_id = ?`, userID).
		Scan(&l.UserID, &l.SCIMUsername, &external, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if external.Valid {
		l.ExternalID = external.String
	}
	if deleted.Valid {
		v := deleted.Time
		l.DeletedAt = &v
	}
	return &l, nil
}

// SetScimUserLink 把 OIDC 账号绑定到 SCIM 的 userName/externalId，或恢复一个软删除的绑定。
func (s *Store) SetScimUserLink(ctx context.Context, userID int64, scimUsername, externalID string) error {
	var external any
	if externalID != "" {
		external = externalID
	}
	t := now()
	existing, err := s.GetScimUserLink(ctx, userID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if existing == nil {
		_, err = s.db.ExecContext(ctx,
			`INSERT INTO scim_user_links (user_id, scim_username, external_id, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?)`,
			userID, scimUsername, external, t, t)
	} else {
		_, err = s.db.ExecContext(ctx,
			`UPDATE scim_user_links SET scim_username = ?, external_id = ?, updated_at = ?, deleted_at = NULL
			 WHERE user_id = ?`,
			scimUsername, external, t, userID)
	}
	if isDuplicate(err) {
		return ErrDuplicate
	}
	return err
}

// DeleteScimUserLink 软删除 SCIM 绑定；用户本身会被停用。
func (s *Store) DeleteScimUserLink(ctx context.Context, userID int64) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE scim_user_links SET deleted_at = ?, updated_at = ? WHERE user_id = ? AND deleted_at IS NULL`, now(), now(), userID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

type ScimUserFilter struct {
	ID         int64
	UserName   string
	ExternalID string
	Active     *bool
}

type ScimUser struct {
	*User
	SCIMUsername string
	ExternalID   string
}

// ListScimUsers 只列 SCIM 绑定且未软删除的 OIDC 员工账号。
func (s *Store) ListScimUsers(ctx context.Context, f ScimUserFilter, start, count int) ([]*ScimUser, int, error) {
	where := `l.deleted_at IS NULL AND u.auth_source = ? AND u.account_type = ?`
	args := []any{AuthOIDC, AccountHuman}
	if f.ID > 0 {
		where += ` AND u.id = ?`
		args = append(args, f.ID)
	}
	if f.UserName != "" {
		where += ` AND l.scim_username = ?`
		args = append(args, f.UserName)
	}
	if f.ExternalID != "" {
		where += ` AND l.external_id = ?`
		args = append(args, f.ExternalID)
	}
	if f.Active != nil {
		where += ` AND u.disabled = ?`
		args = append(args, !*f.Active)
	}
	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM scim_user_links l JOIN users u ON u.id = l.user_id WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if count <= 0 {
		return nil, total, nil
	}
	if start < 1 {
		start = 1
	}
	query := `SELECT ` + userColumns("u.") + `, l.scim_username, COALESCE(l.external_id, '')
		FROM scim_user_links l JOIN users u ON u.id = l.user_id WHERE ` + where + ` ORDER BY u.id LIMIT ? OFFSET ?`
	rows, err := s.db.QueryContext(ctx, query, append(args, count, start-1)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*ScimUser
	for rows.Next() {
		u, err := scanScimUser(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, u)
	}
	return out, total, rows.Err()
}

func (s *Store) GetScimUser(ctx context.Context, id int64) (*ScimUser, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+userColumns("u.")+`, l.scim_username, COALESCE(l.external_id, '')
		 FROM scim_user_links l JOIN users u ON u.id = l.user_id
		 WHERE u.id = ? AND l.deleted_at IS NULL AND u.auth_source = ? AND u.account_type = ?`,
		id, AuthOIDC, AccountHuman)
	return scanScimUser(row)
}

func scanScimUser(row interface{ Scan(...any) error }) (*ScimUser, error) {
	var scimName, external string
	u, err := scanUser(row, &scimName, &external)
	if err != nil {
		return nil, err
	}
	return &ScimUser{User: u, SCIMUsername: scimName, ExternalID: external}, nil
}
