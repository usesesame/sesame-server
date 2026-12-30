package testdb

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func DeleteAccount(ctx context.Context, db *sql.DB, accountID string) error {
	var deleted string
	return db.QueryRowContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1 RETURNING id`, accountID).Scan(&deleted)
}

func RaceWithDeletion(t testing.TB, db *sql.DB, accountID string, act, remove func() error) (error, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	gate, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback()
	if _, err := gate.ExecContext(ctx, `SELECT id FROM sesame_mail_mailboxes WHERE account_id = $1 FOR UPDATE`, accountID); err != nil {
		t.Fatal(err)
	}
	acted, removed := make(chan error, 1), make(chan error, 1)
	go func() { acted <- act() }()
	waitForWaiters(ctx, t, db, 1)
	go func() { removed <- remove() }()
	waitForWaiters(ctx, t, db, 2)
	if err := gate.Commit(); err != nil {
		t.Fatal(err)
	}
	return <-acted, <-removed
}

func waitForWaiters(ctx context.Context, t testing.TB, db *sql.DB, want int) {
	t.Helper()
	for {
		var waiting int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatalf("%d of %d sessions wait for a lock: %v", waiting, want, err)
		}
		if waiting >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}
