package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/httpapi"
	"usesesame.app/backend/internal/testdb"
)

type syncBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(data []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.Write(data)
}

func (b *syncBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.String()
}

func startRestrictionJobs(t *testing.T, enabled bool, db *sql.DB, interval, budget time.Duration, tell adminstore.RestrictionTeller) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	var group sync.WaitGroup
	startBackgroundJobs(ctx, &group, enabled, []backgroundJob{
		{name: "ended restrictions", run: func(ctx context.Context) { runEndedRestrictions(ctx, db, interval) }},
		{name: "restriction notices", run: func(ctx context.Context) { runRestrictionNotices(ctx, db, interval, budget, tell) }},
	})
	stop := sync.OnceFunc(func() {
		cancel()
		group.Wait()
	})
	t.Cleanup(stop)
	return stop
}

func restrictionFixtures(t *testing.T, prefix string, count int) (*accounts.PostgresStore, func(string), func(string) bool) {
	t.Helper()
	store := testdb.Open(t, accounts.Open)
	remove := func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id LIKE $1`, prefix+"-%")
	}
	remove()
	t.Cleanup(remove)
	if _, err := store.DB().ExecContext(t.Context(), `INSERT INTO sesame_accounts (id, email, password_hash) SELECT $1 || '-' || n, $1 || '-' || n || '@example.invalid', 'fictional-hash' FROM generate_series(1, $2::int) n`, prefix, count); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := store.DB().ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	holds := func(query string) bool {
		t.Helper()
		var result bool
		if err := store.DB().QueryRowContext(t.Context(), query).Scan(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	return store, exec, holds
}

func waitUntil(t *testing.T, limit time.Duration, problem string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(limit); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(problem)
		}
	}
}

func TestTheRestrictionJobsStartAtOnceRetryAndLogNoNames(t *testing.T) {
	store, exec, holds := restrictionFixtures(t, "ended-job", 1)
	exec(`UPDATE sesame_accounts SET suspended_at = NOW() - INTERVAL '2 days', suspended_reason = 'reason_withheld', suspended_until = NOW() - INTERVAL '1 hour' WHERE id = 'ended-job-1'`)
	var log syncBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	news := httpapi.WithheldRestrictionNews(nil, nil, "https://account.example.invalid")
	attempts := 0
	stop := startRestrictionJobs(t, true, store.DB(), 20*time.Millisecond, time.Minute, func(ctx context.Context, tx *sql.Tx, accountID string, told adminstore.RestrictionNews) (bool, error) {
		if attempts++; attempts < 3 {
			return false, errors.New("fictional outage")
		}
		return news(ctx, tx, accountID, told)
	})
	waitUntil(t, 10*time.Second, "the restriction was not lifted and told", func() bool {
		return holds(`SELECT suspended_at IS NULL AND NOT EXISTS (SELECT 1 FROM sesame_owed_end_notices WHERE account_id = a.id) FROM sesame_accounts a WHERE id = 'ended-job-1'`)
	})
	stop()
	if attempts != 3 || strings.Count(log.String(), "could not send every owed restriction notice") != 2 || !strings.Contains(log.String(), "count=1") {
		t.Fatalf("attempts %d, log %s", attempts, log.String())
	}
	if strings.Contains(log.String(), "ended-job") {
		t.Fatalf("the log names the account: %s", log.String())
	}

	exec(`UPDATE sesame_accounts SET suspended_at = NOW(), suspended_reason = 'reason_withheld', suspended_until = NOW() - INTERVAL '1 minute' WHERE id = 'ended-job-1'`)
	stop = startRestrictionJobs(t, true, store.DB(), time.Hour, time.Minute, news)
	waitUntil(t, 10*time.Second, "a restarted server did not lift at once", func() bool {
		return holds(`SELECT suspended_at IS NULL FROM sesame_accounts WHERE id = 'ended-job-1'`)
	})
	stop()
	stop = startRestrictionJobs(t, true, store.DB(), time.Hour, time.Minute, news)
	waitUntil(t, 10*time.Second, "a restarted server did not tell the person at once", func() bool {
		return holds(`SELECT COUNT(*) = 2 FROM sesame_account_notices WHERE account_id = 'ended-job-1'`)
	})
	stop()
	if endedRestrictionsInterval > 5*time.Minute || restrictionNoticesBudget <= 0 || restrictionNoticesBudget >= endedRestrictionsInterval {
		t.Fatalf("notices can take %s of every %s", restrictionNoticesBudget, endedRestrictionsInterval)
	}
}

func TestAServerWithoutBackgroundJobsKeepsConvertedRestrictionsOwed(t *testing.T) {
	store, exec, holds := restrictionFixtures(t, "ended-canary", 1)
	exec(`UPDATE sesame_accounts SET suspended_at = NOW() - INTERVAL '9 days', suspended_reason = 'reason_withheld', suspended_until = NOW() + INTERVAL '2 days' WHERE id = 'ended-canary-1'`)
	exec(`INSERT INTO sesame_owed_start_notices (account_id, measure, started_at) SELECT id, 'account_suspend', suspended_at FROM sesame_accounts WHERE id = 'ended-canary-1'`)
	news := httpapi.WithheldRestrictionNews(nil, nil, "https://account.example.invalid")
	stop := startRestrictionJobs(t, false, store.DB(), 5*time.Millisecond, time.Minute, news)
	time.Sleep(200 * time.Millisecond)
	stop()
	if !holds(`SELECT EXISTS (SELECT 1 FROM sesame_owed_start_notices WHERE account_id = 'ended-canary-1') AND NOT EXISTS (SELECT 1 FROM sesame_account_notices WHERE account_id = 'ended-canary-1')`) {
		t.Fatal("a server without background jobs sent or lost an owed notice")
	}
	startRestrictionJobs(t, true, store.DB(), time.Hour, time.Minute, news)
	waitUntil(t, 10*time.Second, "the notice was not stored once background jobs were on", func() bool {
		return holds(`SELECT NOT EXISTS (SELECT 1 FROM sesame_owed_start_notices WHERE account_id = 'ended-canary-1') AND (SELECT COUNT(*) FROM sesame_account_notices WHERE account_id = 'ended-canary-1') = 1`)
	})
}

func TestMainRunsTheLiftsAndTheNoticesAsSeparateJobs(t *testing.T) {
	source := readMainSource(t)
	for name, call := range map[string]string{"ended restrictions": "runEndedRestrictions(ctx, store.DB(), endedRestrictionsInterval)", "restriction notices": "runRestrictionNotices(ctx, store.DB(), endedRestrictionsInterval, restrictionNoticesBudget, httpapi.WithheldRestrictionNews(emailSender, storedText, webOrigin))"} {
		if !strings.Contains(source, `jobs = append(jobs, backgroundJob{name: "`+name+`", run: func(ctx context.Context) {`+"\n\t\t"+call+"\n\t}})") {
			t.Fatalf("main has no background job of its own for %s", name)
		}
	}
}

func TestStuckNoticesNeverHoldUpALift(t *testing.T) {
	store, exec, holds := restrictionFixtures(t, "ended-stuck", 9)
	exec(`INSERT INTO sesame_owed_end_notices (account_id, measure) SELECT 'ended-stuck-' || n, 'account_suspend' FROM generate_series(1, 8) n`)
	hanging, release := make(chan struct{}, 1), make(chan struct{})
	startRestrictionJobs(t, true, store.DB(), 10*time.Millisecond, time.Minute, func(ctx context.Context, _ *sql.Tx, _ string, _ adminstore.RestrictionNews) (bool, error) {
		select {
		case hanging <- struct{}{}:
		default:
		}
		<-release
		return false, errors.New("fictional outage")
	})
	t.Cleanup(sync.OnceFunc(func() { close(release) }))
	<-hanging
	exec(`UPDATE sesame_accounts SET suspended_at = NOW() - INTERVAL '1 day', suspended_reason = 'reason_withheld', suspended_until = NOW() - INTERVAL '1 second' WHERE id = 'ended-stuck-9'`)
	waitUntil(t, 10*time.Second, "a stuck notice held up a lift", func() bool {
		return holds(`SELECT suspended_at IS NULL FROM sesame_accounts WHERE id = 'ended-stuck-9'`)
	})
}

func TestAPassOfNoticesEndsWithItsBudget(t *testing.T) {
	store, exec, _ := restrictionFixtures(t, "ended-budget", 1)
	exec(`INSERT INTO sesame_owed_end_notices (account_id, measure) VALUES ('ended-budget-1', 'account_suspend')`)
	const budget = 200 * time.Millisecond
	left := make(chan time.Duration, 1)
	startRestrictionJobs(t, true, store.DB(), time.Hour, budget, func(ctx context.Context, _ *sql.Tx, _ string, _ adminstore.RestrictionNews) (bool, error) {
		deadline, _ := ctx.Deadline()
		left <- time.Until(deadline)
		<-ctx.Done()
		return false, ctx.Err()
	})
	select {
	case remaining := <-left:
		if remaining > budget {
			t.Fatalf("a notice could still take %s of a pass of %s", remaining, budget)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no notice was tried")
	}
}

func TestALiftOutwaitsAStuckNoticeForTheSamePerson(t *testing.T) {
	store, exec, holds := restrictionFixtures(t, "ended-same", 1)
	exec(`INSERT INTO sesame_mail_mailboxes (id, account_id, oidc_sub, primary_address, quota_bytes, outbound_enabled, outbound_paused_reason, outbound_paused_at, outbound_paused_until)
		VALUES ('mb_ended_same_fixture', 'ended-same-1', 'sub-ended-same', 'ended-same@mail.example.invalid', 1000, FALSE, 'staff_reason_withheld', NOW() - INTERVAL '1 day', NOW() - INTERVAL '1 second')`)
	exec(`INSERT INTO sesame_owed_end_notices (account_id, measure) VALUES ('ended-same-1', 'account_suspend')`)
	hanging, done := make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = adminstore.SendOwedNotices(t.Context(), store.DB(), func(ctx context.Context, _ *sql.Tx, _ string, _ adminstore.RestrictionNews) (bool, error) {
			hanging <- struct{}{}
			<-ctx.Done()
			return false, ctx.Err()
		})
	}()
	<-hanging
	lifted, failed, err := adminstore.LiftEndedRestrictions(t.Context(), store.DB(), time.Now().UTC())
	<-done
	if lifted != 1 || failed != 0 || err != nil || !holds(`SELECT outbound_enabled FROM sesame_mail_mailboxes WHERE account_id = 'ended-same-1'`) {
		t.Fatalf("lift = %d %d %v", lifted, failed, err)
	}
}
