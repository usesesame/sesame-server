package accounts

import (
	"bytes"
	"context"
	"testing"
	"time"

	"usesesame.app/backend/internal/testdb"
)

func TestOldNoticesArePurgedButAStatementStaysWhileSuspended(t *testing.T) {
	ctx := context.Background()
	store := testdb.Open(t, Open)
	db := store.DB()
	seed := func(id string, suspended bool) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash, suspended_at) VALUES ($1, $2, 'fictional-hash', CASE WHEN $3 THEN NOW() - INTERVAL '200 days' END)`, id, id+"@example.invalid", suspended); err != nil {
			t.Fatalf("seed account: %v", err)
		}
		t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1`, id) })
	}
	seed("notice-purge-active", false)
	seed("notice-purge-suspended", true)
	for _, row := range []struct{ account, kind, age string }{
		{"notice-purge-active", "security-sign-in", "181 days"},
		{"notice-purge-active", "statement-of-reasons", "181 days"},
		{"notice-purge-active", "security-sign-in", "10 days"},
		{"notice-purge-suspended", "statement-of-reasons", "199 days"},
		{"notice-purge-suspended", "abuse-warning", "199 days"},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO sesame_account_notices (account_id, kind, subject, body, created_at) VALUES ($1, $2, 'Fictional', 'Fictional body.', NOW() - $3::interval)`, row.account, row.kind, row.age); err != nil {
			t.Fatalf("seed notice: %v", err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_contact_codes (account_id, email, code_hash, security_generation, expires_at) VALUES ('notice-purge-active', 'notice-purge-new@example.invalid', $1, 0, NOW() - INTERVAL '1 second')`, make([]byte, 32)); err != nil {
		t.Fatalf("seed code: %v", err)
	}
	if err := store.PurgeExpired(ctx); err != nil {
		t.Fatal(err)
	}
	kept := map[string]int{}
	rows, err := db.QueryContext(ctx, `SELECT account_id || '/' || kind FROM sesame_account_notices WHERE account_id LIKE 'notice-purge-%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		kept[key]++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"notice-purge-active/security-sign-in": 1, "notice-purge-suspended/statement-of-reasons": 1}
	if len(kept) != len(want) || kept["notice-purge-active/security-sign-in"] != 1 || kept["notice-purge-suspended/statement-of-reasons"] != 1 {
		t.Fatalf("kept %v, want %v", kept, want)
	}
	var codes int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_contact_codes WHERE account_id = 'notice-purge-active'`).Scan(&codes); err != nil {
		t.Fatal(err)
	}
	if codes != 0 {
		t.Fatalf("%d expired codes survive the clean-up", codes)
	}
}

func TestAResetLinkRequestThatRacesRecoveryEmailRemovalLeavesNoLink(t *testing.T) {
	store, db := lifecycleTestStore(t)
	clearFixtureAccount(t, db, "acct-race-reset-name")
	if _, err := db.ExecContext(context.Background(), `
		INSERT INTO sesame_accounts (id, username, email, password_hash, email_verified_at)
		VALUES ('acct-race-reset-name', 'race-reset-name', 'race-reset-name@example.invalid', 'fictional-hash', NOW())
	`); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	removal := holdAccountLock(t, db, "acct-race-reset-name", `UPDATE sesame_accounts SET email = NULL, email_verified_at = NULL WHERE id = $1`)
	type outcome struct {
		found bool
		err   error
	}
	result := make(chan outcome, 1)
	go func() {
		_, found, err := store.CreatePasswordRecoveryForUsername(context.Background(), "race-reset-name", bytes.Repeat([]byte{0xd4}, 32), time.Now().UTC().Add(time.Hour))
		result <- outcome{found, err}
	}()
	waitForBlockedStatement(t, db, "FOR NO KEY UPDATE")
	if err := removal.Commit(); err != nil {
		t.Fatalf("commit the removal: %v", err)
	}
	got := awaitResult(t, result)
	if got.err != nil || got.found {
		t.Fatalf("reset request that waited for the removal = found %v, err %v, want not found", got.found, got.err)
	}
	if count := countRows(t, db, `SELECT COUNT(*) FROM sesame_account_tokens WHERE account_id = $1`, "acct-race-reset-name"); count != 0 {
		t.Fatalf("reset links left after the removal = %d, want 0", count)
	}
}

func TestAResetLinkByEmailThatRacesRecoveryEmailRemovalLeavesNoLink(t *testing.T) {
	store, db := lifecycleTestStore(t)
	clearFixtureAccount(t, db, "acct-race-reset-mail")
	if _, err := db.ExecContext(context.Background(), `
		INSERT INTO sesame_accounts (id, username, email, password_hash, email_verified_at)
		VALUES ('acct-race-reset-mail', 'race-reset-mail', 'race-reset-mail@example.invalid', 'fictional-hash', NOW())
	`); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	removal := holdAccountLock(t, db, "acct-race-reset-mail", `UPDATE sesame_accounts SET email = NULL, email_verified_at = NULL WHERE id = $1`)
	type outcome struct {
		found bool
		err   error
	}
	result := make(chan outcome, 1)
	go func() {
		_, found, err := store.CreatePasswordRecovery(context.Background(), "race-reset-mail@example.invalid", bytes.Repeat([]byte{0xd5}, 32), time.Now().UTC().Add(time.Hour))
		result <- outcome{found, err}
	}()
	waitForBlockedStatement(t, db, "FOR NO KEY UPDATE")
	if err := removal.Commit(); err != nil {
		t.Fatalf("commit the removal: %v", err)
	}
	got := awaitResult(t, result)
	if got.err != nil || got.found {
		t.Fatalf("reset request that waited for the removal = found %v, err %v, want not found", got.found, got.err)
	}
	if count := countRows(t, db, `SELECT COUNT(*) FROM sesame_account_tokens WHERE account_id = $1`, "acct-race-reset-mail"); count != 0 {
		t.Fatalf("reset links left after the removal = %d, want 0", count)
	}
}
