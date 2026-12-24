package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
)

func (e *syncHostEnv) seedMailbox(accountID string) {
	e.t.Helper()
	if _, err := e.db.ExecContext(context.Background(), `
		INSERT INTO sesame_mail_mailboxes (id, account_id, oidc_sub, primary_address, quota_bytes, outbound_enabled, outbound_paused_reason, outbound_paused_at)
		VALUES ($1, $2, $3, $4, 1000000, FALSE, 'burst_rate_exceeded', NOW())
	`, "mb_"+accountID+"_fixture0000", accountID, "sub-"+accountID+"-fixture", accountID+"@mail.example.invalid"); err != nil {
		e.t.Fatalf("seed mailbox: %v", err)
	}
}

func (e *syncHostEnv) mailboxOutbound(accountID string) (bool, sql.NullString, sql.NullTime) {
	e.t.Helper()
	var enabled bool
	var reason sql.NullString
	var at sql.NullTime
	if err := e.db.QueryRowContext(context.Background(), `SELECT outbound_enabled, outbound_paused_reason, outbound_paused_at FROM sesame_mail_mailboxes WHERE account_id = $1`, accountID).Scan(&enabled, &reason, &at); err != nil {
		e.t.Fatal(err)
	}
	return enabled, reason, at
}

func TestAdminPausesAndResumesMailboxOutboundWithAudit(t *testing.T) {
	env := newSyncHostEnv(t)
	started := time.Now().UTC().Add(-time.Second)
	env.seedAccount("abuse-outbound", false)
	env.seedMailbox("abuse-outbound")
	support := env.seedAdmin("abuse-outbound-admin", adminstore.RoleSupport)
	path := "/v1/admin/users/abuse-outbound/mail-outbound"

	if recorder := env.adminCall(support, time.Now().UTC(), http.MethodDelete, path, nil); recorder.Code != http.StatusNoContent {
		t.Fatalf("resume = %d %s", recorder.Code, recorder.Body.String())
	}
	if enabled, reason, at := env.mailboxOutbound("abuse-outbound"); !enabled || reason.Valid || at.Valid {
		t.Fatalf("after resume enabled=%v reason=%v at=%v", enabled, reason, at)
	}
	if recorder := env.adminCall(support, time.Now().UTC(), http.MethodPost, path, map[string]any{"reason": "abuse"}); recorder.Code != http.StatusNoContent {
		t.Fatalf("pause = %d %s", recorder.Code, recorder.Body.String())
	}
	if enabled, reason, at := env.mailboxOutbound("abuse-outbound"); enabled || reason.String != "staff_abuse" || !at.Valid {
		t.Fatalf("after pause enabled=%v reason=%v at=%v", enabled, reason, at)
	}
	if recorder := env.adminCall(support, time.Now().UTC(), http.MethodDelete, path, nil); recorder.Code != http.StatusNoContent {
		t.Fatalf("resume after a staff pause = %d %s", recorder.Code, recorder.Body.String())
	}
	if enabled, reason, at := env.mailboxOutbound("abuse-outbound"); !enabled || reason.Valid || at.Valid {
		t.Fatalf("after the second resume enabled=%v reason=%v at=%v", enabled, reason, at)
	}
	var resumedAt sql.NullTime
	if err := env.db.QueryRowContext(context.Background(), `SELECT outbound_resumed_at FROM sesame_mail_mailboxes WHERE account_id = 'abuse-outbound'`).Scan(&resumedAt); err != nil || !resumedAt.Valid || resumedAt.Time.Before(started) {
		t.Fatalf("resume did not record when it happened: %v %v", resumedAt, err)
	}
	rows, err := env.db.QueryContext(context.Background(), `
		SELECT action, COALESCE(detail->>'previous_reason', '-'), COALESCE(detail->>'reason', '')
		FROM sesame_admin_audit_log
		WHERE created_at >= $1 AND action LIKE 'mail.outbound.%' AND target_id = 'abuse-outbound'
		ORDER BY id
	`, started)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var trail []string
	for rows.Next() {
		var action, previous, reason string
		if err := rows.Scan(&action, &previous, &reason); err != nil {
			t.Fatal(err)
		}
		trail = append(trail, action+" "+previous+" "+reason)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"mail.outbound.resume burst_rate_exceeded ", "mail.outbound.pause  abuse", "mail.outbound.resume staff_abuse "}
	if strings.Join(trail, "|") != strings.Join(want, "|") {
		t.Fatalf("audit trail %q, want %q", trail, want)
	}
}

