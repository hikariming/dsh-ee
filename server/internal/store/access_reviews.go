package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/rbac"
)

const (
	AccessReviewScopePrivileged = "privileged"
	AccessReviewScopeAll        = "all"
	AccessReviewStatusOpen      = "open"
	AccessReviewStatusClosed    = "closed"
	AccessReviewPending         = "pending"
	AccessReviewKeep            = "keep"
	AccessReviewRevoke          = "revoke"
)

// ErrNoAccessReviewItems 表示按范围快照不到任何角色分配。
var ErrNoAccessReviewItems = errors.New("no access review items")

type AccessReview struct {
	ID            int64               `json:"id"`
	Title         string              `json:"title"`
	Scope         string              `json:"scope"`
	Status        string              `json:"status"`
	CreatedBy     *int64              `json:"created_by"`
	CreatedByName string              `json:"created_by_name"`
	CreatedAt     time.Time           `json:"created_at"`
	ClosedBy      *int64              `json:"closed_by"`
	ClosedByName  string              `json:"closed_by_name"`
	ClosedAt      *time.Time          `json:"closed_at"`
	ItemCount     int                 `json:"item_count"`
	PendingCount  int                 `json:"pending_count"`
	KeepCount     int                 `json:"keep_count"`
	RevokeCount   int                 `json:"revoke_count"`
	Items         []*AccessReviewItem `json:"items,omitempty"`
}

// AccessReviewItem 是评审创建时的角色分配快照；用户或角色之后改名、删除也能看懂当时评的是什么。
type AccessReviewItem struct {
	ID            int64      `json:"id"`
	ReviewID      int64      `json:"review_id"`
	UserID        int64      `json:"user_id"`
	RoleID        int64      `json:"role_id"`
	Username      string     `json:"username"`
	DisplayName   string     `json:"display_name"`
	Department    string     `json:"department"`
	AuthSource    string     `json:"auth_source"`
	Disabled      bool       `json:"disabled"`
	RoleCode      string     `json:"role_code"`
	RoleName      string     `json:"role_name"`
	RoleIsSuper   bool       `json:"role_is_super"`
	Decision      string     `json:"decision"`
	DecidedBy     *int64     `json:"decided_by"`
	DecidedByName string     `json:"decided_by_name"`
	DecidedAt     *time.Time `json:"decided_at"`
	CreatedAt     time.Time  `json:"created_at"`
	// ReviewStatus 只在按条目查询时填充，给决定接口判断评审是否还开着。
	ReviewStatus string `json:"review_status,omitempty"`
}

const accessReviewSelect = `SELECT r.id, r.title, r.scope, r.status, r.created_by,
	COALESCE(cb.display_name, cb.username, ''), r.created_at, r.closed_by, COALESCE(cl.display_name, cl.username, ''), r.closed_at,
	(SELECT COUNT(*) FROM access_review_items i WHERE i.review_id = r.id),
	(SELECT COUNT(*) FROM access_review_items i WHERE i.review_id = r.id AND i.decision = 'pending'),
	(SELECT COUNT(*) FROM access_review_items i WHERE i.review_id = r.id AND i.decision = 'keep'),
	(SELECT COUNT(*) FROM access_review_items i WHERE i.review_id = r.id AND i.decision = 'revoke')
	FROM access_reviews r
	LEFT JOIN users cb ON cb.id = r.created_by
	LEFT JOIN users cl ON cl.id = r.closed_by`

func scanAccessReview(row interface{ Scan(...any) error }) (*AccessReview, error) {
	var r AccessReview
	var createdBy, closedBy sql.NullInt64
	var closedAt sql.NullTime
	if err := row.Scan(&r.ID, &r.Title, &r.Scope, &r.Status, &createdBy, &r.CreatedByName, &r.CreatedAt,
		&closedBy, &r.ClosedByName, &closedAt, &r.ItemCount, &r.PendingCount, &r.KeepCount, &r.RevokeCount); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if createdBy.Valid {
		r.CreatedBy = &createdBy.Int64
	}
	if closedBy.Valid {
		r.ClosedBy = &closedBy.Int64
	}
	if closedAt.Valid {
		r.ClosedAt = &closedAt.Time
	}
	return &r, nil
}

