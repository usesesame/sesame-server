package accounts

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

type verificationOutboxRow struct {
	kind     string
	to       string
	status   string
	attempts int
	age      time.Duration
}

func seedVerificationOutbox(t *testing.T, db *sql.DB, rows ...verificationOutboxRow) {
	t.Helper()
	ctx := context.Background()
	for _, row := range rows {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO sesame_email_outbox (kind, to_email, action_url, expires_at, status, attempts, error_message, created_at, updated_at)
			VALUES ($1, $2, 'sealed:fictional-link', now() + interval '1 day', $3, $4, 'fictional smtp failure', now() - make_interval(secs => $5), now() - make_interval(secs => $5))`,
			row.kind, row.to, row.status, row.attempts, row.age.Seconds()); err != nil {
			t.Fatalf("seed outbox row: %v", err)
		}
	}
}

func clearVerificationOutbox(t *testing.T, db *sql.DB, addresses ...string) {
	t.Helper()
	clear := func() {
		for _, address := range addresses {
			_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_email_outbox WHERE to_email = $1`, address)
		}
	}
	clear()
	t.Cleanup(clear)
}

func seedVerificationAccount(t *testing.T, db *sql.DB, id, email string, age time.Duration) {
	t.Helper()
	clearFixtureAccount(t, db, id)
	if _, err := db.ExecContext(context.Background(), `INSERT INTO sesame_accounts (id, email, password_hash, created_at) VALUES ($1, $2, 'fictional', now() - make_interval(secs => $3))`, id, email, age.Seconds()); err != nil {
		t.Fatalf("seed account: %v", err)
	}
}

func TestVerificationEmailDeliveryReportsTheNewestVerificationMessage(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	const accountID = "acct-verification-delivery"
	const email = "verification-delivery@example.invalid"
	seedVerificationAccount(t, db, accountID, email, time.Hour)

	for _, testCase := range []struct {
		name        string
		rows        []verificationOutboxRow
		want        VerificationEmailState
		wantAttempt bool
	}{
		{name: "no message", want: VerificationEmailNone},
		{name: "queued and not yet tried", rows: []verificationOutboxRow{{kind: "verify-email", to: email, status: "pending"}}, want: VerificationEmailWaiting},
		{name: "being sent for the first time", rows: []verificationOutboxRow{{kind: "verify-email", to: email, status: "processing"}}, want: VerificationEmailWaiting},
		{name: "delivered", rows: []verificationOutboxRow{{kind: "verify-email", to: email, status: "delivered", attempts: 1}}, want: VerificationEmailSent, wantAttempt: true},
		{name: "failed once with retries left", rows: []verificationOutboxRow{{kind: "verify-email", to: email, status: "pending", attempts: 2}}, want: VerificationEmailDelayed, wantAttempt: true},
		{name: "every attempt used", rows: []verificationOutboxRow{{kind: "verify-email", to: email, status: "failed", attempts: 8}}, want: VerificationEmailFailed, wantAttempt: true},
		{name: "expired before any attempt", rows: []verificationOutboxRow{{kind: "verify-email", to: email, status: "failed"}}, want: VerificationEmailFailed},
		{name: "newest message wins", rows: []verificationOutboxRow{
			{kind: "verify-email", to: email, status: "failed", attempts: 8, age: 20 * time.Minute},
			{kind: "verify-email", to: email, status: "delivered", attempts: 1, age: time.Minute},
		}, want: VerificationEmailSent, wantAttempt: true},
		{name: "other kinds of mail are ignored", rows: []verificationOutboxRow{
			{kind: "verify-email", to: email, status: "delivered", attempts: 1, age: 20 * time.Minute},
			{kind: "recover-password", to: email, status: "failed", attempts: 8, age: time.Minute},
		}, want: VerificationEmailSent, wantAttempt: true},
		{name: "mail for this address from before the account existed is ignored", rows: []verificationOutboxRow{
			{kind: "verify-email", to: email, status: "failed", attempts: 8, age: 2 * time.Hour},
		}, want: VerificationEmailNone},
		{name: "mail for another address is ignored", rows: []verificationOutboxRow{
			{kind: "verify-email", to: "verification-delivery-other@example.invalid", status: "failed", attempts: 8},
		}, want: VerificationEmailNone},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			clearVerificationOutbox(t, db, email, "verification-delivery-other@example.invalid")
			seedVerificationOutbox(t, db, testCase.rows...)
			delivery, err := store.VerificationEmailDelivery(ctx, accountID)
			if err != nil {
				t.Fatalf("read delivery: %v", err)
			}
			if delivery.State != testCase.want {
				t.Fatalf("state = %q, want %q", delivery.State, testCase.want)
			}
			if (delivery.LastAttemptAt != nil) != testCase.wantAttempt {
				t.Fatalf("lastAttemptAt = %v, want present %v", delivery.LastAttemptAt, testCase.wantAttempt)
			}
		})
	}
}

