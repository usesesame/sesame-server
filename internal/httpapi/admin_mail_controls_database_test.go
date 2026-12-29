package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/maildir"
)

const outgoingPausePath = "/v1/admin/mail/outgoing-pause"

func newMailControlsEnv(t *testing.T, account string, options ...func(*Config)) *withheldEnv {
	t.Helper()
	env := newWithheldEnv(t, account, append([]func(*Config){func(config *Config) {
		config.DeploymentProfile = DeploymentProfileProject
		db := config.Accounts.(*accounts.PostgresStore).DB()
		service, err := maildir.New(db, maildir.Config{PrimaryDomain: "mail.example.invalid", SubjectPepper: []byte("fictional-mail-controls-pepper-32b"), Names: openTestNames(t, db)})
		if err != nil {
			t.Fatal(err)
		}
		config.MailDir = service
	}}, options...)...)
	env.exec(`DELETE FROM sesame_mail_outgoing_pause`)
	t.Cleanup(func() { _, _ = env.db.ExecContext(context.Background(), `DELETE FROM sesame_mail_outgoing_pause`) })
	return env
}

func (w *withheldEnv) sending() maildir.Sending {
	w.t.Helper()
	recorder := w.adminCall(w.support, time.Now().UTC(), http.MethodGet, "/v1/admin/users/"+w.account, nil)
	var answer struct {
		User adminstore.UserDetail `json:"user"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil || answer.User.Mailbox == nil || answer.User.Mailbox.Sending == nil {
		w.t.Fatalf("account = %d %s %v", recorder.Code, recorder.Body, err)
	}
	return *answer.User.Mailbox.Sending
}

func (w *withheldEnv) pauseAnswer(actor adminstore.Account) *maildir.OutgoingPause {
	w.t.Helper()
	recorder := w.adminCall(actor, time.Now().UTC(), http.MethodGet, "/v1/admin/mail/health", nil)
	var answer struct {
		OutgoingPause *maildir.OutgoingPause `json:"outgoingPause"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil || recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"outgoingPause"`) {
		w.t.Fatalf("mail health = %d %s %v", recorder.Code, recorder.Body, err)
	}
	return answer.OutgoingPause
}

func limitBody(hour, day, days int, reason string) map[string]any {
	return map[string]any{"hour": hour, "day": day, "days": days, "reason": reason}
}

func TestAdminRaisesAndEndsAPersonsLimit(t *testing.T) {
	w := newMailControlsEnv(t, "limit-raise")
	usual := w.sending().Usual
	w.must(w.owner, http.MethodPost, "mail-limit", limitBody(100, 800, 7, "person_asked"))
	state := w.sending()
	if state.Usual != usual || state.Limit != (maildir.RecipientLimits{Hour: 100, Day: 800}) || state.EndsAt == nil || time.Until(*state.EndsAt).Round(time.Hour) != 7*24*time.Hour {
		t.Fatalf("raised = %+v", state)
	}
	subject, body := w.lastMail()
	if !strings.HasPrefix(subject, "Your Sesame sending limit until ") || !strings.Contains(body, "100 recipients outside Sesame in 60 minutes and 800 in 24 hours") || !strings.Contains(body, "Any other restriction on your account stays in place") || strings.Contains(body, "Ground:") {
		t.Fatalf("raise notice = %q %q", subject, body)
	}
	if w.audited("mail.limit.set", `{"hour":100,"day":800,"lowered":false,"reason":"person_asked","statementEmailed":true}`) != 1 {
		t.Fatal("the raise is not in the audit record")
	}
	w.must(w.owner, http.MethodDelete, "mail-limit", nil)
	if state := w.sending(); state.Limit != usual || state.EndsAt != nil {
		t.Fatalf("after the end = %+v", state)
	}
	if subject, _ := w.lastMail(); subject != "Your usual Sesame sending limit applies again" {
		t.Fatalf("end notice = %q", subject)
	}
	if w.audited("mail.limit.clear", `{"previousHour":100,"previousDay":800}`) != 1 {
		t.Fatal("the end is not in the audit record")
	}
	w.refused(w.owner, http.MethodDelete, "mail-limit", nil, http.StatusNotFound, "admin_record_not_found")
}

func TestAdminLoweredLimitSendsAStatementOfReasons(t *testing.T) {
	w := newMailControlsEnv(t, "limit-lower")
	body := limitBody(5, 10, 1, "abuse")
	body["details"] = "Fictional facts about bulk mail."
	w.must(w.owner, http.MethodPost, "mail-limit", body)
	subject, text := w.lastMail()
	if subject != "Statement of reasons: your Sesame sending limit" {
		t.Fatalf("subject = %q", subject)
	}
	for _, want := range []string{"5 recipients outside Sesame in 60 minutes and 10 in 24 hours", "ends by itself on", "applies worldwide", "Ground: Sesame Terms of Use", "Fictional facts about bulk mail.", "How to contest this decision", "judicial redress"} {
		if !strings.Contains(text, want) {
			t.Errorf("the statement lacks %q: %s", want, text)
		}
	}
	if strings.Contains(text, "lowered") || strings.Contains(text, "still arrives") {
		t.Errorf("the statement says more than the limit does: %s", text)
	}
	if w.audited("mail.limit.set", `{"lowered":true,"source":"own_initiative","hasDetails":true}`) != 1 || w.audited("mail.limit.set", `{"details":"Fictional facts about bulk mail."}`) != 0 {
		t.Fatal("the audit record is wrong")
	}
}

func TestALimitWithOneLowerNumberStillGivesReasons(t *testing.T) {
	noEmail := []func(*Config){func(config *Config) { config.EmailSender = nil }}
	for name, test := range map[string]struct {
		hour, day int
		options   []func(*Config)
	}{"hour-emailed": {-1, 1, nil}, "hour-stored": {-1, 1, noEmail}, "day-emailed": {1, -1, nil}, "day-stored": {1, -1, noEmail}} {
		t.Run(name, func(t *testing.T) {
			w := newMailControlsEnv(t, name, test.options...)
			usual, emails := w.sending().Usual, len(w.outboxRows(w.email))
			hour, day := int(usual.Hour)+test.hour, int(usual.Day)+test.day
			w.must(w.owner, http.MethodPost, "mail-limit", limitBody(hour, day, 7, "person_asked"))
			notices, err := w.accounts.ListNotices(context.Background(), w.account)
			if err != nil || len(notices) != 1 {
				t.Fatalf("notices = %+v %v", notices, err)
			}
			if notices[0].Subject != "Statement of reasons: your Sesame sending limit" {
				t.Fatalf("subject = %q", notices[0].Subject)
			}
			for _, want := range []string{fmt.Sprintf("%d recipients outside Sesame in 60 minutes and %d in 24 hours", hour, day), "Ground: account holder request.", "How to contest this decision"} {
				if !strings.Contains(notices[0].Body, want) {
					t.Errorf("the notice lacks %q: %s", want, notices[0].Body)
				}
			}
			emailed := test.options == nil
			if sent := len(w.outboxRows(w.email)) - emails; (sent == 1) != emailed || sent > 1 {
				t.Fatalf("%d emails", sent)
			}
			if w.audited("mail.limit.set", fmt.Sprintf(`{"lowered":true,"statementEmailed":%t}`, emailed)) != 1 {
				t.Fatal("the audit record is wrong")
			}
		})
	}
}

func TestAdminLimitRefusals(t *testing.T) {
	w := newMailControlsEnv(t, "limit-refusals")
	usual := w.sending().Usual
	good := limitBody(100, 800, 7, "person_asked")
	w.refused(w.support, http.MethodPost, "mail-limit", good, http.StatusForbidden, "admin_forbidden")
	w.refused(w.support, http.MethodDelete, "mail-limit", nil, http.StatusForbidden, "admin_forbidden")
	if recorder := w.adminCall(w.owner, time.Now().UTC().Add(-time.Hour), http.MethodPost, "/v1/admin/users/"+w.account+"/mail-limit", good); recorder.Code != http.StatusForbidden || errorCode(t, recorder) != "admin_step_up_required" {
		t.Fatalf("a limit without step-up = %d %s", recorder.Code, recorder.Body)
	}
	for _, attempt := range []struct {
		body map[string]any
		code string
	}{
		{limitBody(0, 10, 7, "person_asked"), "invalid_limit"},
		{limitBody(-1, 10, 7, "person_asked"), "invalid_limit"},
		{limitBody(20, 19, 7, "person_asked"), "invalid_limit"},
		{limitBody(251, 800, 7, "person_asked"), "invalid_limit"},
		{limitBody(100, 2001, 7, "person_asked"), "invalid_limit"},
		{limitBody(100, 800, 0, "person_asked"), "invalid_limit_length"},
		{limitBody(100, 800, 91, "person_asked"), "invalid_limit_length"},
		{limitBody(100, 800, 7, "reason_withheld"), "invalid_limit_reason"},
		{limitBody(100, 800, 7, ""), "invalid_limit_reason"},
		{limitBody(100, 800, 7, "abuse"), "invalid_limit_reason"},
		{limitBody(int(usual.Hour)-1, 2000, 7, "abuse"), "invalid_limit_reason"},
		{limitBody(int(usual.Hour)+1, int(usual.Day)-1, 7, "account_takeover"), "invalid_limit_reason"},
	} {
		w.refused(w.owner, http.MethodPost, "mail-limit", attempt.body, http.StatusBadRequest, attempt.code)
	}
	w.refused(w.owner, http.MethodPost, "mail-limit", limitBody(int(usual.Hour), int(usual.Day), 7, "person_asked"), http.StatusConflict, "usual_limit")
	w.must(w.support, http.MethodPost, "mail-outbound", map[string]any{"reason": "abuse"})
	w.refused(w.owner, http.MethodPost, "mail-limit", good, http.StatusConflict, "mail_paused")
	w.refused(w.owner, http.MethodPost, "mail-limit", limitBody(int(usual.Hour)-1, 2000, 7, "person_asked"), http.StatusConflict, "mail_paused")
	if state := w.sending(); state.Limit != usual {
		t.Fatalf("a refused limit was stored: %+v", state)
	}
	w.must(w.owner, http.MethodPost, "mail-limit", limitBody(int(usual.Hour)-1, int(usual.Day)-1, 7, "abuse"))
}

func TestLimitFailsWhenThePersonCannotBeTold(t *testing.T) {
	w := newMailControlsEnv(t, "limit-untold", func(config *Config) { config.EmailSender = &syncEmailRecorder{} })
	w.refused(w.owner, http.MethodPost, "mail-limit", limitBody(5, 10, 1, "abuse"), http.StatusServiceUnavailable, "email_unavailable")
	if state := w.sending(); state.EndsAt != nil {
		t.Fatalf("an unannounced limit was stored: %+v", state)
	}
}

type breakingSender struct {
	supportQueuedEmail
	noticed []int
}

func (s *breakingSender) SendAccountEmailTx(ctx context.Context, tx *sql.Tx, message AccountEmail) error {
	if err := s.supportQueuedEmail.SendAccountEmailTx(ctx, tx, message); err != nil {
		return err
	}
	var notices int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_account_notices WHERE account_id = $1`, message.AccountID).Scan(&notices); err != nil {
		return err
	}
	s.noticed = append(s.noticed, notices)
	return errors.New("fictional outbox outage")
}

