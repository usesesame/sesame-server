package notifications

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/httpapi"
	"usesesame.app/backend/internal/testdb"
)

func seedNoticeAccount(t *testing.T, db *sql.DB, label, username, email string, verified bool) string {
	t.Helper()
	id := fmt.Sprintf("notice-%s-%d", label, time.Now().UnixNano())
	var name, address any
	if username != "" {
		name = username + fmt.Sprint(time.Now().UnixNano()%1000000)
	}
	if email != "" {
		address = email
	}
	var verifiedAt any
	if verified {
		verifiedAt = time.Now().UTC()
	}
	if _, err := db.ExecContext(context.Background(), `
		INSERT INTO sesame_accounts (id, username, email, email_verified_at, password_hash) VALUES ($1, $2, $3, $4, 'fictional-hash')
	`, id, name, address, verifiedAt); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, id)
	})
	return id
}

func seedNoticeMailbox(t *testing.T, db *sql.DB, accountID, address string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `
		INSERT INTO sesame_mail_mailboxes (id, account_id, oidc_sub, primary_address, quota_bytes)
		VALUES ($1, $2, $1, $3, 1048576)
	`, "mailbox-"+accountID, accountID, address); err != nil {
		t.Fatalf("seed mailbox: %v", err)
	}
}

func noticeMessage(accountID string) httpapi.AccountEmail {
	return httpapi.AccountEmail{
		Kind: "security-password-changed", AccountID: accountID, To: "ignored@example.invalid",
		Subject: "Fictional notice", Body: "Fictional notice body.", ExpiresAt: time.Now().UTC().Add(time.Hour),
	}
}

func queuedFor(t *testing.T, db *sql.DB, accountID string) (map[string]int, int) {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `SELECT to_email FROM sesame_email_outbox WHERE body = 'Fictional notice body.'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	queued := map[string]int{}
	for rows.Next() {
		var to string
		if err := rows.Scan(&to); err != nil {
			t.Fatal(err)
		}
		queued[to]++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	var notices int
	if err := db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_account_notices WHERE account_id = $1`, accountID).Scan(&notices); err != nil {
		t.Fatal(err)
	}
	return queued, notices
}

func TestANoticeForAnAccountWithNoUsableAddressIsListedButNotMailed(t *testing.T) {
	outbox, _, db := testOutbox(t)
	sender := NewOutboxEmailSender(outbox)
	for _, account := range []struct{ label, email string }{
		{"no-email", ""},
		{"unverified", "notice-unverified@example.invalid"},
	} {
		id := seedNoticeAccount(t, db, account.label, "fictional-notice", account.email, false)
		if err := sender.SendAccountEmail(context.Background(), noticeMessage(id)); err != nil {
			t.Fatalf("%s: %v", account.label, err)
		}
		queued, notices := queuedFor(t, db, id)
		if len(queued) != 0 || notices != 1 {
			t.Fatalf("%s: queued %v and listed %d notices, want nothing mailed and one notice", account.label, queued, notices)
		}
	}
}

func TestAnAccountNoticeWithoutAnAccountIsRefused(t *testing.T) {
	outbox, _, db := testOutbox(t)
	sender := NewOutboxEmailSender(outbox)
	message := noticeMessage("")
	if err := sender.SendAccountEmail(context.Background(), message); err == nil {
		t.Fatal("a notice with no account was accepted")
	}
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := sender.SendAccountEmailTx(context.Background(), tx, message); err == nil {
		t.Fatal("a notice with no account was accepted inside a transaction")
	}
	if missing := sender.SendAccountEmail(context.Background(), noticeMessage("notice-missing-account")); missing == nil {
		t.Fatal("a notice for a missing account was accepted")
	}
	queued, _ := queuedFor(t, db, "")
	if len(queued) != 0 {
		t.Fatalf("queued %v for refused notices", queued)
	}
}

