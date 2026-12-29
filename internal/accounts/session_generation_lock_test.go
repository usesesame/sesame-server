package accounts

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func TestASignInFinishingDuringARecoveryWaitsForItAndIsRefused(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	accountID := "acct-generation-sign-in-during-recovery"
	clearFixtureAccount(t, db, accountID)
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash, email_verified_at) VALUES ($1, $2, 'fictional-test-hash', NOW())`, accountID, accountID+"@example.invalid"); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	before := securityGenerationOf(t, db, accountID)
	recovery := holdAccountLock(t, db, accountID, `UPDATE sesame_accounts SET security_generation = security_generation + 1 WHERE id = $1`)
	finished := make(chan error, 1)
	go func() {
		finished <- store.CreateSession(ctx, accountID, before, bytes.Repeat([]byte{191}, 32), time.Now().UTC().Add(time.Hour), "Browser")
	}()
	waitForBlockedCount(t, db, 1)
	if _, err := recovery.ExecContext(ctx, `DELETE FROM sesame_sessions WHERE account_id = $1`, accountID); err != nil {
		t.Fatalf("end the sessions inside the recovery: %v", err)
	}
	if err := recovery.Commit(); err != nil {
		t.Fatalf("commit the recovery: %v", err)
	}
	if err := awaitResult(t, finished); !errors.Is(err, ErrSecurityStateChanged) {
		t.Fatalf("a sign-in that finished while a recovery held the account = %v, want ErrSecurityStateChanged", err)
	}
	var sessions int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_sessions WHERE account_id = $1`, accountID).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 0 {
		t.Fatalf("a sign-in that raced a recovery left %d sessions", sessions)
	}
}
