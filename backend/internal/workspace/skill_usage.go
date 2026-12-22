package workspace

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"
)

const skillUsageTimeFormat = "2006-01-02T15:04:05.000000000Z"

// RecordSkillUsage counts each platform skill once per task run. Replayed journal
// events cannot inflate popularity. No command, employee identity or output is stored.
func (s *Store) RecordSkillUsage(ctx context.Context, taskID, runID, skillID string, now time.Time) error {
	if taskID == "" || runID == "" || skillID == "" {
		return nil
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(taskID+"\x00"+runID)))
	_, err := s.db.ExecContext(ctx, `INSERT INTO skill_usage(run_key,skill_id,used_at) VALUES(?,?,?) ON CONFLICT(run_key,skill_id) DO NOTHING`, key, skillID, now.UTC().Format(skillUsageTimeFormat))
	return err
}

func (s *Store) RecentSkillUsage(ctx context.Context, now time.Time) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT skill_id,COUNT(*) FROM skill_usage WHERE used_at>=? AND used_at<=? GROUP BY skill_id`, now.Add(-30*24*time.Hour).UTC().Format(skillUsageTimeFormat), now.UTC().Format(skillUsageTimeFormat))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var id string
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			return nil, err
		}
		counts[id] += count
	}
	return counts, rows.Err()
}
