package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/notifications"
	"usesesame.app/backend/internal/testdb"
)

type notifyAllTest struct {
	db     *sql.DB
	store  *adminstore.Store
	outbox *notifications.PostgresOutbox
	actor  adminstore.Account
	label  string
}

func newNotifyAllTest(t *testing.T) *notifyAllTest {
	t.Helper()
	ctx := context.Background()
	key := bytes.Repeat([]byte{1}, 32)
	db := testdb.Open(t, accounts.Open).DB()
	store := testdb.Open(t, func(ctx context.Context, url string) (*adminstore.Store, error) {
		return adminstore.Open(ctx, url, key)
	})
	sealer, err := notifications.NewActionURLSealer(key)
	if err != nil {
		t.Fatal(err)
	}
	label := fmt.Sprintf("notify-all-%d", time.Now().UnixNano())
	actor := adminstore.Account{ID: label + "-admin", Email: label + "@example.invalid", Role: adminstore.RoleSuper}
	if _, err := db.ExecContext(ctx, `INSERT INTO sesame_admin_accounts (id, email, password_hash, role, totp_verified) VALUES ($1, $2, 'test', 'super', TRUE)`, actor.ID, actor.Email); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM sesame_email_outbox WHERE subject LIKE $1`, label+"%")
		_, _ = db.ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id LIKE $1`, label+"%")
		_, _ = db.ExecContext(ctx, `DELETE FROM sesame_admin_accounts WHERE id = $1`, actor.ID)
	})
	return &notifyAllTest{db: db, store: store, outbox: notifications.NewPostgresOutbox(db, sealer), actor: actor, label: label}
}

func (n *notifyAllTest) account(t *testing.T, name string, username, verified, suspended bool) string {
	t.Helper()
	id := n.label + "-" + name
	if _, err := n.db.ExecContext(context.Background(), `
		INSERT INTO sesame_accounts (id, username, email, email_verified_at, suspended_at, password_hash)
		VALUES ($1, CASE WHEN $2 THEN $5::text END, $1 || '@example.invalid', CASE WHEN $3 THEN NOW() END, CASE WHEN $4 THEN NOW() END, 'fictional-hash')
	`, id, username, verified, suspended, fmt.Sprintf("%s%d", name, time.Now().UnixNano()%1000000)); err != nil {
		t.Fatal(err)
	}
	return id
}

func (n *notifyAllTest) run(subject string, send bool) (string, error) {
	var output bytes.Buffer
	err := notifyAll(context.Background(), n.store, n.outbox, n.actor, subject, "First paragraph.\n\nSecond paragraph.", send, &output)
	return output.String(), err
}

func (n *notifyAllTest) received(t *testing.T, accountID, subject string) (saved, emailed int) {
	t.Helper()
	if err := n.db.QueryRowContext(context.Background(), `
		SELECT (SELECT COUNT(*) FROM sesame_account_notices WHERE account_id = $1 AND subject = $2 AND kind = 'service-change'),
		       (SELECT COUNT(*) FROM sesame_email_outbox WHERE to_email = $1 || '@example.invalid' AND subject = $2 AND kind = 'service-change')
	`, accountID, subject).Scan(&saved, &emailed); err != nil {
		t.Fatal(err)
	}
	return saved, emailed
}

func (n *notifyAllTest) recorded(t *testing.T, subject string) (entries, count int) {
	t.Helper()
	if err := n.db.QueryRowContext(context.Background(), `
		SELECT COUNT(*), COALESCE(MAX((detail->>'accounts')::int), 0) FROM sesame_admin_audit_log
		WHERE action = 'account.notify_all' AND target_id = $1
	`, subject).Scan(&entries, &count); err != nil {
		t.Fatal(err)
	}
	return entries, count
}

