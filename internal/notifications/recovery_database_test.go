package notifications

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/httpapi"
	"usesesame.app/backend/internal/testdb"
)

const recoveryRecipient = "sample-recovery@example.invalid"

func queueContact(t *testing.T, store *accounts.PostgresStore, outbox *PostgresOutbox, account string) (string, string) {
	t.Helper()
	ctx := t.Context()
	code, err := accounts.NewContactCode()
	if err != nil {
		t.Fatal(err)
	}
	var id string
	expiry := time.Now().UTC().Add(30 * time.Minute)
	err = store.StartRecoveryEmail(ctx, account, 0, recoveryRecipient, accounts.HashContactCode(account, recoveryRecipient, code), expiry, func(tx *sql.Tx) error {
		var enqueueErr error
		id, enqueueErr = outbox.EnqueueTx(ctx, tx, httpapi.AccountEmail{AccountID: account, To: recoveryRecipient, Kind: "contact-code", Subject: "Confirmation", Body: "Enter " + code + " in Sesame.", ExpiresAt: expiry})
		return enqueueErr
	})
	if err != nil {
		t.Fatal(err)
	}
	return id, code
}

func TestContactCodeOutboxSealed(t *testing.T) {
	outbox, sealer, db := testOutbox(t)
	store := testdb.Open(t, accounts.Open)
	account := seedNoticeAccount(t, db, "sealed", "seal", "", false)
	id, code := queueContact(t, store, outbox, account)
	var body, action string
	if err := db.QueryRow("SELECT body,action_url FROM sesame_email_outbox WHERE id=$1", id).Scan(&body, &action); err != nil {
		t.Fatal(err)
	}
	if body != "" || !strings.HasPrefix(action, actionURLSealedPrefix) {
		t.Fatal("outbox contains an unprotected confirmation")
	}
	sender := &recordingSender{}
	NewWorker(outbox, sender, sealer).DeliverAllOnce(t.Context())
	sent := sender.sent()
	if len(sent) != 1 || sent[0].ActionURL != "" || !strings.Contains(sent[0].Body, code) {
		t.Fatal("confirmation did not round trip")
	}
}

