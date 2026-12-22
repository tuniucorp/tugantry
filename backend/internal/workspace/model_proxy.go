package workspace

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

func (s *Store) DailyModelProxyTokens(ctx context.Context, scopeKind, scopeID, usageDay string) (int64, error) {
	scopeKind = strings.TrimSpace(scopeKind)
	scopeID = strings.TrimSpace(scopeID)
	usageDay = strings.TrimSpace(usageDay)
	if scopeKind == "" || scopeID == "" || usageDay == "" {
		return 0, errors.New("scopeKind, scopeID, and usageDay are required")
	}
	var used int64
	err := s.db.QueryRowContext(ctx, `SELECT tokens_used FROM model_proxy_daily_usage
		WHERE scope_kind=? AND scope_id=? AND usage_day=?`, scopeKind, scopeID, usageDay).Scan(&used)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return used, err
}

func (s *Store) AddDailyModelProxyTokens(ctx context.Context, scopeKind, scopeID, usageDay string, tokens int64) (int64, error) {
	scopeKind = strings.TrimSpace(scopeKind)
	scopeID = strings.TrimSpace(scopeID)
	usageDay = strings.TrimSpace(usageDay)
	if scopeKind == "" || scopeID == "" || usageDay == "" || tokens < 0 {
		return 0, errors.New("invalid daily model proxy usage parameters")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `INSERT INTO model_proxy_daily_usage(scope_kind,scope_id,usage_day,tokens_used,requests_count,updated_at)
		VALUES(?,?,?,?,1,?)
		ON CONFLICT(scope_kind,scope_id,usage_day) DO UPDATE SET
			tokens_used = model_proxy_daily_usage.tokens_used + excluded.tokens_used,
			requests_count = model_proxy_daily_usage.requests_count + 1,
			updated_at = excluded.updated_at`,
		scopeKind, scopeID, usageDay, tokens, now)
	if err != nil {
		return 0, err
	}
	return s.DailyModelProxyTokens(ctx, scopeKind, scopeID, usageDay)
}
