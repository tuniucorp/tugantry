package workspace

import (
	"context"
	"errors"
	"strings"
	"time"

	"tugantry/backend/internal/qichachapolicy"
)

type QichachaUsage struct {
	Available             bool   `json:"available"`
	PeriodStart           string `json:"periodStart,omitempty"`
	PeriodEnd             string `json:"periodEnd,omitempty"`
	Requests              int64  `json:"requests"`
	Succeeded             int64  `json:"succeeded"`
	Failed                int64  `json:"failed"`
	Unknown               int64  `json:"unknown"`
	PricedRequests        int64  `json:"pricedRequests"`
	UnpricedRequests      int64  `json:"unpricedRequests"`
	EstimatedCostMilliCNY int64  `json:"estimatedCostMilliCNY"`
	BackfilledRequests    int64  `json:"backfilledRequests"`
}

const qichachaTimeFormat = "2006-01-02T15:04:05.000000000Z"

// StartQichachaUsage persists a minimal receipt before dispatch. It deliberately
// accepts no query arguments, company names, output or credentials.
func (s *Store) StartQichachaUsage(ctx context.Context, owner, service, tool string) (string, error) {
	return s.startQichachaUsage(ctx, owner, service, tool, nil)
}

// StartReviewLimitedQichachaUsage keeps the paid-call receipt and the reviewer
// allowance atomic. Ordinary employees continue using StartQichachaUsage.
func (s *Store) StartReviewLimitedQichachaUsage(ctx context.Context, owner, service, tool string, quota CapabilityDailyLimit) (string, error) {
	return s.startQichachaUsage(ctx, owner, service, tool, &quota)
}

func (s *Store) startQichachaUsage(ctx context.Context, owner, service, tool string, quota *CapabilityDailyLimit) (string, error) {
	if strings.TrimSpace(owner) == "" {
		return "", errors.New("owner is required")
	}
	if _, _, err := qichachapolicy.ValidateArgv([]string{service, tool, "--json"}); err != nil {
		return "", err
	}
	var price any
	if amount, known := qichachapolicy.ReferencePrice(service, tool); known {
		price = amount
	}
	id := randomID()
	createdAt := time.Now()
	if quota == nil {
		_, err := s.db.ExecContext(ctx, `INSERT INTO qichacha_usage (id,owner,service,tool,status,unit_milli_cny,pricing_version,created_at) VALUES (?,?,?,?,'unknown',?,?,?)`, id, owner, service, tool, price, qichachapolicy.PricingVersion, createdAt.UTC().Format(qichachaTimeFormat))
		return id, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err = consumeCapabilityDailyTx(ctx, tx, owner, *quota, createdAt); err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO qichacha_usage (id,owner,service,tool,status,unit_milli_cny,pricing_version,created_at) VALUES (?,?,?,?,'unknown',?,?,?)`, id, owner, service, tool, price, qichachapolicy.PricingVersion, createdAt.UTC().Format(qichachaTimeFormat)); err != nil {
		return "", err
	}
	return id, tx.Commit()
}

// Finish is idempotent. An interrupted dispatch stays unknown, not successful
// or free. Known pre-execution rejection is excluded from usage totals.
func (s *Store) FinishQichachaUsage(ctx context.Context, owner, id, status string) error {
	if strings.TrimSpace(owner) == "" || id == "" {
		return errors.New("owner and receipt are required")
	}
	if status != "succeeded" && status != "failed" && status != "unknown" && status != "rejected" {
		return errors.New("invalid Qichacha usage status")
	}
	_, err := s.db.ExecContext(ctx, `UPDATE qichacha_usage SET status=? WHERE id=? AND owner=? AND status='unknown'`, status, id, owner)
	return err
}

func (s *Store) QichachaUsage(ctx context.Context, owner string) (QichachaUsage, error) {
	return s.qichachaUsageAt(ctx, owner, time.Now())
}

func (s *Store) qichachaUsageAt(ctx context.Context, owner string, now time.Time) (QichachaUsage, error) {
	if strings.TrimSpace(owner) == "" {
		return QichachaUsage{}, errors.New("owner is required")
	}
	loc := time.FixedZone("Asia/Shanghai", 8*60*60)
	today := now.In(loc)
	day := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc)
	start := day.AddDate(0, 0, -29)
	u := QichachaUsage{Available: true, PeriodStart: start.Format("2006-01-02"), PeriodEnd: day.Format("2006-01-02")}
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*),
	 COALESCE(SUM(CASE WHEN status='succeeded' THEN 1 ELSE 0 END),0),
	 COALESCE(SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END),0),
	 COALESCE(SUM(CASE WHEN status='unknown' THEN 1 ELSE 0 END),0),
	 COALESCE(SUM(CASE WHEN status='succeeded' AND unit_milli_cny IS NOT NULL THEN 1 ELSE 0 END),0),
	 COALESCE(SUM(CASE WHEN status='succeeded' AND unit_milli_cny IS NULL THEN 1 ELSE 0 END),0),
	 COALESCE(SUM(CASE WHEN status='succeeded' THEN unit_milli_cny ELSE 0 END),0),
	 COALESCE(SUM(CASE WHEN pricing_version LIKE 'backfill/%' THEN 1 ELSE 0 END),0)
	 FROM qichacha_usage WHERE owner=? AND created_at>=? AND created_at<=? AND status<>'rejected'`, owner, start.UTC().Format(qichachaTimeFormat), now.UTC().Format(qichachaTimeFormat)).Scan(&u.Requests, &u.Succeeded, &u.Failed, &u.Unknown, &u.PricedRequests, &u.UnpricedRequests, &u.EstimatedCostMilliCNY, &u.BackfilledRequests)
	return u, err
}
