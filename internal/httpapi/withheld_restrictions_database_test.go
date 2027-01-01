package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/testdb"
)

var withheldMeasures = map[string]adminstore.Measure{
	"suspend":       adminstore.MeasureSuspension,
	"mail-outbound": adminstore.MeasureMailPause,
}

type withheldEnv struct {
	*syncHostEnv
	account string
	email   string
	owner   adminstore.Account
	support adminstore.Account
	started time.Time
}

func newWithheldEnv(t *testing.T, account string, options ...func(*Config)) *withheldEnv {
	t.Helper()
	queued := &lateQueuedEmail{}
	env := newSyncHostEnv(t, append([]func(*Config){func(config *Config) {
		config.EmailSender, config.LiftsEndedRestrictions = queued, true
	}}, options...)...)
	queued.db = env.db
	return withheldAccount(env, account)
}

func withheldAccount(env *syncHostEnv, account string) *withheldEnv {
	env.t.Helper()
	w := &withheldEnv{syncHostEnv: env, account: account, email: account + "@example.invalid", started: time.Now().UTC().Add(-time.Second)}
	env.seedAccount(account, false)
	env.seedMailbox(account)
	w.exec(`UPDATE sesame_mail_mailboxes SET outbound_enabled = TRUE, outbound_paused_reason = NULL, outbound_paused_at = NULL WHERE account_id = $1`, account)
	env.forgetOutbox(w.email)
	env.forgetOutbox(account + "@mail.example.invalid")
	w.owner = env.seedAdmin(account+"-owner", adminstore.RoleSuper)
	w.support = env.seedAdmin(account+"-support", adminstore.RoleSupport)
	return w
}

func (w *withheldEnv) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.db.ExecContext(context.Background(), query, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *withheldEnv) call(actor adminstore.Account, method, path string, body any) *httptest.ResponseRecorder {
	w.t.Helper()
	return w.adminCall(actor, time.Now().UTC(), method, "/v1/admin/users/"+w.account+"/"+path, body)
}

func (w *withheldEnv) must(actor adminstore.Account, method, path string, body any) {
	w.t.Helper()
	if rec := w.call(actor, method, path, body); rec.Code != http.StatusNoContent {
		w.t.Fatalf("%s %s %v = %d %s", method, path, body, rec.Code, rec.Body.String())
	}
}

func (w *withheldEnv) refused(actor adminstore.Account, method, path string, body any, status int, code string) {
	w.t.Helper()
	before, mails, audits := w.state(), len(w.outboxRows(w.email)), w.audits()
	if rec := w.call(actor, method, path, body); rec.Code != status || errorCode(w.t, rec) != code {
		w.t.Fatalf("%s %s %v = %d %s, want %d %s", method, path, body, rec.Code, rec.Body.String(), status, code)
	}
	if after := w.state(); after != before || len(w.outboxRows(w.email)) != mails || w.audits() != audits {
		w.t.Fatalf("a refused %s %s %v changed %q to %q, or sent or recorded something", method, path, body, before, after)
	}
}

func (w *withheldEnv) audits() int {
	w.t.Helper()
	return w.countSince(w.started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND target_id = $2`, w.account)
}

func (w *withheldEnv) state() string {
	w.t.Helper()
	var suspended, paused string
	var until, pausedUntil sql.NullTime
	if err := w.db.QueryRowContext(context.Background(), `
		SELECT CASE WHEN a.suspended_at IS NULL THEN 'open' ELSE COALESCE(a.suspended_reason, 'none') END, a.suspended_until,
			CASE WHEN m.outbound_enabled THEN 'open' ELSE COALESCE(m.outbound_paused_reason, 'none') END, m.outbound_paused_until
		FROM sesame_accounts a JOIN sesame_mail_mailboxes m ON m.account_id = a.id
		WHERE a.id = $1`, w.account).Scan(&suspended, &until, &paused, &pausedUntil); err != nil {
		w.t.Fatal(err)
	}
	end := func(at sql.NullTime) string {
		if !at.Valid {
			return "-"
		}
		return at.Time.UTC().Format(time.RFC3339)
	}
	return strings.Join([]string{suspended, end(until), paused, end(pausedUntil)}, " ")
}

func (w *withheldEnv) reachEnd() {
	w.t.Helper()
	w.exec(`UPDATE sesame_accounts SET suspended_until = NOW() - INTERVAL '1 second' WHERE id = $1 AND suspended_until IS NOT NULL`, w.account)
	w.exec(`UPDATE sesame_mail_mailboxes SET outbound_paused_until = NOW() - INTERVAL '1 second' WHERE account_id = $1 AND outbound_paused_until IS NOT NULL`, w.account)
}

func (w *withheldEnv) lift() (int, int, error) {
	w.t.Helper()
	return adminstore.LiftEndedRestrictions(context.Background(), w.db, time.Now().UTC())
}

func (w *withheldEnv) tell(want int) {
	w.t.Helper()
	if sent, failed, err := adminstore.SendOwedNotices(context.Background(), w.db, w.teller()); sent != want || failed != 0 || err != nil {
		w.t.Fatalf("owed notices = %d %d %v, want %d", sent, failed, err, want)
	}
}

func (w *withheldEnv) audited(action, detail string) int {
	w.t.Helper()
	return w.countSince(w.started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND target_id = $2 AND action = $3 AND detail @> $4::jsonb`, w.account, action, detail)
}

func (w *withheldEnv) teller() adminstore.RestrictionTeller {
	return WithheldRestrictionNews(supportQueuedEmail{db: w.db}, nil, "https://account.example.invalid")
}

func (w *withheldEnv) lastMail() (string, string) {
	w.t.Helper()
	var subject, body string
	if err := w.db.QueryRowContext(context.Background(), `SELECT subject, body FROM sesame_email_outbox WHERE to_email = $1 ORDER BY created_at DESC, id DESC LIMIT 1`, w.email).Scan(&subject, &body); err != nil {
		w.t.Fatal(err)
	}
	return subject, body
}

func withheldUntil(until time.Time) map[string]any {
	return map[string]any{"reason": "reason_withheld", "endsAt": until.UTC().Format(time.RFC3339)}
}

func inHours(hours int) time.Time {
	return time.Now().UTC().Add(time.Duration(hours) * time.Hour).Truncate(time.Minute)
}