func TestAdminOutboundPauseRefusesBadRequestsAndChangesNothing(t *testing.T) {
	env := newSyncHostEnv(t)
	started := time.Now().UTC().Add(-time.Second)
	env.seedAccount("abuse-refuse", false)
	env.seedMailbox("abuse-refuse")
	env.seedAccount("abuse-no-mailbox", false)
	support := env.seedAdmin("abuse-refuse-admin", adminstore.RoleSupport)
	viewer := env.seedAdmin("abuse-refuse-viewer", adminstore.RoleReadonly)
	path := "/v1/admin/users/abuse-refuse/mail-outbound"

	for _, body := range []map[string]any{{}, {"reason": ""}, {"reason": "Abuse"}, {"reason": "spam from person@example.invalid"}} {
		if recorder := env.adminCall(support, time.Now().UTC(), http.MethodPost, path, body); recorder.Code != http.StatusBadRequest || errorCode(t, recorder) != "invalid_pause_reason" {
			t.Fatalf("%v = %d %s", body, recorder.Code, recorder.Body.String())
		}
	}
	if recorder := env.adminCall(support, time.Now().UTC().Add(-time.Hour), http.MethodDelete, path, nil); recorder.Code == http.StatusNoContent {
		t.Fatal("resume without a fresh step-up was accepted")
	}
	if recorder := env.adminCall(viewer, time.Now().UTC(), http.MethodDelete, path, nil); recorder.Code == http.StatusNoContent {
		t.Fatal("a viewer resumed outbound mail")
	}
	if recorder := env.adminCall(support, time.Now().UTC(), http.MethodDelete, "/v1/admin/users/abuse-no-mailbox/mail-outbound", nil); recorder.Code != http.StatusNotFound {
		t.Fatalf("no mailbox = %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/users/abuse-no-mailbox/mail-outbound", map[string]any{"reason": "abuse"}); recorder.Code != http.StatusNotFound {
		t.Fatalf("pause with no mailbox = %d %s", recorder.Code, recorder.Body.String())
	}
	if enabled, reason, _ := env.mailboxOutbound("abuse-refuse"); enabled || reason.String != "burst_rate_exceeded" {
		t.Fatalf("a refused request changed the mailbox: enabled=%v reason=%v", enabled, reason)
	}
	if audits := env.countSince(started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND action LIKE 'mail.outbound.%' AND target_id IN ('abuse-refuse', 'abuse-no-mailbox')`); audits != 0 {
		t.Fatalf("refused requests wrote %d audit entries", audits)
	}
}

type lateQueuedEmail struct {
	db *sql.DB
}

func (l *lateQueuedEmail) SendAccountEmail(ctx context.Context, message AccountEmail) error {
	return supportQueuedEmail{db: l.db}.SendAccountEmail(ctx, message)
}

func (l *lateQueuedEmail) SendAccountEmailTx(ctx context.Context, tx *sql.Tx, message AccountEmail) error {
	return supportQueuedEmail{db: l.db}.SendAccountEmailTx(ctx, tx, message)
}

func (e *syncHostEnv) outboxRows(email string) []string {
	e.t.Helper()
	rows, err := e.db.QueryContext(context.Background(), `SELECT kind, body FROM sesame_email_outbox WHERE to_email = $1 ORDER BY created_at, id`, email)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var kind, body string
		if err := rows.Scan(&kind, &body); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, kind+" "+body)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *syncHostEnv) forgetOutbox(email string) {
	e.t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM sesame_email_outbox WHERE to_email = $1`, email)
	})
}

func TestAdminWarningQueuesOneEmailWithItsAudit(t *testing.T) {
	queued := &lateQueuedEmail{}
	env := newSyncHostEnv(t, func(config *Config) { config.EmailSender = queued })
	queued.db = env.db
	started := time.Now().UTC().Add(-time.Second)
	env.seedAccount("abuse-warn", false)
	env.forgetOutbox("abuse-warn@example.invalid")
	support := env.seedAdmin("abuse-warn-admin", adminstore.RoleSupport)
	viewer := env.seedAdmin("abuse-warn-viewer", adminstore.RoleReadonly)
	path := "/v1/admin/users/abuse-warn/warn"

	for _, body := range []map[string]any{{}, {"reason": "abuse"}, {"reason": "Spam"}} {
		if recorder := env.adminCall(support, time.Now().UTC(), http.MethodPost, path, body); recorder.Code != http.StatusBadRequest || errorCode(t, recorder) != "invalid_warning_reason" {
			t.Fatalf("%v = %d %s", body, recorder.Code, recorder.Body.String())
		}
	}
	if recorder := env.adminCall(support, time.Now().UTC().Add(-time.Hour), http.MethodPost, path, map[string]any{"reason": "spam"}); recorder.Code == http.StatusNoContent {
		t.Fatal("a warning without a fresh step-up was accepted")
	}
	if recorder := env.adminCall(viewer, time.Now().UTC(), http.MethodPost, path, map[string]any{"reason": "spam"}); recorder.Code == http.StatusNoContent {
		t.Fatal("a viewer sent a warning")
	}
	if recorder := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/users/abuse-nobody/warn", map[string]any{"reason": "spam"}); recorder.Code != http.StatusNotFound {
		t.Fatalf("unknown account = %d %s", recorder.Code, recorder.Body.String())
	}
	if sent := env.outboxRows("abuse-warn@example.invalid"); len(sent) != 0 {
		t.Fatalf("refused warnings queued %v", sent)
	}
	if recorder := env.adminCall(support, time.Now().UTC(), http.MethodPost, path, map[string]any{"reason": "phishing"}); recorder.Code != http.StatusNoContent {
		t.Fatalf("warning = %d %s", recorder.Code, recorder.Body.String())
	}
	sent := env.outboxRows("abuse-warn@example.invalid")
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "abuse-warning ") || !strings.Contains(sent[0], "phishing") {
		t.Fatalf("queued %v", sent)
	}
	if audits := env.countSince(started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'user.warn' AND target_id = 'abuse-warn'`); audits != 1 {
		t.Fatalf("warning audits = %d", audits)
	}
}

func TestAdminWarningIsAllOrNothing(t *testing.T) {
	for name, sender := range map[string]EmailSender{"failing enqueue": supportFailingEmail{}, "no transaction": &workEmails{}} {
		wantCode := "admin_action_unavailable"
		if name == "no transaction" {
			wantCode = "email_unavailable"
		}
		t.Run(name, func(t *testing.T) {
			env := newSyncHostEnv(t, func(config *Config) { config.EmailSender = sender })
			started := time.Now().UTC().Add(-time.Second)
			env.seedAccount("abuse-warn-fail", false)
			env.forgetOutbox("abuse-warn-fail@example.invalid")
			support := env.seedAdmin("abuse-warn-fail-admin", adminstore.RoleSupport)
			recorder := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/users/abuse-warn-fail/warn", map[string]any{"reason": "spam"})
			if recorder.Code != http.StatusServiceUnavailable || errorCode(t, recorder) != wantCode {
				t.Fatalf("warning = %d %s, want 503 %s", recorder.Code, recorder.Body.String(), wantCode)
			}
			if audits := env.countSince(started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'user.warn' AND target_id = 'abuse-warn-fail'`); audits != 0 {
				t.Fatalf("a failed warning wrote %d audits", audits)
			}
			if fake, ok := sender.(*workEmails); ok && len(fake.kinds()) != 0 {
				t.Fatalf("a refused warning sent %v", fake.kinds())
			}
			if queued := env.outboxRows("abuse-warn-fail@example.invalid"); len(queued) != 0 {
				t.Fatalf("a failed warning queued %v", queued)
			}
		})
	}
}

