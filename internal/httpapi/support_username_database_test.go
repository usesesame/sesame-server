package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
)

func (e *supportTestEnv) seedUsernameAccount(t *testing.T, id, username string) string {
	t.Helper()
	ctx := context.Background()
	if _, err := e.db.ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1 OR username = $2`, id, username); err != nil {
		t.Fatalf("clear account %s: %v", id, err)
	}
	if _, err := e.db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, username, password_hash) VALUES ($1, $2, 'fictional-test-hash')`, id, username); err != nil {
		t.Fatalf("seed username account %s: %v", id, err)
	}
	t.Cleanup(func() {
		if _, err := e.db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, id); err != nil {
			t.Error(err)
		}
	})
	token := id + "-session-token"
	if err := e.accountStore.CreateSession(ctx, id, sessionGeneration(t, e.accountStore, id), accounts.HashSessionToken(token), time.Now().UTC().Add(time.Hour), "Browser"); err != nil {
		t.Fatalf("create session for %s: %v", id, err)
	}
	return token
}

func (e *supportTestEnv) ticketOf(t *testing.T, accountID string) (string, string) {
	t.Helper()
	var id, email string
	if err := e.db.QueryRowContext(context.Background(), `SELECT id, email FROM sesame_support_requests WHERE account_id = $1`, accountID).Scan(&id, &email); err != nil {
		t.Fatalf("read ticket of %s: %v", accountID, err)
	}
	return id, email
}

func TestAnAccountWithoutEmailOpensATicketAndGetsNoReceipt(t *testing.T) {
	sender := &recordingEmailSender{}
	env := newSupportTestEnv(t, func(config *Config) {
		config.EmailSender = sender
		config.SupportNotifyEmail = "staff@example.invalid"
	})
	token := env.seedUsernameAccount(t, "account-support-username", "support-username")
	for _, typed := range []string{"", "someone-else@example.invalid"} {
		sender.sent = nil
		if _, err := env.db.ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE account_id = 'account-support-username'`); err != nil {
			t.Fatal(err)
		}
		response := env.request(http.MethodPost, "/v1/support/requests", map[string]any{
			"email":   typed,
			"subject": "Cannot open the vault",
			"message": "The vault list stays empty after the update.",
		}, supportWebMutation(), supportSession(token))
		if response.Code != http.StatusAccepted {
			t.Fatalf("typed %q: intake status = %d: %s", typed, response.Code, response.Body.String())
		}
		if _, email := env.ticketOf(t, "account-support-username"); email != "" {
			t.Fatalf("typed %q: ticket email = %q, want none", typed, email)
		}
		if len(sender.sent) != 1 || sender.sent[0].Kind != "support-staff-notify" {
			t.Fatalf("typed %q: queued %+v, want only the staff notice", typed, sender.sent)
		}
	}
}

func TestAGuestStillNeedsAnEmailForSupport(t *testing.T) {
	env := newSupportTestEnv(t)
	response := env.request(http.MethodPost, "/v1/support/requests", map[string]any{
		"subject": "Cannot open the vault",
		"message": "The vault list stays empty after the update.",
	}, supportWebMutation())
	if response.Code != http.StatusBadRequest {
		t.Fatalf("guest intake without email = %d: %s", response.Code, response.Body.String())
	}
}

func TestAnAccountWithEmailKeepsItsOwnAddressOnTheTicket(t *testing.T) {
	env := newSupportTestEnv(t)
	token := env.seedAccount(t, "account-support-email", "owner-support@example.invalid")
	response := env.request(http.MethodPost, "/v1/support/requests", map[string]any{
		"email":   "someone-else@example.invalid",
		"subject": "Cannot open the vault",
		"message": "The vault list stays empty after the update.",
	}, supportWebMutation(), supportSession(token))
	if response.Code != http.StatusAccepted {
		t.Fatalf("intake status = %d: %s", response.Code, response.Body.String())
	}
	if _, email := env.ticketOf(t, "account-support-email"); email != "owner-support@example.invalid" {
		t.Fatalf("ticket email = %q, want the account email", email)
	}
}

func TestAReplyToAnAccountWithoutEmailQueuesNoEmail(t *testing.T) {
	sender := &transactionalRecordingSender{}
	env := newSupportTestEnv(t, func(config *Config) { config.EmailSender = sender })
	support := env.seedAdmin(t, "admin-support-username", "support-username@example.invalid", adminstore.RoleSupport)
	env.seedUsernameAccount(t, "account-reply-username", "reply-username")
	env.seedTicket(t, "ticket-reply-username", "account-reply-username", "")
	response := env.adminRequest(t, support, http.MethodPost, "/v1/admin/support/ticket-reply-username/reply", map[string]any{"body": "We found the cause and fixed it in the next release."})
	if response.Code != http.StatusOK {
		t.Fatalf("reply status = %d: %s", response.Code, response.Body.String())
	}
	if len(sender.sent) != 0 {
		t.Fatalf("queued %+v, want no email", sender.sent)
	}
	var messages int
	if err := env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_support_messages WHERE ticket_id = 'ticket-reply-username' AND author_role <> 'user'`).Scan(&messages); err != nil {
		t.Fatal(err)
	}
	if messages != 1 {
		t.Fatalf("staff replies = %d, want 1", messages)
	}
}

