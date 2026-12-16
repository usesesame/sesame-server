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
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_daily_totals WHERE day < $1::date - INTERVAL '2 years'`, dayEnd.Format("2006-01-02")); err != nil {
		return err
	}
	var recorded bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_daily_totals WHERE day = $1::date)`, dayStart.Format("2006-01-02")).Scan(&recorded); err != nil {
		return err
	}
	if recorded {
		return tx.Commit()
	}
	totals, err := ProjectTotalsAt(ctx, tx, dayEnd, dayStart)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_daily_totals (
			day, accounts, verified_accounts, new_accounts, web_active_30d,
			desktops_linked, desktops_active_7d, sync_vaults, sync_licences, new_tickets
		)
		VALUES ($1::date, $2, $3, $4, $5, $6, $7, $8, $9,
			(SELECT COUNT(*) FROM sesame_support_requests WHERE created_at >= $10 AND created_at < $11))
		ON CONFLICT (day) DO NOTHING
	`, dayStart.Format("2006-01-02"), totals.Accounts, totals.VerifiedAccounts, totals.NewAccounts, totals.SignedIn30d,
		totals.DesktopsLinked, totals.DesktopsActive7d, totals.SyncVaults, totals.SyncLicences, dayStart, dayEnd); err != nil {
		return err
	}
	return tx.Commit()
}
