package accounts

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/support"
)

func TestPurgeExpiredClosesOpenTicketsLeftAloneForSixtyDays(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	stale := now.Add(-61 * 24 * time.Hour)
	recent := now.Add(-59 * 24 * time.Hour)
	seedMaintenanceTicket(t, db, "ticket-stale-open", "open", time.Time{}, stale)
	seedMaintenanceTicket(t, db, "ticket-stale-progress", "in_progress", time.Time{}, stale)
	seedMaintenanceTicket(t, db, "ticket-recent-open", "open", time.Time{}, recent)
	seedMaintenanceTicket(t, db, "ticket-waiting-fourteen", "waiting", time.Time{}, now.Add(-support.AutoCloseAfter-time.Hour))
	seedMaintenanceTicket(t, db, "ticket-stale-noted", "in_progress", time.Time{}, stale)
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_admin_accounts (id, email, password_hash, role, totp_verified) VALUES ('admin-stale-notes', 'admin-stale-notes@example.invalid', 'fictional-hash', 'support', TRUE) ON CONFLICT (id) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_support_notes WHERE admin_id = 'admin-stale-notes'`)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_admin_accounts WHERE id = 'admin-stale-notes'`)
	})
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_support_notes (id, ticket_id, admin_id, admin_email, body, created_at) VALUES ('note-stale-noted', 'ticket-stale-noted', 'admin-stale-notes', 'admin-stale-notes@example.invalid', 'Fictional note', NOW() - INTERVAL '10 days')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_support_access_links (token_hash, ticket_id, requester_email, expires_at)
		VALUES ('\x0102'::bytea, 'ticket-stale-open', 'maintenance@example.invalid', NOW() + INTERVAL '7 days')
	`); err != nil {
		t.Fatal(err)
	}

	if err := store.PurgeExpired(ctx); err != nil {
		t.Fatalf("purge expired: %v", err)
	}

	for _, id := range []string{"ticket-stale-open", "ticket-stale-progress", "ticket-waiting-fourteen"} {
		var status string
		var closedBySystem bool
		var reopenUntil sql.NullTime
		if err := db.QueryRowContext(ctx, `SELECT status, closed_by_system, account_reopen_until FROM sesame_support_requests WHERE id = $1`, id).Scan(&status, &closedBySystem, &reopenUntil); err != nil {
			t.Fatal(err)
		}
		if status != "closed" || !closedBySystem || !reopenUntil.Valid {
			t.Fatalf("%s = %s, closed by the system %v, reopen until %v", id, status, closedBySystem, reopenUntil)
		}
	}
	if status := readMaintenanceStatus(t, db, "ticket-recent-open"); status != "open" {
		t.Fatalf("an open ticket with activity inside 60 days = %s", status)
	}
	if status := readMaintenanceStatus(t, db, "ticket-stale-noted"); status != "in_progress" {
		t.Fatalf("a ticket with a staff note inside 60 days = %s", status)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sesame_support_access_links WHERE ticket_id = 'ticket-stale-open' AND revoked_at IS NULL`); got != 0 {
		t.Fatalf("a closed stale ticket kept %d live access links", got)
	}

	if _, err := db.ExecContext(ctx, `UPDATE sesame_support_requests SET closed_at = $2 WHERE id = $1`, "ticket-stale-open", now.Add(-support.RetentionAfter-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := store.PurgeExpired(ctx); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sesame_support_requests WHERE id = 'ticket-stale-open'`); got != 0 {
		t.Fatalf("a stale ticket closed 90 days ago was kept")
	}
}

func TestAStaleCloseLeavesATicketThatGotAReplyAfterItWasPicked(t *testing.T) {
	_, db := lifecycleTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	staleBefore := now.Add(-support.StaleOpenCloseAfter)
	seedMaintenanceTicket(t, db, "ticket-stale-race", "open", time.Time{}, staleBefore.Add(-time.Hour))
	if _, err := db.ExecContext(ctx, `UPDATE sesame_support_requests SET updated_at = NOW() WHERE id = 'ticket-stale-race'`); err != nil {
		t.Fatal(err)
	}
	result, err := support.CloseStaleOpen(ctx, db, "ticket-stale-race", staleBefore, now)
	if err != nil {
		t.Fatal(err)
	}
	if affected, _ := result.RowsAffected(); affected != 0 {
		t.Fatalf("the stale close changed %d rows", affected)
	}
	if status := readMaintenanceStatus(t, db, "ticket-stale-race"); status != "open" {
		t.Fatalf("a ticket with a fresh reply = %s", status)
	}
}

func TestPurgeExpiredKeepsReferredAbuseTicketsOpen(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	stale := now.Add(-65 * 24 * time.Hour)
	seedMaintenanceTicket(t, db, "ticket-referred-open", "open", time.Time{}, stale)
	seedMaintenanceTicket(t, db, "ticket-referred-waiting", "waiting", time.Time{}, stale)
	seedMaintenanceTicket(t, db, "ticket-action-taken-open", "open", time.Time{}, stale)
	for _, id := range []string{"ticket-referred-open", "ticket-referred-waiting"} {
		if _, err := db.ExecContext(ctx, `UPDATE sesame_support_requests SET category = 'abuse', abuse_decision_outcome = 'referred', abuse_decided_at = $2, updated_at = $2 WHERE id = $1`, id, stale); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE sesame_support_requests SET category = 'abuse', abuse_decision_outcome = 'action_taken', abuse_decided_at = $1, updated_at = $1 WHERE id = 'ticket-action-taken-open'`, stale); err != nil {
		t.Fatal(err)
	}
	if err := store.PurgeExpired(ctx); err != nil {
		t.Fatalf("purge expired: %v", err)
	}
	if status := readMaintenanceStatus(t, db, "ticket-referred-open"); status != "open" {
		t.Fatalf("referred open ticket was auto-closed: %s", status)
	}
	if status := readMaintenanceStatus(t, db, "ticket-referred-waiting"); status != "waiting" {
		t.Fatalf("referred waiting ticket was auto-closed: %s", status)
	}
	if status := readMaintenanceStatus(t, db, "ticket-action-taken-open"); status != "closed" {
		t.Fatalf("action_taken stale open ticket = %s, want closed", status)
	}
	if res, err := support.CloseAutomatically(ctx, db, "ticket-referred-waiting", now, now); err != nil {
		t.Fatal(err)
	} else if n, _ := res.RowsAffected(); n != 0 {
		t.Fatalf("CloseAutomatically closed referred ticket (%d rows)", n)
	}
	if res, err := support.CloseStaleOpen(ctx, db, "ticket-referred-open", now, now); err != nil {
		t.Fatal(err)
	} else if n, _ := res.RowsAffected(); n != 0 {
		t.Fatalf("CloseStaleOpen closed referred ticket (%d rows)", n)
	}
}

