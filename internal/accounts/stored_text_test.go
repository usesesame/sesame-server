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
	recordNoticeForTest(t, db, store.text, "acct-stored-text", "Fictional walnut notice", "Fictional walnut warning")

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
	if err != nil || len(notices) != 1 || notices[0].Subject != "Fictional walnut notice" || notices[0].Body != "Fictional walnut warning" {
		t.Fatalf("notices = %+v, %v", notices, err)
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
	recordNoticeForTest(t, db, nil, "acct-stored-text-old", "Fictional walnut notice", "Fictional walnut warning")
	if _, err := db.ExecContext(ctx, `UPDATE sesame_support_requests SET updated_at = NOW() - INTERVAL '3 days' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	store.UseTextSealer(textSealerWith(t, 9))

	read := func(when string) time.Time {
		detail, err := store.SupportTicketForAccount(ctx, "acct-stored-text-old", id)
		if err != nil || detail.Subject != "Fictional walnut subject" || len(detail.Messages) != 1 || detail.Messages[0].Body != "Fictional walnut question" {
			t.Fatalf("ticket %s = %+v, %v", when, detail, err)
		}
		notices, err := store.ListNotices(ctx, "acct-stored-text-old")
		if err != nil || len(notices) != 1 || notices[0].Subject != "Fictional walnut notice" || notices[0].Body != "Fictional walnut warning" {
			t.Fatalf("notices %s = %+v, %v", when, notices, err)
		}
		return detail.UpdatedAt
	}
	before := read("before encryption")
	if count, err := store.SealStoredText(ctx); err != nil || count < 5 {
		t.Fatalf("encrypted %d values, %v; want at least 5", count, err)
	}
	if stored := storedTextRows(t, db); strings.Contains(stored, "walnut") {
		t.Fatalf("the database still holds readable text: %s", stored)
	}
	if after := read("after encryption"); !after.Equal(before) {
		t.Fatalf("encryption moved the ticket's last activity from %s to %s", before, after)
	}
	if count, err := store.SealStoredText(ctx); err != nil || count != 0 {
		t.Fatalf("a second run encrypted %d values, %v; want none", count, err)
	}
}

func TestEncryptedSupportTextCannotBeMovedToAnotherTicket(t *testing.T) {
	store, db := lifecycleTestStore(t)
	store.UseTextSealer(textSealerWith(t, 9))
	ctx := context.Background()
	seedEmailAccount(t, db, "acct-stored-text-moved", "stored-text-moved@example.invalid", true)
	var ids []string
	for _, subject := range []string{"Fictional first", "Fictional second"} {
		id, err := store.CreateSupportRequest(ctx, SupportRequest{AccountID: "acct-stored-text-moved", Email: "stored-text-moved@example.invalid", Subject: subject, Message: subject + " question"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sesame_support_requests SET subject = (SELECT subject FROM sesame_support_requests WHERE id = $2) WHERE id = $1`, ids[0], ids[1]); err != nil {
		t.Fatal(err)
	}
	if detail, err := store.SupportTicketForAccount(ctx, "acct-stored-text-moved", ids[0]); !errors.Is(err, authkit.ErrTextUnreadable) {
		t.Fatalf("a copied subject opened as %q, %v", detail.Subject, err)
	}
}
