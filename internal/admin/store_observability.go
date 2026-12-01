package admin

import (
	"context"
	"database/sql"
)

func (s *Store) Overview(ctx context.Context) (Overview, error) {
	var overview Overview
	err := s.db.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM sesame_accounts),
			(SELECT COUNT(*) FROM sesame_accounts WHERE created_at >= NOW() - INTERVAL '7 days'),
			(SELECT COUNT(*) FROM sesame_accounts WHERE beta_access = TRUE),
			(SELECT COUNT(*) FROM sesame_accounts WHERE email_verified_at IS NULL),
			(SELECT COUNT(*) FROM sesame_accounts WHERE suspended_at IS NOT NULL),
			(SELECT COUNT(*) FROM sesame_admin_sessions WHERE expires_at > NOW()),
			(SELECT COUNT(*) FROM sesame_support_requests WHERE `+notClosedTicketCondition+`),
			(SELECT COUNT(*) FROM sesame_support_requests WHERE `+notClosedTicketCondition+` AND assigned_admin_id IS NULL),
			(SELECT COUNT(*) FROM sesame_support_requests WHERE `+notClosedTicketCondition+` AND priority = 'urgent')
	`).Scan(&overview.Users, &overview.NewUsersThisWeek, &overview.BetaUsers, &overview.UnverifiedUsers, &overview.SuspendedUsers, &overview.ActiveAdminSessions, &overview.OpenTickets, &overview.UnassignedTickets, &overview.UrgentTickets)
	return overview, err
}

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *Store) SchemaVersion(ctx context.Context) (string, error) {
	var version string
	err := s.db.QueryRowContext(ctx, `SELECT version FROM sesame_schema_migrations ORDER BY version DESC LIMIT 1`).Scan(&version)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return version, err
}

const projectHistoryDays = 182

func (s *Store) ProjectNumbers(ctx context.Context) (ProjectNumbers, error) {
	numbers := ProjectNumbers{Platforms: []NamedCount{}, Versions: []NamedCount{}, Days: []DailyTotals{}}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return ProjectNumbers{}, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM sesame_accounts),
			(SELECT COUNT(*) FROM sesame_accounts WHERE email_verified_at IS NOT NULL),
			(SELECT COUNT(*) FROM sesame_accounts WHERE created_at >= NOW() - INTERVAL '30 days'),
			(SELECT COUNT(DISTINCT account_id) FROM sesame_sessions WHERE last_seen_at >= NOW() - INTERVAL '30 days'),
			(SELECT COUNT(*) FROM sesame_desktop_connections WHERE expires_at > NOW()),
			(SELECT COUNT(*) FROM sesame_desktop_connections WHERE last_seen_at >= NOW() - INTERVAL '7 days'),
			(SELECT COUNT(*) FROM sesame_sync3_vaults),
			(SELECT COUNT(*) FROM sesame_licences WHERE product = 'sync' AND status IN ('active', 'grace_period'))
	`).Scan(&numbers.Accounts, &numbers.VerifiedAccounts, &numbers.NewAccounts30d, &numbers.WebActive30d, &numbers.DesktopsLinked, &numbers.DesktopsActive7d, &numbers.SyncVaults, &numbers.SyncLicences); err != nil {
		return ProjectNumbers{}, err
	}
	for _, breakdown := range []struct {
		column string
		into   *[]NamedCount
	}{{"platform", &numbers.Platforms}, {"app_version", &numbers.Versions}} {
		counts, err := desktopCounts(ctx, tx, breakdown.column)
		if err != nil {
			return ProjectNumbers{}, err
		}
		*breakdown.into = counts
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT to_char(day, 'YYYY-MM-DD'), accounts, verified_accounts, new_accounts, web_active_30d,
			desktops_linked, desktops_active_7d, sync_vaults, sync_licences, new_tickets
		FROM sesame_daily_totals
		WHERE day >= (NOW() AT TIME ZONE 'UTC')::date - $1::int
		ORDER BY day
	`, projectHistoryDays)
	if err != nil {
		return ProjectNumbers{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var day DailyTotals
		if err := rows.Scan(&day.Day, &day.Accounts, &day.VerifiedAccounts, &day.NewAccounts, &day.WebActive30d, &day.DesktopsLinked, &day.DesktopsActive7d, &day.SyncVaults, &day.SyncLicences, &day.NewTickets); err != nil {
			return ProjectNumbers{}, err
		}
		numbers.Days = append(numbers.Days, day)
	}
	return numbers, rows.Err()
}

func desktopCounts(ctx context.Context, tx *sql.Tx, column string) ([]NamedCount, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT COALESCE(NULLIF(TRIM(`+column+`), ''), ''), COUNT(*)
		FROM sesame_desktop_connections
		WHERE expires_at > NOW()
		GROUP BY 1
		ORDER BY 2 DESC, 1
		LIMIT 8
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := []NamedCount{}
	for rows.Next() {
		var count NamedCount
		if err := rows.Scan(&count.Name, &count.Count); err != nil {
			return nil, err
		}
		counts = append(counts, count)
	}
	return counts, rows.Err()
}
