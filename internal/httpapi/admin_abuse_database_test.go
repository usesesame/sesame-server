package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
	"time"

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
	rows, err := e.db.QueryContext(context.Background(), `SELECT kind, body FROM sesame_email_outbox WHERE to_email = $1`, email)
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
