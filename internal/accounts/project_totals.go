package accounts

import (
	"context"
	"database/sql"
	"errors"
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
			(SELECT COUNT(*) FROM sesame_desktop_connections WHERE `+linkedDesktopCondition("$1")+`),
			(SELECT COUNT(*) FROM sesame_desktop_connections WHERE `+linkedDesktopCondition("$1")+` AND last_seen_at >= $1::timestamptz - INTERVAL '7 days'),
			(SELECT COUNT(*) FROM sesame_sync3_vaults WHERE created_at < $1),
			(SELECT COUNT(DISTINCT licence.account_id) FROM sesame_licences licence JOIN sesame_accounts account ON account.id = licence.account_id
				WHERE account.email_verified_at IS NOT NULL AND licence.product = $3 AND licence.issued_at < $1 AND `+liveLicenceCondition("$1")+`),
			(SELECT COUNT(*) FROM sesame_support_requests WHERE created_at >= $2 AND created_at < $1)
	`, asOf.UTC(), newSince.UTC(), SyncProduct).Scan(&totals.Accounts, &totals.VerifiedAccounts, &totals.NewAccounts, &totals.SignedIn30d, &totals.DesktopsLinked, &totals.DesktopsActive7d, &totals.SyncVaults, &totals.SyncLicences, &totals.NewTickets)
	return totals, err
}

func liveLicenceCondition(at string) string {
	return "((status = 'active' AND (expires_at IS NULL OR expires_at > " + at + ")) OR (status = 'grace_period' AND grace_ends_at > " + at + "))"
}

func linkedDesktopCondition(at string) string {
	return "created_at < " + at + " AND expires_at > " + at
}

func DesktopGroupsAt(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, asOf time.Time, column string) (map[string]int, error) {
	if column != "platform" && column != "app_version" {
		return nil, errors.New("desktops can be grouped only by platform or app version")
	}
	rows, err := q.QueryContext(ctx, `
		SELECT COALESCE(TRIM(`+column+`), ''), COUNT(*)
		FROM sesame_desktop_connections
		WHERE `+linkedDesktopCondition("$1")+`
		GROUP BY 1
	`, asOf.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := map[string]int{}
	for rows.Next() {
		var name string
		var count int
		if err := rows.Scan(&name, &count); err != nil {
			return nil, err
		}
		groups[name] += count
	}
	return groups, rows.Err()
}