func (e *syncHostEnv) seedTicket(id, email, category, status string) {
	e.t.Helper()
	if _, err := e.db.ExecContext(context.Background(), `
		INSERT INTO sesame_support_requests (id, email, subject, message, category, priority, status)
		VALUES ($1, $2, 'Abuse report: Phishing', 'Reported address: sender@mail.example.invalid', $3, 'high', $4)
	`, id, email, category, status); err != nil {
		e.t.Fatalf("seed ticket %s: %v", id, err)
	}
	e.t.Cleanup(func() {
		if _, err := e.db.ExecContext(context.Background(), `UPDATE sesame_support_requests SET abuse_released_at = NOW() WHERE id = $1 AND abuse_decision_outcome = 'referred'`, id); err != nil {
			e.t.Error(err)
		}
		if _, err := e.db.ExecContext(context.Background(), `DELETE FROM sesame_support_requests WHERE id = $1`, id); err != nil {
			e.t.Error(err)
		}
	})
}

func TestAdminReplyRefusedOnAnonymousAbuseTicket(t *testing.T) {
	queued := &lateQueuedEmail{}
	env := newSyncHostEnv(t, func(config *Config) { config.EmailSender = queued })
	queued.db = env.db
	env.seedTicket("ticket-anon-reply", "", "abuse", "open")
	support := env.seedAdmin("anon-reply-admin", adminstore.RoleSupport)

	recorder := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/support/ticket-anon-reply/reply", map[string]any{"body": "Thank you for reporting."})
	if recorder.Code != http.StatusConflict || errorCode(t, recorder) != "anonymous_ticket" {
		t.Fatalf("reply on anonymous ticket = %d %s, want 409 anonymous_ticket", recorder.Code, recorder.Body.String())
	}
	var messages int
	if err := env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_support_messages WHERE ticket_id = 'ticket-anon-reply'`).Scan(&messages); err != nil || messages != 0 {
		t.Fatalf("messages = %d err=%v", messages, err)
	}
	var links int
	if err := env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_support_access_links WHERE ticket_id = 'ticket-anon-reply'`).Scan(&links); err != nil || links != 0 {
		t.Fatalf("access links = %d err=%v", links, err)
	}
}