// ListAccessReviews 列出评审，未关闭的在前，最多 limit 条。
func (s *Store) ListAccessReviews(ctx context.Context, limit int) ([]*AccessReview, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, accessReviewSelect+" ORDER BY r.status = 'open' DESC, r.id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AccessReview{}
	for rows.Next() {
		r, err := scanAccessReview(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AccessReviewSummary 只取评审头与统计，不带条目。
func (s *Store) AccessReviewSummary(ctx context.Context, id int64) (*AccessReview, error) {
	return scanAccessReview(s.db.QueryRowContext(ctx, accessReviewSelect+" WHERE r.id = ?", id))
}

// GetAccessReview 取评审和全部条目。用 Get 接口时条目按待处理优先排列。
func (s *Store) GetAccessReview(ctx context.Context, id int64) (*AccessReview, error) {
	review, err := s.AccessReviewSummary(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT i.id, i.review_id, i.user_id, i.role_id, i.username, i.display_name, i.department, i.auth_source, i.disabled,
			i.role_code, i.role_name, i.role_is_super, i.decision, i.decided_by, COALESCE(db.display_name, db.username, ''),
			i.decided_at, i.created_at
		 FROM access_review_items i LEFT JOIN users db ON db.id = i.decided_by
		 WHERE i.review_id = ?
		 ORDER BY i.decision = 'pending' DESC, i.username, i.role_name, i.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	review.Items = []*AccessReviewItem{}
	for rows.Next() {
		it, err := scanAccessReviewItem(rows, false, nil)
		if err != nil {
			return nil, err
		}
		review.Items = append(review.Items, it)
	}
	return review, rows.Err()
}

// AccessReviewItem 取一条评审项，附带评审状态。
func (s *Store) AccessReviewItem(ctx context.Context, reviewID, itemID int64) (*AccessReviewItem, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT i.id, i.review_id, i.user_id, i.role_id, i.username, i.display_name, i.department, i.auth_source, i.disabled,
			i.role_code, i.role_name, i.role_is_super, i.decision, i.decided_by, COALESCE(db.display_name, db.username, ''),
			i.decided_at, i.created_at, r.status
		 FROM access_review_items i
		 JOIN access_reviews r ON r.id = i.review_id
		 LEFT JOIN users db ON db.id = i.decided_by
		 WHERE i.review_id = ? AND i.id = ?`, reviewID, itemID)
	var status string
	it, err := scanAccessReviewItem(row, true, &status)
	if err != nil {
		return nil, err
	}
	it.ReviewStatus = status
	return it, nil
}

func scanAccessReviewItem(row interface{ Scan(...any) error }, withReviewStatus bool, status *string) (*AccessReviewItem, error) {
	var it AccessReviewItem
	var decidedBy sql.NullInt64
	var decidedAt sql.NullTime
	dest := []any{&it.ID, &it.ReviewID, &it.UserID, &it.RoleID, &it.Username, &it.DisplayName, &it.Department,
		&it.AuthSource, &it.Disabled, &it.RoleCode, &it.RoleName, &it.RoleIsSuper, &it.Decision,
		&decidedBy, &it.DecidedByName, &decidedAt, &it.CreatedAt}
	if withReviewStatus {
		dest = append(dest, status)
	}
	if err := row.Scan(dest...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if decidedBy.Valid {
		it.DecidedBy = &decidedBy.Int64
	}
	if decidedAt.Valid {
		it.DecidedAt = &decidedAt.Time
	}
	return &it, nil
}

// accessReviewPrivilegedWhere 用权限点目录推导「管理类权限」：员工自己用的权限点不算，
// 其余（含自定义权限点）与超级管理员角色都算特权。
func accessReviewPrivilegedWhere() (string, []any) {
	var employeePerms []string
	for _, p := range rbac.Catalog {
		if !rbac.IsAdminPerm(p.Code) {
			employeePerms = append(employeePerms, p.Code)
		}
	}
	if len(employeePerms) == 0 {
		return " WHERE (r.is_super = 1 OR EXISTS (SELECT 1 FROM role_permissions rp WHERE rp.role_id = r.id))", nil
	}
	args := make([]any, len(employeePerms))
	for i, p := range employeePerms {
		args[i] = p
	}
	return " WHERE (r.is_super = 1 OR EXISTS (SELECT 1 FROM role_permissions rp WHERE rp.role_id = r.id AND rp.permission_code NOT IN (?" +
		strings.Repeat(", ?", len(employeePerms)-1) + ")))", args
}

// CreateAccessReview 创建评审并快照当前角色分配。scope = privileged（默认，只含管理类角色）或 all。
func (s *Store) CreateAccessReview(ctx context.Context, title, scope string, createdBy int64) (*AccessReview, error) {
	if scope != AccessReviewScopePrivileged && scope != AccessReviewScopeAll {
		return nil, errors.New("invalid access review scope")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, errors.New("empty access review title")
	}
	now := now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		"INSERT INTO access_reviews (title, scope, status, created_by, created_at) VALUES (?, ?, ?, ?, ?)",
		title, scope, AccessReviewStatusOpen, createdBy, now)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	query := `INSERT INTO access_review_items
		(review_id, user_id, role_id, username, display_name, department, auth_source, disabled,
		 role_code, role_name, role_is_super, decision, created_at)
		SELECT ?, u.id, r.id, u.username, u.display_name, u.department, u.auth_source, u.disabled,
			r.code, r.name, r.is_super, 'pending', ?
		FROM user_roles ur
		JOIN users u ON u.id = ur.user_id
		JOIN roles r ON r.id = ur.role_id`
	args := []any{id, now}
	if scope == AccessReviewScopePrivileged {
		where, whereArgs := accessReviewPrivilegedWhere()
		query += where
		args = append(args, whereArgs...)
	}
	ins, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if n, _ := ins.RowsAffected(); n == 0 {
		return nil, ErrNoAccessReviewItems
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetAccessReview(ctx, id)
}

// DecideAccessReviewItem 在一个事务里写决定；revoke 会同时从用户当前角色里移除该项的角色。
// 评审已关闭、条目已决定或用户已不再持有该角色时返回 ErrConflict。
func (s *Store) DecideAccessReviewItem(ctx context.Context, reviewID, itemID, actorID int64, decision string) error {
	if decision != AccessReviewKeep && decision != AccessReviewRevoke {
		return errors.New("invalid access review decision")
	}
	now := now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	if err := tx.QueryRowContext(ctx, "SELECT status FROM access_reviews WHERE id = ? FOR UPDATE", reviewID).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if status != AccessReviewStatusOpen {
		return ErrConflict
	}
	var userID, roleID int64
	var current string
	if err := tx.QueryRowContext(ctx,
		"SELECT user_id, role_id, decision FROM access_review_items WHERE review_id = ? AND id = ? FOR UPDATE",
		reviewID, itemID).Scan(&userID, &roleID, &current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if current != AccessReviewPending {
		return ErrConflict
	}
	if decision == AccessReviewRevoke {
		res, err := tx.ExecContext(ctx, "DELETE FROM user_roles WHERE user_id = ? AND role_id = ?", userID, roleID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrConflict
		}
	}
	res, err := tx.ExecContext(ctx,
		"UPDATE access_review_items SET decision = ?, decided_by = ?, decided_at = ? WHERE id = ? AND review_id = ? AND decision = ?",
		decision, actorID, now, itemID, reviewID, AccessReviewPending)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	return tx.Commit()
}

// CloseAccessReview 关闭评审；还有未决定的条目时返回 ErrConflict。
func (s *Store) CloseAccessReview(ctx context.Context, reviewID, actorID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	if err := tx.QueryRowContext(ctx, "SELECT status FROM access_reviews WHERE id = ? FOR UPDATE", reviewID).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if status != AccessReviewStatusOpen {
		return ErrConflict
	}
	var pending int
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM access_review_items WHERE review_id = ? AND decision = ?",
		reviewID, AccessReviewPending).Scan(&pending); err != nil {
		return err
	}
	if pending > 0 {
		return ErrConflict
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE access_reviews SET status = ?, closed_by = ?, closed_at = ? WHERE id = ?",
		AccessReviewStatusClosed, actorID, now(), reviewID); err != nil {
		return err
	}
	return tx.Commit()
}
