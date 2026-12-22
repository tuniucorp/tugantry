package workspace

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// TaskArtifact records a user-owned task artifact stored in optional external
// S3-compatible object storage.
type TaskArtifact struct {
	ID          string `json:"id"`
	Owner       string `json:"-"`
	TaskID      string `json:"taskId"`
	Filename    string `json:"filename"`
	ContentType string `json:"contentType"`
	SizeBytes   int64  `json:"sizeBytes"`
	SHA256      string `json:"sha256"`
	StorageKey  string `json:"-"`
	CreatedAt   string `json:"createdAt"`
}

func (s *Store) CreateTaskArtifact(ctx context.Context, art TaskArtifact) (TaskArtifact, error) {
	art.ID = strings.TrimSpace(art.ID)
	art.Owner = strings.TrimSpace(art.Owner)
	art.TaskID = strings.TrimSpace(art.TaskID)
	art.Filename = strings.TrimSpace(art.Filename)
	art.ContentType = strings.TrimSpace(art.ContentType)
	art.StorageKey = strings.TrimSpace(art.StorageKey)
	if art.ID == "" || art.Owner == "" || art.TaskID == "" || art.Filename == "" || art.StorageKey == "" {
		return TaskArtifact{}, errors.New("incomplete artifact record")
	}
	if art.SizeBytes < 0 {
		return TaskArtifact{}, errors.New("negative artifact size")
	}
	if art.ContentType == "" {
		art.ContentType = "application/octet-stream"
	}
	if art.CreatedAt == "" {
		art.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO task_artifacts(id,owner,task_id,filename,content_type,size_bytes,sha256,storage_key,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		art.ID, art.Owner, art.TaskID, art.Filename, art.ContentType, art.SizeBytes, art.SHA256, art.StorageKey, art.CreatedAt)
	if err != nil {
		return TaskArtifact{}, err
	}
	return art, nil
}

func (s *Store) ListTaskArtifacts(ctx context.Context, owner, taskID string) ([]TaskArtifact, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,owner,task_id,filename,content_type,size_bytes,sha256,storage_key,created_at
		FROM task_artifacts WHERE owner=? AND task_id=? ORDER BY created_at DESC`, owner, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskArtifact{}
	for rows.Next() {
		var item TaskArtifact
		if err := rows.Scan(&item.ID, &item.Owner, &item.TaskID, &item.Filename, &item.ContentType, &item.SizeBytes, &item.SHA256, &item.StorageKey, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) GetTaskArtifactForOwner(ctx context.Context, owner, artifactID string) (TaskArtifact, bool, error) {
	var item TaskArtifact
	err := s.db.QueryRowContext(ctx, `SELECT id,owner,task_id,filename,content_type,size_bytes,sha256,storage_key,created_at
		FROM task_artifacts WHERE id=? AND owner=?`, artifactID, owner).
		Scan(&item.ID, &item.Owner, &item.TaskID, &item.Filename, &item.ContentType, &item.SizeBytes, &item.SHA256, &item.StorageKey, &item.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskArtifact{}, false, nil
	}
	if err != nil {
		return TaskArtifact{}, false, err
	}
	return item, true, nil
}

func (s *Store) GetTaskArtifactByID(ctx context.Context, artifactID string) (TaskArtifact, bool, error) {
	var item TaskArtifact
	err := s.db.QueryRowContext(ctx, `SELECT id,owner,task_id,filename,content_type,size_bytes,sha256,storage_key,created_at
		FROM task_artifacts WHERE id=?`, artifactID).
		Scan(&item.ID, &item.Owner, &item.TaskID, &item.Filename, &item.ContentType, &item.SizeBytes, &item.SHA256, &item.StorageKey, &item.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskArtifact{}, false, nil
	}
	if err != nil {
		return TaskArtifact{}, false, err
	}
	return item, true, nil
}

func (s *Store) DeleteTaskArtifactForOwner(ctx context.Context, owner, artifactID string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM task_artifacts WHERE id=? AND owner=?`, artifactID, owner)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}
