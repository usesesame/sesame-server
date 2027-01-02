package httpapi

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/testdb"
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
		found := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support?query="+query, nil)
		if body := found.Body.String(); found.Code != http.StatusOK || strings.Contains(body, id) != want || strings.Contains(body, other) {
			t.Fatalf("search for %s = %d %s", query, found.Code, body)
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
		`UPDATE sesame_support_requests SET subject = 'damaged text' WHERE id = $1`:                                                                 damaged,
		`UPDATE sesame_support_requests SET subject = 'Fictional walnut typed earlier', message = 'Question', text_encrypted = FALSE WHERE id = $1`: older,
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
	if body := list.Body.String(); list.Code != http.StatusOK || !strings.Contains(body, damaged) || !strings.Contains(body, "This text cannot be read") || !strings.Contains(body, "Fictional walnut typed earlier") || strings.Contains(body, "damaged text") {
		t.Fatalf("list = %d %s", list.Code, body)
	}
	own, err := env.accountStore.SupportTicketsForAccount(context.Background(), "acct-stored-damaged")
	if err != nil || len(own) != 3 || !slices.ContainsFunc(own, func(ticket accounts.SupportTicketSummary) bool {
		return ticket.ID == damaged && ticket.Subject == "This text cannot be read"
	}) {
		t.Fatalf("the person's list = %+v, %v", own, err)
	}
	if detail := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support/"+damaged, nil); detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), "This text cannot be read") || !strings.Contains(detail.Body.String(), "Fictional question") {
		t.Fatalf("the unreadable ticket = %d %s", detail.Code, detail.Body.String())
	}
}

func TestAnUnconfirmedKeyKeepsSupportTextReadable(t *testing.T) {
	env := newSupportTestEnv(t)
	ctx := context.Background()
	env.seedAccount(t, "acct-unconfirmed", supportTestOwnerEmail)
	t.Cleanup(func() {
		if _, err := env.db.ExecContext(ctx, `DELETE FROM sesame_support_requests WHERE account_id = 'acct-unconfirmed'`); err != nil {
			t.Error(err)
		}
	})
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	write := func(staff *adminstore.Store, subject string) string {
		t.Helper()
		env.accountStore.UseTextSealer(staff.TextSealer())
		log.Reset()
		id, err := env.accountStore.CreateSupportRequest(ctx, supportRequestFor("acct-unconfirmed", subject))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.accountStore.SealStoredText(ctx); err != nil {
			t.Fatal(err)
		}
		return id
	}
	readable := func(id string) bool {
		t.Helper()
		var plain bool
		if err := env.db.QueryRowContext(ctx, `
			SELECT NOT ticket.text_encrypted AND ticket.subject LIKE 'Fictional%' AND bool_and(NOT message.text_encrypted AND message.body LIKE 'Fictional%')
			FROM sesame_support_requests ticket JOIN sesame_support_messages message ON message.ticket_id = ticket.id
			WHERE ticket.id = $1 GROUP BY ticket.id`, id).Scan(&plain); err != nil {
			t.Fatal(err)
		}
		return plain
	}
	warned := func() bool { return strings.Contains(log.String(), "keeps support messages readable") }

	if id := write(env.adminStore, "Fictional without an admin"); !readable(id) || !warned() {
		t.Fatalf("without an admin: readable %v, log %s", readable(id), log.String())
	}
	support := env.seedAdmin(t, "admin-unconfirmed", "unconfirmed@example.invalid", adminstore.RoleSupport)
	wrong, err := adminstore.Open(ctx, testdb.URL(t), bytes.Repeat([]byte{8}, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wrong.Close() })
	id := write(wrong, "Fictional with a wrong key")
	admin := adminstore.Account{ID: "admin-unconfirmed", Email: "unconfirmed@example.invalid", Role: adminstore.RoleSupport}
	if _, err := wrong.ReplyTicket(ctx, admin, id, "Fictional reply", nil, nil, ""); err != nil {
		t.Fatal(err)
	}
	if !readable(id) || !warned() {
		t.Fatalf("with a wrong key: readable %v, log %s", readable(id), log.String())
	}
	write(env.adminStore, "Fictional with the right key")
	if readable(id) || warned() {
		t.Fatalf("with the right key: readable %v, log %s", readable(id), log.String())
	}
	if detail := env.adminRequest(t, support, http.MethodGet, "/v1/admin/support/"+id, nil).Body.String(); !strings.Contains(detail, "Fictional with a wrong key") || !strings.Contains(detail, "Fictional reply") {
		t.Fatalf("staff see %s", detail)
	}
}

