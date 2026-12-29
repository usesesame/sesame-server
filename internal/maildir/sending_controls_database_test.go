package maildir_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/maildir"
	"usesesame.app/backend/internal/testdb"
)

type sendingControls struct {
	t       *testing.T
	db      *sql.DB
	clock   *fakeClock
	svc     *maildir.Service
	account string
	mailbox maildir.Mailbox
}

func newSendingControls(t *testing.T, name string) *sendingControls {
	t.Helper()
	store := testdb.Open(t, accounts.Open)
	clock := &fakeClock{now: time.Date(2026, 12, 22, 12, 34, 0, 0, time.UTC)}
	c := &sendingControls{t: t, db: store.DB(), clock: clock, svc: newTestService(t, store, clock, newFakeDNS())}
	c.account = seedAccount(t, store, name, true, false)
	c.exec(`UPDATE sesame_accounts SET created_at = $2 WHERE id = $1`, c.account, clock.Now())
	mailbox, _, err := openMailbox(t, c.svc, store, c.account, name)
	if err != nil {
		t.Fatal(err)
	}
	c.mailbox = mailbox
	t.Cleanup(func() { _, _ = c.db.ExecContext(context.Background(), `DELETE FROM sesame_mail_outgoing_pause`) })
	return c
}

func (c *sendingControls) exec(query string, args ...any) {
	c.t.Helper()
	if _, err := c.db.ExecContext(context.Background(), query, args...); err != nil {
		c.t.Fatal(err)
	}
}

func (c *sendingControls) own(hour, day int, length time.Duration) {
	c.t.Helper()
	c.exec(`UPDATE sesame_mail_mailboxes SET outbound_limit_hour = $2, outbound_limit_day = $3, outbound_limit_set_at = $4, outbound_limit_until = $5 WHERE account_id = $1`,
		c.account, hour, day, c.clock.Now(), c.clock.Now().Add(length))
}

func (c *sendingControls) pauseEveryone(length time.Duration) {
	c.t.Helper()
	c.exec(`INSERT INTO sesame_mail_outgoing_pause (started_at, set_at, ends_at) VALUES ($1, $1, $2)`, c.clock.Now(), c.clock.Now().Add(length))
}

func (c *sendingControls) send(count int, refusal string) {
	c.t.Helper()
	response, err := burstHook(c.svc, c.mailbox, count)
	if err != nil {
		c.t.Fatal(err)
	}
	if refusal == "" {
		if response.Action != "accept" {
			c.t.Fatalf("%d recipients were refused: %+v", count, response.Response)
		}
		return
	}
	if response.Action != "reject" || response.Response == nil || !strings.Contains(response.Response.Message, refusal) {
		c.t.Fatalf("%d recipients = %s %+v, want %q", count, response.Action, response.Response, refusal)
	}
}

func (c *sendingControls) shown(limit, sent maildir.RecipientLimits, own bool) {
	c.t.Helper()
	state, err := c.svc.Sending(context.Background(), c.account)
	if err != nil {
		c.t.Fatal(err)
	}
	if state.Limit != limit || state.Sent != sent || (state.EndsAt != nil) != own {
		c.t.Fatalf("shown = %+v, want limit %+v sent %+v own %t", state, limit, sent, own)
	}
}

func (c *sendingControls) paused() bool {
	c.t.Helper()
	var enabled bool
	if err := c.db.QueryRowContext(context.Background(), `SELECT outbound_enabled FROM sesame_mail_mailboxes WHERE account_id = $1`, c.account).Scan(&enabled); err != nil {
		c.t.Fatal(err)
	}
	return !enabled
}

func TestRaisedLimitEndsByItself(t *testing.T) {
	c := newSendingControls(t, "raised-limit")
	c.own(40, 60, 2*time.Hour)
	c.shown(maildir.RecipientLimits{Hour: 40, Day: 60}, maildir.RecipientLimits{}, true)
	c.send(40, "")
	c.send(1, "Limit of 40 external recipients in 60 minutes")
	c.clock.Advance(time.Hour)
	c.send(21, "Limit of 60 external recipients in 24 hours")
	c.send(9, "")
	c.clock.Advance(time.Hour - time.Second)
	c.shown(maildir.RecipientLimits{Hour: 40, Day: 60}, maildir.RecipientLimits{Hour: 9, Day: 49}, true)
	c.clock.Advance(time.Second)
	c.shown(maildir.RecipientLimits{Hour: 15, Day: 50}, maildir.RecipientLimits{Day: 49}, false)
	c.send(2, "Limit of 50 external recipients in 24 hours")
	c.send(1, "")
}

func TestLoweredLimitRefusesWithoutPausing(t *testing.T) {
	c := newSendingControls(t, "lowered-limit")
	c.own(2, 3, 24*time.Hour)
	c.send(3, "Limit of 2 external recipients in 60 minutes")
	c.send(15, "Limit of 3 external recipients in 24 hours")
	if c.paused() {
		t.Fatal("an ordinary message above a lowered limit paused the person")
	}
	c.send(2, "")
	c.send(16, "Sending paused. A message to more than 15 external recipients pauses sending.")
	if !c.paused() {
		t.Fatal("a burst above the usual limit did not pause the person")
	}
}

func TestRaisedLimitStillPausesABurst(t *testing.T) {
	c := newSendingControls(t, "raised-burst")
	c.own(40, 60, 24*time.Hour)
	c.send(41, "Sending paused. This message exceeds the limit of 40")
	c.send(1, "temporarily paused")
}

