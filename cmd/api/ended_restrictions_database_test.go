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

func TestTheRestrictionJobLiftsAtStartRetriesAndLogsNoNames(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	const id = "ended-job-account"
	remove := func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, id)
	}
	remove()
	t.Cleanup(remove)
	if _, err := store.DB().ExecContext(t.Context(), `
		INSERT INTO sesame_accounts (id, email, password_hash, suspended_at, suspended_reason, suspended_until)
		VALUES ($1, 'ended-job@example.invalid', 'fictional-hash', NOW() - INTERVAL '2 days', 'reason_withheld', NOW() - INTERVAL '1 hour')`, id); err != nil {
		t.Fatal(err)
	}
	var log syncBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	run := func(interval time.Duration, tell adminstore.RestrictionTeller) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			runEndedRestrictions(ctx, store.DB(), interval, tell)
		}()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			var held bool
			if err := store.DB().QueryRowContext(t.Context(), `SELECT suspended_at IS NOT NULL OR EXISTS (SELECT 1 FROM sesame_owed_end_notices WHERE account_id = $1) FROM sesame_accounts WHERE id = $1`, id).Scan(&held); err != nil {
				t.Fatal(err)
			}
			if !held {
				break
			}
		}
		cancel()
		<-done
	}
	ended := httpapi.WithheldRestrictionEnded(nil, "https://account.example.invalid")
	attempts := 0
	run(20*time.Millisecond, func(ctx context.Context, tx *sql.Tx, accountID string, measure adminstore.Measure) (bool, error) {
		if attempts++; attempts < 3 {
			return false, errors.New("fictional outage")
		}
		return ended(ctx, tx, accountID, measure)
	})
	if attempts != 3 || strings.Count(log.String(), "could not tell everyone that a restriction ended") != 2 || !strings.Contains(log.String(), "count=1") {
		t.Fatalf("attempts %d, log %s", attempts, log.String())
	}
	if strings.Contains(log.String(), "ended-job") {
		t.Fatalf("the log names the account: %s", log.String())
	}

	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sesame_accounts SET suspended_at = NOW(), suspended_reason = 'reason_withheld', suspended_until = NOW() - INTERVAL '1 minute' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	run(time.Hour, ended)
	notices, err := store.ListNotices(t.Context(), id)
	if err != nil || len(notices) != 2 {
		t.Fatalf("a restarted server did not lift at once: %+v %v", notices, err)
	}
	if endedRestrictionsInterval > 5*time.Minute {
		t.Fatalf("the job runs only every %s", endedRestrictionsInterval)
	}
}

func TestStuckEndNoticesDoNotHoldUpTheNextLift(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	db := store.DB()
	remove := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id LIKE 'ended-stuck-%'`)
	}
	remove()
	t.Cleanup(remove)
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO sesame_accounts (id, email, password_hash) SELECT 'ended-stuck-' || n, 'ended-stuck-' || n || '@example.invalid', 'fictional-hash' FROM generate_series(1, 9) n`)
	exec(`INSERT INTO sesame_owed_end_notices (account_id, measure) SELECT 'ended-stuck-' || n, 'account_suspend' FROM generate_series(1, 8) n`)
	budget := owedEndNoticesBudget
	owedEndNoticesBudget = 50 * time.Millisecond
	t.Cleanup(func() { owedEndNoticesBudget = budget })

	ctx, cancel := context.WithCancel(t.Context())
	hanging, done := make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(done)
		runEndedRestrictions(ctx, db, 10*time.Millisecond, func(ctx context.Context, _ *sql.Tx, _ string, _ adminstore.Measure) (bool, error) {
			select {
			case hanging <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return false, ctx.Err()
		})
	}()
	defer func() {
		cancel()
		<-done
	}()
	<-hanging
	exec(`UPDATE sesame_accounts SET suspended_at = NOW() - INTERVAL '1 day', suspended_reason = 'reason_withheld', suspended_until = NOW() - INTERVAL '1 second' WHERE id = 'ended-stuck-9'`)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var held bool
		if err := db.QueryRowContext(t.Context(), `SELECT suspended_at IS NOT NULL FROM sesame_accounts WHERE id = 'ended-stuck-9'`).Scan(&held); err != nil {
			t.Fatal(err)
		}
		if !held {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stuck end notices held up a lift")
		}
	}
	if budget <= 0 || budget >= endedRestrictionsInterval {
		t.Fatalf("a pass of end notices can take %s of every %s", budget, endedRestrictionsInterval)
	}
}