func TestContactCodeReplacementDuringRetry(t *testing.T) {
	outbox, sealer, db := testOutbox(t)
	store := testdb.Open(t, accounts.Open)
	account := seedNoticeAccount(t, db, "retry", "retry", "", false)
	id, _ := queueContact(t, store, outbox, account)
	NewWorker(outbox, &recordingSender{err: errors.New("fictional private SMTP diagnostic")}, sealer).DeliverAllOnce(t.Context())
	state := readOutboxRow(t, db, id)
	if state.status != "pending" || state.attempts != 1 || !state.nextAttemptAt.After(time.Now()) || state.errorMessage.String != "recovery email delivery failed" {
		t.Fatal("missing backoff")
	}
	_, code := queueContact(t, store, outbox, account)
	if _, err := db.Exec("UPDATE sesame_email_outbox SET next_attempt_at=now() WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	sender := &recordingSender{}
	NewWorker(outbox, sender, sealer).DeliverAllOnce(t.Context())
	if sent := sender.sent(); len(sent) != 1 || !strings.Contains(sent[0].Body, code) {
		t.Fatal("superseded code reached sender")
	}
}

func queueReset(t *testing.T, store *accounts.PostgresStore, outbox *PostgresOutbox) string {
	t.Helper()
	token, hash, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().UTC().Add(time.Hour)
	_, found, err := store.CreatePasswordRecovery(t.Context(), recoveryRecipient, hash, expiry)
	if err != nil || !found {
		t.Fatal("reset request failed")
	}
	link := "https://account.example.invalid/reset-password#token=" + token
	_, err = outbox.Enqueue(t.Context(), httpapi.AccountEmail{Kind: "recover-password", To: recoveryRecipient, ActionURL: link, ExpiresAt: expiry})
	if err != nil {
		t.Fatal(err)
	}
	return link
}

func TestOnlyLivePasswordResetIsSent(t *testing.T) {
	for _, mode := range []string{"replacement", "expired", "used"} {
		t.Run(mode, func(t *testing.T) {
			outbox, sealer, db := testOutbox(t)
			store := testdb.Open(t, accounts.Open)
			account := seedNoticeAccount(t, db, "reset", "reset", recoveryRecipient, true)
			queueReset(t, store, outbox)
			link := queueReset(t, store, outbox)
			if mode == "expired" {
				if _, err := db.Exec("UPDATE sesame_account_tokens SET expires_at=now() WHERE account_id=$1", account); err != nil {
					t.Fatal(err)
				}
			} else if mode == "used" {
				if _, err := db.Exec("UPDATE sesame_account_tokens SET used_at=now() WHERE account_id=$1", account); err != nil {
					t.Fatal(err)
				}
			}
			sender := &recordingSender{}
			NewWorker(outbox, sender, sealer).DeliverAllOnce(context.Background())
			sent := sender.sent()
			if mode == "replacement" {
				if len(sent) != 1 || sent[0].ActionURL != link {
					t.Fatal("expected only the latest reset link")
				}
			} else if len(sent) != 0 {
				t.Fatal("invalid reset reached sender")
			}
		})
	}
}

func TestContactClaimRecheckedBeforeSMTP(t *testing.T) {
	for _, mode := range []string{"replacement", "expired", "consumed", "generation", "removed"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			outbox, sealer, db := testOutbox(t)
			store := testdb.Open(t, accounts.Open)
			account := seedNoticeAccount(t, db, "pending", "pending", "", false)
			id, code := queueContact(t, store, outbox, account)
			items, err := outbox.Poll(ctx, 1)
			if err != nil || len(items) != 1 {
				t.Fatal("missing claim")
			}
			switch mode {
			case "replacement":
				queueContact(t, store, outbox, account)
			case "generation":
				_, err = db.Exec("UPDATE sesame_accounts SET security_generation=security_generation+1 WHERE id=$1", account)
			case "expired":
				_, err = db.Exec("UPDATE sesame_contact_codes SET expires_at=now() WHERE account_id=$1", account)
			case "removed":
				_, err = db.Exec("DELETE FROM sesame_accounts WHERE id=$1", account)
			case "consumed":
				_, err = store.ConfirmRecoveryEmail(ctx, account, 0, code, time.Now(), func(*sql.Tx, accounts.User, string) error { return nil })
			}
			if err != nil {
				t.Fatal(err)
			}
			sender := &recordingSender{}
			err = NewWorker(outbox, sender, sealer).deliver(ctx, sender, items[0])
			if !errors.Is(err, errClaimSkipped) || len(sender.sent()) != 0 {
				t.Fatal("stale claim was not retired")
			}
			var rows int
			if err := db.QueryRow("SELECT count(*) FROM sesame_email_outbox WHERE id=$1", id).Scan(&rows); err != nil || rows != 0 {
				t.Fatal("stale claim still queued")
			}
		})
	}
}

func TestContactCodeCannotMoveBetweenDeliveries(t *testing.T) {
	outbox, sealer, db := testOutbox(t)
	store := testdb.Open(t, accounts.Open)
	a := seedNoticeAccount(t, db, "first", "one", "", false)
	b := seedNoticeAccount(t, db, "second", "two", "", false)
	one, code := queueContact(t, store, outbox, a)
	two, _ := queueContact(t, store, outbox, b)
	if _, err := db.Exec("UPDATE sesame_email_outbox SET action_url=(SELECT action_url FROM sesame_email_outbox WHERE id=$1) WHERE id=$2", one, two); err != nil {
		t.Fatal(err)
	}
	sender := &recordingSender{}
	NewWorker(outbox, sender, sealer).DeliverAllOnce(t.Context())
	if sent := sender.sent(); len(sent) != 1 || !strings.Contains(sent[0].Body, code) {
		t.Fatal("a swapped payload reached SMTP or disrupted the other account")
	}
	if state := readOutboxRow(t, db, two); state.status != "pending" || state.attempts != 1 {
		t.Fatal("expected a sealed payload failure")
	}
}