func TestRaisedLimitDoesNotSurviveAResume(t *testing.T) {
	c := newSendingControls(t, "raised-resume")
	c.own(40, 60, 24*time.Hour)
	c.clock.Advance(time.Minute)
	c.exec(`UPDATE sesame_mail_mailboxes SET outbound_resumed_at = $2 WHERE account_id = $1`, c.account, c.clock.Now())
	c.shown(maildir.RecipientLimits{Hour: 15, Day: 50}, maildir.RecipientLimits{}, true)
	c.send(15, "")
	c.send(1, "Limit of 15 external recipients in 60 minutes")
	c.own(2, 3, 24*time.Hour)
	c.clock.Advance(time.Minute)
	c.exec(`UPDATE sesame_mail_mailboxes SET outbound_resumed_at = $2 WHERE account_id = $1`, c.account, c.clock.Now())
	c.shown(maildir.RecipientLimits{Hour: 2, Day: 3}, maildir.RecipientLimits{Hour: 15, Day: 15}, true)
}

func TestRaisedLimitKeepsTheOtherChecks(t *testing.T) {
	c := newSendingControls(t, "raised-checks")
	c.own(40, 60, 24*time.Hour)
	c.exec(`UPDATE sesame_mail_mailboxes SET outbound_enabled = FALSE WHERE account_id = $1`, c.account)
	c.send(1, "temporarily paused")
	c.exec(`UPDATE sesame_mail_mailboxes SET outbound_enabled = TRUE WHERE account_id = $1`, c.account)
	c.exec(`UPDATE sesame_accounts SET suspended_at = $2 WHERE id = $1`, c.account, c.clock.Now())
	c.send(1, "not eligible")
	c.exec(`UPDATE sesame_accounts SET suspended_at = NULL, email_verified_at = NULL WHERE id = $1`, c.account)
	c.send(1, "Verify your email address")
}

func TestPauseForEveryoneStopsOnlyNewOutsideMail(t *testing.T) {
	c := newSendingControls(t, "pause-everyone")
	c.pauseEveryone(time.Hour)
	response, err := burstHook(c.svc, c.mailbox, 1)
	if err != nil {
		t.Fatal(err)
	}
	if response.Action != "reject" || response.Response == nil || response.Response.Status != 451 || response.Response.Enhanced != "4.7.1" {
		t.Fatalf("a message during the pause = %+v %+v, want a temporary refusal", response, response.Response)
	}
	c.send(200, "paused for everyone")
	if c.paused() {
		t.Fatal("a refused burst paused the person")
	}
	c.shown(maildir.RecipientLimits{Hour: 15, Day: 50}, maildir.RecipientLimits{}, false)

	if _, err := c.svc.RegisterPublicKey(context.Background(), c.account, newTestPGPKey(t, c.clock.Now().Add(-time.Hour), 365*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	from := &maildir.MTAHookAddress{Address: c.mailbox.PrimaryAddress}
	hook := func(name string, request maildir.MTAHookRequest) {
		t.Helper()
		response, err := c.svc.EvaluateMTAHook(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		if response.Action != "accept" {
			t.Fatalf("the pause stopped %s: %+v", name, response.Response)
		}
	}
	inside := []maildir.MTAHookAddress{{Address: c.mailbox.PrimaryAddress}}
	hook("mail between Sesame addresses", maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "DATA", SASL: &maildir.MTAHookSASL{Login: c.mailbox.OIDCSub}},
		Envelope: maildir.MTAHookEnvelope{From: from, To: inside},
		Message:  &maildir.MTAHookMessage{Size: 1024, Headers: fromHeader(c.mailbox.PrimaryAddress)},
	})
	hook("incoming mail", maildir.MTAHookRequest{
		Context:  maildir.MTAHookContext{Stage: "DATA"},
		Envelope: maildir.MTAHookEnvelope{From: &maildir.MTAHookAddress{Address: "friend@outside.example"}, To: inside},
		Message:  &maildir.MTAHookMessage{Size: 1024},
	})

	c.clock.Advance(time.Hour - time.Second)
	c.send(1, "paused for everyone")
	c.clock.Advance(time.Second)
	if pause, err := c.svc.OutgoingPause(context.Background()); err != nil || pause != nil {
		t.Fatalf("an ended pause is still shown: %+v %v", pause, err)
	}
	c.send(1, "")
}

func TestDatabaseRefusesControlsWithoutAnEnd(t *testing.T) {
	c := newSendingControls(t, "control-ends")
	now := c.clock.Now()
	for name, attempt := range map[string]struct {
		query string
		args  []any
	}{
		"a pause for more than a day": {`INSERT INTO sesame_mail_outgoing_pause (started_at, set_at, ends_at) VALUES ($1, $1, $2)`, []any{now, now.Add(24*time.Hour + time.Second)}},
		"a pause that ends at once":   {`INSERT INTO sesame_mail_outgoing_pause (started_at, set_at, ends_at) VALUES ($1, $1, $1)`, []any{now}},
		"a limit without an end":      {`UPDATE sesame_mail_mailboxes SET outbound_limit_hour = 5, outbound_limit_day = 5, outbound_limit_set_at = $2 WHERE account_id = $1`, []any{c.account, now}},
		"a day below an hour":         {`UPDATE sesame_mail_mailboxes SET outbound_limit_hour = 5, outbound_limit_day = 4, outbound_limit_set_at = $2, outbound_limit_until = $3 WHERE account_id = $1`, []any{c.account, now, now.Add(time.Hour)}},
		"a limit for a year":          {`UPDATE sesame_mail_mailboxes SET outbound_limit_hour = 5, outbound_limit_day = 5, outbound_limit_set_at = $2, outbound_limit_until = $3 WHERE account_id = $1`, []any{c.account, now, now.AddDate(1, 0, 0)}},
	} {
		if _, err := c.db.ExecContext(context.Background(), attempt.query, attempt.args...); err == nil || !strings.Contains(err.Error(), "check constraint") {
			t.Errorf("the database accepted %s: %v", name, err)
		}
	}
}
