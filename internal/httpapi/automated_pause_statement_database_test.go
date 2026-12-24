package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/maildir"
)

func TestAutomaticPauseQueuesAnAutomatedStatementOfReasons(t *testing.T) {
	queued := &lateQueuedEmail{}
	var mailSvc *maildir.Service
	env := newSyncHostEnv(t, func(config *Config) {
		config.EmailSender = queued
		service, err := maildir.New(config.Accounts.(*accounts.PostgresStore).DB(), maildir.Config{
			PrimaryDomain: "mail.example.invalid",
			SubjectPepper: []byte("fictional-pause-statement-pepper-32"),
			Names:         openTestNames(t, config.Accounts.(*accounts.PostgresStore).DB()),
		})
		if err != nil {
			t.Fatalf("maildir: %v", err)
		}
		mailSvc = service
		config.MailDir = service
	})
	queued.db = env.db
	env.seedAccount("auto-pause", false)
	env.seedMailbox("auto-pause")
	email := "auto-pause@example.invalid"
	env.forgetOutbox(email)
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_mail_mailboxes SET outbound_enabled = TRUE, outbound_paused_reason = NULL, outbound_paused_at = NULL WHERE account_id = 'auto-pause'`); err != nil {
		t.Fatalf("enable outbound: %v", err)
	}
	for range 3 {
		if _, err := mailSvc.RecordDeliveryFeedback(context.Background(), maildir.DeliveryFeedback{MailboxID: "mb_auto-pause_fixture0000", EventType: maildir.EventComplaint, RecipientCount: 1}); err != nil {
			t.Fatalf("feedback: %v", err)
		}
	}
	sent := env.outboxRows(email)
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "statement-of-reasons ") {
		t.Fatalf("automatic pause outbox = %v", sent)
	}
	for _, want := range []string{
		"paused outgoing mail",
		"Mail sent to you still arrives.",
		"applies worldwide",
		"Ground: Sesame Terms of Use",
		"Recipients reported 2 or more messages from your address as spam within 24 hours.",
		"made automatically by Sesame's sending limits",
		"No person reviewed it before it took effect.",
		"a person will review it",
		"Communications Regulatory Authority of the Republic of Lithuania (RRT)",
		"judicial redress",
		"a person will review it. You may also lodge a complaint",
	} {
		if !strings.Contains(sent[0], want) {
			t.Fatalf("automatic pause statement missing %q: %s", want, sent[0])
		}
	}
	if strings.Contains(sent[0], "without automated decision-making") {
		t.Fatalf("automatic pause statement claims a person decided: %s", sent[0])
	}
}

func TestAdminReasonChangeFromAnOwnerRestrictionSendsAStatement(t *testing.T) {
	queued := &lateQueuedEmail{}
	env := newSyncHostEnv(t, func(config *Config) { config.EmailSender = queued })
	queued.db = env.db
	env.seedAccount("dsa-change", false)
	env.seedMailbox("dsa-change")
	email := "dsa-change@example.invalid"
	env.forgetOutbox(email)
	owner := env.seedAdmin("dsa-change-admin", adminstore.RoleSuper)

	for _, path := range []string{"/v1/admin/users/dsa-change/mail-outbound", "/v1/admin/users/dsa-change/suspend"} {
		before := len(env.outboxRows(email))
		if rec := env.adminCall(owner, time.Now().UTC(), http.MethodPost, path, map[string]any{"reason": "owner_restriction"}); rec.Code != http.StatusNoContent {
			t.Fatalf("%s owner_restriction = %d %s", path, rec.Code, rec.Body.String())
		}
		if got := len(env.outboxRows(email)); got != before {
			t.Fatalf("%s owner_restriction queued %d emails", path, got-before)
		}
		if rec := env.adminCall(owner, time.Now().UTC(), http.MethodPost, path, map[string]any{"reason": "abuse"}); rec.Code != http.StatusNoContent {
			t.Fatalf("%s abuse = %d %s", path, rec.Code, rec.Body.String())
		}
		sent := env.outboxRows(email)
		if len(sent) != before+1 || !strings.HasPrefix(sent[len(sent)-1], "statement-of-reasons ") {
			t.Fatalf("%s reason change from owner_restriction to abuse queued %v", path, sent)
		}
	}
}