func TestLimitIsUndoneWhenTheNoticeFailsHalfway(t *testing.T) {
	sender := &breakingSender{}
	w := newMailControlsEnv(t, "limit-halfway", func(config *Config) { config.EmailSender = sender })
	sender.db = w.db
	for _, body := range []map[string]any{limitBody(5, 10, 1, "abuse"), limitBody(100, 800, 1, "person_asked")} {
		audits, tried := w.audits(), len(sender.noticed)
		if recorder := w.call(w.owner, http.MethodPost, "mail-limit", body); recorder.Code < http.StatusInternalServerError {
			t.Fatalf("a limit without a notice = %d %s", recorder.Code, recorder.Body)
		}
		if len(sender.noticed) != tried+1 || sender.noticed[tried] != 1 {
			t.Fatalf("the notice was not stored inside the change: %v", sender.noticed)
		}
		if notices, err := w.accounts.ListNotices(context.Background(), w.account); err != nil || len(notices) != 0 {
			t.Fatalf("an account notice stayed after the change failed: %+v %v", notices, err)
		}
		if emails, records := len(w.outboxRows(w.email)), w.audits()-audits; emails != 0 || records != 0 {
			t.Fatalf("%d emails and %d records stayed after the notice failed", emails, records)
		}
		if state := w.sending(); state.EndsAt != nil {
			t.Fatalf("a limit stayed after the notice failed: %+v", state)
		}
	}
}

