package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/maildir"
	"usesesame.app/backend/internal/names"
	"usesesame.app/backend/internal/testdb"
)

const startNameKey = "fictional-name-pepper-shared-by-database-tests"

func TestStartingMailRecordsNamesFromBeforeClaims(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	ctx := context.Background()
	db := store.DB()
	clear := func() { _, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_name_claims`) }
	clear()
	t.Cleanup(clear)
	env := func(key string) string {
		switch key {
		case "SESAME_MAIL_PRIMARY_DOMAIN":
			return "start.example.test"
		case "SESAME_MAIL_INTERNAL_SECRET":
			return "fictional-secret-at-least-thirty-two-bytes-long"
		case "SESAME_OIDC_SUBJECT_PEPPER":
			return "fictional-pepper-at-least-sixteen-bytes"
		case "SESAME_NAME_PEPPER":
			return startNameKey
		default:
			return ""
		}
	}
	hash, err := accounts.HashPassword("fictional-start-pw-123456")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	_, token, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	user, err := store.Register(ctx, "start-names@example.test", hash, token, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, user.ID)
	})
	if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET email_verified_at = NOW() WHERE id = $1`, user.ID); err != nil {
		t.Fatalf("verify: %v", err)
	}
	svc, _, _, err := startMailDir(ctx, env, db, time.Now())
	if err != nil || svc == nil {
		t.Fatalf("first start: %v", err)
	}
	if _, _, err := svc.ActivateMailbox(ctx, user.ID, "start-early"); err != nil {
		t.Fatalf("activate: %v", err)
	}
	clear()

	if _, _, _, err := startMailDir(ctx, env, db, time.Now()); err != nil {
		t.Fatalf("second start: %v", err)
	}
	claims, err := names.Open(ctx, db, startNameKey)
	if err != nil || !claims.Ready() {
		t.Fatalf("open claims: %v", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback()
	if err := claims.Claim(ctx, tx, "start-early", time.Now()); !errors.Is(err, names.ErrTaken) {
		t.Fatalf("a name from before the restart: %v, want ErrTaken", err)
	}
	var offDay int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_name_claims WHERE claimed_at <> date_trunc('day', claimed_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'`).Scan(&offDay); err != nil || offDay != 0 {
		t.Fatalf("backfilled claims with more than the day: %d, %v", offDay, err)
	}
}

func TestStartingMailWithAnotherNameKeyKeepsTheAPIRunning(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	ctx := context.Background()
	db := store.DB()
	if _, err := names.Open(ctx, db, startNameKey); err != nil {
		t.Fatalf("bind the shared key: %v", err)
	}
	env := func(key string) string {
		switch key {
		case "SESAME_MAIL_PRIMARY_DOMAIN":
			return "start.example.test"
		case "SESAME_MAIL_INTERNAL_SECRET":
			return "fictional-secret-at-least-thirty-two-bytes-long"
		case "SESAME_OIDC_SUBJECT_PEPPER":
			return "fictional-pepper-at-least-sixteen-bytes"
		case "SESAME_NAME_PEPPER":
			return "fictional-a-different-name-pepper-0000003"
		default:
			return ""
		}
	}
	svc, _, _, err := startMailDir(ctx, env, db, time.Now())
	if err != nil || svc == nil {
		t.Fatalf("start with another name key: svc=%v err=%v, want Mail running", svc, err)
	}
	hash, err := accounts.HashPassword("fictional-start-pw-123456")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	_, token, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	user, err := store.Register(ctx, "start-other-key@example.test", hash, token, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, user.ID)
	})
	if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET email_verified_at = NOW() WHERE id = $1`, user.ID); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if _, _, err := svc.ActivateMailbox(ctx, user.ID, "start-other"); !errors.Is(err, maildir.ErrNamesUnavailable) {
		t.Fatalf("activate with another name key: %v, want ErrNamesUnavailable", err)
	}
}