func TestAdminAbuseDecisionValidationAuthAndEmailWithRedress(t *testing.T) {
	queued := &lateQueuedEmail{}
	env := newSyncHostEnv(t, func(config *Config) { config.EmailSender = queued })
	queued.db = env.db
	started := time.Now().UTC().Add(-time.Second)

	reporterEmail := "decision-reporter@example.invalid"
	env.forgetOutbox(reporterEmail)
	env.seedTicket("ticket-abuse-open", reporterEmail, "abuse", "open")
	env.seedTicket("ticket-abuse-closed", reporterEmail, "abuse", "closed")
	env.seedTicket("ticket-general-open", reporterEmail, "general", "open")
	support := env.seedAdmin("decision-support", adminstore.RoleSupport)
	viewer := env.seedAdmin("decision-viewer", adminstore.RoleReadonly)

	if rec := env.adminCall(viewer, time.Now().UTC(), http.MethodPost, "/v1/admin/support/ticket-abuse-open/decision", map[string]any{"outcome": "action_taken", "summary": "We suspended the reported mailbox."}); rec.Code != http.StatusForbidden {
		t.Fatalf("readonly decision = %d %s", rec.Code, rec.Body.String())
	}
	if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/support/ticket-missing/decision", map[string]any{"outcome": "action_taken", "summary": "We suspended the reported mailbox."}); rec.Code != http.StatusNotFound {
		t.Fatalf("missing ticket = %d %s", rec.Code, rec.Body.String())
	}
	if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/support/ticket-general-open/decision", map[string]any{"outcome": "action_taken", "summary": "We suspended the reported mailbox."}); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "not_abuse_ticket" {
		t.Fatalf("non-abuse ticket = %d %s", rec.Code, rec.Body.String())
	}
	if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/support/ticket-abuse-closed/decision", map[string]any{"outcome": "action_taken", "summary": "We suspended the reported mailbox."}); rec.Code != http.StatusConflict || errorCode(t, rec) != "ticket_closed" {
		t.Fatalf("closed abuse ticket = %d %s", rec.Code, rec.Body.String())
	}
	for name, body := range map[string]map[string]any{
		"bad outcome":   {"outcome": "banned", "summary": "We suspended the reported mailbox."},
		"short summary": {"outcome": "no_action", "summary": "Too short"},
		"long summary":  {"outcome": "no_action", "summary": strings.Repeat("a", 2001)},
		"nul summary":   {"outcome": "no_action", "summary": "Reviewed headers\x00and took no action."},
		"secret shaped": {"outcome": "action_taken", "summary": "Found -----BEGIN PRIVATE KEY----- in the pasted text."},
	} {
		rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/support/ticket-abuse-open/decision", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if sent := env.outboxRows(reporterEmail); len(sent) != 0 {
		t.Fatalf("refused decisions queued %v", sent)
	}

	rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/support/ticket-abuse-open/decision", map[string]any{
		"outcome": "action_taken",
		"summary": "We paused outgoing mail on the reported account\nafter reviewing the headers.",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("valid decision = %d %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Ticket struct {
			AbuseDecisionOutcome string `json:"abuseDecisionOutcome"`
			AbuseDecidedAt       string `json:"abuseDecidedAt"`
		} `json:"ticket"`
		EmailSent bool `json:"emailSent"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || !payload.EmailSent || payload.Ticket.AbuseDecisionOutcome != "action_taken" || payload.Ticket.AbuseDecidedAt == "" {
		t.Fatalf("decision response = %s", rec.Body.String())
	}
	sent := env.outboxRows(reporterEmail)
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "abuse-decision ") {
		t.Fatalf("decision outbox = %v", sent)
	}
	for _, want := range []string{
		"ticket-abuse-open",
		"We took action after reviewing your abuse report.",
		"We paused outgoing mail on the reported account after reviewing the headers.",
		"without automated decision-making",
		"review this decision again. You may also lodge a complaint",
		"Communications Regulatory Authority of the Republic of Lithuania (RRT)",
		"judicial redress",
	} {
		if !strings.Contains(sent[0], want) {
			t.Fatalf("decision email missing %q: %s", want, sent[0])
		}
	}
	if strings.ContainsRune(sent[0], '\r') || !strings.Contains(sent[0], "\n\n") {
		t.Fatalf("decision email body should use paragraph breaks without CR: %q", sent[0])
	}
	var firstResp sql.NullTime
	if err := env.db.QueryRowContext(context.Background(), `SELECT first_response_at FROM sesame_support_requests WHERE id = 'ticket-abuse-open'`).Scan(&firstResp); err != nil || !firstResp.Valid {
		t.Fatalf("first_response_at not set: %v %v", firstResp, err)
	}
	var auditDetail string
	if err := env.db.QueryRowContext(context.Background(), `SELECT detail::text FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'ticket.abuse_decision' AND target_id = 'ticket-abuse-open'`, started).Scan(&auditDetail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(auditDetail, `"outcome": "action_taken"`) || !strings.Contains(auditDetail, `"summaryLength": 76`) || strings.Contains(auditDetail, reporterEmail) || strings.Contains(auditDetail, "headers") {
		t.Fatalf("unexpected audit detail: %s", auditDetail)
	}
	if dup := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/support/ticket-abuse-open/decision", map[string]any{
		"outcome": "no_action",
		"summary": "Second attempt should be refused without another email.",
	}); dup.Code != http.StatusConflict || errorCode(t, dup) != "decision_already_recorded" {
		t.Fatalf("duplicate decision = %d %s, want 409 decision_already_recorded", dup.Code, dup.Body.String())
	}
	if len(env.outboxRows(reporterEmail)) != 1 {
		t.Fatalf("duplicate decision queued another email: %v", env.outboxRows(reporterEmail))
	}
}

func TestAdminAbuseDecisionAtomicityAndAnonymousRecording(t *testing.T) {
	for name, sender := range map[string]EmailSender{"nil sender": nil, "non-transactional": &workEmails{}, "failing enqueue": supportFailingEmail{}} {
		wantCode := "email_unavailable"
		if name == "failing enqueue" {
			wantCode = "admin_action_unavailable"
		}
		t.Run(name, func(t *testing.T) {
			env := newSyncHostEnv(t, func(config *Config) { config.EmailSender = sender })
			started := time.Now().UTC().Add(-time.Second)
			ticketID := "ticket-dec-fail-" + strings.ReplaceAll(name, " ", "-")
			env.seedTicket(ticketID, "fail-reporter@example.invalid", "abuse", "open")
			env.forgetOutbox("fail-reporter@example.invalid")
			support := env.seedAdmin("dec-fail-"+strings.ReplaceAll(name, " ", "-"), adminstore.RoleSupport)
			rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/support/"+ticketID+"/decision", map[string]any{
				"outcome": "referred",
				"summary": "We referred this report to the Lithuanian Police.",
			})
			if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != wantCode {
				t.Fatalf("got %d %s, want 503 %s", rec.Code, rec.Body.String(), wantCode)
			}
			var msgs int
			if err := env.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_support_messages WHERE ticket_id = $1`, ticketID).Scan(&msgs); err != nil || msgs != 0 {
				t.Fatalf("rolled back decision left %d messages", msgs)
			}
			if audits := env.countSince(started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'ticket.abuse_decision' AND target_id = '`+ticketID+`'`); audits != 0 {
				t.Fatalf("rolled back decision left %d audits", audits)
			}
		})
	}

	env := newSyncHostEnv(t)
	env.seedTicket("ticket-anon-decision", "", "abuse", "open")
	support := env.seedAdmin("anon-dec-support", adminstore.RoleSupport)
	rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/support/ticket-anon-decision/decision", map[string]any{
		"outcome": "referred",
		"summary": "Referred to Lithuanian Police under DSA Article 18.",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("anonymous decision = %d %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		EmailSent bool `json:"emailSent"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.EmailSent {
		t.Fatalf("anonymous decision payload = %s", rec.Body.String())
	}
	var sentViaEmail bool
	if err := env.db.QueryRowContext(context.Background(), `SELECT sent_via_email FROM sesame_support_messages WHERE ticket_id = 'ticket-anon-decision'`).Scan(&sentViaEmail); err != nil || sentViaEmail {
		t.Fatalf("sent_via_email = %v err=%v", sentViaEmail, err)
	}
}