func (w *withheldEnv) whileWaiting(method, path string, body any, change string) {
	w.t.Helper()
	tx, err := w.db.BeginTx(context.Background(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(context.Background(), `SELECT 1 FROM sesame_mail_mailboxes WHERE account_id = $1 FOR UPDATE`, w.account); err != nil {
		w.t.Fatal(err)
	}
	var holder int
	if err := tx.QueryRowContext(context.Background(), `SELECT pg_backend_pid()`).Scan(&holder); err != nil {
		w.t.Fatal(err)
	}
	answer := make(chan *httptest.ResponseRecorder, 1)
	go func() { answer <- w.call(w.owner, method, path, body) }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var waiting int
		if err := w.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, holder).Scan(&waiting); err != nil {
			w.t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			w.t.Fatal("the change never waited for the mailbox")
		}
	}
	if _, err := tx.ExecContext(context.Background(), change, w.account); err != nil {
		w.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
	if recorder := <-answer; recorder.Code != http.StatusNoContent {
		w.t.Fatalf("%s %s = %d %s", method, path, recorder.Code, recorder.Body)
	}
}

func TestResumeThatWaitedStillEndsAnOlderRaisedLimit(t *testing.T) {
	w := newMailControlsEnv(t, "resume-waited")
	usual := w.sending().Usual
	w.must(w.support, http.MethodPost, "mail-outbound", map[string]any{"reason": "abuse"})
	w.whileWaiting(http.MethodDelete, "mail-outbound", nil, `
		UPDATE sesame_mail_mailboxes SET outbound_limit_hour = 100, outbound_limit_day = 800,
			outbound_limit_set_at = statement_timestamp(), outbound_limit_until = statement_timestamp() + INTERVAL '7 days'
		WHERE account_id = $1`)
	if state := w.sending(); state.Limit != usual {
		t.Fatalf("a raised limit survived a later resume: %+v", state)
	}
}

func TestLimitThatWaitedForAResumeIsTheOnePromised(t *testing.T) {
	w := newMailControlsEnv(t, "limit-waited")
	w.whileWaiting(http.MethodPost, "mail-limit", limitBody(100, 800, 7, "person_asked"), `UPDATE sesame_mail_mailboxes SET outbound_resumed_at = statement_timestamp() WHERE account_id = $1`)
	if state := w.sending(); state.Limit != (maildir.RecipientLimits{Hour: 100, Day: 800}) {
		t.Fatalf("the person was promised 100 and 800 but has %+v", state)
	}
}

func TestResumingAnOpenMailboxKeepsTheRaisedLimit(t *testing.T) {
	w := newMailControlsEnv(t, "resume-twice")
	w.must(w.support, http.MethodPost, "mail-outbound", map[string]any{"reason": "abuse"})
	w.must(w.support, http.MethodDelete, "mail-outbound", nil)
	w.must(w.owner, http.MethodPost, "mail-limit", limitBody(100, 800, 7, "person_asked"))
	w.must(w.support, http.MethodDelete, "mail-outbound", nil)
	if state := w.sending(); state.Limit != (maildir.RecipientLimits{Hour: 100, Day: 800}) {
		t.Fatalf("a second resume changed the limit: %+v", state)
	}
	if w.audited("mail.outbound.resume", `{"unchanged":true}`) != 1 {
		t.Fatal("the second resume is not recorded as unchanged")
	}
}

func TestAdminPausesOutgoingMailForEveryone(t *testing.T) {
	w := newMailControlsEnv(t, "pause-all")
	call := func(actor adminstore.Account, at time.Time, method string, body any, status int, code string) {
		t.Helper()
		recorder := w.adminCall(actor, at, method, outgoingPausePath, body)
		if recorder.Code != status || (code != "" && errorCode(t, recorder) != code) {
			t.Fatalf("%s %v = %d %s, want %d %s", method, body, recorder.Code, recorder.Body, status, code)
		}
	}
	now := time.Now().UTC()
	ops := w.seedAdmin("pause-all-ops", adminstore.RoleOps)
	records := func(actor adminstore.Account) int {
		t.Helper()
		return w.countSince(w.started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND action LIKE 'mail.outgoing.%' AND admin_id = $2`, actor.ID)
	}
	call(ops, now, http.MethodPost, map[string]any{"hours": 1}, http.StatusForbidden, "admin_forbidden")
	call(w.support, now, http.MethodPost, map[string]any{"hours": 1}, http.StatusForbidden, "admin_forbidden")
	call(w.owner, now.Add(-time.Hour), http.MethodPost, map[string]any{"hours": 1}, http.StatusForbidden, "admin_step_up_required")
	for _, hours := range []int{-1, 0, 2, 25} {
		call(w.owner, now, http.MethodPost, map[string]any{"hours": hours}, http.StatusBadRequest, "invalid_pause_length")
	}
	if w.pauseAnswer(ops) != nil {
		t.Fatal("a refused pause was stored")
	}
	for _, actor := range []adminstore.Account{ops, w.support, w.owner} {
		if count := records(actor); count != 0 {
			t.Fatalf("refused pauses left %d audit records for %s", count, actor.Role)
		}
	}
	call(w.owner, now, http.MethodPost, map[string]any{"hours": 24}, http.StatusNoContent, "")
	first := w.pauseAnswer(ops)
	if first == nil || time.Until(first.EndsAt).Round(time.Minute) != 24*time.Hour {
		t.Fatalf("pause = %+v", first)
	}
	for _, role := range []adminstore.Role{adminstore.RoleOps, adminstore.RoleSupport, adminstore.RoleBilling, adminstore.RoleReadonly} {
		actor := w.seedAdmin("pause-all-end-"+string(role), role)
		call(actor, now, http.MethodDelete, nil, http.StatusForbidden, "admin_forbidden")
		if count := records(actor); count != 0 {
			t.Fatalf("a refused %s left %d audit records", role, count)
		}
	}
	call(w.owner, now.Add(-time.Hour), http.MethodDelete, nil, http.StatusForbidden, "admin_step_up_required")
	if kept := w.pauseAnswer(ops); kept == nil || !kept.EndsAt.Equal(first.EndsAt) {
		t.Fatalf("a refused end changed the pause: %+v, first %+v", kept, first)
	}
	call(w.owner, now, http.MethodPost, map[string]any{"hours": 1}, http.StatusNoContent, "")
	second := w.pauseAnswer(ops)
	if second == nil || !second.StartedAt.Equal(first.StartedAt) || time.Until(second.EndsAt).Round(time.Minute) != time.Hour {
		t.Fatalf("changed pause = %+v, first %+v", second, first)
	}
	w.exec(`UPDATE sesame_mail_outgoing_pause SET started_at = NOW() - INTERVAL '3 hours', set_at = NOW() - INTERVAL '2 hours', ends_at = NOW() - INTERVAL '1 hour'`)
	if w.pauseAnswer(ops) != nil {
		t.Fatal("an ended pause is still shown")
	}
	call(w.owner, now, http.MethodDelete, nil, http.StatusNotFound, "admin_record_not_found")
	call(w.owner, now, http.MethodPost, map[string]any{"hours": 3}, http.StatusNoContent, "")
	if third := w.pauseAnswer(ops); third == nil || time.Since(third.StartedAt) > time.Minute {
		t.Fatalf("a new pause kept the old start: %+v", third)
	}
	call(w.owner, now, http.MethodDelete, nil, http.StatusNoContent, "")
	if w.pauseAnswer(ops) != nil {
		t.Fatal("the pause did not end")
	}
	call(w.owner, now, http.MethodDelete, nil, http.StatusNotFound, "admin_record_not_found")
	if paused, resumed := w.countSince(w.started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'mail.outgoing.pause' AND admin_id = $2`, w.owner.ID), w.countSince(w.started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND action = 'mail.outgoing.resume' AND admin_id = $2`, w.owner.ID); paused != 3 || resumed != 1 {
		t.Fatalf("audit = %d pauses and %d ends", paused, resumed)
	}
}

func TestPeopleHeldBackNeedsPeoplePermission(t *testing.T) {
	w := newMailControlsEnv(t, "held-back")
	list := func(actor adminstore.Account) (int, []adminstore.HeldBackPerson) {
		t.Helper()
		recorder := w.adminCall(actor, time.Now().UTC(), http.MethodGet, "/v1/admin/mail/people", nil)
		var answer struct {
			People []adminstore.HeldBackPerson `json:"people"`
		}
		if recorder.Code == http.StatusOK {
			if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
				t.Fatal(err)
			}
		}
		var mine []adminstore.HeldBackPerson
		for _, person := range answer.People {
			if person.AccountID == w.account {
				mine = append(mine, person)
			}
		}
		return recorder.Code, mine
	}
	if code, _ := list(w.seedAdmin("held-back-ops", adminstore.RoleOps)); code != http.StatusForbidden {
		t.Fatalf("ops read the people list: %d", code)
	}
	if code, mine := list(w.support); code != http.StatusOK || len(mine) != 0 {
		t.Fatalf("before = %d %+v", code, mine)
	}
	w.must(w.owner, http.MethodPost, "mail-limit", limitBody(5, 10, 1, "abuse"))
	if _, mine := list(w.support); len(mine) != 1 || mine[0].Paused || mine[0].LimitUntil == nil || mine[0].Email != w.email {
		t.Fatalf("limited = %+v", mine)
	}
	w.must(w.support, http.MethodPost, "mail-outbound", map[string]any{"reason": "abuse"})
	if _, mine := list(w.support); len(mine) != 1 || !mine[0].Paused || mine[0].PausedReason != "staff_abuse" {
		t.Fatalf("paused = %+v", mine)
	}
	w.must(w.support, http.MethodDelete, "mail-outbound", nil)
	end := time.Now().UTC().Add(3 * time.Hour).Truncate(time.Minute)
	w.must(w.owner, http.MethodPost, "mail-outbound", withheldUntil(end))
	if _, mine := list(w.support); len(mine) != 1 || !mine[0].Paused || mine[0].PausedUntil == nil || !mine[0].PausedUntil.Equal(end) {
		t.Fatalf("paused until %s = %+v", end, mine)
	}
	w.must(w.owner, http.MethodDelete, "mail-outbound", nil)
	w.exec(`UPDATE sesame_mail_mailboxes SET outbound_limit_set_at = NOW() - INTERVAL '2 days', outbound_limit_until = NOW() - INTERVAL '1 day' WHERE account_id = $1`, w.account)
	if _, mine := list(w.support); len(mine) != 0 {
		t.Fatalf("after the end = %+v", mine)
	}
}

func (w *withheldEnv) heldPage(after string) ([]adminstore.HeldBackPerson, string) {
	w.t.Helper()
	recorder := w.adminCall(w.support, time.Now().UTC(), http.MethodGet, "/v1/admin/mail/people?after="+after, nil)
	var answer struct {
		People []adminstore.HeldBackPerson `json:"people"`
		Next   string                      `json:"next"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil || recorder.Code != http.StatusOK {
		w.t.Fatalf("page after %q = %d %s %v", after, recorder.Code, recorder.Body, err)
	}
	if len(answer.People) > 100 || (answer.Next != "" && len(answer.People) != 100) {
		w.t.Fatalf("page after %q has %d people, next %q", after, len(answer.People), answer.Next)
	}
	return answer.People, answer.Next
}

func TestPeopleHeldBackComeInPages(t *testing.T) {
	w := newMailControlsEnv(t, "held-pages")
	const more = 101
	for index := range more {
		id := fmt.Sprintf("held-pages-%03d", index)
		w.seedAccount(id, false)
		w.seedMailbox(id)
	}
	setups := map[string]string{
		"each limited at another time, the newest last by name": `UPDATE sesame_mail_mailboxes SET outbound_enabled = TRUE, outbound_paused_reason = NULL, outbound_paused_at = NULL, outbound_limit_hour = 5, outbound_limit_day = 10, outbound_limit_set_at = NOW() - (1000 - RIGHT(account_id, 3)::int) * INTERVAL '1 second', outbound_limit_until = NOW() + INTERVAL '1 day' WHERE account_id LIKE 'held-pages-___'`,
		"paused at one time":               `UPDATE sesame_mail_mailboxes SET outbound_enabled = FALSE, outbound_paused_reason = 'staff_abuse', outbound_paused_at = NOW() WHERE account_id LIKE 'held-pages-___'`,
		"paused without a time":            `UPDATE sesame_mail_mailboxes SET outbound_enabled = FALSE, outbound_paused_reason = 'staff_abuse', outbound_paused_at = NULL WHERE account_id LIKE 'held-pages-___'`,
		"one lower after a hundred paused": `UPDATE sesame_mail_mailboxes SET outbound_enabled = account_id > 'held-pages-099', outbound_paused_reason = CASE WHEN account_id > 'held-pages-099' THEN NULL ELSE 'staff_abuse' END, outbound_paused_at = CASE WHEN account_id > 'held-pages-099' THEN NULL ELSE NOW() END, outbound_limit_hour = 5, outbound_limit_day = 10, outbound_limit_set_at = NOW() - RIGHT(account_id, 3)::int * INTERVAL '1 microsecond', outbound_limit_until = NOW() + INTERVAL '1 day' WHERE account_id LIKE 'held-pages-___'`,
	}
	for name, setup := range setups {
		w.exec(setup)
		seen, pages := map[string]int{}, 0
		for after := ""; pages == 0 || after != ""; pages++ {
			var people []adminstore.HeldBackPerson
			people, after = w.heldPage(after)
			for _, person := range people {
				seen[person.AccountID]++
			}
		}
		if pages < 2 {
			t.Fatalf("%s: %d pages", name, pages)
		}
		for index := range more {
			if id := fmt.Sprintf("held-pages-%03d", index); seen[id] != 1 {
				t.Errorf("%s: %s was listed %d times", name, id, seen[id])
			}
		}
	}
	for _, after := range []string{"0", "2_1_held", "0__held", "0_1_", "0_-1_held", "0_1_held%20back", "0_99999999999999999_held", "0_1_%ff", "two"} {
		if recorder := w.adminCall(w.support, time.Now().UTC(), http.MethodGet, "/v1/admin/mail/people?after="+after, nil); recorder.Code != http.StatusBadRequest || errorCode(t, recorder) != "invalid_page" {
			t.Errorf("after %s = %d %s", after, recorder.Code, recorder.Body)
		}
	}
	w.heldPage("1_9999999999999999_held")
}

func TestNobodyIsSkippedWhenALimitEndsBetweenPages(t *testing.T) {
	w := newMailControlsEnv(t, "held-ending")
	const more = 101
	for index := range more {
		id := fmt.Sprintf("held-ending-%03d", index)
		w.seedAccount(id, false)
		w.seedMailbox(id)
	}
	w.exec(`UPDATE sesame_mail_mailboxes SET outbound_enabled = TRUE, outbound_paused_reason = NULL, outbound_paused_at = NULL, outbound_limit_hour = 5, outbound_limit_day = 10, outbound_limit_set_at = NOW(), outbound_limit_until = NOW() + INTERVAL '1 day' WHERE account_id LIKE 'held-ending-___'`)
	seen := map[string]bool{}
	people, after := w.heldPage("")
	for _, person := range people {
		seen[person.AccountID] = true
	}
	if after == "" {
		t.Fatal("there is no second page")
	}
	w.exec(`UPDATE sesame_mail_mailboxes SET outbound_limit_set_at = NOW() - INTERVAL '2 days', outbound_limit_until = NOW() - INTERVAL '1 day' WHERE account_id = 'held-ending-000'`)
	for after != "" {
		people, after = w.heldPage(after)
		for _, person := range people {
			seen[person.AccountID] = true
		}
	}
	for index := range more {
		if id := fmt.Sprintf("held-ending-%03d", index); !seen[id] {
			t.Errorf("%s was skipped", id)
		}
	}
}

func TestEachPageOfPeopleIsRecordedOnce(t *testing.T) {
	w := newMailControlsEnv(t, "held-audit")
	const more = 101
	for index := range more {
		id := fmt.Sprintf("held-audit-%03d", index)
		w.seedAccount(id, false)
		w.seedMailbox(id)
	}
	w.exec(`UPDATE sesame_mail_mailboxes SET outbound_enabled = FALSE, outbound_paused_reason = 'staff_abuse', outbound_paused_at = NOW() WHERE account_id LIKE 'held-audit-___'`)
	w.support = w.seedAdmin(fmt.Sprintf("held-audit-reader-%d", time.Now().UnixNano()), adminstore.RoleSupport)
	var last, next string
	for range 2 {
		people, after := w.heldPage("")
		last, next = people[len(people)-1].AccountID, after
		w.heldPage(next)
	}
	records := func(detail string) int {
		return w.countSince(w.started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND admin_id = $2 AND action = 'mail.people.list' AND detail = $3::jsonb`, w.support.ID, detail)
	}
	if first, second := records(`{}`), records(fmt.Sprintf(`{"after":%q}`, last)); first != 1 || second != 1 {
		t.Fatalf("records = %d for the first page and %d for the second", first, second)
	}
}
