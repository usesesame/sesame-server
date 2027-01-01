package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/maildir"
)

func TestAServerWithoutEmailStoresTheNoticeForEveryReason(t *testing.T) {
	const password = "fictional-emailless-password"
	hash, err := accounts.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"abuse", "account_takeover", "person_asked"} {
		t.Run(reason, func(t *testing.T) {
			w := newWithheldEnv(t, "no-email-"+strings.ReplaceAll(reason, "_", "-"), func(config *Config) { config.EmailSender = nil })
			w.exec(`UPDATE sesame_accounts SET password_hash = $2 WHERE id = $1`, w.account, hash)
			signIn := func(word string) (int, string, string) {
				t.Helper()
				answer := w.web(http.MethodPost, "/v1/auth/login", "", map[string]any{"email": w.email, "password": word})
				var payload struct{ Statement accounts.Notice }
				decodeBody(t, answer, &payload)
				return answer.Code, payload.Statement.Subject, payload.Statement.Body
			}
			for step, measure := range []struct{ path, action, subject string }{
				{"mail-outbound", "mail.outbound.pause", "outgoing mail was paused"},
				{"suspend", "user.suspend", "your Sesame account was suspended"},
			} {
				for repeat := 0; repeat < 2; repeat++ {
					w.must(w.support, http.MethodPost, measure.path, map[string]any{"reason": reason, "details": "Fictional facts."})
				}
				notices, err := w.accounts.ListNotices(context.Background(), w.account)
				if err != nil || len(notices) != step+1 {
					t.Fatalf("%s stored %+v %v", measure.path, notices, err)
				}
				if notices[0].Kind != "statement-of-reasons" || !strings.Contains(notices[0].Subject, measure.subject) || !strings.Contains(notices[0].Body, statementGrounds[reason]) || !strings.Contains(notices[0].Body, "Fictional facts.") {
					t.Fatalf("%s stored %+v", measure.path, notices[0])
				}
				if mailed := w.audited(measure.action, `{"statementEmailed":true}`); mailed != 0 || w.audited(measure.action, `{"statementEmailed":false}`) != 2 {
					t.Fatalf("the audit log says %d %s emails went out", mailed, measure.path)
				}
			}
			if len(w.outboxRows(w.email)) != 0 {
				t.Fatal("a server without email queued one")
			}
			if code, subject, body := signIn(password); code != http.StatusLocked || !strings.Contains(subject, "your Sesame account was suspended") || !strings.Contains(body, statementGrounds[reason]) {
				t.Fatalf("sign-in = %d %q %q", code, subject, body)
			}
			if code, subject, _ := signIn("a stranger's wrong guess"); code != http.StatusUnauthorized || subject != "" {
				t.Fatalf("a wrong password = %d %q", code, subject)
			}
		})
	}
}

func TestAConvertedRestrictionGivenAReasonWithoutEmailStoresTheStatement(t *testing.T) {
	w := newWithheldEnv(t, "no-email-converted", func(config *Config) { config.EmailSender = nil })
	w.convert()
	for step, measure := range []struct{ path, action, subject string }{
		{"mail-outbound", "mail.outbound.pause", "outgoing mail was paused"},
		{"suspend", "user.suspend", "your Sesame account was suspended"},
	} {
		before := w.audited(measure.action, `{"statementEmailed":false}`)
		w.must(w.owner, http.MethodPost, measure.path, map[string]any{"reason": "abuse"})
		notices, err := w.accounts.ListNotices(context.Background(), w.account)
		if err != nil || len(notices) != step+1 || !strings.Contains(notices[0].Subject, measure.subject) || !strings.Contains(notices[0].Body, statementGrounds["abuse"]) {
			t.Fatalf("%s stored %+v %v", measure.path, notices, err)
		}
		if w.audited(measure.action, `{"statementEmailed":false}`) != before+1 {
			t.Fatalf("the audit entry for %s is wrong", measure.path)
		}
	}
	sent, failed, err := adminstore.SendOwedNotices(context.Background(), w.db, WithheldRestrictionNews(nil, nil, "https://account.example.invalid"))
	if sent != 0 || failed != 0 || err != nil || w.owedStarts() != 0 {
		t.Fatalf("pass = %d %d %v, left %d", sent, failed, err, w.owedStarts())
	}
	statement, found, err := w.accounts.LatestSuspensionStatement(context.Background(), w.account)
	if err != nil || !found || !strings.Contains(statement.Body, statementGrounds["abuse"]) {
		t.Fatalf("the statement at sign-in = %+v %v %v", statement, found, err)
	}
}

func TestAServerWithoutEmailStoresAnAutomaticPauseNotice(t *testing.T) {
	var mail *maildir.Service
	w := newWithheldEnv(t, "no-email-automatic", func(config *Config) {
		db := config.Accounts.(*accounts.PostgresStore).DB()
		service, err := maildir.New(db, maildir.Config{PrimaryDomain: "mail.example.invalid", SubjectPepper: []byte("fictional-pause-statement-pepper-32"), Names: openTestNames(t, db)})
		if err != nil {
			t.Fatal(err)
		}
		mail, config.MailDir, config.EmailSender = service, service, nil
	})
	for range 3 {
		if _, err := mail.RecordDeliveryFeedback(context.Background(), maildir.DeliveryFeedback{MailboxID: "mb_" + w.account + "_fixture0000", EventType: maildir.EventComplaint, RecipientCount: 1}); err != nil {
			t.Fatal(err)
		}
	}
	notices, err := w.accounts.ListNotices(context.Background(), w.account)
	if err != nil || len(notices) != 1 || !strings.Contains(notices[0].Body, "made automatically by Sesame's sending limits") {
		t.Fatalf("an automatic pause stored %+v %v", notices, err)
	}
}

func TestARestrictionIsRefusedWhenItsNoticeCannotBeSaved(t *testing.T) {
	w := newWithheldEnv(t, "no-email-refused", func(config *Config) { config.EmailSender = &workEmails{} })
	for path := range withheldMeasures {
		w.refused(w.support, http.MethodPost, path, map[string]any{"reason": "abuse"}, http.StatusServiceUnavailable, "email_unavailable")
	}
}
