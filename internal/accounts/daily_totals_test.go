package accounts

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/testdb"
)

type dailyRow struct {
	accounts, verified, newAccounts, webActive, desktopsLinked, desktopsActive, vaults, licences, newTickets int
}

func readDailyRow(t *testing.T, db *sql.DB, day string) (dailyRow, bool) {
	t.Helper()
	var row dailyRow
	err := db.QueryRowContext(context.Background(), `
		SELECT accounts, verified_accounts, new_accounts, web_active_30d, desktops_linked, desktops_active_7d, sync_vaults, sync_licences, new_tickets
		FROM sesame_daily_totals WHERE day = $1::date
	`, day).Scan(&row.accounts, &row.verified, &row.newAccounts, &row.webActive, &row.desktopsLinked, &row.desktopsActive, &row.vaults, &row.licences, &row.newTickets)
	if err == sql.ErrNoRows {
		return dailyRow{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return row, true
}

func TestDailyTotalsDescribeTheEndOfOneUTCDayAndKeepIt(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	dayStart := time.Date(2001, 3, 10, 0, 0, 0, 0, time.UTC)
	dayEnd := dayStart.Add(24 * time.Hour)
	cleanup := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_daily_totals WHERE day = '2001-03-10'`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_sync3_vaults WHERE id LIKE 'daily-totals-%'`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id LIKE 'daily-totals-%'`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE id LIKE 'daily-totals-%'`)
	}
	cleanup()
	t.Cleanup(cleanup)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	for _, account := range []struct {
		id       string
		created  time.Time
		verified any
	}{
		{"daily-totals-before", dayStart.Add(-time.Microsecond), dayStart.Add(-time.Microsecond)},
		{"daily-totals-first", dayStart, dayStart.Add(time.Hour)},
		{"daily-totals-last", dayEnd.Add(-time.Microsecond), nil},
		{"daily-totals-after", dayEnd, dayEnd},
	} {
		exec(`INSERT INTO sesame_accounts (id, email, password_hash, created_at, email_verified_at) VALUES ($1, $1 || '@example.invalid', 'fictional-hash', $2, $3)`, account.id, account.created, account.verified)
		exec(`INSERT INTO sesame_support_requests (id, email, subject, message, status, created_at, updated_at) VALUES ($1, 'daily-totals@example.invalid', 'Fictional subject', 'Fictional body', 'closed', $2, $2)`, account.id, account.created)
	}
	for index, signIn := range []struct {
		account string
		at      time.Time
	}{
		{"daily-totals-first", dayStart.Add(2 * time.Hour)},
		{"daily-totals-first", dayStart.Add(3 * time.Hour)},
		{"daily-totals-first", dayStart.Add(4 * time.Hour)},
		{"daily-totals-before", dayEnd.Add(-31 * 24 * time.Hour)},
		{"daily-totals-last", dayEnd},
	} {
		exec(`INSERT INTO sesame_account_events (id, account_id, event_type, label, created_at, expires_at) VALUES ($1, $2, 'sign_in', 'Firefox on Linux', $3, $3::timestamptz + INTERVAL '180 days')`, fmt.Sprintf("daily-totals-event-%d", index), signIn.account, signIn.at)
	}
	exec(`INSERT INTO sesame_account_events (id, account_id, event_type, label, created_at, expires_at) VALUES
		('daily-totals-event-password', 'daily-totals-after', 'password_changed', 'Firefox on Linux', $1, $1::timestamptz + INTERVAL '180 days'),
		('daily-totals-event-recovered', 'daily-totals-before', 'password_recovered', 'Firefox on Linux', $2, $2::timestamptz + INTERVAL '180 days')`, dayEnd.Add(-time.Hour), dayStart)
	exec(`INSERT INTO sesame_sessions (token_hash, id, account_id, expires_at, created_at) VALUES ('\x0d01'::bytea, 'daily-totals-session', 'daily-totals-last', $1, $2)`, dayEnd.Add(29*24*time.Hour), dayEnd.Add(-2*time.Hour))
	for index, desktop := range []struct {
		created, expires, seen time.Time
	}{
		{dayStart, dayEnd.Add(10 * 24 * time.Hour), dayEnd.Add(-24 * time.Hour)},
		{dayStart, dayEnd.Add(-time.Hour), dayEnd.Add(-8 * 24 * time.Hour)},
		{dayEnd.Add(time.Hour), dayEnd.Add(30 * 24 * time.Hour), dayEnd.Add(time.Hour)},
		{dayStart, dayEnd.Add(30 * 24 * time.Hour), dayEnd},
		{dayStart, dayEnd.Add(-time.Hour), dayEnd.Add(-2 * time.Hour)},
		{dayStart, dayEnd.Add(30 * 24 * time.Hour), dayEnd.Add(-8 * 24 * time.Hour)},
	} {
		exec(`INSERT INTO sesame_desktop_connections (token_hash, account_id, device_id, device_name, created_at, expires_at, last_seen_at) VALUES (convert_to($1, 'UTF8'), 'daily-totals-first', $1, 'Fictional desktop', $2, $3, $4)`, fmt.Sprintf("daily-totals-device-%d", index), desktop.created, desktop.expires, desktop.seen)
	}
	for index, created := range []time.Time{dayStart, dayEnd} {
		exec(`INSERT INTO sesame_sync3_vaults (id, owner_key, current_revision, head_index, epoch, created_at, updated_at) VALUES ($1, $1, 0, 0, 0, $2, $2)`, fmt.Sprintf("daily-totals-vault-%d", index), created)
	}
	for index, edge := range []struct {
		kind string
		at   time.Time
	}{
		{"event", dayEnd.Add(-30 * 24 * time.Hour)},
		{"event", dayEnd.Add(-30*24*time.Hour - time.Microsecond)},
		{"event", dayEnd},
		{"session", dayEnd.Add(-30 * 24 * time.Hour)},
		{"session", dayEnd.Add(-30*24*time.Hour - time.Microsecond)},
		{"session", dayEnd},
	} {
		account := fmt.Sprintf("daily-totals-edge-%d", index)
		exec(`INSERT INTO sesame_accounts (id, email, password_hash, created_at) VALUES ($1, $1 || '@example.invalid', 'fictional-hash', $2)`, account, dayEnd.Add(time.Hour))
		if edge.kind == "event" {
			exec(`INSERT INTO sesame_account_events (id, account_id, event_type, label, created_at, expires_at) VALUES ($1, $1, 'sign_in', 'Firefox on Linux', $2, $2::timestamptz + INTERVAL '180 days')`, account, edge.at)
		} else {
			exec(`INSERT INTO sesame_sessions (token_hash, id, account_id, expires_at, created_at) VALUES (convert_to($1, 'UTF8'), $1, $1, $2::timestamptz + INTERVAL '30 days', $2)`, account, edge.at)
		}
	}

	for index, licence := range []struct {
		account, product, status string
		issued                   time.Time
		expires, graceEnds       any
	}{
		{"daily-totals-first", "sync", "active", dayStart, nil, nil},
		{"daily-totals-first", "other", "active", dayStart, nil, nil},
		{"daily-totals-before", "sync", "grace_period", dayStart, nil, dayEnd.Add(time.Hour)},
		{"daily-totals-before", "sync", "revoked", dayStart, nil, nil},
		{"daily-totals-last", "sync", "active", dayStart, dayEnd.Add(-time.Hour), nil},
		{"daily-totals-edge-0", "sync", "grace_period", dayStart, nil, dayEnd.Add(-time.Hour)},
		{"daily-totals-edge-1", "other", "active", dayStart, nil, nil},
		{"daily-totals-edge-2", "sync", "active", dayEnd, nil, nil},
		{"daily-totals-edge-3", "sync", "active", dayStart, nil, nil},
	} {
		exec(`INSERT INTO sesame_licences (id, account_id, product, status, source, issued_at, expires_at, grace_ends_at) VALUES ($1, $2, $3, $4, 'manual', $5, $6, $7)`, fmt.Sprintf("daily-totals-licence-%d", index), licence.account, licence.product, licence.status, licence.issued, licence.expires, licence.graceEnds)
	}
	exec(`INSERT INTO sesame_licences (id, account_id, product, status, source, issued_at) VALUES ('daily-totals-licence-billing', 'daily-totals-first', 'sync', 'active', 'billing', $1)`, dayStart)
	firstPass := dayEnd.Add(5 * time.Minute)
	if err := store.RecordDailyTotals(ctx, firstPass); err != nil {
		t.Fatal(err)
	}
	want := dailyRow{accounts: 3, verified: 2, newAccounts: 2, webActive: 5, desktopsLinked: 3, desktopsActive: 2, vaults: 1, licences: 2, newTickets: 2}
	row, found := readDailyRow(t, db, "2001-03-10")
	if !found || row != want {
		t.Fatalf("the row for 2001-03-10 = %+v found %v, want %+v", row, found, want)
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
		exec(step.change, step.args...)
		if err := store.RecordDailyTotals(ctx, step.pass); err != nil {
			t.Fatal(err)
		}
		if again, _ := readDailyRow(t, db, "2001-03-10"); again != want {
			t.Fatalf("a later pass changed the row to %+v", again)
		}
	}
	var rows int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_daily_totals WHERE day = '2001-03-10'`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("rows for one day = %d %v", rows, err)
	}
	for _, name := range []string{"account_id", "email", "device_id"} {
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
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_daily_totals WHERE day IN ('1999-03-10', '1999-03-11', '2001-03-10')`)
	}
	cleanup()
	t.Cleanup(cleanup)
	for _, day := range []string{"1999-03-10", "1999-03-11"} {
		if _, err := db.ExecContext(ctx, `INSERT INTO sesame_daily_totals (day, accounts, verified_accounts, new_accounts, web_active_30d, desktops_linked, desktops_active_7d, sync_vaults, sync_licences, new_tickets) VALUES ($1::date, 0, 0, 0, 0, 0, 0, 0, 0, 0)`, day); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RecordDailyTotals(ctx, time.Date(2001, 3, 11, 0, 5, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	var kept []string
	rows, err := db.QueryContext(ctx, `SELECT to_char(day, 'YYYY-MM-DD') FROM sesame_daily_totals WHERE day IN ('1999-03-10', '1999-03-11') ORDER BY day`)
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
	if strings.Join(kept, ",") != "1999-03-11" {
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
	row, found := readDailyRow(t, db, "2001-05-20")
	if !found || row.newAccounts != 2 {
		t.Fatalf("a pass at 00:30 UTC on 21 May wrote the row for 20 May %v with %d new accounts, want 2", found, row.newAccounts)
	}
	if _, found := readDailyRow(t, db, "2001-05-19"); found {
		t.Fatal("a session behind UTC wrote the row for the wrong day")
	}
}

func TestTheMaintenanceEntryRecordsYesterdayByTheDatabaseClock(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	var yesterday string
	if err := db.QueryRowContext(ctx, `SELECT to_char((NOW() AT TIME ZONE 'UTC')::date - 1, 'YYYY-MM-DD')`).Scan(&yesterday); err != nil {
		t.Fatal(err)
	}
	cleanup := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_daily_totals WHERE day >= $1::date - 3`, yesterday)
	}
	cleanup()
	t.Cleanup(cleanup)
	if err := store.RecordDailyTotalsNow(ctx); err != nil {
		t.Fatal(err)
	}
	var days []string
	rows, err := db.QueryContext(ctx, `SELECT to_char(day, 'YYYY-MM-DD') FROM sesame_daily_totals WHERE day >= $1::date - 3 ORDER BY day`, yesterday)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var day string
		if err := rows.Scan(&day); err != nil {
			t.Fatal(err)
		}
		days = append(days, day)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(days, ",") != yesterday {
		t.Fatalf("the maintenance entry wrote %v, want only %s", days, yesterday)
	}
}

func TestADayThatAlreadyHasARowIsNotCountedAgain(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	cleanup := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_daily_totals WHERE day = '2001-08-14'`)
	}
	cleanup()
	t.Cleanup(cleanup)
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_daily_totals (day, accounts, verified_accounts, new_accounts, web_active_30d, desktops_linked, desktops_active_7d, sync_vaults, sync_licences, new_tickets) VALUES ('2001-08-14', 0, 0, 0, 0, 0, 0, 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	blocker, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.ExecContext(ctx, `LOCK TABLE sesame_accounts IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	budget, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := store.RecordDailyTotals(budget, time.Date(2001, 8, 15, 0, 40, 0, 0, time.UTC)); err != nil {
		t.Fatalf("a pass for a day that already has a row read the counted tables: %v", err)
	}
}

func TestTheMaintenanceEntryTakesTheDayFromTheDatabaseClock(t *testing.T) {
	_, db := lifecycleTestStore(t)
	ctx := context.Background()
	const schema = "daily_totals_test_clock"
	cleanup := func() {
		_, _ = db.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS `+schema+` CASCADE`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_daily_totals WHERE day IN ('2001-07-03', '2001-07-04')`)
	}
	cleanup()
	t.Cleanup(cleanup)
	if _, err := db.ExecContext(ctx, `CREATE SCHEMA `+schema+`; CREATE FUNCTION `+schema+`.now() RETURNS timestamptz LANGUAGE sql AS $$ SELECT TIMESTAMPTZ '2001-07-04 00:30:00+00' $$`); err != nil {
		t.Fatal(err)
	}
	separator := "?"
	if strings.Contains(testdb.URL(t), "?") {
		separator = "&"
	}
	clocked, err := Open(ctx, testdb.URL(t)+separator+"search_path=public,"+schema+",pg_catalog")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = clocked.Close() })
	if err := clocked.RecordDailyTotalsNow(ctx); err != nil {
		t.Fatal(err)
	}
	if _, found := readDailyRow(t, db, "2001-07-03"); !found {
		t.Fatal("the maintenance entry did not take the day from the database clock")
	}
}

func TestTheActivityEventsHaveAnIndexForTheSignInCount(t *testing.T) {
	_, db := lifecycleTestStore(t)
	var definition string
	if err := db.QueryRowContext(context.Background(), `SELECT indexdef FROM pg_indexes WHERE indexname = 'sesame_account_events_type_time_idx'`).Scan(&definition); err != nil {
		t.Fatalf("the sign-in count index is missing: %v", err)
	}
	if !strings.Contains(definition, "(event_type, created_at)") {
		t.Fatalf("the sign-in count index = %s", definition)
	}
}

func TestTwoProcessesWritingTheSameDayBothSucceedWithOneRow(t *testing.T) {
	store, db := lifecycleTestStore(t)
	other, err := Open(context.Background(), testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	cleanup := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_daily_totals WHERE day BETWEEN '2001-09-01' AND '2001-09-20'`)
	}
	cleanup()
	t.Cleanup(cleanup)
	for day := 1; day <= 20; day++ {
		pass := time.Date(2001, 9, day+1, 0, 30, 0, 0, time.UTC)
		errs := make(chan error, 2)
		for _, writer := range []*PostgresStore{store, other} {
			go func(writer *PostgresStore) { errs <- writer.RecordDailyTotals(context.Background(), pass) }(writer)
		}
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatalf("a concurrent writer for 2001-09-%02d failed: %v", day, err)
			}
		}
	}
	var rows int
	if err := db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_daily_totals WHERE day BETWEEN '2001-09-01' AND '2001-09-20'`).Scan(&rows); err != nil || rows != 20 {
		t.Fatalf("rows = %d %v, want one for each of 20 days", rows, err)
	}
}
