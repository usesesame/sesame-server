package notifications

import (
	"context"
	"testing"
	"time"

	"usesesame.app/backend/internal/httpapi"
)

func TestTheOutboxAcceptsEverySecurityEmailTheAPISends(t *testing.T) {
	outbox, _, db := testOutbox(t)
	sender := NewOutboxEmailSender(outbox)
	accountID := seedNoticeAccount(t, db, "kinds", "", "security-kinds@example.invalid", true)
	for _, kind := range httpapi.SecurityEmailKinds {
		if err := sender.SendAccountEmail(context.Background(), httpapi.AccountEmail{
			Kind: kind, AccountID: accountID, To: "security-kinds@example.invalid", Subject: "Fictional notice", Body: "Fictional notice body.",
			ExpiresAt: time.Now().UTC().Add(time.Hour),
		}); err != nil {
			t.Errorf("queue %s: %v", kind, err)
		}
	}
	var queued int
	if err := db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_email_outbox WHERE to_email = 'security-kinds@example.invalid'`).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued != len(httpapi.SecurityEmailKinds) {
		t.Fatalf("queued %d security emails, want %d", queued, len(httpapi.SecurityEmailKinds))
	}
}