func TestVerificationEmailDeliveryReadsOnlyTheNamedAccount(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	seedVerificationAccount(t, db, "acct-verification-owner", "verification-owner@example.invalid", time.Hour)
	seedVerificationAccount(t, db, "acct-verification-other", "verification-other@example.invalid", time.Hour)
	clearVerificationOutbox(t, db, "verification-owner@example.invalid", "verification-other@example.invalid")
	seedVerificationOutbox(t, db, verificationOutboxRow{kind: "verify-email", to: "verification-owner@example.invalid", status: "failed", attempts: 8})

	other, err := store.VerificationEmailDelivery(ctx, "acct-verification-other")
	if err != nil {
		t.Fatalf("read other delivery: %v", err)
	}
	if other.State != VerificationEmailNone || other.LastAttemptAt != nil {
		t.Fatalf("other account delivery = %+v, want none", other)
	}
	missing, err := store.VerificationEmailDelivery(ctx, "acct-verification-missing")
	if err != nil {
		t.Fatalf("read missing delivery: %v", err)
	}
	if missing.State != VerificationEmailNone {
		t.Fatalf("missing account delivery = %+v, want none", missing)
	}
}

func seedVerificationOutboxCrowd(t *testing.T, db *sql.DB, prefix string, rows int) {
	t.Helper()
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sesame_email_outbox (kind, to_email, action_url, expires_at, status, attempts, created_at, updated_at)
		SELECT (ARRAY['verify-email', 'recover-password', 'change-email', 'security-sign-in'])[1 + n % 4],
		       $1 || (n % 1500) || '@example.invalid', 'sealed:fictional-link', now() + interval '1 day',
		       (ARRAY['pending', 'processing', 'delivered', 'failed'])[1 + n % 4], n % 3,
		       now() - make_interval(secs => n), now() - make_interval(secs => n)
		FROM generate_series(1, $2) AS n`, prefix, rows); err != nil {
		t.Fatalf("seed outbox crowd: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_email_outbox WHERE to_email LIKE $1 || '%'`, prefix)
	})
	if _, err := db.ExecContext(ctx, `ANALYZE sesame_email_outbox`); err != nil {
		t.Fatalf("analyze outbox: %v", err)
	}
}

func explainVerificationEmailDelivery(t *testing.T, db *sql.DB, accountID string) string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `EXPLAIN `+verificationEmailDeliveryQuery, accountID)
	if err != nil {
		t.Fatalf("explain delivery lookup: %v", err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("read plan: %v", err)
		}
		plan = append(plan, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read plan: %v", err)
	}
	return strings.Join(plan, "\n")
}

func TestVerificationEmailDeliveryUsesTheRecipientIndexOnACrowdedOutbox(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	const accountID = "acct-verification-crowd"
	const email = "verification-crowd@example.invalid"
	const crowd = "verification-crowd-other-"
	seedVerificationAccount(t, db, accountID, email, time.Hour)
	clearVerificationOutbox(t, db, email)
	seedVerificationOutboxCrowd(t, db, crowd, 4000)

	plan := explainVerificationEmailDelivery(t, db, accountID)
	if !strings.Contains(plan, "idx_email_outbox_verification_recipient") {
		t.Fatalf("the delivery lookup does not use the recipient index:\n%s", plan)
	}
	if strings.Contains(plan, "Seq Scan on sesame_email_outbox") {
		t.Fatalf("the delivery lookup scans the whole outbox:\n%s", plan)
	}

	for _, testCase := range []struct {
		name        string
		rows        []verificationOutboxRow
		want        VerificationEmailState
		wantAttempt bool
	}{
		{name: "no message", want: VerificationEmailNone},
		{name: "queued", rows: []verificationOutboxRow{{kind: "verify-email", to: email, status: "pending"}}, want: VerificationEmailWaiting},
		{name: "being sent", rows: []verificationOutboxRow{{kind: "verify-email", to: email, status: "processing"}}, want: VerificationEmailWaiting},
		{name: "retrying", rows: []verificationOutboxRow{{kind: "verify-email", to: email, status: "pending", attempts: 2}}, want: VerificationEmailDelayed, wantAttempt: true},
		{name: "delivered", rows: []verificationOutboxRow{{kind: "verify-email", to: email, status: "delivered", attempts: 1}}, want: VerificationEmailSent, wantAttempt: true},
		{name: "failed", rows: []verificationOutboxRow{{kind: "verify-email", to: email, status: "failed", attempts: 8}}, want: VerificationEmailFailed, wantAttempt: true},
		{name: "newest wins over older and other kinds", rows: []verificationOutboxRow{
			{kind: "verify-email", to: email, status: "failed", attempts: 8, age: 30 * time.Minute},
			{kind: "verify-email", to: email, status: "delivered", attempts: 1, age: 10 * time.Minute},
			{kind: "recover-password", to: email, status: "failed", attempts: 8, age: time.Minute},
		}, want: VerificationEmailSent, wantAttempt: true},
		{name: "mail from before the account existed", rows: []verificationOutboxRow{
			{kind: "verify-email", to: email, status: "delivered", attempts: 1, age: 2 * time.Hour},
		}, want: VerificationEmailNone},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			clearVerificationOutbox(t, db, email)
			seedVerificationOutbox(t, db, testCase.rows...)
			delivery, err := store.VerificationEmailDelivery(ctx, accountID)
			if err != nil {
				t.Fatalf("read delivery: %v", err)
			}
			if delivery.State != testCase.want || (delivery.LastAttemptAt != nil) != testCase.wantAttempt {
				t.Fatalf("delivery = %+v, want state %q with attempt %v", delivery, testCase.want, testCase.wantAttempt)
			}
		})
	}
}
