package accounts

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/testdb"
)

func dailyTotalsRow(t *testing.T, db *sql.DB, day string) (newAccounts, newTickets, accounts int, found bool) {
	t.Helper()
	err := db.QueryRowContext(context.Background(), `SELECT new_accounts, new_tickets, accounts FROM sesame_daily_totals WHERE day = $1::date`, day).Scan(&newAccounts, &newTickets, &accounts)
	if err == sql.ErrNoRows {
		return 0, 0, 0, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return newAccounts, newTickets, accounts, true
}

func TestDailyTotalsWriteOneRowPerUTCDayAndKeepIt(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	dayStart := time.Date(2001, 3, 10, 0, 0, 0, 0, time.UTC)
	cleanup := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_daily_totals WHERE day IN ('2001-03-10', '1999-03-09', '1999-03-12')`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id LIKE 'daily-totals-%'`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE id LIKE 'daily-totals-%'`)
	}
	cleanup()
	t.Cleanup(cleanup)
	for id, created := range map[string]time.Time{
		"daily-totals-first":  dayStart,
		"daily-totals-last":   dayStart.Add(24*time.Hour - time.Microsecond),
		"daily-totals-before": dayStart.Add(-time.Microsecond),
		"daily-totals-after":  dayStart.Add(24 * time.Hour),
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash, created_at) VALUES ($1, $1 || '@example.invalid', 'fictional-hash', $2)`, id, created); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO sesame_support_requests (id, email, subject, message, status, created_at, updated_at) VALUES ($1, 'daily-totals@example.invalid', 'Fictional subject', 'Fictional body', 'closed', $2, $2)`, id, created); err != nil {
			t.Fatal(err)
		}
	}
	firstPass := dayStart.Add(24*time.Hour + 5*time.Minute)
	if err := store.RecordDailyTotals(ctx, firstPass); err != nil {
		t.Fatal(err)
	}
	newAccounts, newTickets, accounts, found := dailyTotalsRow(t, db, "2001-03-10")
	if !found || newAccounts != 2 || newTickets != 2 {
		t.Fatalf("the row for 2001-03-10 = found %v, %d new accounts, %d new tickets, want 2 and 2", found, newAccounts, newTickets)
	}
	steps := []struct {
		change string
		args   []any
		pass   time.Time
	}{
		{`DELETE FROM sesame_accounts WHERE id = 'daily-totals-first'`, nil, firstPass.Add(time.Hour)},
		{`INSERT INTO sesame_accounts (id, email, password_hash, created_at) VALUES ('daily-totals-late', 'daily-totals-late@example.invalid', 'fictional-hash', $1), ('daily-totals-later', 'daily-totals-later@example.invalid', 'fictional-hash', $1)`, []any{dayStart.Add(time.Hour)}, firstPass.Add(23 * time.Hour)},
	}
	for _, step := range steps {
		if _, err := db.ExecContext(ctx, step.change, step.args...); err != nil {
			t.Fatal(err)
		}
		if err := store.RecordDailyTotals(ctx, step.pass); err != nil {
			t.Fatal(err)
		}
		again, againTickets, againAccounts, _ := dailyTotalsRow(t, db, "2001-03-10")
		if again != newAccounts || againTickets != newTickets || againAccounts != accounts {
			t.Fatalf("a later pass changed the row: %d %d %d, was %d %d %d", again, againTickets, againAccounts, newAccounts, newTickets, accounts)
		}
	}
	var rows int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_daily_totals WHERE day = '2001-03-10'`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("rows for one day = %d %v", rows, err)
	}
	for _, name := range []string{"accounts_id", "account_id", "email", "device_id"} {
		var exists bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = 'sesame_daily_totals' AND column_name = $1)`, name).Scan(&exists); err != nil || exists {
			t.Fatalf("the daily totals table has a %s column", name)
		}
	}
}

func TestDailyTotalsArePurgedAfterTwoYears(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	cleanup := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_daily_totals WHERE day IN ('1999-03-09', '1999-03-12', '2001-03-10')`)
	}
	cleanup()
	t.Cleanup(cleanup)
	for _, day := range []string{"1999-03-09", "1999-03-12"} {
		if _, err := db.ExecContext(ctx, `INSERT INTO sesame_daily_totals (day, accounts, verified_accounts, new_accounts, web_active_30d, desktops_linked, desktops_active_7d, sync_vaults, sync_licences, new_tickets) VALUES ($1::date, 0, 0, 0, 0, 0, 0, 0, 0, 0)`, day); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RecordDailyTotals(ctx, time.Date(2001, 3, 11, 0, 5, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	var kept []string
	rows, err := db.QueryContext(ctx, `SELECT to_char(day, 'YYYY-MM-DD') FROM sesame_daily_totals WHERE day IN ('1999-03-09', '1999-03-12') ORDER BY day`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var day string
		if err := rows.Scan(&day); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, day)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(kept, ",") != "1999-03-12" {
		t.Fatalf("rows kept = %v, want only the one inside two years", kept)
	}
}

func TestDailyTotalsUseTheUTCDayWhateverTheSessionTimeZone(t *testing.T) {
	_, db := lifecycleTestStore(t)
	separator := "?"
	if strings.Contains(testdb.URL(t), "?") {
		separator = "&"
	}
	behind, err := Open(context.Background(), testdb.URL(t)+separator+"timezone=America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = behind.Close() })
	cleanup := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_daily_totals WHERE day IN ('2001-05-19', '2001-05-20')`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id LIKE 'daily-zone-%'`)
	}
	cleanup()
	t.Cleanup(cleanup)
	for id, created := range map[string]time.Time{
		"daily-zone-early": time.Date(2001, 5, 20, 0, 30, 0, 0, time.UTC),
		"daily-zone-late":  time.Date(2001, 5, 20, 23, 30, 0, 0, time.UTC),
		"daily-zone-next":  time.Date(2001, 5, 21, 0, 10, 0, 0, time.UTC),
	} {
		if _, err := db.ExecContext(context.Background(), `INSERT INTO sesame_accounts (id, email, password_hash, created_at) VALUES ($1, $1 || '@example.invalid', 'fictional-hash', $2)`, id, created); err != nil {
			t.Fatal(err)
		}
	}
	if err := behind.RecordDailyTotals(context.Background(), time.Date(2001, 5, 21, 0, 30, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	newAccounts, _, _, found := dailyTotalsRow(t, db, "2001-05-20")
	if !found || newAccounts != 2 {
		t.Fatalf("a pass at 00:30 UTC on 21 May wrote the row for 20 May %v with %d new accounts, want 2", found, newAccounts)
	}
	if _, _, _, found := dailyTotalsRow(t, db, "2001-05-19"); found {
		t.Fatal("a session behind UTC wrote the row for the wrong day")
	}
}
