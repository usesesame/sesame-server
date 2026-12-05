package admin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestStoreStepUpTakesOnlyAnUnusedCodeCounter(t *testing.T) {
	store, accountStore := inviteTestStores(t)
	db := accountStore.DB()
	ctx := context.Background()
	id := fmt.Sprintf("admin-step-up-store-%d", time.Now().UnixNano())
	email := id + "@example.invalid"
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_admin_accounts (id, email, password_hash, role, totp_verified) VALUES ($1, $2, 'fictional-unused-hash', 'super', TRUE)`, id, email); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	actor := Account{ID: id, Email: email, Role: RoleSuper}
	sessionHash := HashToken(id)
	if err := store.CreateSession(ctx, actor, sessionHash, "", "store-test", time.Now().UTC().Add(time.Hour), 2); err != nil {
		t.Fatalf("create admin session: %v", err)
	}
	stale := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if _, err := db.ExecContext(ctx, `UPDATE sesame_admin_sessions SET authenticated_at = $2 WHERE token_hash = $1`, sessionHash, stale); err != nil {
		t.Fatalf("age admin session: %v", err)
	}

	for _, counter := range []int64{-1, 0, 1, 2} {
		if err := store.MarkSessionAuthenticated(ctx, actor, sessionHash, "", time.Now().UTC(), counter); !errors.Is(err, ErrTOTPReplay) {
			t.Fatalf("step-up with used code counter %d = %v, want a replay refusal", counter, err)
		}
	}
	authenticatedAt, audits := stepUpState(t, db, sessionHash, id)
	if !authenticatedAt.Equal(stale) || audits != 0 {
		t.Fatalf("after refused step-ups the session was authenticated at %v with %d audit rows, want %v and 0", authenticatedAt, audits, stale)
	}

	if err := store.MarkSessionAuthenticated(ctx, actor, sessionHash, "", time.Now().UTC(), 3); err != nil {
		t.Fatalf("step-up with a new code counter: %v", err)
	}
	authenticatedAt, audits = stepUpState(t, db, sessionHash, id)
	if !authenticatedAt.After(stale) || audits != 1 {
		t.Fatalf("after a step-up the session was authenticated at %v with %d audit rows, want later than %v and 1", authenticatedAt, audits, stale)
	}
	if err := store.MarkSessionAuthenticated(ctx, actor, sessionHash, "", time.Now().UTC(), 3); !errors.Is(err, ErrTOTPReplay) {
		t.Fatalf("second step-up with the same code counter = %v, want a replay refusal", err)
	}
}

func stepUpState(t *testing.T, db *sql.DB, sessionHash []byte, adminID string) (time.Time, int) {
	t.Helper()
	var authenticatedAt time.Time
	if err := db.QueryRowContext(context.Background(), `SELECT authenticated_at FROM sesame_admin_sessions WHERE token_hash = $1`, sessionHash).Scan(&authenticatedAt); err != nil {
		t.Fatalf("read admin session: %v", err)
	}
	var audits int
	if err := db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE action = 'admin.step_up' AND admin_id = $1`, adminID).Scan(&audits); err != nil {
		t.Fatalf("count step-up audit rows: %v", err)
	}
	return authenticatedAt, audits
}
