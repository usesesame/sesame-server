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
	numbers, err := clocked.ProjectNumbers(ctx, RoleReadonly)
	if err != nil {
		t.Fatal(err)
	}
	if numbers.Accounts != 4 || numbers.NewAccounts30d != 2 {
		t.Fatalf("as of 2001-07-04 the numbers are %d accounts and %d new in 30 days, want 4 and 2", numbers.Accounts, numbers.NewAccounts30d)
	}
}

func TestTicketDeadlineUsesDatabaseTime(t *testing.T) {
	_, db := ticketTestStore(t)
	ctx := context.Background()
	const schema = "ticket_test_clock"
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE") })
	if _, err := db.ExecContext(ctx, `CREATE SCHEMA `+schema+`; CREATE FUNCTION `+schema+`.now() RETURNS timestamptz LANGUAGE sql AS $$ SELECT TIMESTAMPTZ '2001-07-04 00:30:00+00' $$`); err != nil {
		t.Fatal(err)
	}
	separator := "?"
	if strings.Contains(testdb.URL(t), "?") {
		separator = "&"
	}
	store, err := Open(ctx, testdb.URL(t)+separator+"search_path=public,"+schema+",pg_catalog", bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.db.ExecContext(ctx, `INSERT INTO sesame_support_requests (id,email,subject,message,status,created_at,updated_at,first_response_at)
	SELECT id, 'fiction@example.invalid','Subject','Body',state,NOW()-age,NOW()-changed,reply FROM (VALUES
	('due','open',INTERVAL '24 hours',INTERVAL '1 minute',NULL::timestamptz),
	('early','in_progress',INTERVAL '23 hours',INTERVAL '2 minutes',NULL),
	('late','waiting',INTERVAL '24 hours 1 microsecond',INTERVAL '1 minute',NULL),
	('done','closed',INTERVAL '25 hours',INTERVAL '5 minutes',NULL),
	('answered','open',INTERVAL '24 hours 1 microsecond',INTERVAL '3 minutes',NOW()),
	('on-time','open',INTERVAL '24 hours',INTERVAL '4 minutes',NOW())
	) AS cases(id,state,age,changed,reply)`); err != nil {
		t.Fatal(err)
	}
	list, total, err := store.Tickets(ctx, TicketListFilter{Status: "not_closed"}, 1, 10)
	if err != nil || total != 5 || len(list) != 5 {
		t.Fatalf("active list %d %v", total, err)
	}
	for i, row := range list {
		detail, err := store.Ticket(ctx, row.ID)
		if err != nil {
			t.Fatal(err)
		}
		if row.SLABreached != (row.ID == "late") || detail.SLABreached != row.SLABreached {
			t.Errorf("inconsistent deadline for %s", row.ID)
		}
		if row.FirstResponseLate != (row.ID == "answered") || detail.FirstResponseLate != row.FirstResponseLate {
			t.Errorf("late reply classification for %s", row.ID)
		}
		if detail.QueuePosition != i+1 || row.QueuePosition != i+1 {
			t.Errorf("%s at %d, detail %d", row.ID, i+1, detail.QueuePosition)
		}
	}
	second, _, err := store.Tickets(ctx, TicketListFilter{Status: "not_closed"}, 2, 1)
	if err != nil || len(second) != 1 || second[0].ID != "late" || second[0].QueuePosition != 2 {
		t.Fatalf("second page rank: %v %v", second, err)
	}
	for _, want := range []int{1, 2} {
		rows, count, err := store.Tickets(ctx, TicketListFilter{Status: "overdue"}, 1, 10)
		if err != nil || count != want || len(rows) != want || rows[0].ID != "late" || rows[0].QueuePosition != 0 {
			t.Fatalf("overdue count %d want %d, %v", count, want, err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE sesame_support_requests SET status='open' WHERE id='done'`); err != nil {
			t.Fatal(err)
		}
	}
}