func TestPurgeExpiredRemovesExpiredDesktopUpdateTicketsOnly(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	const releaseID = "release-privacy-retention"
	const accountID = "account-privacy-retention"
	cleanup := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_desktop_update_tickets WHERE account_id = $1`, accountID)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, accountID)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_releases WHERE id = $1`, releaseID)
	}
	cleanup()
	t.Cleanup(cleanup)
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash) VALUES ($1, 'privacy-retention@example.invalid', 'fictional-hash')`, accountID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_releases (id, channel, platform, architecture, version, download_url, artifact_object_key, sha256, signature, signing_key_id, supported_windows, release_notes_url, rollback_notice, status, rollout_percent, update_enabled, kill_switch, published_at) VALUES ($1, 'beta', 'linux', 'x86_64', '0.2.9', 'https://downloads.example.invalid/Sesame.AppImage', 'linux/0.2.9/appimage', repeat('a', 64), '', '', '', 'https://example.invalid/releases/0.2.9', '', 'published', 100, TRUE, FALSE, NOW())`, releaseID); err != nil {
		t.Fatal(err)
	}
	for hash, expires := range map[string]string{`\x0a01`: "NOW() - INTERVAL '1 minute'", `\x0a02`: "NOW() + INTERVAL '1 hour'"} {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO sesame_desktop_update_tickets (token_hash, account_id, device_id, release_id, artifact_url, artifact_sha256, updater_signature, expires_at)
			VALUES ($1::bytea, $2, 'device-privacy-retention', $3, 'https://downloads.example.invalid/update', repeat('d', 64), repeat('s', 64), `+expires+`)
		`, hash, accountID, releaseID); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.PurgeExpired(ctx); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sesame_desktop_update_tickets WHERE account_id = $1 AND expires_at <= NOW()`, accountID); got != 0 {
		t.Fatalf("%d expired update tickets were kept", got)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM sesame_desktop_update_tickets WHERE account_id = $1`, accountID); got != 1 {
		t.Fatalf("update tickets left = %d, want the unexpired one", got)
	}
}

func TestTheForgetMigrationClearsTypedSuspensionReasons(t *testing.T) {
	_, db := lifecycleTestStore(t)
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_accounts (id, email, password_hash, suspended_at, suspended_reason) VALUES
			('account-typed-reason', 'typed-reason@example.invalid', 'fictional-hash', NOW(), 'Chargeback from Casey, card ending 4242'),
			('account-coded-reason', 'coded-reason@example.invalid', 'fictional-hash', NOW(), 'payment_fraud')
	`); err != nil {
		t.Fatal(err)
	}
	migrations, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	ran := false
	for _, m := range migrations {
		if m.version == "0063_forget_deleted_accounts" {
			if _, err := tx.ExecContext(ctx, m.sql); err != nil {
				t.Fatal(err)
			}
			ran = true
		}
	}
	if !ran {
		t.Fatal("migration 0063 was not found")
	}
	for id, want := range map[string]sql.NullString{"account-typed-reason": {}, "account-coded-reason": {String: "payment_fraud", Valid: true}} {
		var reason sql.NullString
		var suspended bool
		if err := tx.QueryRowContext(ctx, `SELECT suspended_reason, suspended_at IS NOT NULL FROM sesame_accounts WHERE id = $1`, id).Scan(&reason, &suspended); err != nil {
			t.Fatal(err)
		}
		if reason != want || !suspended {
			t.Fatalf("%s = reason %v suspended %v, want %v and still suspended", id, reason, suspended, want)
		}
	}
}