func TestOnlyTheOwnerSetsExtendsChangesOrLiftsAWithheldRestriction(t *testing.T) {
	w := newWithheldEnv(t, "held-owner")
	stale := time.Now().UTC().Add(-time.Hour)
	for path := range withheldMeasures {
		w.refused(w.support, http.MethodPost, path, withheldUntil(inHours(24)), http.StatusForbidden, "owner_only_restriction")
		w.must(w.owner, http.MethodPost, path, withheldUntil(inHours(24)))
		later := map[string]any{"endsAt": inHours(72)}
		w.refused(w.support, http.MethodPost, path+"/extend", later, http.StatusForbidden, "owner_only_restriction")
		w.refused(w.support, http.MethodPost, path, map[string]any{"reason": "abuse"}, http.StatusForbidden, "owner_only_restriction")
		w.refused(w.support, http.MethodDelete, path, nil, http.StatusForbidden, "owner_only_restriction")
		for method, target := range map[string]string{http.MethodPost: path + "/extend", http.MethodDelete: path} {
			before := w.state()
			if rec := w.adminCall(w.owner, stale, method, "/v1/admin/users/"+w.account+"/"+target, later); rec.Code == http.StatusNoContent || w.state() != before {
				t.Fatalf("%s %s without a fresh step-up = %d", method, target, rec.Code)
			}
		}
		w.must(w.owner, http.MethodPost, path+"/extend", later)
		w.must(w.owner, http.MethodDelete, path, nil)
	}
	if got := w.state(); got != "open - open -" {
		t.Fatalf("state after the owner lifted both = %q", got)
	}
	for _, action := range []string{"user.suspend", "user.suspend.extend", "user.unsuspend", "mail.outbound.pause", "mail.outbound.extend", "mail.outbound.resume"} {
		if got := w.countSince(w.started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND target_id = $2 AND action = $3 AND admin_id = $4`, w.account, action, w.owner.ID); got != 1 {
			t.Fatalf("%s has %d audit entries, want 1", action, got)
		}
	}
}

func TestAWithheldRestrictionAlwaysNeedsAnEndInRange(t *testing.T) {
	w := newWithheldEnv(t, "held-range")
	for path := range withheldMeasures {
		for name, body := range map[string]map[string]any{
			"no end":                     {"reason": "reason_withheld"},
			"a past end":                 withheldUntil(inHours(-1)),
			"over 48 hours":              withheldUntil(time.Now().Add(48*time.Hour + 2*time.Minute)),
			"another reason with an end": {"reason": "abuse", "endsAt": inHours(24)},
		} {
			t.Logf("%s with %s", path, name)
			w.refused(w.owner, http.MethodPost, path, body, http.StatusBadRequest, "invalid_restriction_end")
		}
		for _, extra := range []string{"source", "details"} {
			body := withheldUntil(inHours(24))
			body[extra] = "notice"
			w.refused(w.owner, http.MethodPost, path, body, http.StatusBadRequest, "invalid_statement_details")
		}
		w.refused(w.owner, http.MethodPost, path+"/extend", map[string]any{"endsAt": inHours(24)}, http.StatusConflict, "nothing_to_extend")

		first := inHours(47)
		w.must(w.owner, http.MethodPost, path, withheldUntil(first))
		w.refused(w.owner, http.MethodPost, path, withheldUntil(inHours(46)), http.StatusConflict, "restriction_active")
		for name, until := range map[string]time.Time{"the same end": first, "an earlier end": inHours(24), "over 30 days": time.Now().Add(30*24*time.Hour + 2*time.Minute)} {
			t.Logf("extend %s to %s", path, name)
			w.refused(w.owner, http.MethodPost, path+"/extend", map[string]any{"endsAt": until}, http.StatusBadRequest, "invalid_restriction_end")
		}
		w.must(w.owner, http.MethodPost, path+"/extend", map[string]any{"endsAt": inHours(30*24 - 1)})
		w.refused(w.owner, http.MethodPost, path+"/extend", map[string]any{"endsAt": inHours(31 * 24)}, http.StatusBadRequest, "invalid_restriction_end")
		w.reachEnd()
		w.refused(w.owner, http.MethodPost, path+"/extend", map[string]any{"endsAt": inHours(24)}, http.StatusConflict, "nothing_to_extend")
	}
}

func TestAWithheldReasonNeverCoversAnotherRestriction(t *testing.T) {
	w := newWithheldEnv(t, "held-other")
	for path := range withheldMeasures {
		w.must(w.support, http.MethodPost, path, map[string]any{"reason": "abuse"})
		w.refused(w.owner, http.MethodPost, path, withheldUntil(inHours(24)), http.StatusConflict, "restriction_active")
		w.refused(w.owner, http.MethodPost, path+"/extend", map[string]any{"endsAt": inHours(24)}, http.StatusConflict, "nothing_to_extend")
	}
	if got := w.state(); got != "abuse - staff_abuse -" {
		t.Fatalf("state = %q", got)
	}
}

func TestThePersonIsToldWhenAWithheldRestrictionStartsIsExtendedAndEnds(t *testing.T) {
	w := newWithheldEnv(t, "held-told")
	for path, words := range map[string][3]string{
		"suspend":       {"We have suspended your Sesame account", "extended the suspension of your Sesame account", "The suspension of your Sesame account has ended"},
		"mail-outbound": {"We have paused outgoing mail from your Sesame Mail address. Mail sent to you still arrives.", "extended the pause on outgoing mail", "The pause on outgoing mail from your Sesame Mail address has ended"},
	} {
		startedAt := func() time.Time {
			t.Helper()
			var started time.Time
			if err := w.db.QueryRowContext(context.Background(), map[string]string{
				"suspend":       `SELECT suspended_at FROM sesame_accounts WHERE id = $1`,
				"mail-outbound": `SELECT outbound_paused_at FROM sesame_mail_mailboxes WHERE account_id = $1`,
			}[path], w.account).Scan(&started); err != nil {
				t.Fatal(err)
			}
			return started.UTC()
		}
		told := func(step int, until time.Time) string {
			t.Helper()
			subject, body := w.lastMail()
			wants := []string{words[step], "ask for a review", "Sesame support at the link below", "Communications Regulatory Authority of the Republic of Lithuania (RRT)", "judicial redress before a competent court"}
			if step < 2 {
				end := until.Format("2 January 2006 at 15:04 UTC")
				if step == 1 {
					wants = append(wants, "started on "+startedAt().Format("2 January 2006 at 15:04 UTC")+". It now", "We can extend it more than once, and there is no fixed total limit.")
				}
				wants = append(wants, "ends by itself on "+end+".", "applies worldwide", "A person made this decision, and we can't give you the reason now. A reason is sometimes withheld for a security check, someone's safety or a legal duty.")
				if !strings.HasSuffix(subject, "until "+end) {
					t.Fatalf("subject = %q, want the end %s", subject, end)
				}
			}
			for _, want := range wants {
				if !strings.Contains(body, want) {
					t.Fatalf("%s step %d is missing %q: %s", path, step, want, body)
				}
			}
			for _, hint := range []string{"order", "police", "prosecutor", "investigat", "authorities", "confidential"} {
				if strings.Contains(strings.ToLower(subject+" "+body), hint) {
					t.Fatalf("%s step %d hints at a cause with %q: %s", path, step, hint, body)
				}
			}
			return subject + "\n" + body
		}
		before := len(w.outboxRows(w.email))
		first, extended := inHours(24), inHours(200)
		w.must(w.owner, http.MethodPost, path, withheldUntil(first))
		told(0, first)
		w.must(w.owner, http.MethodPost, path+"/extend", map[string]any{"endsAt": extended})
		told(1, extended)
		if path == "suspend" {
			if statement, found, err := w.accounts.LatestSuspensionStatement(context.Background(), w.account); err != nil || !found || !strings.Contains(statement.Body, words[1]) {
				t.Fatalf("the statement at sign-in = %+v %v %v", statement, found, err)
			}
		}
		w.must(w.owner, http.MethodDelete, path, nil)
		w.tell(1)
		early := told(2, time.Time{})
		w.must(w.owner, http.MethodPost, path, withheldUntil(inHours(24)))
		w.reachEnd()
		if lifted, failed, err := w.lift(); lifted != 1 || failed != 0 || err != nil {
			t.Fatalf("lift = %d %d %v", lifted, failed, err)
		}
		w.tell(1)
		if onTime := told(2, time.Time{}); onTime != early {
			t.Fatalf("an early end reads differently from a planned one:\n%s\n%s", early, onTime)
		}
		if got := len(w.outboxRows(w.email)) - before; got != 5 {
			t.Fatalf("%s sent %d emails, want 5", path, got)
		}
	}
}

func TestSomeoneWhoGetsNoEmailTheyCanReadSeesTheWithheldNoticeAtSignIn(t *testing.T) {
	for name, account := range map[string]struct {
		id         string
		hasMailbox bool
	}{
		"only a username":               {"held-nameonly", false},
		"only their own Sesame mailbox": {"held-ownmail", true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWithheldEnv(t, account.id)
			const word = "fictional held passphrase 2026"
			hash, err := accounts.HashPassword(word)
			if err != nil {
				t.Fatal(err)
			}
			w.exec(`UPDATE sesame_accounts SET email = NULL, username = $1, password_hash = $2 WHERE id = $1`, w.account, hash)
			mailed, emailed := 1, `{"statementEmailed":true}`
			if !account.hasMailbox {
				w.exec(`DELETE FROM sesame_mail_mailboxes WHERE account_id = $1`, w.account)
				mailed, emailed = 0, `{"statementEmailed":false}`
			}
			signIn := func(username, password string) *httptest.ResponseRecorder {
				t.Helper()
				return w.web(http.MethodPost, "/v1/auth/login", "", map[string]any{"username": username, "password": password})
			}
			reads := func(until time.Time) {
				t.Helper()
				rec := signIn(w.account, word)
				var answer struct {
					Error     struct{ Code string }
					Statement accounts.Notice
				}
				decodeBody(t, rec, &answer)
				if rec.Code != http.StatusLocked || answer.Error.Code != "account_suspended" {
					t.Fatalf("sign-in = %d %s", rec.Code, rec.Body.String())
				}
				end := until.Format("2 January 2006 at 15:04 UTC")
				if !strings.HasSuffix(answer.Statement.Subject, "until "+end) {
					t.Fatalf("subject = %q, want the end %s", answer.Statement.Subject, end)
				}
				for _, want := range []string{"ends by itself on " + end + ".", "we can't give you the reason now", "contact Sesame support at the link below to ask for a review", "Communications Regulatory Authority of the Republic of Lithuania (RRT)", "judicial redress before a competent court"} {
					if !strings.Contains(answer.Statement.Body, want) {
						t.Fatalf("the notice at sign-in is missing %q: %s", want, answer.Statement.Body)
					}
				}
			}
			strangerLearnsNothing := func() {
				t.Helper()
				wrong, unknown := signIn(w.account, "a stranger's wrong guess"), signIn(w.account+"-nobody", "a stranger's wrong guess")
				if wrong.Code != http.StatusUnauthorized || wrong.Code != unknown.Code || errorBody(t, wrong) != errorBody(t, unknown) {
					t.Fatalf("a wrong password = %d %s, an unknown name = %d %s", wrong.Code, wrong.Body.String(), unknown.Code, unknown.Body.String())
				}
				if strings.Contains(wrong.Body.String(), "statement") || strings.Contains(wrong.Body.String(), "suspend") {
					t.Fatalf("a wrong password reveals the restriction: %s", wrong.Body.String())
				}
			}

			first, extended := inHours(24), inHours(24*20)
			w.must(w.owner, http.MethodPost, "suspend", withheldUntil(first))
			if sent := w.outboxRows(w.account + "@mail.example.invalid"); len(sent) != mailed {
				t.Fatalf("their Sesame Mail address got %d emails, want %d", len(sent), mailed)
			}
			reads(first)
			strangerLearnsNothing()
			w.must(w.owner, http.MethodPost, "suspend/extend", map[string]any{"endsAt": extended})
			reads(extended)
			strangerLearnsNothing()
			w.exec(`UPDATE sesame_accounts SET suspended_until = NOW() - INTERVAL '1 second' WHERE id = $1`, w.account)
			if lifted, _, err := w.lift(); lifted != 1 || err != nil {
				t.Fatalf("lift = %d %v", lifted, err)
			}
			w.tell(1)
			for _, action := range []string{"user.suspend", "user.suspend.extend", "user.unsuspend.notice"} {
				if got := w.audited(action, emailed); got != 1 {
					t.Fatalf("%d %s entries say %s, want 1", got, action, emailed)
				}
			}
			if rec := signIn(w.account, word); rec.Code != http.StatusOK {
				t.Fatalf("sign-in after the end = %d %s", rec.Code, rec.Body.String())
			}
			notices, err := w.accounts.ListNotices(context.Background(), w.account)
			if err != nil || !strings.Contains(fmt.Sprint(notices), "no longer suspended") {
				t.Fatalf("notices = %+v %v", notices, err)
			}
		})
	}
}

func errorBody(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	var answer struct {
		Error struct{ Code, Message string }
	}
	decodeBody(t, recorder, &answer)
	return answer.Error.Code + " " + answer.Error.Message
}

func TestAWithheldRestrictionIsRefusedWhenThePersonCannotBeTold(t *testing.T) {
	for name, sender := range map[string]EmailSender{"no sender": nil, "non-transactional": &workEmails{}} {
		t.Run(name, func(t *testing.T) {
			w := newWithheldEnv(t, "held-untold", func(config *Config) { config.EmailSender = sender })
			for path := range withheldMeasures {
				w.refused(w.owner, http.MethodPost, path, withheldUntil(inHours(24)), http.StatusServiceUnavailable, "email_unavailable")
			}
			w.exec(`UPDATE sesame_accounts SET suspended_at = NOW(), suspended_reason = 'reason_withheld', suspended_until = NOW() + INTERVAL '1 day' WHERE id = $1`, w.account)
			w.must(w.owner, http.MethodDelete, "suspend", nil)
			tell := WithheldRestrictionNews(sender, nil, "https://account.example.invalid")
			if sent, failed, err := adminstore.SendOwedNotices(context.Background(), w.db, tell); sent != 1 || failed != 0 || err != nil {
				t.Fatalf("owed notices = %d %d %v", sent, failed, err)
			}
			if none, claimed := w.audited("user.unsuspend.notice", `{"statementEmailed":false}`), w.audited("user.unsuspend.notice", `{"statementEmailed":true}`); none == 0 || claimed != 0 {
				t.Fatal("the audit log claims an email that nobody could send")
			}
			notices, err := w.accounts.ListNotices(context.Background(), w.account)
			if err != nil || len(notices) != 1 || !strings.Contains(notices[0].Subject, "no longer suspended") {
				t.Fatalf("notices after a lift without email = %+v %v", notices, err)
			}
		})
	}
	w := newWithheldEnv(t, "held-failing", func(config *Config) { config.EmailSender = supportFailingEmail{} })
	for path := range withheldMeasures {
		w.refused(w.owner, http.MethodPost, path, withheldUntil(inHours(24)), http.StatusServiceUnavailable, "admin_action_unavailable")
	}
}

func TestEndedWithheldRestrictionsLiftByThemselves(t *testing.T) {
	w := newWithheldEnv(t, "held-ended")
	for path := range withheldMeasures {
		w.must(w.owner, http.MethodPost, path, withheldUntil(inHours(24)))
	}
	held := w.state()
	if lifted, failed, err := w.lift(); lifted != 0 || failed != 0 || err != nil || w.state() != held {
		t.Fatalf("a pass before the end = %d %d %v, state %q", lifted, failed, err, w.state())
	}
	w.reachEnd()
	mails := len(w.outboxRows(w.email))
	var group sync.WaitGroup
	totals := make([]int, 4)
	for i := range totals {
		group.Go(func() {
			totals[i], _, _ = w.lift()
			_, _, _ = adminstore.SendOwedNotices(context.Background(), w.db, w.teller())
		})
	}
	group.Wait()
	w.tell(0)
	if sum := totals[0] + totals[1] + totals[2] + totals[3]; sum != 2 || w.state() != "open - open -" {
		t.Fatalf("four passes at once lifted %v, state %q", totals, w.state())
	}
	if got := len(w.outboxRows(w.email)) - mails; got != 2 {
		t.Fatalf("four passes sent %d emails, want 2", got)
	}
	for _, action := range []string{"user.unsuspend", "mail.outbound.resume"} {
		if got := w.countSince(w.started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND target_id = $2 AND action = $3 AND admin_id IS NULL AND admin_email = ''`, w.account, action); got != 1 {
			t.Fatalf("%s has %d entries by the system, want 1", action, got)
		}
	}
	if got := w.countSince(w.started, `SELECT COUNT(*) FROM sesame_mail_mailboxes WHERE outbound_resumed_at >= $1 AND account_id = $2`, w.account); got != 1 {
		t.Fatal("the sending limits still count mail from before the pause")
	}
}