func TestAdminAbuseDecisionAndCloseRaceRespectsRowLock(t *testing.T) {
	queued := &lateQueuedEmail{}
	env := newSyncHostEnv(t, func(config *Config) { config.EmailSender = queued })
	queued.db = env.db
	reporterEmail := "race-decision@example.invalid"
	env.forgetOutbox(reporterEmail)
	env.seedTicket("ticket-race-dec", reporterEmail, "abuse", "open")
	support := env.seedAdmin("race-dec-support", adminstore.RoleSupport)
	supportTwo := env.seedAdmin("race-dec-support-2", adminstore.RoleSupport)

	var wg sync.WaitGroup
	var decCode, closeCode int
	wg.Add(2)
	go func() {
		defer wg.Done()
		decCode = env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/support/ticket-race-dec/decision", map[string]any{
			"outcome": "no_action",
			"summary": "No violation found after checking the reported address.",
		}).Code
	}()
	go func() {
		defer wg.Done()
		closeCode = env.adminCall(supportTwo, time.Now().UTC(), http.MethodPost, "/v1/admin/support/ticket-race-dec/status", map[string]any{
			"status": "closed",
		}).Code
	}()
	wg.Wait()
	if closeCode != http.StatusNoContent {
		t.Fatalf("close status = %d", closeCode)
	}
	sent := env.outboxRows(reporterEmail)
	if decCode == http.StatusOK && len(sent) != 1 {
		t.Fatalf("decision succeeded but queued %d emails", len(sent))
	}
	if decCode == http.StatusConflict && len(sent) != 0 {
		t.Fatalf("decision saw closed ticket but still queued %d emails", len(sent))
	}
	if decCode != http.StatusOK && decCode != http.StatusConflict {
		t.Fatalf("unexpected decision status = %d", decCode)
	}

	dupEmail := "race-dup-decision@example.invalid"
	env.forgetOutbox(dupEmail)
	env.seedTicket("ticket-race-dup", dupEmail, "abuse", "open")
	actors := []adminstore.Account{support, supportTwo}
	var wg2 sync.WaitGroup
	codes := make([]int, 2)
	wg2.Add(2)
	for i := 0; i < 2; i++ {
		go func(idx int) {
			defer wg2.Done()
			codes[idx] = env.adminCall(actors[idx], time.Now().UTC(), http.MethodPost, "/v1/admin/support/ticket-race-dup/decision", map[string]any{
				"outcome": "action_taken",
				"summary": "Concurrent decision click should send only one email.",
			}).Code
		}(i)
	}
	wg2.Wait()
	if !((codes[0] == http.StatusOK && codes[1] == http.StatusConflict) || (codes[0] == http.StatusConflict && codes[1] == http.StatusOK)) {
		t.Fatalf("concurrent duplicate decisions = %v, want one 200 and one 409", codes)
	}
	if got := env.outboxRows(dupEmail); len(got) != 1 {
		t.Fatalf("concurrent duplicate decisions queued %d emails", len(got))
	}
}

