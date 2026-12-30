package notifications

import (
	"context"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/httpapi"
)

func TestQueuedEmailTextCannotBeReadInTheDatabase(t *testing.T) {
	outbox, sealer, db := testOutbox(t)
	ctx := context.Background()
	id, err := outbox.Enqueue(ctx, httpapi.AccountEmail{
		Kind: "security-sign-in", To: outboxTestRecipient, ActionURL: "https://account.example.invalid/walnut",
		Subject: "Fictional walnut subject", Body: "Fictional walnut body", ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	var row string
	if err := db.QueryRowContext(ctx, `SELECT message::text FROM sesame_email_outbox message WHERE id = $1`, id).Scan(&row); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row, "walnut") {
		t.Fatalf("the queue holds readable text: %s", row)
	}
	var refusedByOlderServer bool
	if err := db.QueryRowContext(ctx, `SELECT action_url <> '' AND action_url NOT LIKE 'v1:%' FROM sesame_email_outbox WHERE id = $1`, id).Scan(&refusedByOlderServer); err != nil || !refusedByOlderServer {
		t.Fatalf("an older server would send this email without its text: %v", err)
	}
	sender := &recordingSender{}
	NewWorker(outbox, sender, sealer).DeliverAllOnce(ctx)
	sent := sender.sent()
	if len(sent) != 1 || sent[0].Subject != "Fictional walnut subject" || sent[0].Body != "Fictional walnut body" || sent[0].ActionURL != "https://account.example.invalid/walnut" {
		t.Fatalf("delivered = %+v", sent)
	}
}

func TestAnUnreadableQueuedEmailDoesNotStopTheOthers(t *testing.T) {
	outbox, sealer, db := testOutbox(t)
	ctx := context.Background()
	var ids []string
	for _, to := range []string{"first@example.invalid", "second@example.invalid"} {
		id, err := outbox.Enqueue(ctx, httpapi.AccountEmail{Kind: "security-sign-in", To: to, Subject: "Fictional subject", Body: "Fictional body", ExpiresAt: time.Now().Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sesame_email_outbox SET action_url = (SELECT action_url FROM sesame_email_outbox WHERE id = $2) WHERE id = $1`, ids[0], ids[1]); err != nil {
		t.Fatal(err)
	}
	sender := &recordingSender{}
	NewWorker(outbox, sender, sealer).DeliverAllOnce(ctx)
	if sent := sender.sent(); len(sent) != 1 || sent[0].To != "second@example.invalid" {
		t.Fatalf("delivered = %+v, want only the readable email", sent)
	}
	if state := readOutboxRow(t, db, ids[0]); state.status != "pending" || state.attempts != 1 {
		t.Fatalf("unreadable email = %+v, want one failed attempt", state)
	}
}