func TestStaffCannotReadEncryptedTextOutsideItsOwnPlace(t *testing.T) {
	env := newSupportTestEnv(t)
	ctx := context.Background()
	env.seedAccount(t, "acct-stored-places", supportTestOwnerEmail)
	env.seedAdmin(t, "admin-stored-places", "stored-places@example.invalid", adminstore.RoleSupport)
	admin := adminstore.Account{ID: "admin-stored-places", Email: "stored-places@example.invalid", Role: adminstore.RoleSupport}
	t.Cleanup(func() {
		if _, err := env.db.ExecContext(ctx, `DELETE FROM sesame_support_requests WHERE account_id = 'acct-stored-places'`); err != nil {
			t.Error(err)
		}
	})
	newTicket := func() string {
		t.Helper()
		id, err := env.accountStore.CreateSupportRequest(ctx, supportRequestFor("acct-stored-places", "Fictional places"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.adminStore.ReplyTicket(ctx, admin, id, "Fictional reply", nil, nil, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := env.adminStore.AddTicketNote(ctx, admin, id, "Fictional note", ""); err != nil {
			t.Fatal(err)
		}
		return id
	}
	replies, from, to, mixed, same, renamed := newTicket(), newTicket(), newTicket(), newTicket(), newTicket(), newTicket()
	for query, args := range map[string][]any{
		`UPDATE sesame_support_messages message SET body = other.body FROM sesame_support_messages other
			WHERE message.ticket_id = $1 AND other.ticket_id = $1 AND message.id <> other.id`: {replies},
		`UPDATE sesame_support_notes SET ticket_id = $2 WHERE ticket_id = $1`: {from, to},
		`WITH staff AS (SELECT id, body FROM sesame_support_messages WHERE ticket_id = $1 AND author_role <> 'user'),
			note AS (SELECT id, body FROM sesame_support_notes WHERE ticket_id = $1),
			swapped AS (UPDATE sesame_support_messages message SET body = note.body FROM note, staff WHERE message.id = staff.id)
			UPDATE sesame_support_notes target SET body = staff.body FROM staff, note WHERE target.id = note.id`: {mixed},
		`UPDATE sesame_support_notes SET id = id || '-moved' WHERE ticket_id = $1`: {renamed},
		`UPDATE sesame_support_notes note SET id = message.id, body = message.body FROM sesame_support_messages message
			WHERE note.ticket_id = $1 AND message.ticket_id = $1 AND message.author_role <> 'user'`: {same},
	} {
		if _, err := env.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	seen := func(id string) string {
		t.Helper()
		ticket, err := env.adminStore.Ticket(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		var texts []string
		for _, message := range ticket.Messages {
			texts = append(texts, message.Body)
		}
		for _, note := range ticket.Notes {
			texts = append(texts, "note: "+note.Body)
		}
		slices.Sort(texts)
		return strings.Join(texts, ", ")
	}
	const closed = "This text cannot be read"
	for name, test := range map[string]struct{ id, want string }{
		"two messages of one ticket swapped":          {replies, closed + ", " + closed + ", note: Fictional note"},
		"a note moved to another ticket":              {to, "Fictional question, Fictional reply, note: Fictional note, note: " + closed},
		"a message and a note swapped":                {mixed, "Fictional question, " + closed + ", note: " + closed},
		"a message copied to a note with the same id": {same, "Fictional question, Fictional reply, note: " + closed},
		"a note moved to another id in its ticket":    {renamed, "Fictional question, Fictional reply, note: " + closed},
	} {
		if got := seen(test.id); got != test.want {
			t.Errorf("%s: staff see %s, want %s", name, got, test.want)
		}
	}
}