func TestTheEndNeverLiftsALaterRestriction(t *testing.T) {
	w := newWithheldEnv(t, "held-later")
	for path := range withheldMeasures {
		w.must(w.owner, http.MethodPost, path, withheldUntil(inHours(24)))
		w.must(w.owner, http.MethodPost, path, map[string]any{"reason": "abuse"})
	}
	if _, body := w.lastMail(); !strings.Contains(body, "Ground: Sesame Terms of Use") {
		t.Fatalf("the later reason was not sent: %s", body)
	}
	later := "abuse - staff_abuse -"
	if got := w.state(); got != later {
		t.Fatalf("a later reason kept the old end: %q", got)
	}
	w.exec(`UPDATE sesame_accounts SET suspended_until = NOW() - INTERVAL '1 hour' WHERE id = $1`, w.account)
	w.exec(`UPDATE sesame_mail_mailboxes SET outbound_paused_until = NOW() - INTERVAL '1 hour' WHERE account_id = $1`, w.account)
	if lifted, failed, err := w.lift(); lifted != 0 || failed != 0 || err != nil {
		t.Fatalf("lift = %d %d %v", lifted, failed, err)
	}
	if got := strings.Fields(w.state()); got[0] != "abuse" || got[2] != "staff_abuse" {
		t.Fatalf("the end lifted a later restriction: %v", got)
	}
}

