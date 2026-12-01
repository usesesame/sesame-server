package accounts

import (
	"context"
	"time"
)

func (s *PostgresStore) RecordDailyTotalsNow(ctx context.Context) error {
	var now time.Time
	if err := s.db.QueryRowContext(ctx, `SELECT NOW()`).Scan(&now); err != nil {
		return err
	}
	return s.RecordDailyTotals(ctx, now)
}

func (s *PostgresStore) RecordDailyTotals(ctx context.Context, now time.Time) error {
	dayEnd := now.UTC().Truncate(24 * time.Hour)
	dayStart := dayEnd.Add(-24 * time.Hour)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_daily_totals WHERE day < ($1::timestamptz AT TIME ZONE 'UTC')::date - INTERVAL '2 years'`, now.UTC()); err != nil {
		return err
	}
	var recorded bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_daily_totals WHERE day = ($1::timestamptz AT TIME ZONE 'UTC')::date)`, dayStart).Scan(&recorded); err != nil {
		return err
	}
	if recorded {
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_daily_totals (
			day, accounts, verified_accounts, new_accounts, web_active_30d,
			desktops_linked, desktops_active_7d, sync_vaults, sync_licences, new_tickets
		)
		SELECT
			($1::timestamptz AT TIME ZONE 'UTC')::date,
			(SELECT COUNT(*) FROM sesame_accounts WHERE created_at < $2),
			(SELECT COUNT(*) FROM sesame_accounts WHERE created_at < $2 AND email_verified_at IS NOT NULL),
			(SELECT COUNT(*) FROM sesame_accounts WHERE created_at >= $1 AND created_at < $2),
			(SELECT COUNT(*) FROM (
				SELECT account_id FROM sesame_account_events WHERE event_type IN ('sign_in', 'password_recovered') AND created_at >= $2::timestamptz - INTERVAL '30 days' AND created_at < $2
				UNION
				SELECT account_id FROM sesame_sessions WHERE created_at >= $2::timestamptz - INTERVAL '30 days' AND created_at < $2
			) signed_in),
			(SELECT COUNT(*) FROM sesame_desktop_connections WHERE created_at < $2 AND expires_at > $2),
			(SELECT COUNT(*) FROM sesame_desktop_connections WHERE created_at < $2 AND last_seen_at >= $2::timestamptz - INTERVAL '7 days' AND expires_at > $2),
			(SELECT COUNT(*) FROM sesame_sync3_vaults WHERE created_at < $2),
			(SELECT COUNT(*) FROM sesame_licences WHERE product = 'sync' AND status IN ('active', 'grace_period') AND issued_at < $2),
			(SELECT COUNT(*) FROM sesame_support_requests WHERE created_at >= $1 AND created_at < $2)
		ON CONFLICT (day) DO NOTHING
	`, dayStart, dayEnd); err != nil {
		return err
	}
	return tx.Commit()
}
