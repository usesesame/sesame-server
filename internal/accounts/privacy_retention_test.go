package accounts

import (
	"context"
	"database/sql"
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
	cleanup := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id IN ('account-typed-reason', 'account-coded-reason')`)
	}
	cleanup()
	t.Cleanup(cleanup)
	if _, err := db.ExecContext(ctx, `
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
			if _, err := db.ExecContext(ctx, m.sql); err != nil {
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
		if err := db.QueryRowContext(ctx, `SELECT suspended_reason, suspended_at IS NOT NULL FROM sesame_accounts WHERE id = $1`, id).Scan(&reason, &suspended); err != nil {
			t.Fatal(err)
		}
		if reason != want || !suspended {
			t.Fatalf("%s = reason %v suspended %v, want %v and still suspended", id, reason, suspended, want)
		}
	}
}