func TestAnExtensionMadeWhileThePassRunsWins(t *testing.T) {
	w := newWithheldEnv(t, "held-race")
	for path, change := range map[string]string{
		"suspend":       `UPDATE sesame_accounts SET suspended_until = NOW() + INTERVAL '1 day' WHERE id = $1`,
		"mail-outbound": `UPDATE sesame_mail_mailboxes SET outbound_paused_until = NOW() + INTERVAL '1 day' WHERE account_id = $1`,
	} {
		w.must(w.owner, http.MethodPost, path, withheldUntil(inHours(24)))
		w.reachEnd()
		tx, err := w.db.BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(context.Background(), change, w.account); err != nil {
			t.Fatal(err)
		}
		done := make(chan string, 1)
		go func() {
			lifted, failed, err := w.lift()
			done <- fmt.Sprint(lifted, failed, err)
		}()
		waiting := 0
		for deadline := time.Now().Add(4 * time.Second); waiting == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if err := w.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%FOR UPDATE%'`).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
		}
		if waiting == 0 {
			t.Fatal("the pass never waited for the change")
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if got := <-done; got != "0 0 <nil>" {
			t.Fatalf("%s pass = %s", path, got)
		}
		if strings.HasPrefix(w.state(), "open") && path == "suspend" {
			t.Fatalf("state = %q", w.state())
		}
		w.must(w.owner, http.MethodDelete, path, nil)
	}
}

func TestAStuckAccountIsRetriedAndDoesNotHoldUpOthers(t *testing.T) {
	w := newWithheldEnv(t, "held-retry")
	other := withheldAccount(w.syncHostEnv, "held-retry-other")
	for _, env := range []*withheldEnv{w, other} {
		env.must(env.owner, http.MethodPost, "suspend", withheldUntil(inHours(24)))
		env.reachEnd()
	}
	held, audits := w.state(), w.audits()
	stuck, err := w.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stuck.Rollback()
	if _, err := stuck.ExecContext(context.Background(), `SELECT 1 FROM sesame_accounts WHERE id = $1 FOR UPDATE`, w.account); err != nil {
		t.Fatal(err)
	}
	lifted, failed, err := w.lift()
	if lifted != 1 || failed != 1 || err == nil || strings.Contains(err.Error(), "held-retry") {
		t.Fatalf("lift = %d %d %v", lifted, failed, err)
	}
	if w.state() != held || w.audits() != audits || !strings.HasPrefix(other.state(), "open") {
		t.Fatalf("after a failed lift = %q, the other account = %q", w.state(), other.state())
	}
	if err := stuck.Rollback(); err != nil {
		t.Fatal(err)
	}
	if lifted, failed, err := w.lift(); lifted != 1 || failed != 0 || err != nil || !strings.HasPrefix(w.state(), "open") {
		t.Fatalf("the next pass = %d %d %v, state %q", lifted, failed, err, w.state())
	}
}

