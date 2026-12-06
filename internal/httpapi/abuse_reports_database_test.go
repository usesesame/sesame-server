package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func abuseReport(email string, work any) map[string]any {
	body := map[string]any{
		"email": email, "reportedAddress": "sender@mail.example.invalid", "kind": "phishing",
		"details": "This message asked for my bank login on a fake page.",
		"headers": "Received: from mail.example.invalid\nDKIM-Signature: v=1; a=rsa-sha256; d=example.invalid; b=" + strings.Repeat("A", 120),
	}
	if work != nil {
		body["work"] = work
	}
	return body
}

type abuseTicket struct {
	category, priority, subject, message, email string
}

func (e *preHijackEnv) abuseTickets(t *testing.T, email string) []abuseTicket {
	t.Helper()
	rows, err := e.db.QueryContext(context.Background(), `SELECT category, priority, subject, message, email FROM sesame_support_requests WHERE email = $1`, email)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []abuseTicket
	for rows.Next() {
		var ticket abuseTicket
		if err := rows.Scan(&ticket.category, &ticket.priority, &ticket.subject, &ticket.message, &ticket.email); err != nil {
			t.Fatal(err)
		}
		out = append(out, ticket)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func (e *preHijackEnv) forgetTicketsByEmail(t *testing.T, email string) {
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE email = $1`, email)
	})
}

func TestAbuseReportFilesOneTicketWithThePriorityForItsKind(t *testing.T) {
	env, emails := newWorkEnv(t, 8, 8)
	client := newPreHijackClient(t, env)
	for kind, priority := range map[string]string{"phishing": "high", "child_abuse": "urgent", "spam": "normal"} {
		email := env.uniqueEmail("reporter-" + kind)
		env.forgetTicketsByEmail(t, email)
		body := abuseReport(email, solvedWork(t, client, "abuse-report"))
		body["kind"] = kind
		response := client.request(http.MethodPost, "/v1/abuse/reports", body)
		if response.Code != http.StatusAccepted {
			t.Fatalf("%s status=%d body=%s", kind, response.Code, response.Body.String())
		}
		var reply map[string]any
		_ = json.Unmarshal(response.Body.Bytes(), &reply)
		if len(reply) != 1 || reply["reference"] == "" {
			t.Fatalf("reply should hold only a reference: %v", reply)
		}
		tickets := env.abuseTickets(t, email)
		if len(tickets) != 1 || tickets[0].category != "abuse" || tickets[0].priority != priority {
			t.Fatalf("%s tickets=%+v", kind, tickets)
		}
		if !strings.Contains(tickets[0].message, "Reported address: sender@mail.example.invalid") || !strings.Contains(tickets[0].message, "DKIM-Signature") {
			t.Fatalf("message lost the report fields: %q", tickets[0].message)
		}
		sent := emails.kinds()
		if !slices.Contains(sent, "support-receipt "+email) || !slices.Contains(sent, "support-staff-notify staff@example.invalid") {
			t.Fatalf("emails=%v", sent)
		}
		emails.mu.Lock()
		notice := emails.sent[len(emails.sent)-1]
		emails.mu.Unlock()
		if urgent := strings.HasPrefix(notice.Subject, "Urgent"); urgent != (priority == "urgent") {
			t.Fatalf("%s staff notice subject %q", kind, notice.Subject)
		}
	}
}

func TestAbuseReportRefusesBadInputWithoutFilingATicket(t *testing.T) {
	env, _ := newWorkEnv(t, 8, 8)
	client := newPreHijackClient(t, env)
	cases := map[string]func(map[string]any){
		"bad email":      func(b map[string]any) { b["email"] = "not-an-address" },
		"bad reported":   func(b map[string]any) { b["reportedAddress"] = "nobody" },
		"unknown kind":   func(b map[string]any) { b["kind"] = "rudeness" },
		"short details":  func(b map[string]any) { b["details"] = "bad" },
		"long details":   func(b map[string]any) { b["details"] = strings.Repeat("x", 4001) },
		"long headers":   func(b map[string]any) { b["headers"] = strings.Repeat("h", 3501) },
		"no proof":       func(b map[string]any) { delete(b, "work") },
		"register proof": func(b map[string]any) { b["work"] = solvedWork(t, client, "register") },
		"unknown field":  func(b map[string]any) { b["attachment"] = "x" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			email := env.uniqueEmail("bad-report-" + strings.ReplaceAll(name, " ", "-"))
			env.forgetTicketsByEmail(t, email)
			body := abuseReport(email, solvedWork(t, client, "abuse-report"))
			change(body)
			if response := client.request(http.MethodPost, "/v1/abuse/reports", body); response.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if tickets := env.abuseTickets(t, email); len(tickets) != 0 {
				t.Fatalf("filed %d tickets", len(tickets))
			}
		})
	}
}

func (e *preHijackEnv) abuseReportFrom(address string, body map[string]any) *httptest.ResponseRecorder {
	encoded, _ := json.Marshal(body)
	request := httptest.NewRequest(http.MethodPost, "/v1/abuse/reports", strings.NewReader(string(encoded)))
	request.RemoteAddr = address
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", preHijackOrigin)
	request.Header.Set("X-Sesame-CSRF", "abuse-csrf")
	request.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "abuse-csrf"})
	response := httptest.NewRecorder()
	e.handler.ServeHTTP(response, request)
	return response
}

func (e *preHijackEnv) forgetReporterLimits(t *testing.T) {
	t.Cleanup(func() {
		if _, err := e.db.ExecContext(context.Background(), `DELETE FROM sesame_rate_limits WHERE key LIKE 'abuse-report%:subject:%'`); err != nil {
			t.Error(err)
		}
	})
}

func TestAbuseReportIsLimitedPerReporterAndClientWithoutLockingOutTheReporter(t *testing.T) {
	env, emails := newWorkEnv(t, 8, 8)
	client := newPreHijackClient(t, env)
	email := env.uniqueEmail("busy-reporter")
	env.forgetTicketsByEmail(t, email)
	env.forgetReporterLimits(t)
	first := env.nextAddress()
	limited := false
	for i := 0; i < 7; i++ {
		response := env.abuseReportFrom(first, abuseReport(email, solvedWork(t, client, "abuse-report")))
		if response.Code == http.StatusTooManyRequests {
			limited = i == 5
			break
		}
		if response.Code != http.StatusAccepted {
			t.Fatalf("report %d = %d %s", i, response.Code, response.Body.String())
		}
	}
	if !limited {
		t.Fatal("one client could file more than 5 reports a day for one reporter")
	}
	second := env.nextAddress()
	if response := env.abuseReportFrom(second, abuseReport(email, solvedWork(t, client, "abuse-report"))); response.Code != http.StatusAccepted {
		t.Fatalf("another client could not report for the same email: %d %s", response.Code, response.Body.String())
	}
	if tickets := env.abuseTickets(t, email); len(tickets) != 6 {
		t.Fatalf("tickets = %d", len(tickets))
	}
	receipts := 0
	for _, sent := range emails.kinds() {
		if sent == "support-receipt "+email {
			receipts++
		}
	}
	if receipts != 5 {
		t.Fatalf("receipts to one address = %d, want 5", receipts)
	}
}

func TestSupportFormCannotFileAbuseTickets(t *testing.T) {
	env, _ := newWorkEnv(t, 8, 8)
	client := newPreHijackClient(t, env)
	email := env.uniqueEmail("support-abuse")
	env.forgetTicketsByEmail(t, email)
	response := client.request(http.MethodPost, "/v1/support/requests", map[string]any{
		"email": email, "subject": "Report", "message": "Someone sent me phishing.", "category": "abuse",
	})
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "invalid_ticket_category") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestAbuseReportIsLimitedPerClient(t *testing.T) {
	env, _ := newWorkEnv(t, WorkProofOff, WorkProofOff)
	address := env.nextAddress()
	limited := false
	for i := 0; i < 7; i++ {
		email := env.uniqueEmail("client-reporter")
		env.forgetTicketsByEmail(t, email)
		response := env.abuseReportFrom(address, abuseReport(email, nil))
		if response.Code == http.StatusTooManyRequests {
			limited = i == 5
			break
		}
		if response.Code != http.StatusAccepted {
			t.Fatalf("report %d = %d %s", i, response.Code, response.Body.String())
		}
	}
	if !limited {
		t.Fatal("one client could file more than 5 reports an hour")
	}
}

func TestAbuseReportCountsCharactersNotBytes(t *testing.T) {
	env, _ := newWorkEnv(t, 8, 8)
	client := newPreHijackClient(t, env)
	email := env.uniqueEmail("long-lithuanian-report")
	env.forgetTicketsByEmail(t, email)
	body := abuseReport(email, solvedWork(t, client, "abuse-report"))
	body["details"] = strings.Repeat("ž", 4000)
	body["headers"] = strings.Repeat("ą", 3500)
	if response := client.request(http.MethodPost, "/v1/abuse/reports", body); response.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if tickets := env.abuseTickets(t, email); len(tickets) != 1 {
		t.Fatalf("tickets=%d", len(tickets))
	}
}
