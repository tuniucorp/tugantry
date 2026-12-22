package workspace

import (
	"context"
	"errors"
	"time"
)

var ErrCapabilityDailyLimit = errors.New("capability daily limit exceeded")

// CapabilityDailyLimit is supplied only by Backend's fixed capability policy.
// The owner is the authenticated Runtime owner or browser session resource key.
type CapabilityDailyLimit struct {
	Capability string
	Limit      int
}

var capabilityDayLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

func (s *Store) consumeCapabilityDailyAt(ctx context.Context, owner string, quota CapabilityDailyLimit, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := consumeCapabilityDailyTx(ctx, tx, owner, quota, now); err != nil {
		return err
	}
	return tx.Commit()
}

func consumeCapabilityDailyTx(ctx context.Context, tx *portableTx, owner string, quota CapabilityDailyLimit, now time.Time) error {
	if owner == "" || quota.Capability == "" || len(quota.Capability) > 64 || quota.Limit <= 0 || now.IsZero() {
		return errors.New("invalid capability daily limit")
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO capability_daily_usage(owner,capability,usage_day,used,updated_at)
		VALUES(?,?,?,1,?) ON CONFLICT(owner,capability,usage_day) DO UPDATE SET
		used=capability_daily_usage.used+1, updated_at=excluded.updated_at
		WHERE capability_daily_usage.used < ?`, owner, quota.Capability, now.In(capabilityDayLocation).Format("2006-01-02"), now.UTC().Format(time.RFC3339Nano), quota.Limit)
	if err != nil {
		return err
	}
	if rows, err := result.RowsAffected(); err != nil {
		return err
	} else if rows != 1 {
		return ErrCapabilityDailyLimit
	}
	return nil
}