func TestTheEndWinsWhileTheOutboxStaysBroken(t *testing.T) {
	w := newWithheldEnv(t, "held-outbox")
	broken := WithheldRestrictionNews(supportFailingEmail{}, nil, "https://account.example.invalid")
	halfway := func(ctx context.Context, tx *sql.Tx, accountID string, news adminstore.RestrictionNews) (bool, error) {
		if _, err := w.teller()(ctx, tx, accountID, news); err != nil {
			return false, err
		}
		return false, errors.New("fictional outage")
	}
	for path, told := range map[string]string{"suspend": "user.unsuspend", "mail-outbound": "mail.outbound.resume"} {
		w.must(w.owner, http.MethodPost, path, withheldUntil(inHours(24)))
		w.reachEnd()
		mails := len(w.outboxRows(w.email))
		if lifted, failed, err := w.lift(); lifted != 1 || failed != 0 || err != nil || w.state() != "open - open -" {
			t.Fatalf("%s lift = %d %d %v, state %q", path, lifted, failed, err, w.state())
		}
		for pass, tell := range []adminstore.RestrictionTeller{broken, halfway, broken} {
			sent, failed, err := adminstore.SendOwedNotices(context.Background(), w.db, tell)
			if sent != 0 || failed != 1 || err == nil || strings.Contains(err.Error(), w.account) {
				t.Fatalf("%s pass %d = %d %d %v", path, pass, sent, failed, err)
			}
			if w.state() != "open - open -" || len(w.outboxRows(w.email)) != mails || w.audited(told+".notice", `{}`) != 0 {
				t.Fatalf("%s pass %d left state %q, or sent or recorded a notice", path, pass, w.state())
			}
		}
		if got := w.audited(told, `{"endedOnTime":true,"noticeOwed":true}`); got != 1 {
			t.Fatalf("%d entries say a notice is owed, want 1", got)
		}
		w.tell(1)
		w.tell(0)
		if got := len(w.outboxRows(w.email)) - mails; got != 1 || w.audited(told+".notice", `{"statementEmailed":true}`) != 1 {
			t.Fatalf("%s sent %d emails once the outbox worked, want 1", path, got)
		}
	}
}

func TestAnOwedEndNoticeWaitsWhileTheSameRestrictionIsBack(t *testing.T) {
	w := newWithheldEnv(t, "held-again")
	for path := range withheldMeasures {
		w.must(w.owner, http.MethodPost, path, withheldUntil(inHours(24)))
		w.must(w.owner, http.MethodDelete, path, nil)
		w.must(w.owner, http.MethodPost, path, withheldUntil(inHours(24)))
		w.tell(0)
		if subject, _ := w.lastMail(); strings.Contains(subject, "no longer") {
			t.Fatalf("a restricted person was told it is over: %s", subject)
		}
		w.must(w.owner, http.MethodDelete, path, nil)
		w.tell(1)
		w.tell(0)
	}
}

func (w *withheldEnv) convert() (time.Time, time.Time) {
	w.t.Helper()
	started, until := time.Now().UTC().Add(-9*24*time.Hour).Truncate(time.Second), inHours(48)
	w.exec(`UPDATE sesame_accounts SET suspended_at = $2, suspended_reason = 'reason_withheld', suspended_until = $3, suspension_extensions = 0 WHERE id = $1`, w.account, started, until)
	w.exec(`UPDATE sesame_mail_mailboxes SET outbound_enabled = FALSE, outbound_paused_at = $2, outbound_paused_reason = 'staff_reason_withheld', outbound_paused_until = $3, outbound_pause_extensions = 0 WHERE account_id = $1`, w.account, started, until)
	w.exec(`INSERT INTO sesame_owed_start_notices (account_id, measure, started_at) VALUES ($1, 'account_suspend', $2), ($1, 'mail_outbound_pause', $2)`, w.account, started)
	return started, until
}

func (w *withheldEnv) owedStarts() int {
	w.t.Helper()
	return w.countSince(w.started, `SELECT COUNT(*) FROM sesame_owed_start_notices WHERE owed_at >= $1 AND account_id = $2`, w.account)
}

