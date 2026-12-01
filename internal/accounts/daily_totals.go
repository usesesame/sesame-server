package accounts

import (
	"context"
	"time"
)

const DailyTotalsKept = 730 * 24 * time.Hour

func (s *PostgresStore) RecordDailyTotals(ctx context.Context, now time.Time) error {
	dayEnd := now.UTC().Truncate(24 * time.Hour)
	dayStart := dayEnd.Add(-24 * time.Hour)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_daily_totals (
			day, accounts, verified_accounts, new_accounts, web_active_30d,
			desktops_linked, desktops_active_7d, sync_vaults, sync_licences, new_tickets
		)
		SELECT
			($1::timestamptz AT TIME ZONE 'UTC')::date,
			(SELECT COUNT(*) FROM sesame_accounts),
			(SELECT COUNT(*) FROM sesame_accounts WHERE email_verified_at IS NOT NULL),
			(SELECT COUNT(*) FROM sesame_accounts WHERE created_at >= $1 AND created_at < $2),
			(SELECT COUNT(DISTINCT account_id) FROM sesame_sessions WHERE last_seen_at >= $3::timestamptz - INTERVAL '30 days'),
			(SELECT COUNT(*) FROM sesame_desktop_connections WHERE expires_at > $3),
			(SELECT COUNT(*) FROM sesame_desktop_connections WHERE last_seen_at >= $3::timestamptz - INTERVAL '7 days'),
			(SELECT COUNT(*) FROM sesame_sync3_vaults),
			(SELECT COUNT(*) FROM sesame_licences WHERE product = 'sync' AND status IN ('active', 'grace_period')),
			(SELECT COUNT(*) FROM sesame_support_requests WHERE created_at >= $1 AND created_at < $2)
		ON CONFLICT (day) DO NOTHING
	`, dayStart, dayEnd, now.UTC()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_daily_totals WHERE day < ($1::timestamptz AT TIME ZONE 'UTC')::date`, now.UTC().Add(-DailyTotalsKept)); err != nil {
		return err
	}
	return tx.Commit()
}