func TestAdminPauseAndSuspendSendStatementOfReasonsExceptLegalOrder(t *testing.T) {
	queued := &lateQueuedEmail{}
	env := newSyncHostEnv(t, func(config *Config) { config.EmailSender = queued })
	queued.db = env.db
	env.seedAccount("dsa-user", false)
	env.seedMailbox("dsa-user")
	email := "dsa-user@example.invalid"
	env.forgetOutbox(email)
	support := env.seedAdmin("dsa-user-admin", adminstore.RoleSupport)

	if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/users/dsa-user/mail-outbound", map[string]any{
		"reason":  "abuse",
		"source":  "notice",
		"details": "Repeated phishing links sent to outside recipients.\nBlocked after review.",
	}); rec.Code != http.StatusNoContent {
		t.Fatalf("pause = %d %s", rec.Code, rec.Body.String())
	}
	sent := env.outboxRows(email)
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "statement-of-reasons ") {
		t.Fatalf("pause outbox = %v", sent)
	}
	for _, want := range []string{
		"paused outgoing mail",
		"Mail sent to you still arrives.",
		"applies worldwide",
		"until we review your account and lift it",
		"abuse notice submitted to Sesame under Article 16",
		"Repeated phishing links sent to outside recipients. Blocked after review.",
		"without automated decision-making",
		"to ask for a review. You may also lodge a complaint",
		"Communications Regulatory Authority of the Republic of Lithuania (RRT)",
		"judicial redress",
	} {
		if !strings.Contains(sent[0], want) {
			t.Fatalf("pause statement missing %q: %s", want, sent[0])
		}
	}

	if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/users/dsa-user/mail-outbound", map[string]any{
		"reason": "abuse",
	}); rec.Code != http.StatusNoContent {
		t.Fatalf("repeat pause = %d %s", rec.Code, rec.Body.String())
	}
	if len(env.outboxRows(email)) != 1 {
		t.Fatalf("repeat pause with same staff reason should not queue duplicate email: %v", env.outboxRows(email))
	}

	if rec := env.adminCall(support, time.Now().UTC(), http.MethodDelete, "/v1/admin/users/dsa-user/mail-outbound", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("resume = %d %s", rec.Code, rec.Body.String())
	}
	if len(env.outboxRows(email)) != 1 {
		t.Fatalf("resume should not queue a statement of reasons: %v", env.outboxRows(email))
	}

	if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/users/dsa-user/suspend", map[string]any{
		"reason": "payment_fraud",
	}); rec.Code != http.StatusNoContent {
		t.Fatalf("suspend = %d %s", rec.Code, rec.Body.String())
	}
	sent = env.outboxRows(email)
	if len(sent) != 2 || !strings.Contains(sent[1], "suspended your Sesame account") || !strings.Contains(sent[1], "payment fraud") || !strings.Contains(sent[1], "our own review") || !strings.Contains(sent[1], "\n\n") || strings.ContainsRune(sent[1], '\r') {
		t.Fatalf("suspend statement = %v", sent)
	}
	if statement, found, err := env.accounts.LatestSuspensionStatement(context.Background(), "dsa-user"); err != nil || !found || !strings.Contains(statement.Body, "payment fraud") {
		t.Fatalf("statement shown after the suspension = %+v %v %v", statement, found, err)
	}
	if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/users/dsa-user/suspend", map[string]any{
		"reason": "payment_fraud",
	}); rec.Code != http.StatusNoContent {
		t.Fatalf("repeat suspend = %d %s", rec.Code, rec.Body.String())
	}
	if len(env.outboxRows(email)) != 2 {
		t.Fatalf("repeat suspend should not queue duplicate statement of reasons: %v", env.outboxRows(email))
	}

	if rec := env.adminCall(support, time.Now().UTC(), http.MethodDelete, "/v1/admin/users/dsa-user/suspend", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("unsuspend = %d %s", rec.Code, rec.Body.String())
	}
	if len(env.outboxRows(email)) != 2 {
		t.Fatalf("unsuspend should not queue a statement of reasons: %v", env.outboxRows(email))
	}
	if statement, found, err := env.accounts.LatestSuspensionStatement(context.Background(), "dsa-user"); err != nil || found {
		t.Fatalf("statement shown after the unsuspension = %+v %v %v", statement, found, err)
	}

	if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/users/dsa-user/mail-outbound", map[string]any{"reason": "legal_order"}); rec.Code != http.StatusNoContent {
		t.Fatalf("legal_order pause = %d %s", rec.Code, rec.Body.String())
	}
	if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/users/dsa-user/suspend", map[string]any{"reason": "legal_order"}); rec.Code != http.StatusNoContent {
		t.Fatalf("legal_order suspend = %d %s", rec.Code, rec.Body.String())
	}
	if len(env.outboxRows(email)) != 2 {
		t.Fatalf("legal_order should queue no email, got %d rows", len(env.outboxRows(email)))
	}
	if statement, found, err := env.accounts.LatestSuspensionStatement(context.Background(), "dsa-user"); err != nil || found {
		t.Fatalf("an older statement shown for a later suspension = %+v %v %v", statement, found, err)
	}
}