func (w *withheldEnv) guideNotices() (int, int) {
	w.t.Helper()
	guide, err := os.ReadFile("../../DEPLOYMENT.md")
	if err != nil {
		w.t.Fatal(err)
	}
	const opening, ending = "WITH owed AS (", "ORDER BY notice, account_id;"
	_, rest, opened := strings.Cut(string(guide), opening)
	query, _, closed := strings.Cut(rest, ending)
	if !opened || !closed {
		w.t.Fatal("DEPLOYMENT.md has no query for the owed notices")
	}
	rows, err := w.db.Query(opening + query + ending)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	ended, running := 0, 0
	for rows.Next() {
		var account, measure, notice string
		var started, ends sql.NullTime
		if err := rows.Scan(&account, &measure, &notice, &started, &ends); err != nil {
			w.t.Fatal(err)
		}
		switch {
		case account != w.account:
		case notice == "ended":
			ended++
		default:
			running++
		}
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return ended, running
}

func (w *withheldEnv) wantStartNotices(started, until time.Time) {
	w.t.Helper()
	notices, err := w.accounts.ListNotices(context.Background(), w.account)
	if err != nil || len(notices) != 2 {
		w.t.Fatalf("notices = %+v %v, want one for each restriction", notices, err)
	}
	all := notices[0].Subject + "\n" + notices[0].Body + "\n" + notices[1].Subject + "\n" + notices[1].Body
	since, end := started.Format("2 January 2006 at 15:04 UTC"), until.Format("2 January 2006 at 15:04 UTC")
	for want, times := range map[string]int{
		"We suspended your Sesame account on " + since + ".":                      1,
		"we paused outgoing mail from your Sesame Mail address on " + since + ".": 1,
		"Your Sesame account is suspended until " + end:                           1,
		"Outgoing mail on your Sesame account is paused until " + end:             1,
		"ends by itself on " + end + ".":                                          2,
		"we can't give you the reason now":                                        2,
		"contact Sesame support at the link below to ask for a review":            2,
		"Communications Regulatory Authority of the Republic of Lithuania (RRT)":  2,
		"judicial redress before a competent court":                               2,
		"We have": 0,
	} {
		if got := strings.Count(all, want); got != times {
			w.t.Fatalf("the notices say %q %d times, want %d: %s", want, got, times, all)
		}
	}
	statement, found, err := w.accounts.LatestSuspensionStatement(context.Background(), w.account)
	if err != nil || !found || !strings.Contains(statement.Body, "We suspended your Sesame account on "+since) {
		w.t.Fatalf("the statement at sign-in = %+v %v %v", statement, found, err)
	}
}

func TestConvertedRestrictionsAreToldOnceWithTheirRealStartAndEnd(t *testing.T) {
	w := newWithheldEnv(t, "held-converted")
	started, until := w.convert()
	held, mails := w.state(), len(w.outboxRows(w.email))
	var group sync.WaitGroup
	totals := make([]int, 4)
	for i := range totals {
		group.Go(func() {
			totals[i], _, _ = adminstore.SendOwedNotices(context.Background(), w.db, w.teller())
		})
	}
	group.Wait()
	if sum := totals[0] + totals[1] + totals[2] + totals[3]; sum != 2 || w.owedStarts() != 0 {
		t.Fatalf("four servers at once sent %v and left %d", totals, w.owedStarts())
	}
	w.tell(0)
	w.wantStartNotices(started, until)
	if got := len(w.outboxRows(w.email)) - mails; got != 2 || w.state() != held {
		t.Fatalf("%d emails, want 2, state %q", got, w.state())
	}
	for _, action := range []string{"user.suspend.notice", "mail.outbound.pause.notice"} {
		if got := w.audited(action, `{"statementEmailed":true,"endsAt":"`+until.Format(time.RFC3339)+`"}`); got != 1 {
			t.Fatalf("%d %s entries, want 1", got, action)
		}
	}
	for path := range withheldMeasures {
		w.must(w.owner, http.MethodDelete, path, nil)
	}
	w.tell(2)
}

func TestConvertedRestrictionsAreStoredWhenNothingCanBeEmailed(t *testing.T) {
	w := newWithheldEnv(t, "held-unmailed")
	for name, sender := range map[string]EmailSender{"no sender": nil, "non-transactional": &workEmails{}} {
		w := withheldAccount(w.syncHostEnv, strings.ReplaceAll("held-unmailed-"+name, " ", "-"))
		started, until := w.convert()
		sent, failed, err := adminstore.SendOwedNotices(context.Background(), w.db, WithheldRestrictionNews(sender, nil, "https://account.example.invalid"))
		if sent != 2 || failed != 0 || err != nil || w.owedStarts() != 0 {
			t.Fatalf("%s: pass = %d %d %v, left %d", name, sent, failed, err, w.owedStarts())
		}
		w.wantStartNotices(started, until)
		for _, action := range []string{"user.suspend.notice", "mail.outbound.pause.notice"} {
			if w.audited(action, `{"statementEmailed":false}`) != 1 || w.audited(action, `{"statementEmailed":true}`) != 0 {
				t.Fatalf("%s: %s claims an email that nobody could send", name, action)
			}
		}
	}
	started, _ := w.convert()
	w.exec(`UPDATE sesame_accounts SET email_verified_at = NULL, username = $1 WHERE id = $1`, w.account)
	w.exec(`DELETE FROM sesame_mail_mailboxes WHERE account_id = $1`, w.account)
	w.tell(1)
	statement, found, err := w.accounts.LatestSuspensionStatement(context.Background(), w.account)
	if err != nil || !found || !strings.Contains(statement.Body, "We suspended your Sesame account on "+started.Format("2 January 2006 at 15:04 UTC")) {
		t.Fatalf("the statement of someone with no usable address = %+v %v %v", statement, found, err)
	}
	if got := len(w.outboxRows(w.email)); got != 0 || w.owedStarts() != 0 || w.audited("user.suspend.notice", `{"statementEmailed":false}`) != 1 {
		t.Fatalf("%d emails went to an unproven address, or the audit entry is wrong", got)
	}
}

func TestAStartNoticeSurvivesACrashAndIsStillSentOnce(t *testing.T) {
	w := newWithheldEnv(t, "held-crash")
	started, until := w.convert()
	mails, audits := len(w.outboxRows(w.email)), w.audits()
	for name, crash := range map[string]func(context.CancelFunc) error{
		"an error":            func(context.CancelFunc) error { return errors.New("fictional outage") },
		"a server that stops": func(stop context.CancelFunc) error { stop(); return nil },
	} {
		ctx, stop := context.WithCancel(context.Background())
		sent, failed, err := adminstore.SendOwedNotices(ctx, w.db, func(ctx context.Context, tx *sql.Tx, accountID string, news adminstore.RestrictionNews) (bool, error) {
			if _, err := w.teller()(ctx, tx, accountID, news); err != nil {
				return false, err
			}
			return true, crash(stop)
		})
		stop()
		if sent != 0 || failed == 0 || err == nil || strings.Contains(err.Error(), w.account) {
			t.Fatalf("%s: pass = %d %d %v", name, sent, failed, err)
		}
		if w.owedStarts() != 2 || len(w.outboxRows(w.email)) != mails || w.audits() != audits {
			t.Fatalf("%s: %d owed, or something was sent or recorded", name, w.owedStarts())
		}
	}
	w.tell(2)
	w.tell(0)
	w.wantStartNotices(started, until)
}

func TestNobodyIsToldOfAStartThatNoLongerHolds(t *testing.T) {
	w := newWithheldEnv(t, "held-outdated")
	each := func(change func(path string)) func() {
		return func() {
			for path := range withheldMeasures {
				change(path)
			}
		}
	}
	for name, test := range map[string]struct {
		change func()
		ends   int
	}{
		"lifted": {each(func(path string) { w.must(w.owner, http.MethodDelete, path, nil) }), 2},
		"changed to a stated reason": {each(func(path string) {
			w.must(w.owner, http.MethodPost, path, map[string]any{"reason": "abuse"})
		}), 0},
		"extended": {each(func(path string) {
			w.must(w.owner, http.MethodPost, path+"/extend", map[string]any{"endsAt": inHours(72)})
		}), 0},
		"lifted and set again": {each(func(path string) {
			w.must(w.owner, http.MethodDelete, path, nil)
			w.must(w.owner, http.MethodPost, path, withheldUntil(inHours(24)))
		}), 0},
		"lifted by an older release": {func() {
			w.exec(`UPDATE sesame_accounts SET suspended_at = NULL, suspended_reason = NULL WHERE id = $1`, w.account)
			w.exec(`UPDATE sesame_mail_mailboxes SET outbound_enabled = TRUE, outbound_paused_at = NULL, outbound_paused_reason = NULL WHERE account_id = $1`, w.account)
		}, 0},
	} {
		w.exec(`DELETE FROM sesame_owed_end_notices WHERE account_id = $1`, w.account)
		w.convert()
		if ended, running := w.guideNotices(); ended != 0 || running != 2 {
			t.Fatalf("%s: before it the guide lists %d ended and %d running, want 0 and 2", name, ended, running)
		}
		test.change()
		if ended, running := w.guideNotices(); ended != test.ends || running != 0 {
			t.Fatalf("%s: the guide lists %d ended and %d running, want %d and 0", name, ended, running, test.ends)
		}
		w.exec(`DELETE FROM sesame_account_notices WHERE account_id = $1`, w.account)
		mails := len(w.outboxRows(w.email))
		w.tell(test.ends)
		notices, err := w.accounts.ListNotices(context.Background(), w.account)
		if err != nil || len(notices) != test.ends || len(w.outboxRows(w.email))-mails != test.ends || w.owedStarts() != 0 {
			t.Fatalf("%s: notices = %+v %v, %d still owed", name, notices, err, w.owedStarts())
		}
		for _, notice := range notices {
			if !strings.Contains(notice.Subject, "no longer") {
				t.Fatalf("%s: a person was told %q", name, notice.Subject)
			}
		}
	}
	w.exec(`DELETE FROM sesame_account_notices WHERE account_id = $1`, w.account)
	w.convert()
	w.reachEnd()
	w.tell(0)
	if lifted, failed, err := w.lift(); lifted != 2 || failed != 0 || err != nil {
		t.Fatalf("lift = %d %d %v", lifted, failed, err)
	}
	w.tell(2)
	if notices, err := w.accounts.ListNotices(context.Background(), w.account); err != nil || strings.Count(fmt.Sprint(notices), "no longer") != 2 || len(notices) != 2 || w.owedStarts() != 0 {
		t.Fatalf("after the end = %+v %v", notices, err)
	}
	if w.audited("user.suspend.notice", `{}`) != 0 || w.audited("mail.outbound.pause.notice", `{}`) != 0 {
		t.Fatal("the audit log has a start notice that nobody got")
	}
}

func TestAFreshRestrictionOwesNoStartNotice(t *testing.T) {
	w := newWithheldEnv(t, "held-fresh")
	for path := range withheldMeasures {
		w.must(w.owner, http.MethodPost, path, withheldUntil(inHours(24)))
	}
	mails := len(w.outboxRows(w.email))
	w.tell(0)
	if w.owedStarts() != 0 || len(w.outboxRows(w.email)) != mails {
		t.Fatal("a fresh restriction was announced twice")
	}
}

func TestAPauseWithoutAKnownStartNamesNone(t *testing.T) {
	w := newWithheldEnv(t, "held-undated")
	w.convert()
	w.exec(`UPDATE sesame_mail_mailboxes SET outbound_paused_at = NULL WHERE account_id = $1`, w.account)
	w.exec(`DELETE FROM sesame_owed_start_notices WHERE account_id = $1 AND measure = 'account_suspend'`, w.account)
	w.exec(`UPDATE sesame_owed_start_notices SET started_at = NULL WHERE account_id = $1`, w.account)
	if ended, running := w.guideNotices(); ended != 0 || running != 1 {
		t.Fatalf("the guide lists %d ended and %d running, want 0 and 1", ended, running)
	}
	w.tell(1)
	if _, body := w.lastMail(); !strings.Contains(body, "is paused, and we have no record of when that started. This restriction") {
		t.Fatalf("notice = %s", body)
	}
	extended := inHours(72)
	w.must(w.owner, http.MethodPost, "mail-outbound/extend", map[string]any{"endsAt": extended})
	if _, body := w.lastMail(); !strings.Contains(body, "This restriction applies worldwide. It now ends by itself on "+extended.Format("2 January 2006 at 15:04 UTC")) {
		t.Fatalf("extension = %s", body)
	}
}

func TestDeletingAnAccountDropsItsOwedNotices(t *testing.T) {
	w := newWithheldEnv(t, "held-deleted")
	other := withheldAccount(w.syncHostEnv, "held-deleted-other")
	for path := range withheldMeasures {
		w.must(w.owner, http.MethodPost, path, withheldUntil(inHours(24)))
		w.must(w.owner, http.MethodDelete, path, nil)
	}
	w.convert()
	other.must(other.owner, http.MethodPost, "suspend", withheldUntil(inHours(24)))
	other.must(other.owner, http.MethodDelete, "suspend", nil)
	mails, audits := len(w.outboxRows(w.email)), w.audits()
	if err := testdb.DeleteAccount(context.Background(), w.db, w.account); err != nil {
		t.Fatalf("an owed notice held up the deletion: %v", err)
	}
	ends := w.countSince(w.started, `SELECT COUNT(*) FROM sesame_owed_end_notices WHERE owed_at >= $1 AND account_id = $2`, w.account)
	if ends != 0 || w.owedStarts() != 0 {
		t.Fatalf("%d and %d owed notices outlived the account", w.owedStarts(), ends)
	}
	w.tell(1)
	if len(w.outboxRows(w.email)) != mails || w.audits() != audits {
		t.Fatal("a deleted person was told or recorded")
	}
	if subject, _ := other.lastMail(); !strings.Contains(subject, "no longer") {
		t.Fatalf("the other person got %q", subject)
	}
}

func TestAnAccountDeletedWhileItsEndNoticeIsSentGetsNothing(t *testing.T) {
	w := newWithheldEnv(t, "held-deleting")
	w.must(w.owner, http.MethodPost, "suspend", withheldUntil(inHours(24)))
	w.must(w.owner, http.MethodDelete, "suspend", nil)
	mails := len(w.outboxRows(w.email))
	deleting, err := w.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer deleting.Rollback()
	if _, err := deleting.ExecContext(t.Context(), `DELETE FROM sesame_accounts WHERE id = $1`, w.account); err != nil {
		t.Fatal(err)
	}
	finished := make(chan string, 1)
	go func() {
		sent, failed, err := adminstore.SendOwedNotices(context.Background(), w.db, w.teller())
		finished <- fmt.Sprint(sent, failed, err)
	}()
	time.Sleep(200 * time.Millisecond)
	if err := deleting.Commit(); err != nil {
		t.Fatal(err)
	}
	if result := <-finished; result != "0 0 <nil>" || len(w.outboxRows(w.email)) != mails {
		t.Fatalf("the pass ended with %s and %d new emails", result, len(w.outboxRows(w.email))-mails)
	}
}

func TestDeletingAnAccountAndRestrictingItsMailNeverAbortEachOther(t *testing.T) {
	first := newWithheldEnv(t, "held-order")
	notices := func(w *withheldEnv) error {
		_, _, err := adminstore.SendOwedNotices(context.Background(), w.db, w.teller())
		return err
	}
	held := func(w *withheldEnv) {
		w.must(w.owner, http.MethodPost, "mail-outbound", withheldUntil(inHours(24)))
	}
	answered := func(rec *httptest.ResponseRecorder) error {
		if rec.Code != http.StatusNoContent {
			return fmt.Errorf("%d %s", rec.Code, rec.Body.String())
		}
		return nil
	}
	for name, test := range map[string]struct {
		prepare func(*withheldEnv)
		act     func(*withheldEnv) error
	}{
		"a start notice": {func(w *withheldEnv) {
			w.convert()
			w.exec(`DELETE FROM sesame_owed_start_notices WHERE account_id = $1 AND measure = 'account_suspend'`, w.account)
		}, notices},
		"an end notice": {func(w *withheldEnv) {
			held(w)
			w.must(w.owner, http.MethodDelete, "mail-outbound", nil)
		}, notices},
		"a pause": {func(*withheldEnv) {}, func(w *withheldEnv) error {
			return answered(w.call(w.support, http.MethodPost, "mail-outbound", map[string]any{"reason": "abuse"}))
		}},
		"an extension": {held, func(w *withheldEnv) error {
			return answered(w.call(w.owner, http.MethodPost, "mail-outbound/extend", map[string]any{"endsAt": inHours(72)}))
		}},
		"a lift by hand": {held, func(w *withheldEnv) error {
			return answered(w.call(w.owner, http.MethodDelete, "mail-outbound", nil))
		}},
		"a lift on time": {func(w *withheldEnv) {
			held(w)
			w.reachEnd()
		}, func(w *withheldEnv) error {
			_, _, err := w.lift()
			return err
		}},
	} {
		w := withheldAccount(first.syncHostEnv, "held-order-"+strings.ReplaceAll(name, " ", "-"))
		test.prepare(w)
		acted, deleted := testdb.RaceWithDeletion(t, w.db, w.account, func() error { return test.act(w) }, func() error {
			return testdb.DeleteAccount(context.Background(), w.db, w.account)
		})
		if acted != nil || deleted != nil {
			t.Fatalf("%s ended with %v and the deletion with %v", name, acted, deleted)
		}
	}
}

func TestOwedNoticesStopAtTheirDeadlineAndTakeTurns(t *testing.T) {
	w := newWithheldEnv(t, "held-turns")
	stuck := map[string]bool{w.account: true}
	for _, account := range []string{"held-turns-b", "held-turns-c", "held-turns-d"} {
		other := withheldAccount(w.syncHostEnv, account)
		other.must(other.owner, http.MethodPost, "suspend", withheldUntil(inHours(24)))
		other.must(other.owner, http.MethodDelete, "suspend", nil)
		stuck[account] = account != "held-turns-d"
	}
	w.must(w.owner, http.MethodPost, "suspend", withheldUntil(inHours(24)))
	w.must(w.owner, http.MethodDelete, "suspend", nil)
	w.exec(`UPDATE sesame_owed_end_notices SET owed_at = NOW() + INTERVAL '1 hour' WHERE account_id = 'held-turns-d'`)
	told := 0
	for pass := 0; pass < 60 && told == 0; pass++ {
		deadline, reachDeadline := context.WithCancel(context.Background())
		sent, failed, err := adminstore.SendOwedNotices(deadline, w.db, func(ctx context.Context, tx *sql.Tx, accountID string, news adminstore.RestrictionNews) (bool, error) {
			if stuck[accountID] {
				reachDeadline()
				<-ctx.Done()
				return false, ctx.Err()
			}
			return w.teller()(ctx, tx, accountID, news)
		})
		reachDeadline()
		if err == nil || failed != 1 || strings.Contains(err.Error(), "held-turns") {
			t.Fatalf("pass %d = %d %d %v", pass, sent, failed, err)
		}
		told += sent
	}
	if told != 1 {
		t.Fatal("stuck notices kept the healthy one waiting in every pass")
	}
}

func TestNothingWithheldIsSetWhereNothingWouldEndIt(t *testing.T) {
	w := newWithheldEnv(t, "held-nojobs", func(config *Config) { config.LiftsEndedRestrictions = false })
	for path := range withheldMeasures {
		w.refused(w.owner, http.MethodPost, path, withheldUntil(inHours(24)), http.StatusServiceUnavailable, "background_jobs_off")
	}
	w.exec(`UPDATE sesame_accounts SET suspended_at = NOW(), suspended_reason = 'reason_withheld', suspended_until = NOW() + INTERVAL '1 day' WHERE id = $1`, w.account)
	w.exec(`UPDATE sesame_mail_mailboxes SET outbound_enabled = FALSE, outbound_paused_at = NOW(), outbound_paused_reason = 'staff_reason_withheld', outbound_paused_until = NOW() + INTERVAL '1 day' WHERE account_id = $1`, w.account)
	for path := range withheldMeasures {
		w.refused(w.owner, http.MethodPost, path+"/extend", map[string]any{"endsAt": inHours(72)}, http.StatusServiceUnavailable, "background_jobs_off")
		w.must(w.owner, http.MethodDelete, path, nil)
	}
	w.must(w.support, http.MethodPost, "suspend", map[string]any{"reason": "abuse"})
}

func TestTheConsoleSeesWhenItStartedAndHowOftenItWasExtended(t *testing.T) {
	w := newWithheldEnv(t, "held-count")
	reads := func() (int, int, bool) {
		t.Helper()
		var answer struct{ User adminstore.UserDetail }
		decodeBody(t, w.adminCall(w.support, time.Now().UTC(), http.MethodGet, "/v1/admin/users/"+w.account, nil), &answer)
		started := answer.User.SuspendedAt != nil && answer.User.Mailbox.OutboundPausedAt != nil
		return answer.User.SuspensionExtensions, answer.User.Mailbox.OutboundPauseExtensions, started
	}
	for round := range 2 {
		for path := range withheldMeasures {
			w.must(w.owner, http.MethodPost, path, withheldUntil(inHours(24)))
		}
		for count := range 3 {
			if suspensions, pauses, started := reads(); suspensions != count || pauses != count || !started {
				t.Fatalf("round %d after %d extensions = %d %d, started %v", round, count, suspensions, pauses, started)
			}
			for path := range withheldMeasures {
				w.must(w.owner, http.MethodPost, path+"/extend", map[string]any{"endsAt": inHours(48 + 24*count)})
			}
		}
		for path := range withheldMeasures {
			if round == 0 {
				w.must(w.owner, http.MethodDelete, path, nil)
			} else {
				w.must(w.owner, http.MethodPost, path, map[string]any{"reason": "abuse"})
			}
		}
		if suspensions, pauses, started := reads(); suspensions != 0 || pauses != 0 || started {
			t.Fatalf("round %d left %d %d, started %v", round, suspensions, pauses, started)
		}
	}
}

func TestOldReasonsReadAsWithheldAndNothingNamesThem(t *testing.T) {
	w := newWithheldEnv(t, "held-old")
	auditor := w.seedAdmin("held-old-auditor", adminstore.RoleReadonly)
	end := inHours(24)
	for path, code := range map[string]string{"suspend": "invalid_suspend_reason", "mail-outbound": "invalid_pause_reason"} {
		w.refused(w.owner, http.MethodPost, path, map[string]any{"reason": "legal_order", "endsAt": end}, http.StatusBadRequest, code)
		w.must(w.owner, http.MethodPost, path, withheldUntil(end))
	}
	w.exec(`
		INSERT INTO sesame_admin_audit_log (admin_id, admin_email, action, target_type, target_id, detail, ip_hash)
		VALUES ($1, $1 || '@example.invalid', 'mail.outbound.pause', 'account', $2, '{"reason":"legal_order","previous_reason":"","paused":true}', ''),
			($1, $1 || '@example.invalid', 'mail.outbound.resume', 'account', $2, '{"previous_reason":"staff_legal_order","paused":false}', ''),
			($1, $1 || '@example.invalid', 'user.suspend', 'account', $2, '{"suspended":true,"reason":"legal_order"}', '')`, w.owner.ID, w.account)
	from := "?from=" + w.started.Format(time.RFC3339)
	for path, want := range map[string]string{
		"/v1/admin/audit" + from:             `"previous_reason":"staff_reason_withheld"`,
		"/v1/admin/audit/export" + from:      "reason_withheld",
		"/v1/admin/users/" + w.account:       `"suspendedUntil":"` + end.Local().Format(time.RFC3339) + `"`,
		"/v1/admin/users/" + w.account + "?": `"outboundPausedUntil":"` + end.Local().Format(time.RFC3339) + `"`,
	} {
		rec := w.adminCall(auditor, time.Now().UTC(), http.MethodGet, path, nil)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%s = %d %s, want %s", path, rec.Code, rec.Body.String(), want)
		}
		if bytes.Contains(rec.Body.Bytes(), []byte("legal_order")) {
			t.Fatalf("%s names the old reason: %s", path, rec.Body.String())
		}
	}
	if got := w.countSince(w.started, `SELECT COUNT(*) FROM sesame_admin_audit_log WHERE created_at >= $1 AND target_id = $2 AND detail->>'reason' = 'reason_withheld' AND detail->>'endsAt' = $3 AND detail->>'statementEmailed' = 'true'`, w.account, end.Format(time.RFC3339)); got != 2 {
		t.Fatalf("%d audit entries carry the end, want 2", got)
	}
}