func TestContactCodeRollbackPreservesPreviousRequest(t *testing.T) {
	outbox, sealer, db := testOutbox(t)
	store := testdb.Open(t, accounts.Open)
	account := seedNoticeAccount(t, db, "prior", "prior", "", false)
	_, code := queueContact(t, store, outbox, account)
	failure := errors.New("interrupted")
	deadline := time.Now().UTC().Add(time.Hour)
	err := store.StartRecoveryEmail(t.Context(), account, 0, recoveryRecipient, accounts.HashContactCode(account, recoveryRecipient, "other"), deadline, func(tx *sql.Tx) error {
		_, err := outbox.EnqueueTx(t.Context(), tx, httpapi.AccountEmail{Kind: "contact-code", AccountID: account, To: recoveryRecipient, ExpiresAt: deadline, Body: "replacement"})
		if err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal("test did not reach transaction cutoff")
	}
	sender := &recordingSender{}
	NewWorker(outbox, sender, sealer).DeliverAllOnce(t.Context())
	if sent := sender.sent(); len(sent) != 1 || !strings.Contains(sent[0].Body, code) {
		t.Fatal("interruption lost the previous challenge")
	}
}

func TestReclaimedDeliveryRejectsOldWorker(t *testing.T) {
	ctx := t.Context()
	outbox, sealer, db := testOutbox(t)
	store := testdb.Open(t, accounts.Open)
	account := seedNoticeAccount(t, db, "reclaim", "reclaim", "", false)
	id, _ := queueContact(t, store, outbox, account)
	claim := func() OutboxItem {
		items, err := outbox.Poll(ctx, 1)
		if err != nil || len(items) != 1 {
			t.Fatal("missing claim")
		}
		return items[0]
	}
	old := claim()
	if _, err := db.Exec("UPDATE sesame_email_outbox SET lease_until=now() WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	current := claim()
	sender := &recordingSender{}
	if err := NewWorker(outbox, sender, sealer).deliver(ctx, sender, old); !errors.Is(err, errClaimSkipped) || len(sender.sent()) != 0 {
		t.Fatal("superseded worker sent a message")
	}
	if outbox.MarkDelivered(ctx, old) == nil || outbox.MarkFailed(ctx, old, errors.New("late")) == nil {
		t.Fatal("stale worker completed a newer claim")
	}
	if err := outbox.MarkDelivered(ctx, current); err != nil {
		t.Fatal(err)
	}
}

func TestContactDeliveryUpgradeKeepsOtherMailMoving(t *testing.T) {
	barrier, err := os.ReadFile("../accounts/migrations/0082_contact_body.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"pending", "processing"} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			db := testdb.Open(t, accounts.Open).DB()
			db.SetMaxOpenConns(1)
			if _, err := db.ExecContext(ctx, `CREATE TEMP TABLE sesame_email_outbox
				(LIKE sesame_email_outbox INCLUDING DEFAULTS INCLUDING INDEXES)`); err != nil {
				t.Fatal(err)
			}
			outbox := NewPostgresOutbox(db, testActionURLSealer(t), nil)
			id := enqueueTestMessage(t, outbox, time.Now().Add(time.Hour))
			if _, err := db.ExecContext(ctx, `
				INSERT INTO pg_temp.sesame_email_outbox(kind,to_email,action_url,body,status,expires_at,lease_until)
				VALUES ('contact-code','legacy@example.invalid','','legacy confirmation',$1,
				  now() + CASE WHEN $1 = 'pending' THEN interval '1 hour' ELSE interval '-1 hour' END, now())`, state); err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, string(barrier)); err != nil {
				t.Fatal(err)
			}
			items, err := outbox.Poll(ctx, 10)
			if err != nil || len(items) != 1 || items[0].ID != id {
				t.Fatal("expected only the unrelated verification during the upgrade", err)
			}
		})
	}
}
