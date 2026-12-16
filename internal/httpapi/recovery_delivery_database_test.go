package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"testing"
	"time"
)

type recoveryQueue struct {
	supportQueuedEmail
	fail     bool
	observed string
}

func (q *recoveryQueue) SendAccountEmail(ctx context.Context, message AccountEmail) error {
	if q.fail {
		return errors.New("fictional failure before enqueue")
	}
	return q.supportQueuedEmail.SendAccountEmail(ctx, message)
}

func (q *recoveryQueue) SendAccountEmailTx(ctx context.Context, tx *sql.Tx, message AccountEmail) error {
	if err := q.supportQueuedEmail.SendAccountEmailTx(ctx, tx, message); err != nil {
		return err
	}
	if message.Kind == "security-recovery-email" {
		if err := q.db.QueryRowContext(ctx, "SELECT COALESCE(email, '') FROM sesame_accounts WHERE id = $1", message.AccountID).Scan(&q.observed); err != nil {
			return err
		}
	}
	if q.fail {
		return errors.New("fictional failure after enqueue")
	}
	return nil
}

func (e *preHijackEnv) useRecoverySender(sender EmailSender) {
	e.handler = New(Config{
		Accounts: e.store, AllowedOrigin: preHijackOrigin, WebBaseURL: preHijackOrigin, EmailSender: sender,
		SessionDuration: time.Hour, RecentAuthDuration: 10 * time.Minute, AdminIPPepper: usernameTestPepper,
	})
}

func TestRecoveryResendRollbackPreservesOriginalCodeAndAttempts(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	c := newPreHijackClient(t, env)
	id := env.signUpWithUsername(t, c, uniqueUsername("resend")).User.ID
	address := env.uniqueEmail("resend")
	c.mustConfirmWithPassword(t)
	if got := c.startRecoveryEmail(address).Code; got != http.StatusAccepted {
		t.Fatalf("initial code status %d", got)
	}
	code := env.emails.contactCode(t, address)
	if got := c.confirmRecoveryEmail(wrongCode(code)).Code; got != http.StatusBadRequest {
		t.Fatalf("wrong code status %d", got)
	}
	original := env.handler
	env.useRecoverySender(&recoveryQueue{supportQueuedEmail: supportQueuedEmail{db: env.db}, fail: true})
	c.mustConfirmWithPassword(t)
	if got := c.startRecoveryEmail(address).Code; got != http.StatusServiceUnavailable {
		t.Fatalf("failed resend status %d", got)
	}
	if env.countRows(t, "SELECT COUNT(*) FROM sesame_email_outbox WHERE to_email=$1", address) != 0 {
		t.Fatal("failed resend left mail behind")
	}
	if env.countRows(t, "SELECT attempts FROM sesame_contact_codes WHERE account_id=$1", id) != 1 {
		t.Fatal("failed resend reset the attempt count")
	}
	env.handler = original
	if got := c.confirmRecoveryEmail(code).Code; got != http.StatusOK {
		t.Fatalf("original code after failure status %d", got)
	}
}

func TestRecoveryCodeRequiresTransactionalDelivery(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	c := newPreHijackClient(t, env)
	id := env.signUpWithUsername(t, c, uniqueUsername("noqueue")).User.ID
	sender := &recordingEmailSender{}
	env.useRecoverySender(sender)
	c.mustConfirmWithPassword(t)
	if got := c.startRecoveryEmail(env.uniqueEmail("noqueue")).Code; got != http.StatusServiceUnavailable || len(sender.sent) != 0 || env.pendingContactCodes(t, id) != 0 {
		t.Fatalf("unpaired delivery status %d, messages %d", got, len(sender.sent))
	}
}

func TestRecoveryNoticeUsesTheAddressesAtCommit(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	c := newPreHijackClient(t, env)
	id := env.signUpWithUsername(t, c, uniqueUsername("notice")).User.ID
	first, second := env.uniqueEmail("previous"), env.uniqueEmail("replacement")
	env.setRecoveryEmail(t, c, first)
	c.mustConfirmWithPassword(t)
	if got := c.startRecoveryEmail(second).Code; got != http.StatusAccepted {
		t.Fatalf("start status %d", got)
	}
	code := env.emails.contactCode(t, second)
	q := &recoveryQueue{supportQueuedEmail: supportQueuedEmail{db: env.db}, fail: true}
	env.useRecoverySender(q)
	t.Cleanup(func() {
		if _, err := env.db.ExecContext(context.Background(), "DELETE FROM sesame_email_outbox WHERE to_email IN ($1,$2)", first, second); err != nil {
			t.Error(err)
		}
	})
	check := func(expected string, notices, copies int) {
		t.Helper()
		if got, verified := env.recoveryEmailOf(t, id); got != expected || verified != (expected != "") {
			t.Fatal("unexpected verified address")
		}
		if got := len(c.noticeKinds(t)); got != notices {
			t.Fatalf("listed %d notices, want %d", got, notices)
		}
		for _, to := range []string{first, second} {
			if got := env.countRows(t, "SELECT COUNT(*) FROM sesame_email_outbox WHERE kind='security-recovery-email' AND to_email=$1", to); got != copies {
				t.Fatalf("queued %d messages, want %d", got, copies)
			}
		}
	}
	if got := c.confirmRecoveryEmail(code).Code; got != http.StatusServiceUnavailable {
		t.Fatalf("failed confirmation status %d", got)
	}
	check(first, 1, 0)
	q.fail = false
	if got := c.confirmRecoveryEmail(code).Code; got != http.StatusOK {
		t.Fatalf("confirmation retry status %d", got)
	}
	if q.observed != first {
		t.Fatal("address replacement was visible before the notice committed")
	}
	check(second, 2, 1)
	q.fail = true
	c.mustConfirmWithPassword(t)
	if got := c.request(http.MethodDelete, "/v1/account/recovery-email", nil).Code; got != http.StatusServiceUnavailable {
		t.Fatalf("failed removal status %d", got)
	}
	check(second, 2, 1)
	env.useRecoverySender(nil)
	c.mustConfirmWithPassword(t)
	if got := c.request(http.MethodDelete, "/v1/account/recovery-email", nil).Code; got != http.StatusOK {
		t.Fatalf("removal without SMTP status %d", got)
	}
	check("", 3, 1)
}