func TestTheWithheldMigrationRenamesOldReasonsAndGivesThemAnEnd(t *testing.T) {
	_, db := lifecycleTestStore(t)
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		ALTER TABLE sesame_accounts DROP CONSTRAINT sesame_accounts_withheld_suspension_ends;
		ALTER TABLE sesame_mail_mailboxes DROP CONSTRAINT sesame_mail_mailboxes_withheld_pause_ends`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_accounts (id, email, password_hash, suspended_at, suspended_reason) VALUES
			('account-legal', 'legal@example.invalid', 'fictional-hash', NOW() - INTERVAL '9 days', 'legal_order'),
			('account-fraud', 'fraud@example.invalid', 'fictional-hash', NOW(), 'payment_fraud')`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_mail_mailboxes (id, account_id, oidc_sub, primary_address, quota_bytes, outbound_enabled, outbound_paused_reason, outbound_paused_at) VALUES
			('mb_legal_fixture0000', 'account-legal', 'sub-legal-fixture', 'legal@mail.example.invalid', 1000, FALSE, 'staff_legal_order', NOW() - INTERVAL '8 days'),
			('mb_fraud_fixture0000', 'account-fraud', 'sub-fraud-fixture', 'fraud@mail.example.invalid', 1000, FALSE, 'staff_abuse', NOW())`); err != nil {
		t.Fatal(err)
	}
	migrations, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(migrations, func(m migration) bool { return m.version == "0085_withheld_restrictions" })
	if index < 0 {
		t.Fatal("migration 0085 was not found")
	}
	if _, err := tx.ExecContext(ctx, migrations[index].sql); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"account-legal": "reason_withheld staff_reason_withheld t t", "account-fraud": "payment_fraud staff_abuse f f"} {
		var got string
		if err := tx.QueryRowContext(ctx, `
			SELECT a.suspended_reason || ' ' || m.outbound_paused_reason || ' ' || left((a.suspended_until IS NOT DISTINCT FROM date_trunc('minute', NOW() + INTERVAL '48 hours'))::text, 1) || ' ' || left((m.outbound_paused_until IS NOT DISTINCT FROM date_trunc('minute', NOW() + INTERVAL '48 hours'))::text, 1)
			FROM sesame_accounts a JOIN sesame_mail_mailboxes m ON m.account_id = a.id
			WHERE a.id = $1 AND a.suspended_at IS NOT NULL AND NOT m.outbound_enabled`, id).Scan(&got); err != nil || got != want {
			t.Fatalf("%s = %q %v, want %q", id, got, err, want)
		}
	}
	var owed string
	if err := tx.QueryRowContext(ctx, `
		SELECT string_agg(account_id || ' ' || measure || ' ' || extract(day FROM NOW() - started_at)::int, ', ' ORDER BY measure)
		FROM sesame_owed_start_notices WHERE account_id IN ('account-legal', 'account-fraud')`).Scan(&owed); err != nil || owed != "account-legal account_suspend 9, account-legal mail_outbound_pause 8" {
		t.Fatalf("owed start notices = %q %v", owed, err)
	}
	for _, statement := range []string{
		`UPDATE sesame_accounts SET suspended_until = NULL WHERE id = 'account-legal'`,
		`UPDATE sesame_accounts SET suspended_reason = 'legal_order' WHERE id = 'account-fraud'`,
		`UPDATE sesame_mail_mailboxes SET outbound_paused_until = NULL WHERE account_id = 'account-legal'`,
		`UPDATE sesame_mail_mailboxes SET outbound_paused_reason = 'staff_legal_order' WHERE account_id = 'account-fraud'`,
	} {
		if _, err := tx.ExecContext(ctx, `SAVEPOINT before_statement`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, statement); err == nil || !strings.Contains(err.Error(), "_ends") {
			t.Fatalf("%s was accepted: %v", statement, err)
		}
		if _, err := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT before_statement`); err != nil {
			t.Fatal(err)
		}
	}
}

