package accounts

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"usesesame.app/backend/internal/support"
)

func referReport(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `UPDATE sesame_support_requests SET category = 'abuse', abuse_decision_outcome = 'referred', abuse_decided_at = COALESCE(closed_at, NOW()) WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
}

func releaseReport(t *testing.T, db *sql.DB, id string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `UPDATE sesame_support_requests SET abuse_released_at = $2 WHERE id = $1`, id, at.UTC()); err != nil {
		t.Fatal(err)
	}
}

func reportExists(t *testing.T, db *sql.DB, id string) bool {
	t.Helper()
	return countRows(t, db, `SELECT COUNT(*) FROM sesame_support_requests WHERE id = $1`, id) == 1
}

func TestAClosedReferredReportOutlivesTheRetentionPeriod(t *testing.T) {
	store, db := lifecycleTestStore(t)
	longAgo := time.Now().UTC().Add(-3 * support.RetentionAfter)
	seedMaintenanceTicket(t, db, "report-held-closed", "closed", longAgo, longAgo)
	seedMaintenanceReply(t, db, "report-held-closed", "message-held-closed")
	seedMaintenanceTicket(t, db, "report-ordinary-closed", "closed", longAgo, longAgo)
	referReport(t, db, "report-held-closed")
	if err := store.PurgeExpired(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !reportExists(t, db, "report-held-closed") {
		t.Fatal("the purge deleted a referred report that staff had not released")
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sesame_email_outbox WHERE support_message_id = 'message-held-closed'`); got != 1 {
		t.Fatalf("the purge left %d of the held report's emails, want 1", got)
	}
	if reportExists(t, db, "report-ordinary-closed") {
		t.Fatal("the purge kept an ordinary report past 90 days")
	}
}

func TestAReleasedReportIsDeletedNinetyDaysAfterTheLaterOfClosingAndRelease(t *testing.T) {
	store, db := lifecycleTestStore(t)
	now := time.Now().UTC()
	longAgo := now.Add(-3 * support.RetentionAfter)
	expired := now.Add(-support.RetentionAfter - time.Hour)
	recent := now.Add(-support.RetentionAfter + time.Hour)
	for id, times := range map[string]struct{ closed, released time.Time }{
		"report-released-recently":           {longAgo, recent},
		"report-released-long-ago":           {longAgo, expired},
		"report-closed-recently-after":       {recent, longAgo},
		"report-closed-and-released-earlier": {expired, longAgo},
	} {
		seedMaintenanceTicket(t, db, id, "closed", times.closed, times.closed)
		referReport(t, db, id)
		releaseReport(t, db, id, times.released)
	}
	if err := store.PurgeExpired(context.Background()); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{
		"report-released-recently":           true,
		"report-released-long-ago":           false,
		"report-closed-recently-after":       true,
		"report-closed-and-released-earlier": false,
	} {
		if got := reportExists(t, db, id); got != want {
			t.Errorf("%s kept = %v, want %v", id, got, want)
		}
	}
}

func TestAReleasedOpenReportClosesAfterSixtyQuietDays(t *testing.T) {
	store, db := lifecycleTestStore(t)
	stale := time.Now().UTC().Add(-support.StaleOpenCloseAfter - time.Hour)
	for id, status := range map[string]string{"report-released-open": "open", "report-released-waiting": "waiting"} {
		seedMaintenanceTicket(t, db, id, status, time.Time{}, stale)
		referReport(t, db, id)
		releaseReport(t, db, id, stale)
	}
	if err := store.PurgeExpired(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"report-released-open", "report-released-waiting"} {
		if status := readMaintenanceStatus(t, db, id); status != "closed" {
			t.Errorf("%s = %s, want closed", id, status)
		}
	}
}

func seedReporter(t *testing.T, db *sql.DB, accountID, email string) {
	t.Helper()
	clearFixtureAccount(t, db, accountID)
	if _, err := db.ExecContext(context.Background(), `INSERT INTO sesame_accounts (id, email, email_verified_at, password_hash) VALUES ($1, $2, NOW(), 'fictional-hash')`, accountID, email); err != nil {
		t.Fatal(err)
	}
}

func seedReporterTicket(t *testing.T, db *sql.DB, id string, accountID any, email string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `
		INSERT INTO sesame_support_requests (id, account_id, email, subject, message, category, status)
		VALUES ($1, $2, $3, 'Abuse report: Phishing', 'Fictional report', 'abuse', 'open')
	`, id, accountID, email); err != nil {
		t.Fatal(err)
	}
}

