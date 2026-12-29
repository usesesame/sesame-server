package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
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
	if !strings.HasPrefix(subject, "Your Sesame sending limit is higher until ") || !strings.Contains(body, "100 recipients outside Sesame in 60 minutes and 800 in 24 hours") || strings.Contains(body, "restriction") {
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
	if subject != "Statement of reasons: the sending limit on your Sesame account was lowered" {
		t.Fatalf("subject = %q", subject)
	}
	for _, want := range []string{"5 recipients outside Sesame in 60 minutes and 10 in 24 hours", "ends by itself on", "applies worldwide", "Ground: Sesame Terms of Use", "Fictional facts about bulk mail.", "How to contest this decision", "judicial redress"} {
		if !strings.Contains(text, want) {
			t.Errorf("the statement lacks %q: %s", want, text)
		}
	}
	if w.audited("mail.limit.set", `{"lowered":true,"source":"own_initiative","hasDetails":true}`) != 1 || w.audited("mail.limit.set", `{"details":"Fictional facts about bulk mail."}`) != 0 {
		t.Fatal("the audit record is wrong")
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
	} {
		w.refused(w.owner, http.MethodPost, "mail-limit", attempt.body, http.StatusBadRequest, attempt.code)
	}
	w.refused(w.owner, http.MethodPost, "mail-limit", limitBody(int(usual.Hour), int(usual.Day), 7, "person_asked"), http.StatusConflict, "usual_limit")
	w.must(w.support, http.MethodPost, "mail-outbound", map[string]any{"reason": "abuse"})
	w.refused(w.owner, http.MethodPost, "mail-limit", good, http.StatusConflict, "mail_paused")
	if state := w.sending(); state.Limit != usual {
		t.Fatalf("a refused limit was stored: %+v", state)
	}
}

func TestLimitFailsWhenThePersonCannotBeTold(t *testing.T) {
	w := newMailControlsEnv(t, "limit-untold", func(config *Config) { config.EmailSender = &syncEmailRecorder{} })
	w.refused(w.owner, http.MethodPost, "mail-limit", limitBody(5, 10, 1, "abuse"), http.StatusServiceUnavailable, "email_unavailable")
	if state := w.sending(); state.EndsAt != nil {
		t.Fatalf("an unannounced limit was stored: %+v", state)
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
	call(ops, now, http.MethodPost, map[string]any{"hours": 1}, http.StatusForbidden, "admin_forbidden")
	call(w.support, now, http.MethodPost, map[string]any{"hours": 1}, http.StatusForbidden, "admin_forbidden")
	call(w.owner, now.Add(-time.Hour), http.MethodPost, map[string]any{"hours": 1}, http.StatusForbidden, "admin_step_up_required")
	for _, hours := range []int{-1, 0, 2, 25} {
		call(w.owner, now, http.MethodPost, map[string]any{"hours": hours}, http.StatusBadRequest, "invalid_pause_length")
	}
	if w.pauseAnswer(ops) != nil {
		t.Fatal("a refused pause was stored")
	}
	call(w.owner, now, http.MethodPost, map[string]any{"hours": 24}, http.StatusNoContent, "")
	first := w.pauseAnswer(ops)
	if first == nil || time.Until(first.EndsAt).Round(time.Minute) != 24*time.Hour {
		t.Fatalf("pause = %+v", first)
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
	w.exec(`UPDATE sesame_mail_mailboxes SET outbound_limit_set_at = NOW() - INTERVAL '2 days', outbound_limit_until = NOW() - INTERVAL '1 day' WHERE account_id = $1`, w.account)
	if _, mine := list(w.support); len(mine) != 0 {
		t.Fatalf("after the end = %+v", mine)
	}
}