func TestTheTicketDetailNamesTheAccountByUsername(t *testing.T) {
	env := newSupportTestEnv(t)
	support := env.seedAdmin(t, "admin-detail-username", "detail-username@example.invalid", adminstore.RoleSupport)
	env.seedUsernameAccount(t, "account-detail-username", "detail-name")
	env.seedTicket(t, "ticket-detail-username", "account-detail-username", "")
	env.seedTicket(t, "ticket-detail-guest", "", "guest-detail@example.invalid")
	for ticket, want := range map[string]string{"ticket-detail-username": "detail-name", "ticket-detail-guest": ""} {
		response := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support/"+ticket, nil)
		if response.Code != http.StatusOK {
			t.Fatalf("%s status = %d: %s", ticket, response.Code, response.Body.String())
		}
		var body struct {
			Ticket struct {
				ID              string  `json:"id"`
				AccountUsername *string `json:"accountUsername"`
			} `json:"ticket"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		detail := body.Ticket
		if detail.ID != ticket {
			t.Fatalf("ticket id = %q, want %q", detail.ID, ticket)
		}
		got := ""
		if detail.AccountUsername != nil {
			got = *detail.AccountUsername
		}
		if got != want || (want == "" && detail.AccountUsername != nil) {
			t.Fatalf("%s accountUsername = %v, want %q", ticket, detail.AccountUsername, want)
		}
	}
}

func TestTheTicketListNamesAndFindsTheAccountByUsername(t *testing.T) {
	env := newSupportTestEnv(t)
	support := env.seedAdmin(t, "admin-list-username", "list-username@example.invalid", adminstore.RoleSupport)
	env.seedUsernameAccount(t, "account-list-username", "listed-name")
	env.seedTicket(t, "ticket-list-username", "account-list-username", "")
	env.seedTicket(t, "ticket-list-guest", "", "guest-list@example.invalid")
	response := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support?query=listed-name", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body.String())
	}
	var body struct {
		Tickets []struct {
			ID              string `json:"id"`
			AccountUsername string `json:"accountUsername"`
		} `json:"tickets"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Tickets) != 1 || body.Tickets[0].ID != "ticket-list-username" || body.Tickets[0].AccountUsername != "listed-name" {
		t.Fatalf("tickets = %+v, want only ticket-list-username named listed-name", body.Tickets)
	}
}

func TestAccountsWithoutEmailDoNotShareOneReceiptBudget(t *testing.T) {
	sender := &recordingEmailSender{}
	env := newSupportTestEnv(t, func(config *Config) { config.EmailSender = sender })
	for index := range 6 {
		id := fmt.Sprintf("account-support-budget-%d", index)
		token := env.seedUsernameAccount(t, id, fmt.Sprintf("support-budget-%d", index))
		response := env.request(http.MethodPost, "/v1/support/requests", map[string]any{
			"subject": "Cannot open the vault",
			"message": "The vault list stays empty after the update.",
		}, supportWebMutation(), supportSession(token))
		if response.Code != http.StatusAccepted {
			t.Fatalf("account %d: intake status = %d: %s", index, response.Code, response.Body.String())
		}
		if _, email := env.ticketOf(t, id); email != "" {
			t.Fatalf("account %d: ticket email = %q, want none", index, email)
		}
	}
	if len(sender.sent) != 0 {
		t.Fatalf("queued %+v, want no receipt", sender.sent)
	}
}
