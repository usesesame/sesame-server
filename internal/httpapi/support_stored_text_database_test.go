package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
)

func supportRequestFor(accountID, subject string) accounts.SupportRequest {
	return accounts.SupportRequest{AccountID: accountID, Email: supportTestOwnerEmail, Subject: subject, Message: "Fictional question"}
}

func TestStaffRepliesAndNotesAreEncryptedAndSubjectsStaySearchable(t *testing.T) {
	env := newSupportTestEnv(t)
	owner := env.seedAccount(t, "acct-stored-support", supportTestOwnerEmail)
	support := env.seedAdmin(t, "admin-stored-support", "stored-support@example.invalid", adminstore.RoleSupport)
	t.Cleanup(func() {
		if _, err := env.db.ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE account_id = 'acct-stored-support'`); err != nil {
			t.Error(err)
		}
	})
	id, err := env.accountStore.CreateSupportRequest(context.Background(), supportRequestFor("acct-stored-support", "Fictional walnut 100% subject"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := env.accountStore.CreateSupportRequest(context.Background(), supportRequestFor("acct-stored-support", "Fictional other subject"))
	if err != nil {
		t.Fatal(err)
	}

	longestReply, longestNote := strings.Repeat("🌰", 2000), strings.Repeat("🌰", 1000)
	for path, body := range map[string]map[string]any{
		"/reply": {"body": longestReply},
		"/notes": {"body": longestNote},
	} {
		if response := env.adminRequest(t, support, http.MethodPost, "/v1/admin/support/"+id+path, body); response.Code >= 300 {
			t.Fatalf("%s = %d %s", path, response.Code, response.Body.String())
		}
	}
	var stored string
	if err := env.db.QueryRowContext(context.Background(), `
		SELECT concat_ws(' ',
			(SELECT string_agg(ticket::text, ' ') FROM sesame_support_requests ticket),
			(SELECT string_agg(message::text, ' ') FROM sesame_support_messages message),
			(SELECT string_agg(note::text, ' ') FROM sesame_support_notes note))`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "🌰") || strings.Contains(stored, "walnut") {
		t.Fatal("the database holds readable support text")
	}
	detail := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support/"+id, nil).Body.String()
	if !strings.Contains(detail, "Fictional walnut 100% subject") || !strings.Contains(detail, `"`+longestReply+`"`) || !strings.Contains(detail, `"`+longestNote+`"`) {
		t.Fatalf("staff do not see the ticket: %.400s", detail)
	}
	if seen := env.request(http.MethodGet, "/v1/account/support/"+id, nil, supportSession(owner)).Body.String(); !strings.Contains(seen, `"`+longestReply+`"`) {
		t.Fatalf("the person does not see the staff reply: %.400s", seen)
	}
	for query, want := range map[string]bool{"WALNUT": true, "100%25": true, "missing": false} {
		found := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support?query="+query, nil).Body.String()
		if strings.Contains(found, id) != want || strings.Contains(found, other) {
			t.Fatalf("search for %s = %s", query, found)
		}
	}
}

func TestOneUnreadableSubjectDoesNotHideTheOtherTickets(t *testing.T) {
	env := newSupportTestEnv(t)
	env.seedAccount(t, "acct-stored-damaged", supportTestOwnerEmail)
	support := env.seedAdmin(t, "admin-stored-damaged", "stored-damaged@example.invalid", adminstore.RoleSupport)
	var ids []string
	for _, subject := range []string{"Fictional walnut damaged", "Fictional walnut whole", "Fictional walnut older"} {
		id, err := env.accountStore.CreateSupportRequest(context.Background(), supportRequestFor("acct-stored-damaged", subject))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	damaged, whole, older := ids[0], ids[1], ids[2]
	t.Cleanup(func() {
		if _, err := env.db.ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE account_id = 'acct-stored-damaged'`); err != nil {
			t.Error(err)
		}
	})
	for query, id := range map[string]string{
		`UPDATE sesame_support_requests SET subject = 'sealed-v1:damaged' WHERE id = $1`:                                                                 damaged,
		`UPDATE sesame_support_requests SET subject = 'sealed-v1: walnut typed by a person', message = 'Question', text_encrypted = FALSE WHERE id = $1`: older,
	} {
		if _, err := env.db.ExecContext(context.Background(), query, id); err != nil {
			t.Fatal(err)
		}
	}
	found := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support?query=walnut", nil)
	if body := found.Body.String(); found.Code != http.StatusOK || !strings.Contains(body, whole) || !strings.Contains(body, older) || strings.Contains(body, damaged) {
		t.Fatalf("search = %d %s", found.Code, body)
	}
	list := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support", nil)
	if body := list.Body.String(); list.Code != http.StatusOK || !strings.Contains(body, damaged) || !strings.Contains(body, "This subject cannot be read") || !strings.Contains(body, "sealed-v1: walnut typed by a person") || strings.Contains(body, "sealed-v1:damaged") {
		t.Fatalf("list = %d %s", list.Code, body)
	}
	if detail := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support/"+damaged, nil); detail.Code != http.StatusServiceUnavailable {
		t.Fatalf("the unreadable ticket = %d %s", detail.Code, detail.Body.String())
	}
}
