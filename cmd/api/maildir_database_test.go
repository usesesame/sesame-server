package main

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/maildir"
	"usesesame.app/backend/internal/names"
	"usesesame.app/backend/internal/testdb"
)

const startNameKey = "fictional-name-pepper-shared-by-database-tests"

func forgetStartNames(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, statement := range []string{
		`DELETE FROM sesame_name_claims`,
		`UPDATE sesame_name_key_check SET backfilled_at = NULL WHERE id`,
	} {
		if _, err := db.ExecContext(context.Background(), statement); err != nil {
			t.Fatalf("reset the name fixture: %v", err)
		}
	}
}

func requireStartNameFree(t *testing.T, db *sql.DB, name string) {
	t.Helper()
	probe, err := names.Open(context.Background(), db, startNameKey)
	if err != nil || !probe.Ready() {
		t.Fatalf("open claims: %v", err)
	}
	if taken, err := probe.Taken(context.Background(), name); err != nil || taken {
		t.Fatalf("%s before the restart: taken = %v, %v", name, taken, err)
	}
}

func TestStartingMailRecordsNamesFromBeforeClaims(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	ctx := context.Background()
	db := store.DB()
	clear := func() { forgetStartNames(t, db) }
	clear()
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_name_claims`)
		_, _ = db.ExecContext(context.Background(), `UPDATE sesame_name_key_check SET backfilled_at = NULL WHERE id`)
	})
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
	svc, _, _, _, err := startMailDir(ctx, env, db, time.Now())
	if err != nil || svc == nil {
		t.Fatalf("first start: %v", err)
	}
	if _, _, err := svc.ActivateMailbox(ctx, user.ID, "start-early"); err != nil {
		t.Fatalf("activate: %v", err)
	}
	clear()
	requireStartNameFree(t, db, "start-early")

	if _, _, _, _, err := startMailDir(ctx, env, db, time.Now()); err != nil {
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
	svc, _, _, _, err := startMailDir(ctx, env, db, time.Now())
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

func TestStartingWithMailOffStillRecordsNamesAndOpensClaims(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	ctx := context.Background()
	db := store.DB()
	clear := func() { forgetStartNames(t, db) }
	clear()
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_name_claims`)
		_, _ = db.ExecContext(context.Background(), `UPDATE sesame_name_key_check SET backfilled_at = NULL WHERE id`)
	})
	mailOn := func(key string) string {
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
	mailOff := func(key string) string {
		if key == "SESAME_NAME_PEPPER" {
			return startNameKey
		}
		return ""
	}
	hash, err := accounts.HashPassword("fictional-start-pw-123456")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	_, token, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	user, err := store.Register(ctx, "start-mail-off@example.test", hash, token, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, user.ID)
	})
	if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET email_verified_at = NOW() WHERE id = $1`, user.ID); err != nil {
		t.Fatalf("verify: %v", err)
	}
	svc, _, _, _, err := startMailDir(ctx, mailOn, db, time.Now())
	if err != nil || svc == nil {
		t.Fatalf("start with Mail on: %v", err)
	}
	if _, _, err := svc.ActivateMailbox(ctx, user.ID, "start-offline"); err != nil {
		t.Fatalf("activate: %v", err)
	}
	clear()
	requireStartNameFree(t, db, "start-offline")

	off, claims, _, _, err := startMailDir(ctx, mailOff, db, time.Now())
	if err != nil || off != nil {
		t.Fatalf("start with Mail off: svc=%v err=%v", off, err)
	}
	if !claims.Ready() {
		t.Fatal("name claims stayed closed with Mail off")
	}
	if taken, err := claims.Taken(ctx, "start-offline"); err != nil || !taken {
		t.Fatalf("a mailbox name after a start with Mail off: taken=%v err=%v", taken, err)
	}
	none, closed, _, _, err := startMailDir(ctx, func(string) string { return "" }, db, time.Now())
	if err != nil || none != nil || closed.Ready() {
		t.Fatalf("start with no name key: svc=%v ready=%v err=%v", none, closed.Ready(), err)
	}
}
