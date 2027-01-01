package notifications

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/httpapi"
	"usesesame.app/backend/internal/testdb"
)

func TestRegistrationForATakenAddressLeavesNoOutboxRow(t *testing.T) {
	ctx := context.Background()
	store := testdb.Open(t, accounts.Open)
	db := store.DB()
	lockDatabaseTest(t, db)
	email := fmt.Sprintf("outbox-taken-%d@example.invalid", time.Now().UnixNano())
	cleanup := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_email_outbox WHERE to_email = $1`, email)
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE email = $1`, email)
		for _, address := range []string{"10.251.3.1", "10.251.3.2"} {
			_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_rate_limits WHERE key LIKE $1`, "%:client:"+admin.HashIP("rate-limit-client\x00"+address, "")[:32])
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	const origin = "https://account.example.invalid"
	handler := httpapi.New(httpapi.Config{
		Accounts: store, AllowedOrigin: origin, WebBaseURL: origin, RegistrationMode: "public", RegisterWorkBits: httpapi.WorkProofOff,
		EmailSender:     NewOutboxEmailSender(NewPostgresOutbox(db, testActionURLSealer(t), nil)),
		SessionDuration: time.Hour, RecentAuthDuration: 10 * time.Minute,
	})
	register := func(octet int) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"email":%q,"password":"fictional-outbox-password","termsAccepted":true,"termsVersion":"2026-12-30","privacyAcknowledged":true,"privacyVersion":"2026-12-30"}`, email)
		request := httptest.NewRequest(http.MethodPost, "/v1/auth/register", strings.NewReader(body))
		request.RemoteAddr = fmt.Sprintf("10.251.3.%d:40000", octet)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Origin", origin)
		request.Header.Set("X-Sesame-CSRF", "fictional-outbox-csrf")
		request.AddCookie(&http.Cookie{Name: "sesame_csrf", Value: "fictional-outbox-csrf"})
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	rows := func() int {
		var count int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_email_outbox WHERE to_email = $1`, email).Scan(&count); err != nil {
			t.Fatalf("count outbox rows: %v", err)
		}
		return count
	}

	if fresh := register(1); fresh.Code != http.StatusAccepted || fresh.Body.Len() != 0 {
		t.Fatalf("fresh registration = %d %q", fresh.Code, fresh.Body.String())
	}
	if got := rows(); got != 1 {
		t.Fatalf("outbox rows after a new registration = %d, want 1", got)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM sesame_email_outbox WHERE to_email = $1`, email); err != nil {
		t.Fatalf("clear outbox: %v", err)
	}
	if taken := register(2); taken.Code != http.StatusAccepted || taken.Body.Len() != 0 {
		t.Fatalf("taken registration = %d %q", taken.Code, taken.Body.String())
	}
	if got := rows(); got != 0 {
		t.Fatalf("outbox rows after a registration for a taken address = %d, want 0", got)
	}
}
