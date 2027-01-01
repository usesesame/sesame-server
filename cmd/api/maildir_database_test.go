package main

import (
	"context"
	"database/sql"
	"errors"
	"strings"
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
	if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET email_verified_at = NOW(), mail_invited = TRUE WHERE id = $1`, user.ID); err != nil {
		t.Fatalf("verify: %v", err)
	}
	svc, _, _, _, err := startMailDir(ctx, env, db, time.Now())
	if err != nil || svc == nil {
		t.Fatalf("first start: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET username = 'start-early' WHERE id = $1`, user.ID); err != nil {
		t.Fatalf("name the account: %v", err)
	}
	if _, _, err := svc.ActivateMailbox(ctx, user.ID, ""); err != nil {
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
	svc, claims, _, _, err := startMailDir(ctx, env, db, time.Now())
	if err != nil || svc == nil {
		t.Fatalf("start with another name key: svc=%v err=%v, want Mail running", svc, err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback()
	if err := claims.Claim(ctx, tx, "start-other", time.Now()); !errors.Is(err, names.ErrUnavailable) {
		t.Fatalf("a new name with another name key: %v, want names.ErrUnavailable", err)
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
	if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET email_verified_at = NOW(), mail_invited = TRUE WHERE id = $1`, user.ID); err != nil {
		t.Fatalf("verify: %v", err)
	}
	svc, _, _, _, err := startMailDir(ctx, mailOn, db, time.Now())
	if err != nil || svc == nil {
		t.Fatalf("start with Mail on: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET username = 'start-offline' WHERE id = $1`, user.ID); err != nil {
		t.Fatalf("name the account: %v", err)
	}
	if _, _, err := svc.ActivateMailbox(ctx, user.ID, ""); err != nil {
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

func TestStartingMailEnforcesConfiguredRecipientLimits(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	db := store.DB()
	ctx := context.Background()
	env := map[string]string{
		"SESAME_MAIL_PRIMARY_DOMAIN":  "start.example.test",
		"SESAME_MAIL_INTERNAL_SECRET": "fictional-secret-at-least-thirty-two-bytes-long",
		"SESAME_OIDC_SUBJECT_PEPPER":  "fictional-pepper-at-least-sixteen-bytes",
		"SESAME_NAME_PEPPER":          startNameKey,
		"SESAME_MAIL_NEW_FREE_LIMITS": "3,2",
	}
	get := func(key string) string { return env[key] }
	if _, _, _, _, err := startMailDir(ctx, get, db, time.Now()); err == nil || !strings.Contains(err.Error(), "SESAME_MAIL_NEW_FREE_LIMITS") {
		t.Fatalf("inverted limits: %v", err)
	}
	env["SESAME_MAIL_NEW_FREE_LIMITS"] = "2,3"
	svc, _, _, _, err := startMailDir(ctx, get, db, time.Now())
	if err != nil || svc == nil {
		t.Fatalf("start: %v", err)
	}
	const id = "mail-limit-fixture"
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, username, email, password_hash, email_verified_at, mail_invited)
		VALUES ($1,'sender-limits','sender-limits@example.test','fictional-test-hash',NOW(),TRUE)`, id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, "DELETE FROM sesame_accounts WHERE id=$1", id) })
	mb, _, err := svc.ActivateMailbox(ctx, id, "")
	if err != nil {
		t.Fatal(err)
	}
	req := maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "DATA", SASL: &maildir.MTAHookSASL{Login: mb.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: mb.PrimaryAddress}, To: []maildir.MTAHookAddress{{Address: "first@partner.test"}, {Address: "second@partner.test"}}},
		Message:  &maildir.MTAHookMessage{Size: 100, Headers: [][2]string{{"From", mb.PrimaryAddress}}},
	}
	if r, err := svc.EvaluateMTAHook(ctx, req); err != nil || r.Action != "accept" {
		t.Fatalf("allowed pair: %+v %v", r.Response, err)
	}
	req.Envelope.To = []maildir.MTAHookAddress{{Address: "third@partner.test"}}
	if r, err := svc.EvaluateMTAHook(ctx, req); err != nil || r.Action != "reject" || r.Response == nil || !strings.Contains(r.Response.Message, "2 external recipients in 60 minutes") {
		t.Fatalf("over limit: %+v %v", r.Response, err)
	}
}
