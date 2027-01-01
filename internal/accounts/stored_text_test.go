package accounts

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/authkit"
)

func textSealerWith(t *testing.T, value byte) *authkit.TextSealer {
	t.Helper()
	sealer, err := authkit.NewTextSealer(bytes.Repeat([]byte{value}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return sealer
}

func recordNoticeForTest(t *testing.T, db *sql.DB, sealer *authkit.TextSealer, accountID, subject, body string) {
	t.Helper()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := RecordNotice(context.Background(), tx, sealer, NoticeEntry{AccountID: accountID, Kind: "abuse-warning", Subject: subject, Body: body}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func storedTextRows(t *testing.T, db *sql.DB) string {
	t.Helper()
	var all string
	if err := db.QueryRowContext(context.Background(), `
		SELECT concat_ws(' ',
			(SELECT string_agg(ticket::text, ' ') FROM sesame_support_requests ticket),
			(SELECT string_agg(message::text, ' ') FROM sesame_support_messages message),
			(SELECT string_agg(note::text, ' ') FROM sesame_support_notes note),
			(SELECT string_agg(notice::text, ' ') FROM sesame_account_notices notice WHERE account_id LIKE 'acct-stored-text%'))`).Scan(&all); err != nil {
		t.Fatal(err)
	}
	return all
}

func TestSupportTextAndNoticesCannotBeReadInTheDatabase(t *testing.T) {
	store, db := lifecycleTestStore(t)
	store.UseTextSealer(textSealerWith(t, 9))
	ctx := context.Background()
	seedEmailAccount(t, db, "acct-stored-text", "stored-text@example.invalid", true)

	id, err := store.CreateSupportRequest(ctx, SupportRequest{AccountID: "acct-stored-text", Email: "stored-text@example.invalid", Subject: "Fictional walnut subject", Message: "Fictional walnut question"})
	if err != nil {
		t.Fatal(err)
	}
	longest := strings.Repeat("🌰", 2000)
	if _, err := store.ReplyToSupportTicket(ctx, "acct-stored-text", id, longest); err != nil {
		t.Fatalf("store the longest reply: %v", err)
	}
	longestSubject, longestNotice := strings.Repeat("🌰", 300), strings.Repeat("🌰", 20000)
	recordNoticeForTest(t, db, store.text, "acct-stored-text", longestSubject, longestNotice)

	if stored := storedTextRows(t, db); strings.Contains(stored, "walnut") || strings.Contains(stored, "🌰") {
		t.Fatalf("the database holds readable text: %s", stored)
	}
	detail, err := store.SupportTicketForAccount(ctx, "acct-stored-text", id)
	if err != nil || detail.Subject != "Fictional walnut subject" || len(detail.Messages) != 2 || detail.Messages[0].Body != "Fictional walnut question" || detail.Messages[1].Body != longest {
		t.Fatalf("ticket = %+v, %v", detail, err)
	}
	list, err := store.SupportTicketsForAccount(ctx, "acct-stored-text")
	if err != nil || len(list) != 1 || list[0].Subject != "Fictional walnut subject" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	notices, err := store.ListNotices(ctx, "acct-stored-text")
	if err != nil || len(notices) != 1 || notices[0].Subject != longestSubject || notices[0].Body != longestNotice {
		t.Fatalf("read %d notices, %v", len(notices), err)
	}

	store.UseTextSealer(textSealerWith(t, 8))
	if _, err := store.SupportTicketForAccount(ctx, "acct-stored-text", id); !errors.Is(err, authkit.ErrTextUnreadable) {
		t.Fatalf("a different key read the ticket: %v", err)
	}
	if _, err := store.ListNotices(ctx, "acct-stored-text"); !errors.Is(err, authkit.ErrTextUnreadable) {
		t.Fatalf("a different key read the notices: %v", err)
	}
}

func TestOlderSupportTextStaysReadableAndIsEncryptedLater(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	seedEmailAccount(t, db, "acct-stored-text-old", "stored-text-old@example.invalid", true)
	id, err := store.CreateSupportRequest(ctx, SupportRequest{AccountID: "acct-stored-text-old", Email: "stored-text-old@example.invalid", Subject: "Fictional walnut subject", Message: "Fictional walnut question"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateSupportRequest(ctx, SupportRequest{AccountID: "acct-stored-text-old", Email: "stored-text-old@example.invalid", Subject: "sealed-v1:walnut", Message: "sealed-v1:walnut question"})
	if err != nil {
		t.Fatal(err)
	}
	recordNoticeForTest(t, db, nil, "acct-stored-text-old", "Fictional walnut notice", "Fictional walnut warning")
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_admin_accounts (id, email, password_hash, role, totp_secret) VALUES ('admin-stored-text-old', 'admin-stored-text-old@example.invalid', 'fictional', 'support', '')
		ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM sesame_support_requests WHERE account_id = 'acct-stored-text-old'`)
		_, _ = db.ExecContext(ctx, `DELETE FROM sesame_admin_accounts WHERE id = 'admin-stored-text-old'`)
	})
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_support_notes (id, ticket_id, admin_id, admin_email, body)
		VALUES ('note-stored-text-old', $1, 'admin-stored-text-old', 'admin-stored-text-old@example.invalid', 'Fictional walnut note')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sesame_support_requests SET updated_at = NOW() - INTERVAL '3 days' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	store.UseTextSealer(textSealerWith(t, 9))

	read := func(when string) time.Time {
		detail, err := store.SupportTicketForAccount(ctx, "acct-stored-text-old", id)
		if err != nil || detail.Subject != "Fictional walnut subject" || len(detail.Messages) != 1 || detail.Messages[0].Body != "Fictional walnut question" {
			t.Fatalf("ticket %s = %+v, %v", when, detail, err)
		}
		if other, err := store.SupportTicketForAccount(ctx, "acct-stored-text-old", second); err != nil || other.Subject != "sealed-v1:walnut" || len(other.Messages) != 1 || other.Messages[0].Body != "sealed-v1:walnut question" {
			t.Fatalf("second ticket %s = %+v, %v", when, other, err)
		}
		notices, err := store.ListNotices(ctx, "acct-stored-text-old")
		if err != nil || len(notices) != 1 || notices[0].Subject != "Fictional walnut notice" || notices[0].Body != "Fictional walnut warning" {
			t.Fatalf("notices %s = %+v, %v", when, notices, err)
		}
		return detail.UpdatedAt
	}
	before := read("before encryption")
	if count, err := store.SealStoredText(ctx); err != nil || count < 6 {
		t.Fatalf("encrypted %d rows, %v; want at least 6", count, err)
	}
	if stored := storedTextRows(t, db); strings.Contains(stored, "walnut") {
		t.Fatalf("the database still holds readable text: %s", stored)
	}
	var noteText string
	if err := db.QueryRowContext(ctx, `SELECT body FROM sesame_support_notes WHERE id = 'note-stored-text-old' AND text_encrypted`).Scan(&noteText); err != nil {
		t.Fatal(err)
	}
	if opened, err := store.text.Open(true, SupportNoteText, "note-stored-text-old", noteText); err != nil || opened != "Fictional walnut note" {
		t.Fatalf("the staff note opened as %q, %v", opened, err)
	}
	if after := read("after encryption"); !after.Equal(before) {
		t.Fatalf("encryption moved the ticket's last activity from %s to %s", before, after)
	}
	if count, err := store.SealStoredText(ctx); err != nil || count != 0 {
		t.Fatalf("a second run encrypted %d rows, %v; want none", count, err)
	}
}

func TestEncryptedTextOpensOnlyInItsOwnPlace(t *testing.T) {
	store, db := lifecycleTestStore(t)
	store.UseTextSealer(textSealerWith(t, 9))
	ctx := context.Background()
	const account = "acct-stored-text-moved"
	seedEmailAccount(t, db, account, "stored-text-moved@example.invalid", true)
	newTicket := func(subject string) string {
		id, err := store.CreateSupportRequest(ctx, SupportRequest{AccountID: account, Email: "stored-text-moved@example.invalid", Subject: subject, Message: subject + " question"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	change := func(query string, args ...any) {
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	first, second, third := newTicket("Fictional first"), newTicket("Fictional second"), newTicket("Fictional third")
	change(`UPDATE sesame_support_requests SET subject = (SELECT subject FROM sesame_support_requests WHERE id = $2) WHERE id = $1`, first, second)
	change(`UPDATE sesame_support_requests SET subject = message, message = subject WHERE id = $1`, third)
	for name, id := range map[string]string{"another ticket": first, "another column": third} {
		if detail, err := store.SupportTicketForAccount(ctx, account, id); !errors.Is(err, authkit.ErrTextUnreadable) {
			t.Fatalf("a subject from %s opened as %q, %v", name, detail.Subject, err)
		}
	}

	recordNoticeForTest(t, db, store.text, account, "Fictional first notice", "Fictional first warning")
	recordNoticeForTest(t, db, store.text, account, "Fictional second notice", "Fictional second warning")
	change(`
		UPDATE sesame_account_notices AS notice SET subject = other.subject, body = other.body
		FROM sesame_account_notices AS other
		WHERE notice.account_id = $1 AND other.account_id = $1 AND other.id <> notice.id`, account)
	if notices, err := store.ListNotices(ctx, account); !errors.Is(err, authkit.ErrTextUnreadable) {
		t.Fatalf("swapped notices opened as %+v, %v", notices, err)
	}
}

func TestSuspensionStatementsStayReadableForAnOlderServer(t *testing.T) {
	store, db := lifecycleTestStore(t)
	store.UseTextSealer(textSealerWith(t, 9))
	ctx := context.Background()
	const account = "acct-stored-text-suspended"
	seedEmailAccount(t, db, account, "stored-text-suspended@example.invalid", true)
	if _, err := RecordNotice(ctx, db, store.text, NoticeEntry{AccountID: account, Kind: "statement-of-reasons", Subject: "Fictional statement", Body: "Fictional reasons", SuspensionReason: "abuse"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SealStoredText(ctx); err != nil {
		t.Fatal(err)
	}
	var subject, body string
	if err := db.QueryRowContext(ctx, `SELECT subject, body FROM sesame_account_notices WHERE account_id = $1`, account).Scan(&subject, &body); err != nil {
		t.Fatal(err)
	}
	if subject != "Fictional statement" || body != "Fictional reasons" {
		t.Fatalf("an older server would send %q, %q", subject, body)
	}
}

func TestEncryptingOlderTextNeverOverwritesANewerVersion(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	const account = "acct-stored-text-race"
	seedEmailAccount(t, db, account, "stored-text-race@example.invalid", true)
	id, err := store.CreateSupportRequest(ctx, SupportRequest{AccountID: account, Email: "stored-text-race@example.invalid", Subject: "Fictional newer", Message: "Fictional question"})
	if err != nil {
		t.Fatal(err)
	}
	store.UseTextSealer(textSealerWith(t, 9))
	if err := store.sealTextRow(ctx, encryptedTables[0], id, []string{"Fictional older", "Fictional question"}); err != nil {
		t.Fatal(err)
	}
	if detail, err := store.SupportTicketForAccount(ctx, account, id); err != nil || detail.Subject != "Fictional newer" {
		t.Fatalf("ticket = %+v, %v", detail, err)
	}
}
