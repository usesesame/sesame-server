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
		"details":  "This message asked for my bank login on a fake page.",
		"headers":  "Received: from mail.example.invalid\nDKIM-Signature: v=1; a=rsa-sha256; d=example.invalid; b=" + strings.Repeat("A", 120),
		"bonaFide": true,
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
	for kind, priority := range map[string]string{"phishing": "high", "child_abuse": "urgent", "danger": "urgent", "spam": "normal"} {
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
		"bad email":         func(b map[string]any) { b["email"] = "not-an-address" },
		"empty email":       func(b map[string]any) { b["email"] = "" },
		"bad child email":   func(b map[string]any) { b["kind"] = "child_abuse"; b["email"] = "not-an-address" },
		"bad danger email":  func(b map[string]any) { b["kind"] = "danger"; b["email"] = "not-an-address" },
		"danger no address": func(b map[string]any) { b["kind"] = "danger"; b["reportedAddress"] = "" },
		"long name":         func(b map[string]any) { b["name"] = strings.Repeat("n", 121) },
		"newline in name":   func(b map[string]any) { b["name"] = "Alex\nReported address: fake@example.invalid" },
		"nul in name":       func(b map[string]any) { b["name"] = "Alex\x00Smith" },
		"nul in details":    func(b map[string]any) { b["details"] = "Bad phishing\x00message from account." },
		"nul in headers":    func(b map[string]any) { b["headers"] = "Received: mail\x00.example.invalid" },
		"missing bona fide": func(b map[string]any) { delete(b, "bonaFide") },
		"false bona fide":   func(b map[string]any) { b["bonaFide"] = false },
		"child no bonafide": func(b map[string]any) { b["kind"] = "child_abuse"; b["email"] = ""; b["bonaFide"] = false },
		"bad reported":      func(b map[string]any) { b["reportedAddress"] = "nobody" },
		"unknown kind":      func(b map[string]any) { b["kind"] = "rudeness" },
		"short details":     func(b map[string]any) { b["details"] = "bad" },
		"long details":      func(b map[string]any) { b["details"] = strings.Repeat("x", 4001) },
		"long headers":      func(b map[string]any) { b["headers"] = strings.Repeat("h", 3501) },
		"no proof":          func(b map[string]any) { delete(b, "work") },
		"register proof":    func(b map[string]any) { b["work"] = solvedWork(t, client, "register") },
		"unknown field":     func(b map[string]any) { b["attachment"] = "x" },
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

func TestAbuseReportStoresOptionalNameAndAllowsAnonymousChildAbuseReports(t *testing.T) {
	env, emails := newWorkEnv(t, 8, 8)
	client := newPreHijackClient(t, env)

	namedEmail := env.uniqueEmail("named-reporter")
	env.forgetTicketsByEmail(t, namedEmail)
	named := abuseReport(namedEmail, solvedWork(t, client, "abuse-report"))
	named["name"] = "Alex\tRivera"
	if response := client.request(http.MethodPost, "/v1/abuse/reports", named); response.Code != http.StatusBadRequest {
		t.Fatalf("tab in name = %d %s", response.Code, response.Body.String())
	}
	named["name"] = "Alex\x1bRivera"
	if response := client.request(http.MethodPost, "/v1/abuse/reports", named); response.Code != http.StatusBadRequest {
		t.Fatalf("escape in name = %d %s", response.Code, response.Body.String())
	}
	named["name"] = "  Alex Rivera  "
	if response := client.request(http.MethodPost, "/v1/abuse/reports", named); response.Code != http.StatusAccepted {
		t.Fatalf("named report = %d %s", response.Code, response.Body.String())
	}
	tickets := env.abuseTickets(t, namedEmail)
	if len(tickets) != 1 || !strings.Contains(tickets[0].message, "Reporter name: Alex Rivera\n") || !strings.Contains(tickets[0].message, "Good-faith confirmation: confirmed") {
		t.Fatalf("named ticket = %+v", tickets)
	}

	anon := abuseReport("", solvedWork(t, client, "abuse-report"))
	anon["kind"] = "child_abuse"
	delete(anon, "email")
	before := len(emails.kinds())
	response := client.request(http.MethodPost, "/v1/abuse/reports", anon)
	if response.Code != http.StatusAccepted {
		t.Fatalf("anonymous child abuse report = %d %s", response.Code, response.Body.String())
	}
	var payload struct {
		Reference string `json:"reference"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || payload.Reference == "" {
		t.Fatalf("anonymous reply = %s", response.Body.String())
	}
	t.Cleanup(func() {
		_, _ = env.db.ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE id = $1`, payload.Reference)
	})
	var category, priority, storedEmail, storedMessage string
	if err := env.db.QueryRowContext(context.Background(), `SELECT category, priority, email, message FROM sesame_support_requests WHERE id = $1`, payload.Reference).Scan(&category, &priority, &storedEmail, &storedMessage); err != nil {
		t.Fatal(err)
	}
	if category != "abuse" || priority != "urgent" || storedEmail != "" || !strings.Contains(storedMessage, "Good-faith confirmation: confirmed") {
		t.Fatalf("stored anonymous ticket = %q %q %q %q", category, priority, storedEmail, storedMessage)
	}
	after := emails.kinds()[before:]
	if len(after) != 1 || after[0] != "support-staff-notify staff@example.invalid" {
		t.Fatalf("anonymous child abuse emails = %v, want only urgent staff notify", after)
	}
	emails.mu.Lock()
	notice := emails.sent[len(emails.sent)-1]
	emails.mu.Unlock()
	if !strings.HasPrefix(notice.Subject, "Urgent") {
		t.Fatalf("anonymous child abuse staff subject = %q", notice.Subject)
	}

	for _, kind := range []string{"spam", "phishing", "malware", "harassment", "other"} {
		body := abuseReport("", solvedWork(t, client, "abuse-report"))
		body["kind"] = kind
		if res := client.request(http.MethodPost, "/v1/abuse/reports", body); res.Code != http.StatusBadRequest {
			t.Fatalf("%s without email = %d %s", kind, res.Code, res.Body.String())
		}
	}
}