func TestDeletingTheReportersAccountKeepsOnlyReferredReports(t *testing.T) {
	_, db := lifecycleTestStore(t)
	const accountID = "account-referred-reporter"
	const email = "referred-reporter@example.invalid"
	seedReporter(t, db, accountID, email)
	seedReporterTicket(t, db, "report-held-linked", accountID, email)
	seedReporterTicket(t, db, "report-held-by-address", nil, email)
	seedReporterTicket(t, db, "report-released-linked", accountID, email)
	seedReporterTicket(t, db, "report-undecided-linked", accountID, email)
	seedReporterTicket(t, db, "report-undecided-by-address", nil, email)
	for _, id := range []string{"report-held-linked", "report-held-by-address", "report-released-linked"} {
		referReport(t, db, id)
	}
	releaseReport(t, db, "report-released-linked", time.Now())
	if _, err := db.ExecContext(context.Background(), `INSERT INTO sesame_support_messages (id, ticket_id, author_role, body) VALUES ('message-held-linked', 'report-held-linked', 'user', 'Fictional report')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, accountID); err != nil {
		t.Fatalf("delete the reporter's account: %v", err)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sesame_accounts WHERE id = $1`, accountID); got != 0 {
		t.Fatal("a held report stopped the account from being deleted")
	}
	for id, want := range map[string]bool{
		"report-held-linked":          true,
		"report-held-by-address":      true,
		"report-released-linked":      false,
		"report-undecided-linked":     false,
		"report-undecided-by-address": false,
	} {
		if got := reportExists(t, db, id); got != want {
			t.Errorf("%s kept = %v, want %v", id, got, want)
		}
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sesame_support_messages WHERE id = 'message-held-linked'`); got != 1 {
		t.Error("the held report lost its text")
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sesame_support_requests WHERE id = 'report-held-linked' AND account_id IS NULL`); got != 1 {
		t.Error("the held report still points at the deleted account")
	}
}

func TestAReportReferredWhileItsReporterLeavesIsKept(t *testing.T) {
	_, db := lifecycleTestStore(t)
	ctx := context.Background()
	const accountID = "account-referred-race"
	const email = "referred-race@example.invalid"
	seedReporter(t, db, accountID, email)
	seedReporterTicket(t, db, "report-referred-race", accountID, email)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_support_requests SET abuse_decision_outcome = 'referred', abuse_decided_at = NOW() WHERE id = 'report-referred-race'`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := db.ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1 /* referred-race-waiter */`, accountID)
		done <- err
	}()
	waitForLockWaiter(t, db, "referred-race-waiter")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !reportExists(t, db, "report-referred-race") {
		t.Fatal("the account deletion removed a report that had just been referred")
	}
}

func TestOnlyAReferredReportCanCarryAReleaseTime(t *testing.T) {
	_, db := lifecycleTestStore(t)
	seedMaintenanceTicket(t, db, "report-never-referred", "open", time.Time{}, time.Now())
	if _, err := db.ExecContext(context.Background(), `UPDATE sesame_support_requests SET abuse_released_at = NOW() WHERE id = 'report-never-referred'`); err == nil {
		t.Fatal("an undecided report was marked released")
	}
}

func TestUrgentReportsWaitingCountsOnlyOpenUndecidedUrgentAbuseReports(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	count := func() int64 {
		t.Helper()
		waiting, _, err := store.UrgentReportsWaiting(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return waiting
	}
	if got := count(); got != 0 {
		t.Fatalf("an empty queue counts %d", got)
	}
	for _, row := range []struct {
		id, category, priority, status string
		outcome                        any
	}{
		{"urgent-open", "abuse", "urgent", "open", nil},
		{"urgent-in-progress", "abuse", "urgent", "in_progress", nil},
		{"urgent-waiting", "abuse", "urgent", "waiting", nil},
		{"urgent-closed", "abuse", "urgent", "closed", nil},
		{"urgent-referred", "abuse", "urgent", "open", "referred"},
		{"urgent-acted-on", "abuse", "urgent", "open", "action_taken"},
		{"high-open", "abuse", "high", "open", nil},
		{"urgent-support", "general", "urgent", "open", nil},
	} {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO sesame_support_requests (id, email, subject, message, category, priority, status, abuse_decision_outcome)
			VALUES ($1, '', 'Fictional', 'Fictional', $2, $3, $4, $5)
		`, row.id, row.category, row.priority, row.status, row.outcome); err != nil {
			t.Fatal(err)
		}
	}
	if got := count(); got != 3 {
		t.Fatalf("waiting urgent reports = %d, want 3", got)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := store.UrgentReportsWaiting(cancelled); err == nil {
		t.Fatal("a cancelled count returned a number")
	}
}

func TestTheNewestUrgentReportTimeRisesWhenOneReportReplacesAnother(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	want := func(count, newest int64) {
		t.Helper()
		gotCount, gotNewest, err := store.UrgentReportsWaiting(ctx)
		if err != nil || gotCount != count || gotNewest != newest {
			t.Fatalf("waiting = %d, newest = %d, %v; want %d and %d", gotCount, gotNewest, err, count, newest)
		}
	}
	add := func(id, priority string, arrived int64) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
			INSERT INTO sesame_support_requests (id, email, subject, message, category, priority, status, created_at)
			VALUES ($1, '', 'Fictional', 'Fictional', 'abuse', $2, 'open', to_timestamp($3) + interval '900 milliseconds')
		`, id, priority, arrived); err != nil {
			t.Fatal(err)
		}
	}
	want(0, 0)
	add("urgent-first", "urgent", 1766570000)
	want(1, 1766570000)
	if _, err := db.ExecContext(ctx, `UPDATE sesame_support_requests SET status = 'closed' WHERE id = 'urgent-first'`); err != nil {
		t.Fatal(err)
	}
	add("urgent-second", "urgent", 1766573600)
	add("high-later", "high", 1766577200)
	want(1, 1766573600)
	add("urgent-third", "urgent", 1766580800)
	want(2, 1766580800)
}