func TestANoticeGoesOnceToEachAddressOfTheAccount(t *testing.T) {
	outbox, _, db := testOutbox(t)
	sender := NewOutboxEmailSender(outbox)
	id := seedNoticeAccount(t, db, "both", "fictional-notice", "notice-both@example.invalid", true)
	seedNoticeMailbox(t, db, id, "notice-both@mail.example.invalid")
	message := noticeMessage(id)
	message.CopyTo = "Notice-Both@Example.invalid"
	if err := sender.SendAccountEmail(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	queued, notices := queuedFor(t, db, id)
	if notices != 1 || len(queued) != 2 || queued["notice-both@example.invalid"] != 1 || queued["notice-both@mail.example.invalid"] != 1 {
		t.Fatalf("queued %v and listed %d notices, want each address once and one notice", queued, notices)
	}

	other := seedNoticeAccount(t, db, "email", "", "notice-email@example.invalid", false)
	message = noticeMessage(other)
	message.CopyTo = "notice-old@example.invalid"
	if err := sender.SendAccountEmail(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	queued, notices = queuedFor(t, db, other)
	if notices != 1 || queued["notice-email@example.invalid"] != 1 || queued["notice-old@example.invalid"] != 1 {
		t.Fatalf("an email account's notice queued %v and listed %d", queued, notices)
	}
}

func TestANoticeInARolledBackTransactionLeavesNothing(t *testing.T) {
	outbox, _, db := testOutbox(t)
	sender := NewOutboxEmailSender(outbox)
	id := seedNoticeAccount(t, db, "rollback", "", "notice-rollback@example.invalid", true)
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.SendAccountEmailTx(context.Background(), tx, noticeMessage(id)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	queued, notices := queuedFor(t, db, id)
	if len(queued) != 0 || notices != 0 {
		t.Fatalf("a rolled back notice left %v queued and %d listed", queued, notices)
	}
}

func TestEveryAccountNoticeKindIsRecorded(t *testing.T) {
	for _, kind := range append(append([]string{}, httpapi.SecurityEmailKinds...), "billing-withdrawal", "billing-refund", "abuse-warning", "statement-of-reasons", "service-change") {
		if !httpapi.IsAccountNoticeKind(kind) {
			t.Errorf("%s is not an account notice", kind)
		}
	}
	for _, kind := range []string{"verify-email", "recover-password", "change-email", "contact-code", "abuse-decision", "support-reply", "beta-release"} {
		if httpapi.IsAccountNoticeKind(kind) {
			t.Errorf("%s should not be an account notice", kind)
		}
	}
}

func TestANoticeToEveryoneWaitsForSecurityEmails(t *testing.T) {
	outbox, _, db := testOutbox(t)
	ctx := context.Background()
	id := seedNoticeAccount(t, db, "everyone", "", "notice-everyone@example.invalid", true)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := outbox.EnqueueServiceChangeTx(ctx, tx, id, true, "Fictional change", "Fictional notice body.", time.Now().UTC().Add(time.Hour), map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := outbox.EnqueueAccountNotice(ctx, noticeMessage(id)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"security-password-changed", "service-change"} {
		items, err := outbox.Poll(ctx, 1)
		if err != nil || len(items) != 1 || items[0].Kind != want {
			t.Fatalf("next email = %+v, %v, want %s", items, err, want)
		}
	}
}

func TestANoticeToEveryoneIsQueuedOnOneLineAndHidesAddressesInErrors(t *testing.T) {
	outbox, sealer, db := testOutbox(t)
	ctx := context.Background()
	id := seedNoticeAccount(t, db, "one-line", "", "notice-one-line@example.invalid", true)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := outbox.EnqueueServiceChangeTx(ctx, tx, id, true, "Fictional change", "First line.\nSecond line.\n\nSecond paragraph.", time.Now().UTC().Add(time.Hour), map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	sender := &recordingSender{err: errors.New("550 notice-one-line@example.invalid is unknown")}
	NewWorker(outbox, sender, sealer).DeliverAllOnce(ctx)
	sent := sender.sent()
	if len(sent) != 1 || strings.ContainsAny(sent[0].Body, "\r\n") {
		t.Fatalf("queued emails = %+v, want one without line breaks", sent)
	}
	email := composeForTest(t, sent[0])
	if got := strings.Count(email.html, `<p class="text"`); got != 2 || !strings.Contains(email.text, "First line.\nSecond line.\n\nSecond paragraph.") {
		t.Fatalf("paragraphs = %d:\n%s", got, email.text)
	}
	var saved string
	if err := db.QueryRowContext(ctx, `SELECT error_message FROM sesame_email_outbox WHERE to_email = 'notice-one-line@example.invalid'`).Scan(&saved); err != nil || saved != "service change email delivery failed" {
		t.Fatalf("saved error = %q, %v", saved, err)
	}
	if !strings.Contains(log.String(), "service change email delivery failed") || strings.Contains(log.String(), "notice-one-line@example.invalid") {
		t.Fatalf("worker log = %s", log.String())
	}
}

func TestASuspensionStatementKeepsItsReasonThroughTheOutbox(t *testing.T) {
	outbox, _, db := testOutbox(t)
	store := testdb.Open(t, accounts.Open)
	sender := NewOutboxEmailSender(outbox)
	ctx := context.Background()
	id := seedNoticeAccount(t, db, "suspension", "", "notice-suspension@example.invalid", true)
	if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET suspended_at = NOW() - INTERVAL '1 second', suspended_reason = 'abuse' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := sender.SendAccountEmailTx(ctx, tx, httpapi.AccountEmail{
		Kind: "statement-of-reasons", AccountID: id, To: "notice-suspension@example.invalid",
		Subject: "Fictional suspension statement", Body: "Fictional notice body.",
		ExpiresAt: time.Now().UTC().Add(time.Hour), SuspensionReason: "abuse",
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	statement, found, err := store.LatestSuspensionStatement(ctx, id)
	if err != nil || !found || statement.Subject != "Fictional suspension statement" {
		t.Fatalf("the statement sent through the outbox = %+v %v %v", statement, found, err)
	}
}
