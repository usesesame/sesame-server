package admin

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"usesesame.app/backend/internal/testdb"
)

func TestProjectNumbersCountAsOfTheDatabaseClockAndTheLast30Days(t *testing.T) {
	_, db := ticketTestStore(t)
	ctx := context.Background()
	const schema = "project_numbers_test_clock"
	cleanup := func() {
		_, _ = db.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS `+schema+` CASCADE`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id LIKE 'clock-numbers-%'`)
	}
	cleanup()
	t.Cleanup(cleanup)
	if _, err := db.ExecContext(ctx, `CREATE SCHEMA `+schema+`; CREATE FUNCTION `+schema+`.now() RETURNS timestamptz LANGUAGE sql AS $$ SELECT TIMESTAMPTZ '2001-07-04 00:30:00+00' $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash, created_at) VALUES
		('clock-numbers-recent', 'clock-numbers-recent@example.invalid', 'fictional-hash', '2001-06-10 12:00:00+00'),
		('clock-numbers-older', 'clock-numbers-older@example.invalid', 'fictional-hash', '2001-05-20 12:00:00+00'),
		('clock-numbers-later', 'clock-numbers-later@example.invalid', 'fictional-hash', '2001-07-05 12:00:00+00'),
		('clock-numbers-edge-in', 'clock-numbers-edge-in@example.invalid', 'fictional-hash', '2001-06-04 00:30:00+00'),
		('clock-numbers-edge-out', 'clock-numbers-edge-out@example.invalid', 'fictional-hash', '2001-06-04 00:29:59.999999+00')`); err != nil {
		t.Fatal(err)
	}
	separator := "?"
	if strings.Contains(testdb.URL(t), "?") {
		separator = "&"
	}
	clocked, err := Open(ctx, testdb.URL(t)+separator+"search_path=public,"+schema+",pg_catalog", bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = clocked.Close() })
	numbers, err := clocked.ProjectNumbers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if numbers.Accounts != 4 || numbers.NewAccounts30d != 2 {
		t.Fatalf("as of 2001-07-04 the numbers are %d accounts and %d new in 30 days, want 4 and 2", numbers.Accounts, numbers.NewAccounts30d)
	}
}