func TestTheShownStatementBelongsToTheCurrentSuspension(t *testing.T) {
	queued := &lateQueuedEmail{}
	env := newSyncHostEnv(t, func(config *Config) { config.EmailSender = queued })
	queued.db = env.db
	ctx := context.Background()
	env.seedAccount("dsa-current", false)
	env.seedMailbox("dsa-current")
	env.forgetOutbox("dsa-current@example.invalid")
	support := env.seedAdmin("dsa-current-admin", adminstore.RoleSupport)
	act := func(measure, reason string) {
		t.Helper()
		if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, "/v1/admin/users/dsa-current/"+measure, map[string]any{"reason": reason}); rec.Code != http.StatusNoContent {
			t.Fatalf("%s %s = %d %s", measure, reason, rec.Code, rec.Body.String())
		}
	}
	shown := func() (accounts.Notice, bool) {
		t.Helper()
		statement, found, err := env.accounts.LatestSuspensionStatement(ctx, "dsa-current")
		if err != nil {
			t.Fatalf("statement: %v", err)
		}
		return statement, found
	}

	act("suspend", "abuse")
	act("mail-outbound", "abuse")
	if statement, found := shown(); !found || !strings.Contains(statement.Body, "suspended your Sesame account") || strings.Contains(statement.Body, "paused outgoing mail") {
		t.Fatalf("statement shown after a later mail pause = %+v %v", statement, found)
	}
	notices, err := env.accounts.ListNotices(ctx, "dsa-current")
	if err != nil {
		t.Fatalf("notices: %v", err)
	}
	pauses := 0
	for _, notice := range notices {
		if notice.Kind == "statement-of-reasons" && strings.Contains(notice.Body, "paused outgoing mail") {
			pauses++
		}
	}
	if pauses != 1 {
		t.Fatalf("the pause statement left the notice list: %+v", notices)
	}

	act("suspend", "abuse")
	if _, found := shown(); !found {
		t.Fatal("a repeated suspension with the same reason lost its statement")
	}
	act("suspend", "legal_order")
	if statement, found := shown(); found {
		t.Fatalf("the abuse statement shown after the reason changed to legal_order = %+v", statement)
	}
}