func waitForLockWaiter(t *testing.T, db *sql.DB, needle string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var waiting int
		err := db.QueryRowContext(context.Background(), `
			SELECT COUNT(*)
			FROM pg_stat_activity
			WHERE pid <> pg_backend_pid()
			  AND datname = current_database()
			  AND wait_event_type = 'Lock'
			  AND query LIKE $1
		`, "%"+needle+"%").Scan(&waiting)
		if err == nil && waiting > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for lock waiter matching %q", needle)
}

func TestForgetDeletedAccountAndSupportPurgeSerializeWithConcurrentOutboxEnqueue(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()

	t.Run("account deletion locks support tickets before clearing outbox", func(t *testing.T) {
		const accountID = "account-d25-race"
		const ticketID = "ticket-d25-delete"
		const email = "d25-delete@example.invalid"
		cleanup := func() {
			_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_email_outbox WHERE to_email = $1`, email)
			_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE id = $1`, ticketID)
			_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, accountID)
		}
		cleanup()
		t.Cleanup(cleanup)
		if _, err := db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, email_verified_at, password_hash) VALUES ($1, $2, NOW(), 'fictional-hash')`, accountID, email); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `
			INSERT INTO sesame_support_requests (id, account_id, email, subject, message, category, priority, status, created_at, updated_at)
			VALUES ($1, $2, $3, 'Race ticket', 'Body', 'abuse', 'normal', 'open', NOW(), NOW())
		`, ticketID, accountID, email); err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		var locked string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM sesame_support_requests WHERE id = $1 FOR UPDATE`, ticketID).Scan(&locked); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := db.ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1 /* d25-account-delete-waiter */`, accountID)
			done <- err
		}()
		waitForLockWaiter(t, db, "d25-account-delete-waiter")
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sesame_support_messages (id, ticket_id, author_role, body, sent_via_email)
			VALUES ('msg-d25-delete', $1, 'staff', 'Decision summary', TRUE)
		`, ticketID); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sesame_email_outbox (kind, to_email, subject, body, action_url, support_message_id, expires_at)
			VALUES ('abuse-decision', $1, 'Decision', 'Body', '', 'msg-d25-delete', NOW() + INTERVAL '1 hour')
		`, email); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatalf("delete account: %v", err)
		}
		if got := countRows(t, db, `SELECT COUNT(*) FROM sesame_email_outbox WHERE to_email = $1`, email); got != 0 {
			t.Fatalf("outbox rows left after concurrent account delete = %d, want 0", got)
		}
	})

	t.Run("support retention purge locks retired tickets before clearing outbox", func(t *testing.T) {
		const ticketID = "ticket-d25-purge"
		const email = "d25-purge@example.invalid"
		cleanup := func() {
			_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_email_outbox WHERE to_email = $1`, email)
			_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE id = $1`, ticketID)
		}
		cleanup()
		t.Cleanup(cleanup)
		retired := time.Now().UTC().Add(-support.RetentionAfter - time.Hour)
		if _, err := db.ExecContext(ctx, `
			INSERT INTO sesame_support_requests (id, email, subject, message, category, priority, status, created_at, updated_at, closed_at)
			VALUES ($1, $2, 'Retired ticket', 'Body', 'abuse', 'normal', 'closed', $3, $3, $3)
		`, ticketID, email, retired); err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		var locked string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM sesame_support_requests WHERE id = $1 FOR UPDATE`, ticketID).Scan(&locked); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			done <- store.PurgeExpired(ctx)
		}()
		waitForLockWaiter(t, db, "sesame_support_requests")
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sesame_support_messages (id, ticket_id, author_role, body, sent_via_email)
			VALUES ('msg-d25-purge', $1, 'staff', 'Late reply', TRUE)
		`, ticketID); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sesame_email_outbox (kind, to_email, subject, body, action_url, support_message_id, expires_at)
			VALUES ('support-reply', $1, 'Reply', 'Body', '', 'msg-d25-purge', NOW() + INTERVAL '1 hour')
		`, email); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatalf("purge expired: %v", err)
		}
		if got := countRows(t, db, `SELECT COUNT(*) FROM sesame_email_outbox WHERE to_email = $1`, email); got != 0 {
			t.Fatalf("outbox rows left after concurrent retention purge = %d, want 0", got)
		}
	})
}
