package admin

import (
	"context"
	"database/sql"
	"regexp"
	"sort"
	"time"

	"usesesame.app/backend/internal/accounts"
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

func HistoryStart(today time.Time) time.Time {
	start := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -projectHistoryDays)
	return start.AddDate(0, 0, -((int(start.Weekday()) + 6) % 7))
}

func (s *Store) ProjectNumbers(ctx context.Context) (ProjectNumbers, error) {
	numbers := ProjectNumbers{Platforms: []NamedCount{}, Versions: []NamedCount{}, Days: []DailyTotals{}}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return ProjectNumbers{}, err
	}
	defer tx.Rollback()
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT NOW()`).Scan(&now); err != nil {
		return ProjectNumbers{}, err
	}
	totals, err := accounts.ProjectTotalsAt(ctx, tx, now, now.Add(-30*24*time.Hour))
	if err != nil {
		return ProjectNumbers{}, err
	}
	numbers.Accounts, numbers.VerifiedAccounts, numbers.NewAccounts30d = totals.Accounts, totals.VerifiedAccounts, totals.NewAccounts
	numbers.WebActive30d, numbers.DesktopsLinked, numbers.DesktopsActive7d = totals.SignedIn30d, totals.DesktopsLinked, totals.DesktopsActive7d
	numbers.SyncVaults, numbers.SyncLicences = totals.SyncVaults, totals.SyncLicences
	platforms, err := desktopCounts(ctx, tx, "platform", knownPlatform)
	if err != nil {
		return ProjectNumbers{}, err
	}
	versions, err := desktopCounts(ctx, tx, "app_version", knownVersion)
	if err != nil {
		return ProjectNumbers{}, err
	}
	numbers.Platforms, numbers.Versions = platforms, versions
	rows, err := tx.QueryContext(ctx, `
		SELECT to_char(day, 'YYYY-MM-DD'), accounts, verified_accounts, new_accounts, web_active_30d,
			desktops_linked, desktops_active_7d, sync_vaults, sync_licences, new_tickets
		FROM sesame_daily_totals
		WHERE day >= $1::date
		ORDER BY day
	`, HistoryStart(now.UTC()).Format("2006-01-02"))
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

const (
	desktopGroupsShown = 7
	desktopGroupOther  = "other"
)

var (
	knownPlatforms      = map[string]bool{"linux": true, "windows": true, "macos": true}
	knownVersionPattern = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$`)
)

func knownPlatform(value string) bool { return knownPlatforms[value] }

func knownVersion(value string) bool { return knownVersionPattern.MatchString(value) }

func desktopCounts(ctx context.Context, tx *sql.Tx, column string, known func(string) bool) ([]NamedCount, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT COALESCE(TRIM(`+column+`), ''), COUNT(*)
		FROM sesame_desktop_connections
		WHERE expires_at > NOW()
		GROUP BY 1
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	raw := map[string]int{}
	for rows.Next() {
		var name string
		var count int
		if err := rows.Scan(&name, &count); err != nil {
			return nil, err
		}
		raw[name] += count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return groupDesktopCounts(raw, known), nil
}

func groupDesktopCounts(raw map[string]int, known func(string) bool) []NamedCount {
	grouped := map[string]int{}
	for name, count := range raw {
		if name != "" && !known(name) {
			name = desktopGroupOther
		}
		grouped[name] += count
	}
	counts := make([]NamedCount, 0, len(grouped))
	other := grouped[desktopGroupOther]
	unknown := grouped[""]
	for name, count := range grouped {
		if name != desktopGroupOther && name != "" {
			counts = append(counts, NamedCount{Name: name, Count: count})
		}
	}
	sort.Slice(counts, func(i, j int) bool {
		if counts[i].Count != counts[j].Count {
			return counts[i].Count > counts[j].Count
		}
		return counts[i].Name < counts[j].Name
	})
	if len(counts) > desktopGroupsShown {
		for _, folded := range counts[desktopGroupsShown:] {
			other += folded.Count
		}
		counts = counts[:desktopGroupsShown]
	}
	if unknown > 0 {
		counts = append(counts, NamedCount{Name: "", Count: unknown})
	}
	if other > 0 {
		counts = append(counts, NamedCount{Name: desktopGroupOther, Count: other})
	}
	return counts
}