func TestAdminStatementOfReasonsValidation(t *testing.T) {
	queued := &lateQueuedEmail{}
	env := newSyncHostEnv(t, func(config *Config) { config.EmailSender = queued })
	queued.db = env.db
	env.seedAccount("dsa-val", false)
	env.seedMailbox("dsa-val")
	env.forgetOutbox("dsa-val@example.invalid")
	support := env.seedAdmin("dsa-val-admin", adminstore.RoleSupport)

	for _, path := range []string{"/v1/admin/users/dsa-val/suspend", "/v1/admin/users/dsa-val/mail-outbound"} {
		if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, path, map[string]any{"reason": "abuse", "source": "rumour"}); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_statement_source" {
			t.Fatalf("%s bad source = %d %s", path, rec.Code, rec.Body.String())
		}
		if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, path, map[string]any{"reason": "abuse", "details": strings.Repeat("d", 1501)}); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_statement_details" {
			t.Fatalf("%s long details = %d %s", path, rec.Code, rec.Body.String())
		}
		if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, path, map[string]any{"reason": "abuse", "details": "Facts with\x00nul byte."}); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_statement_details" {
			t.Fatalf("%s nul details = %d %s", path, rec.Code, rec.Body.String())
		}
		if rec := env.adminCall(support, time.Now().UTC(), http.MethodPost, path, map[string]any{"reason": "abuse", "details": "Found -----BEGIN PRIVATE KEY----- in evidence."}); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "secret_shaped_content" {
			t.Fatalf("%s secret details = %d %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestAdminStatementOfReasonsIsAllOrNothing(t *testing.T) {
	for name, sender := range map[string]EmailSender{"non-transactional": &workEmails{}, "failing enqueue": supportFailingEmail{}} {
		wantCode := "email_unavailable"
		if name == "failing enqueue" {
			wantCode = "admin_action_unavailable"
		}
		t.Run(name, func(t *testing.T) {
			fenv := newSyncHostEnv(t, func(config *Config) { config.EmailSender = sender })
			started := time.Now().UTC().Add(-time.Second)
			acct := "dsa-atomic-" + strings.ReplaceAll(name, " ", "-")
			fenv.seedAccount(acct, false)
			fenv.seedMailbox(acct)
			adm := fenv.seedAdmin("adm-"+acct, adminstore.RoleSupport)
			if rec := fenv.adminCall(adm, time.Now().UTC(), http.MethodPost, "/v1/admin/users/"+acct+"/suspend", map[string]any{"reason": "abuse"}); rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != wantCode {
				t.Fatalf("suspend = %d %s, want 503 %s", rec.Code, rec.Body.String(), wantCode)
			}
			var suspendedAt sql.NullTime
			if err := fenv.db.QueryRowContext(context.Background(), `SELECT suspended_at FROM sesame_accounts WHERE id = $1`, acct).Scan(&suspendedAt); err != nil || suspendedAt.Valid {
				t.Fatalf("failed suspend still suspended account: %v %v", suspendedAt, err)
			}
			if audits := fenv.countSince(started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'user.suspend' AND target_id = '`+acct+`'`); audits != 0 {
				t.Fatalf("failed suspend wrote %d audits", audits)
			}
			if rec := fenv.adminCall(adm, time.Now().UTC(), http.MethodPost, "/v1/admin/users/"+acct+"/mail-outbound", map[string]any{"reason": "abuse"}); rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != wantCode {
				t.Fatalf("pause = %d %s, want 503 %s", rec.Code, rec.Body.String(), wantCode)
			}
			if audits := fenv.countSince(started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'mail.outbound.pause' AND target_id = '`+acct+`'`); audits != 0 {
				t.Fatalf("failed pause wrote %d audits", audits)
			}
		})
	}
}

func TestEmailOutboxConstraintAllowsSyncAndDSAEmailKinds(t *testing.T) {
	env := newSyncHostEnv(t)
	ctx := context.Background()
	for _, kind := range []string{"security-sync-device-added", "abuse-warning", "abuse-decision", "statement-of-reasons"} {
		var id string
		if err := env.db.QueryRowContext(ctx, `
			INSERT INTO sesame_email_outbox (kind, to_email, subject, body, action_url, expires_at)
			VALUES ($1, 'kind-check@example.invalid', 'Subject', 'Body', '', NOW() + INTERVAL '1 hour')
			RETURNING id
		`, kind).Scan(&id); err != nil {
			t.Fatalf("outbox refused allowed kind %q: %v", kind, err)
		}
		_, _ = env.db.ExecContext(ctx, `DELETE FROM sesame_email_outbox WHERE id = $1`, id)
	}
	if _, err := env.db.ExecContext(ctx, `
		INSERT INTO sesame_email_outbox (kind, to_email, subject, body, action_url, expires_at)
		VALUES ('unknown-kind', 'kind-check@example.invalid', 'Subject', 'Body', '', NOW() + INTERVAL '1 hour')
	`); err == nil {
		t.Fatal("outbox accepted an unknown kind")
	}
}

func TestAdminReleasesAReferredReportOnce(t *testing.T) {
	queued := &lateQueuedEmail{}
	env := newSyncHostEnv(t, func(config *Config) { config.EmailSender = queued })
	queued.db = env.db
	started := time.Now().UTC().Add(-time.Second)
	reporterEmail := "release-reporter@example.invalid"
	env.forgetOutbox(reporterEmail)
	env.seedTicket("ticket-release", reporterEmail, "abuse", "open")
	env.seedTicket("ticket-release-undecided", reporterEmail, "abuse", "open")
	support := env.seedAdmin("release-support", adminstore.RoleSupport)
	viewer := env.seedAdmin("release-viewer", adminstore.RoleReadonly)
	call := func(actor adminstore.Account, ticketID, action string, body any) *httptest.ResponseRecorder {
		t.Helper()
		return env.adminCall(actor, time.Now().UTC(), http.MethodPost, "/v1/admin/support/"+ticketID+"/"+action, body)
	}
	released := func() bool {
		t.Helper()
		var at sql.NullTime
		if err := env.db.QueryRowContext(context.Background(), `SELECT abuse_released_at FROM sesame_support_requests WHERE id = 'ticket-release'`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at.Valid
	}
	if rec := call(support, "ticket-release", "decision", map[string]any{"outcome": "referred", "summary": "Referred to the Lithuanian Police."}); rec.Code != http.StatusOK {
		t.Fatalf("refer = %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(viewer, "ticket-release", "release", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("readonly release = %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(support, "ticket-release-undecided", "release", nil); rec.Code != http.StatusConflict || errorCode(t, rec) != "report_not_held" {
		t.Fatalf("release of an undecided report = %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(support, "ticket-release-missing", "release", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("release of a missing report = %d %s", rec.Code, rec.Body.String())
	}
	if released() {
		t.Fatal("a refused release still released the report")
	}
	if rec := call(support, "ticket-release", "status", map[string]any{"status": "closed"}); rec.Code != http.StatusNoContent {
		t.Fatalf("close = %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(support, "ticket-release", "release", nil); rec.Code != http.StatusNoContent || !released() {
		t.Fatalf("release = %d %s, released %v", rec.Code, rec.Body.String(), released())
	}
	if rec := call(support, "ticket-release", "release", nil); rec.Code != http.StatusConflict || errorCode(t, rec) != "report_not_held" {
		t.Fatalf("second release = %d %s", rec.Code, rec.Body.String())
	}
	detail := env.adminCall(support, time.Now().UTC(), http.MethodGet, "/v1/admin/support/ticket-release", nil)
	if !strings.Contains(detail.Body.String(), `"abuseReleasedAt":"`) {
		t.Fatalf("detail lacks the release time: %s", detail.Body.String())
	}
	if audits := env.countSince(started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'ticket.abuse_release' AND target_id = 'ticket-release' AND detail = '{}'::jsonb`); audits != 1 {
		t.Fatalf("release audits = %d, want 1 with no detail", audits)
	}
	if audits := env.countSince(started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'ticket.abuse_release'`); audits != 1 {
		t.Fatalf("refused releases left %d audits", audits-1)
	}
}