func TestAnonymousChildAbuseReportsAreRateLimitedPerClient(t *testing.T) {
	env, _ := newWorkEnv(t, WorkProofOff, WorkProofOff)
	address := env.nextAddress()
	limited := false
	for i := 0; i < 7; i++ {
		body := abuseReport("", nil)
		body["kind"] = "child_abuse"
		response := env.abuseReportFrom(address, body)
		if response.Code == http.StatusTooManyRequests {
			limited = i == 5
			break
		}
		if response.Code != http.StatusAccepted {
			t.Fatalf("anonymous report %d = %d %s", i, response.Code, response.Body.String())
		}
		var payload struct {
			Reference string `json:"reference"`
		}
		_ = json.Unmarshal(response.Body.Bytes(), &payload)
		if payload.Reference != "" {
			ref := payload.Reference
			t.Cleanup(func() {
				_, _ = env.db.ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE id = $1`, ref)
			})
		}
	}
	if !limited {
		t.Fatal("one client could file more than 5 anonymous child abuse reports an hour")
	}
}

func TestInvalidBonaFideDoesNotSpendWorkProof(t *testing.T) {
	env, _ := newWorkEnv(t, 8, 8)
	client := newPreHijackClient(t, env)
	email := env.uniqueEmail("bonafide-proof")
	env.forgetTicketsByEmail(t, email)
	proof := solvedWork(t, client, "abuse-report")
	bad := abuseReport(email, proof)
	bad["bonaFide"] = false
	if response := client.request(http.MethodPost, "/v1/abuse/reports", bad); response.Code != http.StatusBadRequest {
		t.Fatalf("without bonaFide = %d %s", response.Code, response.Body.String())
	}
	good := abuseReport(email, proof)
	if response := client.request(http.MethodPost, "/v1/abuse/reports", good); response.Code != http.StatusAccepted {
		t.Fatalf("proof should still be unspent after input refusal: %d %s", response.Code, response.Body.String())
	}
}

func TestADangerReportWithoutAnEmailIsStoredAsUrgent(t *testing.T) {
	env, emails := newWorkEnv(t, 8, 8)
	client := newPreHijackClient(t, env)
	body := abuseReport("", solvedWork(t, client, "abuse-report"))
	body["kind"] = "danger"
	delete(body, "email")
	response := client.request(http.MethodPost, "/v1/abuse/reports", body)
	if response.Code != http.StatusAccepted {
		t.Fatalf("danger report = %d %s", response.Code, response.Body.String())
	}
	var payload struct {
		Reference string `json:"reference"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || payload.Reference == "" {
		t.Fatalf("reply = %s", response.Body.String())
	}
	t.Cleanup(func() {
		_, _ = env.db.ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE id = $1`, payload.Reference)
	})
	var priority, subject string
	if err := env.db.QueryRowContext(context.Background(), `SELECT priority, subject FROM sesame_support_requests WHERE id = $1 AND category = 'abuse' AND status = 'open'`, payload.Reference).Scan(&priority, &subject); err != nil {
		t.Fatal(err)
	}
	if priority != "urgent" || subject != "Abuse report: Someone is in danger" {
		t.Fatalf("stored as %q with subject %q", priority, subject)
	}
	if sent := emails.kinds(); len(sent) != 1 || sent[0] != "support-staff-notify staff@example.invalid" {
		t.Fatalf("emails = %v, want only the staff notice", sent)
	}
	emails.mu.Lock()
	notice := emails.sent[0]
	emails.mu.Unlock()
	if !strings.HasPrefix(notice.Subject, "Urgent") || strings.Contains(notice.Subject+notice.Body, "mail.example.invalid") {
		t.Fatalf("staff notice = %+v", notice)
	}
}
