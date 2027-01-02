package notifications

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/authkit"
	"usesesame.app/backend/internal/testdb"
)

func TestEmailReachesEncryptedAddresses(t *testing.T) {
	_, sealer, db := testOutbox(t)
	text, err := authkit.NewTextSealer(bytes.Repeat([]byte{9}, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	text.SealAddresses()
	outbox := NewPostgresOutbox(db, sealer).WithTextSealer(text)
	store := testdb.Open(t, accounts.Open)
	store.UseTextSealer(text)
	ctx := context.Background()
	member := seedNoticeAccount(t, db, "sealed-member", "sealed", text.StoredAddress(recoveryRecipient), true)
	newcomer := seedNoticeAccount(t, db, "sealed-newcomer", "newcomer", "", false)
	link := queueReset(t, store, outbox)
	_, code := queueContact(t, store, outbox, newcomer)
	if err := outbox.EnqueueAccountNotice(ctx, noticeMessage(member)); err != nil {
		t.Fatal(err)
	}
	statement := noticeMessage(member)
	statement.Kind, statement.SuspensionReason = "statement-of-reasons", "abuse"
	if err := outbox.EnqueueAccountNotice(ctx, statement); err != nil {
		t.Fatal(err)
	}
	var readable int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_email_outbox WHERE to_email LIKE '%@%'`).Scan(&readable); err != nil || readable != 0 {
		t.Fatalf("%d queued emails show the address, %v", readable, err)
	}
	sender := &recordingSender{}
	NewWorker(outbox, sender, sealer).DeliverAllOnce(ctx)
	kinds := map[string]bool{}
	for _, message := range sender.sent() {
		if message.To != recoveryRecipient {
			t.Errorf("%s went to %q", message.Kind, message.To)
		}
		kinds[message.Kind] = message.Kind == "security-password-changed" || message.Kind == "statement-of-reasons" || message.ActionURL == link || strings.Contains(message.Body, code)
	}
	if !kinds["recover-password"] || !kinds["contact-code"] || !kinds["security-password-changed"] || !kinds["statement-of-reasons"] {
		t.Fatalf("delivered = %v", kinds)
	}

	queueReset(t, store, outbox)
	if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET email = $2 WHERE id = $1`, member, text.StoredAddress("moved-recovery@example.invalid")); err != nil {
		t.Fatal(err)
	}
	late := &recordingSender{}
	NewWorker(outbox, late, sealer).DeliverAllOnce(ctx)
	if sent := late.sent(); len(sent) != 0 {
		t.Fatalf("a reset link still went to the old address: %+v", sent)
	}
}
