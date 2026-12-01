package accounts

import (
	"context"
	"database/sql"
	"time"
)

type ProjectTotals struct {
	Accounts         int
	VerifiedAccounts int
	NewAccounts      int
	SignedIn30d      int
	DesktopsLinked   int
	DesktopsActive7d int
	SyncVaults       int
	SyncLicences     int
	NewTickets       int
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func ProjectTotalsAt(ctx context.Context, q rowQuerier, asOf, newSince time.Time) (ProjectTotals, error) {
	var totals ProjectTotals
	err := q.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM sesame_accounts WHERE created_at < $1),
			(SELECT COUNT(*) FROM sesame_accounts WHERE created_at < $1 AND email_verified_at IS NOT NULL),
			(SELECT COUNT(*) FROM sesame_accounts WHERE created_at >= $2 AND created_at < $1),
			(SELECT COUNT(*) FROM (
				SELECT account_id FROM sesame_account_events WHERE event_type IN ('sign_in', 'password_recovered') AND created_at >= $1::timestamptz - INTERVAL '30 days' AND created_at < $1
				UNION
				SELECT account_id FROM sesame_sessions WHERE created_at >= $1::timestamptz - INTERVAL '30 days' AND created_at < $1
			) signed_in),
			(SELECT COUNT(*) FROM sesame_desktop_connections WHERE created_at < $1 AND expires_at > $1),
			(SELECT COUNT(*) FROM sesame_desktop_connections WHERE created_at < $1 AND last_seen_at >= $1::timestamptz - INTERVAL '7 days' AND expires_at > $1),
			(SELECT COUNT(*) FROM sesame_sync3_vaults WHERE created_at < $1),
			(SELECT COUNT(*) FROM sesame_licences WHERE product = 'sync' AND status IN ('active', 'grace_period') AND issued_at < $1),
			(SELECT COUNT(*) FROM sesame_support_requests WHERE created_at >= $2 AND created_at < $1)
	`, asOf.UTC(), newSince.UTC()).Scan(&totals.Accounts, &totals.VerifiedAccounts, &totals.NewAccounts, &totals.SignedIn30d, &totals.DesktopsLinked, &totals.DesktopsActive7d, &totals.SyncVaults, &totals.SyncLicences, &totals.NewTickets)
	return totals, err
}
