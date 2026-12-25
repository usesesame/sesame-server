package notifications

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/httpapi"
	"usesesame.app/backend/internal/testdb"
)

const suspendedRecoveryOrigin = "https://account.example.invalid"

type recoveryRequester struct {
	t       *testing.T
	handler http.Handler
	next    int
}

func newRecoveryRequester(t *testing.T, store *accounts.PostgresStore, outbox *PostgresOutbox) *recoveryRequester {
	t.Helper()
	return &recoveryRequester{t: t, handler: httpapi.New(httpapi.Config{
		Accounts: store, AllowedOrigin: suspendedRecoveryOrigin, WebBaseURL: suspendedRecoveryOrigin,
		EmailSender: NewOutboxEmailSender(outbox), SessionDuration: time.Hour, RecentAuthDuration: 10 * time.Minute,
		AdminIPPepper: fmt.Sprintf("fictional-pepper-%d", time.Now().UnixNano()),
	})}
}

func (r *recoveryRequester) ask(field, value string) {
	r.t.Helper()
	r.next++
	request := httptest.NewRequest(http.MethodPost, "/v1/auth/password/recovery/request", strings.NewReader(fmt.Sprintf(`{%q:%q}`, field, value)))
	request.RemoteAddr = fmt.Sprintf("10.251.4.%d:40000", r.next)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", suspendedRecoveryOrigin)
	request.Header.Set("X-Sesame-CSRF", "fictional-recovery-csrf")
	request.AddCookie(&http.Cookie{Name: "sesame_csrf", Value: "fictional-recovery-csrf"})
	response := httptest.NewRecorder()
	r.handler.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted || response.Body.Len() != 0 {
		r.t.Fatalf("recovery for %s = %d %q", value, response.Code, response.Body.String())
	}
}

func TestAResetRequestFromASuspendedPersonMailsTheNoticeInsteadOfALink(t *testing.T) {
	outbox, sealer, db := testOutbox(t)
	store := testdb.Open(t, accounts.Open)
	requester := newRecoveryRequester(t, store, outbox)
	mustExec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	deliver := func() []httpapi.AccountEmail {
		sender := &recordingSender{}
		NewWorker(outbox, sender, sealer).DeliverAllOnce(t.Context())
		return sender.sent()
	}
	byEmail := seedNoticeAccount(t, db, "asked-email", "", "asked-email@example.invalid", true)
	byName := seedNoticeAccount(t, db, "asked-name", "", "asked-name@example.invalid", true)
	const username = "fictional-asked-name"
	mustExec(`UPDATE sesame_accounts SET username = $2 WHERE id = $1`, byName, username)
	unproven := seedNoticeAccount(t, db, "asked-unproven", "asked", "asked-unproven@example.invalid", false)
	for _, id := range []string{byEmail, byName, unproven} {
		mustExec(`UPDATE sesame_accounts SET suspended_at = NOW() - INTERVAL '1 minute', suspended_reason = 'abuse' WHERE id = $1`, id)
	}

	requester.ask("email", "asked-email@example.invalid")
	requester.ask("email", "asked-unproven@example.invalid")
	requester.ask("email", "asked-nobody@example.invalid")
	sent := deliver()
	if len(sent) != 1 || sent[0].To != "asked-email@example.invalid" || sent[0].Subject != "Your Sesame account is suspended" || !strings.Contains(sent[0].Body, "Contact Sesame support at the link below") {
		t.Fatalf("mail without a statement = %+v", sent)
	}

	mustExec(`INSERT INTO sesame_account_notices (account_id, kind, subject, body, suspension_reason, created_at)
		SELECT id, 'statement-of-reasons', 'Fictional statement for ' || email, 'Fictional facts.' || E'\n\n' || 'Fictional redress.', 'abuse', NOW() FROM sesame_accounts WHERE id = ANY($1)`, []string{byEmail, byName})
	requester.ask("email", "asked-email@example.invalid")
	requester.ask("username", username)
	sent = deliver()
	if len(sent) != 2 {
		t.Fatalf("sent %d emails, want one for each person", len(sent))
	}
	for _, message := range sent {
		if message.Kind != "statement-of-reasons" || message.Subject != "Fictional statement for "+message.To || message.ActionURL != suspendedRecoveryOrigin+"/support" {
			t.Fatalf("the notice = %+v", message)
		}
		content, err := emailContentFor(message)
		if err != nil {
			t.Fatal(err)
		}
		text := content.plainText()
		if strings.Contains(text, "token") || strings.Contains(text, "reset-password") || len(content.Paragraphs) != 3 ||
			content.Paragraphs[0] != "Someone asked to reset the password of this account. It can't be reset while the account is suspended. This is our current notice." ||
			content.Paragraphs[2] != "Fictional redress." || content.ActionLabel != "Contact support" {
			t.Fatalf("the email reads %q", text)
		}
	}
	if _, listed := queuedFor(t, db, byEmail); listed != 1 {
		t.Fatalf("the account lists %d notices, want the original one", listed)
	}
}

