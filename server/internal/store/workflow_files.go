package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// WorkflowFile 是上传给流程用的文件。
type WorkflowFile struct {
	ID        int64
	OwnerID   int64
	Name      string
	Mime      string
	Size      int64
	Key       string
	CreatedAt time.Time
}

func (s *Store) CreateWorkflowFile(ctx context.Context, f *WorkflowFile) error {
	f.CreatedAt = now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO workflow_files (owner_id, name, mime, size, storage_key, created_at) VALUES (?,?,?,?,?,?)`,
		f.OwnerID, f.Name, f.Mime, f.Size, f.Key, f.CreatedAt)
	if err != nil {
		return err
	}
	f.ID, err = res.LastInsertId()
	return err
}

func (s *Store) WorkflowFile(ctx context.Context, id, ownerID int64) (*WorkflowFile, error) {
	f := WorkflowFile{ID: id, OwnerID: ownerID}
	err := s.db.QueryRowContext(ctx, `SELECT name, mime, size, storage_key, created_at FROM workflow_files WHERE id=? AND owner_id=?`, id, ownerID).
		Scan(&f.Name, &f.Mime, &f.Size, &f.Key, &f.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &f, err
}

// WorkflowFileByKey 按随机标识找文件，给外部接口用。
func (s *Store) WorkflowFileByKey(ctx context.Context, key string, ownerID int64) (*WorkflowFile, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM workflow_files WHERE storage_key=? AND owner_id=?`, key, ownerID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.WorkflowFile(ctx, id, ownerID)
}
