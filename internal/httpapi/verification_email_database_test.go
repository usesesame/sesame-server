package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/testdb"
)

const (
	fictionalSMTPError = "550 5.1.1 fictional-mailbox-gone.example.invalid said no"
	fictionalLinkToken = "fictional-outbox-token-7f3a9c"
	fictionalLink      = "https://account.example.invalid/verify-email#token=" + fictionalLinkToken
)

type bootstrapVerification struct {
	VerificationEmail *struct {
		State         string     `json:"state"`
		LastAttemptAt *time.Time `json:"lastAttemptAt"`
	} `json:"verificationEmail"`
}

func (e *preHijackEnv) replaceVerificationOutbox(t *testing.T, email, status string, attempts int) {
	t.Helper()
	ctx := context.Background()
	clear := func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM sesame_email_outbox WHERE to_email = $1`, email)
	}
	clear()
	t.Cleanup(clear)
	if status == "" {
		return
	}
	if _, err := e.db.ExecContext(ctx, `
		INSERT INTO sesame_email_outbox (kind, to_email, action_url, expires_at, subject, body, status, attempts, error_message, created_at, updated_at)
		VALUES ('verify-email', $1, $2, now() + interval '1 day', $3, $4, $5, $6, $7, now() + interval '1 second', now() + interval '1 second')`,
		email, fictionalLink, "Subject "+fictionalLinkToken, "Body "+fictionalLink, status, attempts, fictionalSMTPError); err != nil {
		t.Fatalf("seed outbox row: %v", err)
	}
}

func assertNoMailSecrets(t *testing.T, label, body string) {
	t.Helper()
	for _, secret := range []string{fictionalSMTPError, "fictional-mailbox-gone", fictionalLinkToken, fictionalLink, "#token=", "550 5.1.1"} {
		if strings.Contains(body, secret) {
			t.Fatalf("%s body holds %q: %s", label, secret, body)
		}
	}
}

func TestBootstrapReportsTheSessionAccountsVerificationMailState(t *testing.T) {
	env := newPreHijackEnv(t)
	client := newPreHijackClient(t, env)
	email := env.uniqueEmail("mail-state")
	env.registerAccount(t, client, email)

	for _, testCase := range []struct {
		name        string
		status      string
		attempts    int
		want        string
		wantAttempt bool
	}{
		{name: "none", want: "none"},
		{name: "waiting", status: "pending", want: "waiting"},
		{name: "sent", status: "delivered", attempts: 1, want: "sent", wantAttempt: true},
		{name: "delayed", status: "pending", attempts: 3, want: "delayed", wantAttempt: true},
		{name: "failed", status: "failed", attempts: 8, want: "failed", wantAttempt: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			env.replaceVerificationOutbox(t, email, testCase.status, testCase.attempts)
			response := client.request(http.MethodGet, "/v1/account/bootstrap", nil)
			if response.Code != http.StatusOK {
				t.Fatalf("bootstrap status = %d: %s", response.Code, response.Body.String())
			}
			assertNoMailSecrets(t, testCase.name, response.Body.String())
			var payload bootstrapVerification
			decodeBody(t, response, &payload)
			if payload.VerificationEmail == nil {
				t.Fatalf("bootstrap has no verificationEmail: %s", response.Body.String())
			}
			if payload.VerificationEmail.State != testCase.want {
				t.Fatalf("state = %q, want %q", payload.VerificationEmail.State, testCase.want)
			}
			if (payload.VerificationEmail.LastAttemptAt != nil) != testCase.wantAttempt {
				t.Fatalf("lastAttemptAt = %v, want present %v", payload.VerificationEmail.LastAttemptAt, testCase.wantAttempt)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(response.Body.Bytes(), &fields); err != nil {
				t.Fatal(err)
			}
			var mailFields map[string]json.RawMessage
			if err := json.Unmarshal(fields["verificationEmail"], &mailFields); err != nil {
				t.Fatal(err)
			}
			for key := range mailFields {
				if key != "state" && key != "lastAttemptAt" {
					t.Fatalf("verificationEmail has unexpected field %q", key)
				}
			}
		})
	}
}

func TestBootstrapDoesNotShowAnotherAccountsVerificationMail(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := newPreHijackClient(t, env)
	ownerEmail := env.uniqueEmail("mail-owner")
	env.registerAccount(t, owner, ownerEmail)
	other := newPreHijackClient(t, env)
	otherEmail := env.uniqueEmail("mail-other")
	env.registerAccount(t, other, otherEmail)
	env.replaceVerificationOutbox(t, otherEmail, "", 0)
	env.replaceVerificationOutbox(t, ownerEmail, "failed", 8)

	response := other.request(http.MethodGet, "/v1/account/bootstrap", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("bootstrap status = %d: %s", response.Code, response.Body.String())
	}
	assertNoMailSecrets(t, "other account", response.Body.String())
	if strings.Contains(response.Body.String(), ownerEmail) {
		t.Fatalf("other account bootstrap names the owner: %s", response.Body.String())
	}
	var payload bootstrapVerification
	decodeBody(t, response, &payload)
	if payload.VerificationEmail == nil || payload.VerificationEmail.State != "none" || payload.VerificationEmail.LastAttemptAt != nil {
		t.Fatalf("other account verificationEmail = %+v, want none", payload.VerificationEmail)
	}

	anonymous := newPreHijackClient(t, env).request(http.MethodGet, "/v1/account/bootstrap", nil)
	if anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous bootstrap status = %d, want 401: %s", anonymous.Code, anonymous.Body.String())
	}
	assertNoMailSecrets(t, "anonymous", anonymous.Body.String())
	if strings.Contains(anonymous.Body.String(), "verificationEmail") {
		t.Fatalf("anonymous bootstrap mentions verificationEmail: %s", anonymous.Body.String())
	}
}

func TestBootstrapOmitsVerificationMailOnceTheEmailIsVerified(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, email := env.verifiedOwner(t, "mail-verified")
	env.replaceVerificationOutbox(t, email, "failed", 8)
	response := client.request(http.MethodGet, "/v1/account/bootstrap", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("bootstrap status = %d: %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "verificationEmail") {
		t.Fatalf("verified account bootstrap reports verification mail: %s", response.Body.String())
	}
}

type failingEmailSender struct {
	sent []AccountEmail
}

func (s *failingEmailSender) SendAccountEmail(_ context.Context, message AccountEmail) error {
	s.sent = append(s.sent, message)
	return errors.New("fictional outbox outage for " + message.To)
}

func captureLogs(t *testing.T) *strings.Builder {
	t.Helper()
	logs := &strings.Builder{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return logs
}

func assertQueueFailureLogged(t *testing.T, logs *strings.Builder, want int, addresses ...string) {
	t.Helper()
	if got := strings.Count(logs.String(), "verification email could not be queued"); got != want {
		t.Fatalf("queue failure log lines = %d, want %d: %s", got, want, logs.String())
	}
	for _, address := range addresses {
		if strings.Contains(logs.String(), address) || strings.Contains(logs.String(), strings.Split(address, "@")[0]) {
			t.Fatalf("log names the address %s: %s", address, logs.String())
		}
	}
}

func TestRegistrationQueueFailureDoesNotDependOnAccountExistence(t *testing.T) {
	logs := captureLogs(t)
	responses := make([]*httptest.ResponseRecorder, 0, 4)
	addresses := make([]string, 0, 4)
	for _, testCase := range []struct {
		name       string
		mode       string
		inviteCode string
		emailTaken bool
		gap        bool
		wantSent   int
	}{
		{name: "unknown address", mode: "public", wantSent: 1},
		{name: "known address", mode: "public", emailTaken: true},
		{name: "registered address on the eligibility list", mode: "invite", gap: true},
		{name: "address with a used invitation", mode: "invite", inviteCode: "fictional-used-invite", gap: true},
	} {
		store := &enumerationStoreStub{emailTaken: testCase.emailTaken, registrationGap: testCase.gap}
		sender := &failingEmailSender{}
		handler := newEnumerationAPI(store, sender, testCase.mode)
		email := fmt.Sprintf("queue-outage-%d@example.invalid", len(responses))
		response := registerRequest(handler, "10.0.0.2:40000", registrationBody(email, testCase.inviteCode))
		if len(store.registrations) != 1 {
			t.Fatalf("%s registrations = %d, want 1", testCase.name, len(store.registrations))
		}
		if len(sender.sent) != testCase.wantSent {
			t.Fatalf("%s queue calls = %d, want %d", testCase.name, len(sender.sent), testCase.wantSent)
		}
		responses = append(responses, response)
		addresses = append(addresses, email)
	}
	for index := 1; index < len(responses); index++ {
		assertUniformResponse(t, "registration with a failing queue", responses[0], responses[index])
	}
	assertQueueFailureLogged(t, logs, 1, addresses...)
}

func TestRegistrationWithAFailingQueueCreatesTheAccountAndAnswersLikeATakenAddress(t *testing.T) {
	ctx := context.Background()
	logs := captureLogs(t)
	store := testdb.Open(t, accounts.Open)
	lockDatabaseTests(t, store.DB())
	email := fmt.Sprintf("queue-failure-%d@example.invalid", time.Now().UnixNano())
	client := "10.250.1.9:40000"
	clearEnumerationFixtures(t, store, "10.250.1.9", email)
	sender := &failingEmailSender{}
	handler := newEnumerationAPI(store, sender, "public")

	fresh := registerRequest(handler, client, registrationBody(email, ""))
	taken := registerRequest(handler, client, registrationBody(email, ""))
	assertUniformResponse(t, "registration with a failing queue", fresh, taken)

	var created int
	if err := store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_accounts WHERE email = $1`, email).Scan(&created); err != nil {
		t.Fatalf("count accounts: %v", err)
	}
	if created != 1 {
		t.Fatalf("accounts = %d, want the account created despite the queue failure", created)
	}
	if len(sender.sent) != 1 || sender.sent[0].Discard {
		t.Fatalf("queue calls = %+v, want one verification for the new account only", sender.sent)
	}
	assertQueueFailureLogged(t, logs, 1, email)
}