func TestASuspendedPersonGetsNoMoreResetMailThanAnActiveOne(t *testing.T) {
	outbox, sealer, db := testOutbox(t)
	store := testdb.Open(t, accounts.Open)
	requester := newRecoveryRequester(t, store, outbox)
	suspended := seedNoticeAccount(t, db, "flood-suspended", "", "flood-suspended@example.invalid", true)
	seedNoticeAccount(t, db, "flood-active", "", "flood-active@example.invalid", true)
	if _, err := db.ExecContext(t.Context(), `UPDATE sesame_accounts SET suspended_at = NOW(), suspended_reason = 'abuse' WHERE id = $1`, suspended); err != nil {
		t.Fatal(err)
	}
	sender := &recordingSender{}
	worker := NewWorker(outbox, sender, sealer)
	const requests = 12
	for request := 0; request < requests; request++ {
		requester.ask("email", "flood-suspended@example.invalid")
		requester.ask("email", "flood-active@example.invalid")
		worker.DeliverAllOnce(t.Context())
	}
	mails := map[string]int{}
	for _, message := range sender.sent() {
		mails[message.To]++
	}
	if notices, links := mails["flood-suspended@example.invalid"], mails["flood-active@example.invalid"]; notices != links || notices == 0 || notices >= requests {
		t.Fatalf("%d requests sent %d notices and %d links", requests, notices, links)
	}
}

func TestTheMailFollowsTheAccountAtSendingTime(t *testing.T) {
	outbox, sealer, db := testOutbox(t)
	store := testdb.Open(t, accounts.Open)
	account := seedNoticeAccount(t, db, "sending-time", "", recoveryRecipient, true)
	set := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, account); err != nil {
			t.Fatal(err)
		}
	}
	deliver := func(failure error) []httpapi.AccountEmail {
		sender := &recordingSender{err: failure}
		NewWorker(outbox, sender, sealer).DeliverAllOnce(t.Context())
		return sender.sent()
	}
	const suspend = `UPDATE sesame_accounts SET suspended_at = NOW(), suspended_reason = 'abuse' WHERE id = $1`
	const restore = `UPDATE sesame_accounts SET suspended_at = NULL, suspended_reason = NULL WHERE id = $1`

	link := queueReset(t, store, outbox)
	set(suspend)
	if sent := deliver(errors.New("fictional outage")); len(sent) != 1 || sent[0].Kind != "statement-of-reasons" {
		t.Fatalf("a request from before the suspension sent %+v", sent)
	}
	set(restore)
	if _, err := db.ExecContext(t.Context(), `UPDATE sesame_email_outbox SET next_attempt_at = NOW()`); err != nil {
		t.Fatal(err)
	}
	if sent := deliver(nil); len(sent) != 1 || sent[0].ActionURL != link || sent[0].Kind != "recover-password" {
		t.Fatalf("a retry after the suspension sent %+v", sent)
	}

	set(suspend)
	queueReset(t, store, outbox)
	set(`UPDATE sesame_account_tokens SET expires_at = NOW() WHERE account_id = $1`)
	if sent := deliver(nil); len(sent) != 0 {
		t.Fatalf("a dead request sent %+v", sent)
	}
}

func TestTheSuspensionNoticeNeedsAResetLink(t *testing.T) {
	for _, link := range []string{"", "https://account.example.invalid/verify-email#token=fictional", "://"} {
		if message, err := httpapi.SuspendedRecoveryEmail(httpapi.AccountEmail{To: recoveryRecipient, ActionURL: link}, nil); err == nil {
			t.Fatalf("%q gave %+v", link, message)
		}
	}
	message, err := httpapi.SuspendedRecoveryEmail(httpapi.AccountEmail{To: recoveryRecipient, ActionURL: "https://example.invalid/portal/reset-password?next=1#token=fictional"}, nil)
	if err != nil || message.ActionURL != "https://example.invalid/portal/support" {
		t.Fatalf("the support link = %q %v", message.ActionURL, err)
	}
}
