package workspace

import "context"

// RuntimeSnapshotOwners includes cold runtimes with no Kubernetes resources.
func (s *Store) RuntimeSnapshotOwners(ctx context.Context, after string, limit int) ([]string, error) {
	if limit < 1 || limit > 100 {
		limit = 25
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT runtime_name FROM runtime_volume_snapshots WHERE state='ready' AND runtime_name>? ORDER BY runtime_name LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}