func TestEveryAccountGetsTheNoticeOnce(t *testing.T) {
	n := newNotifyAllTest(t)
	subject := n.label + " terms change"
	withEmail := n.account(t, "email", false, true, false)
	suspended := n.account(t, "suspended", false, true, true)
	stranger := n.account(t, "stranger", false, false, false)
	username := n.account(t, "username", true, false, false)
	noNews := n.account(t, "nonews", false, true, false)
	if _, err := n.db.ExecContext(context.Background(), `INSERT INTO sesame_account_notification_preferences (account_id, product_announcements, support_replies, beta_releases) VALUES ($1, FALSE, FALSE, FALSE)`, noNews); err != nil {
		t.Fatal(err)
	}
	deleted := n.account(t, "deleted", false, true, false)
	if _, err := n.db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, deleted); err != nil {
		t.Fatal(err)
	}
	wanted := map[string][2]int{withEmail: {1, 1}, suspended: {1, 1}, noNews: {1, 1}, stranger: {1, 0}, username: {1, 0}, deleted: {0, 0}}
	if _, err := n.run(subject, true); err != nil {
		t.Fatal(err)
	}
	if _, err := n.run(subject, true); !errors.Is(err, adminstore.ErrNoticeAlreadySent) {
		t.Fatalf("sending the same notice again: %v", err)
	}
	for id, want := range wanted {
		if saved, emailed := n.received(t, id, subject); saved != want[0] || emailed != want[1] {
			t.Errorf("%s has %d saved and %d emailed, want %v", id, saved, emailed, want)
		}
	}
	if entries, count := n.recorded(t, subject); entries != 1 || count < 5 {
		t.Errorf("the administrator log has %d entries for %d accounts", entries, count)
	}
}

func TestAPreviewSendsNothing(t *testing.T) {
	n := newNotifyAllTest(t)
	subject := n.label + " preview"
	id := n.account(t, "email", false, true, false)
	output, err := n.run(subject, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, subject+"\n\nFirst paragraph.\n\nSecond paragraph.") || !strings.Contains(output, "Nothing was sent.") || strings.Contains(output, "\n0 accounts") {
		t.Fatalf("preview = %q", output)
	}
	saved, emailed := n.received(t, id, subject)
	if entries, _ := n.recorded(t, subject); saved != 0 || emailed != 0 || entries != 0 {
		t.Fatalf("a preview left %d saved, %d emailed and %d log entries", saved, emailed, entries)
	}
}

func TestANoticeThatFailsHalfwayReachesNobodyAndCanBeSentAgain(t *testing.T) {
	n := newNotifyAllTest(t)
	subject := n.label + " halfway"
	first, second := n.account(t, "a", false, true, false), n.account(t, "b", false, true, false)
	broken := errors.New("fictional outage")
	_, err := n.store.NotifyAll(context.Background(), n.actor, subject, true, func(tx *sql.Tx, accountID string, ready bool) error {
		if accountID == second {
			return broken
		}
		return n.outbox.EnqueueServiceChangeTx(context.Background(), tx, accountID, ready, subject, "Fictional body.", time.Now().Add(time.Hour))
	})
	if !errors.Is(err, broken) {
		t.Fatal(err)
	}
	if saved, emailed := n.received(t, first, subject); saved != 0 || emailed != 0 {
		t.Fatalf("the first account kept %d saved and %d emailed", saved, emailed)
	}
	if _, err := n.run(subject, true); err != nil {
		t.Fatal(err)
	}
	if saved, emailed := n.received(t, second, subject); saved != 1 || emailed != 1 {
		t.Fatalf("the second try left %d saved and %d emailed", saved, emailed)
	}
}

func TestTwoPeopleSendingAtOnceSendOnce(t *testing.T) {
	n := newNotifyAllTest(t)
	subject := n.label + " race"
	id := n.account(t, "email", false, true, false)
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := n.run(subject, true)
			results <- err
		}()
	}
	refused := 0
	for range 2 {
		if err := <-results; errors.Is(err, adminstore.ErrNoticeAlreadySent) {
			refused++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if saved, emailed := n.received(t, id, subject); refused != 1 || saved != 1 || emailed != 1 {
		t.Fatalf("%d refused, %d saved, %d emailed", refused, saved, emailed)
	}
}

func TestANoticeNeedsASubjectAndAText(t *testing.T) {
	for name, notice := range map[string][2]string{
		"no subject":       {" ", "Text."},
		"an option":        {"--send", "Text."},
		"two line subject": {"One\nTwo", "Text."},
		"long subject":     {strings.Repeat("a", 151), "Text."},
		"no text":          {"Subject", " \n"},
		"long text":        {"Subject", strings.Repeat("ž", 10001)},
		"broken text":      {"Subject", "\xff"},
	} {
		if _, _, err := readNotice(notice[0], strings.NewReader(notice[1])); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	subject, body, err := readNotice(" Subject ", strings.NewReader("One.\r\n\r\nTwo.\n"))
	if err != nil || subject != "Subject" || body != "One.\n\nTwo." {
		t.Fatalf("read %q, %q, %v", subject, body, err)
	}
}

func TestNotifyAllRefusesAServerWithoutEmail(t *testing.T) {
	t.Setenv("SESAME_SMTP_ADDR", "")
	if err := runNotifyAll([]string{"Subject", "--send"}, strings.NewReader("Text."), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "sends no email") {
		t.Fatalf("error = %v", err)
	}
}
