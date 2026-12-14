package names_test

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/names"
	"usesesame.app/backend/internal/testdb"
)

const sharedKey = "fictional-name-pepper-shared-by-database-tests"

var now = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func openClaims(t *testing.T) (*sql.DB, *names.Claims) {
	t.Helper()
	store := testdb.Open(t, accounts.Open)
	db := store.DB()
	claims, err := names.Open(context.Background(), db, sharedKey)
	if err != nil || !claims.Ready() {
		t.Fatalf("open claims: ready=%v err=%v", claims.Ready(), err)
	}
	clear := func() { _, _ = db.ExecContext(context.Background(), `DELETE FROM sesame_name_claims`) }
	clear()
	t.Cleanup(clear)
	return db, claims
}

func claim(t *testing.T, db *sql.DB, claims *names.Claims, name string) error {
	t.Helper()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback()
	if err := claims.Claim(context.Background(), tx, name, now); err != nil {
		return err
	}
	return tx.Commit()
}

func TestClaimRefusesTheSameNameInAnyCase(t *testing.T) {
	db, claims := openClaims(t)
	if err := claim(t, db, claims, "rasa"); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	for _, again := range []string{"rasa", "RASA", " Rasa "} {
		if err := claim(t, db, claims, again); !errors.Is(err, names.ErrTaken) {
			t.Fatalf("claim %q again: %v, want ErrTaken", again, err)
		}
	}
	if err := claim(t, db, claims, "postmaster"); !errors.Is(err, names.ErrInvalid) {
		t.Fatalf("reserved name: %v", err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sesame_name_claims`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("claims rows = %d, %v; want 1", count, err)
	}
}

func TestClaimRolledBackLeavesTheNameFree(t *testing.T) {
	db, claims := openClaims(t)
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := claims.Claim(context.Background(), tx, "rasa", now); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if err := claim(t, db, claims, "rasa"); err != nil {
		t.Fatalf("claim after rollback: %v", err)
	}
}

func TestConcurrentClaimsLetExactlyOneWin(t *testing.T) {
	db, claims := openClaims(t)
	const racers = 8
	var wg sync.WaitGroup
	results := make(chan error, racers)
	start := make(chan struct{})
	for range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tx, err := db.BeginTx(context.Background(), nil)
			if err != nil {
				results <- err
				return
			}
			defer tx.Rollback()
			if err := claims.Claim(context.Background(), tx, "rasa", now); err != nil {
				results <- err
				return
			}
			results <- tx.Commit()
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	won, taken := 0, 0
	for err := range results {
		switch {
		case err == nil:
			won++
		case errors.Is(err, names.ErrTaken):
			taken++
		default:
			t.Fatalf("unexpected claim error: %v", err)
		}
	}
	if won != 1 || taken != racers-1 {
		t.Fatalf("won=%d taken=%d, want 1 and %d", won, taken, racers-1)
	}
}

func TestStoredClaimsHoldOnlyKeyedHashes(t *testing.T) {
	db, claims := openClaims(t)
	if err := claim(t, db, claims, "rasa.k"); err != nil {
		t.Fatalf("claim: %v", err)
	}
	var hash []byte
	if err := db.QueryRow(`SELECT name_hash FROM sesame_name_claims`).Scan(&hash); err != nil {
		t.Fatalf("read claim: %v", err)
	}
	if len(hash) != 32 {
		t.Fatalf("stored %d bytes, want a 32 byte hash", len(hash))
	}
	var readable bool
	if err := db.QueryRow(`SELECT position('rasa' in encode(name_hash, 'escape')) > 0 FROM sesame_name_claims`).Scan(&readable); err != nil || readable {
		t.Fatalf("the stored claim contains the name: %v %v", readable, err)
	}
}

func TestAnotherPepperClosesClaimsWithoutStoppingStartUp(t *testing.T) {
	db, claims := openClaims(t)
	if err := claim(t, db, claims, "rasa"); err != nil {
		t.Fatalf("claim: %v", err)
	}
	other, err := names.Open(context.Background(), db, "fictional-a-different-name-pepper-0000002")
	if err != nil {
		t.Fatalf("open with another pepper: %v", err)
	}
	if other.Ready() {
		t.Fatal("claims opened with a pepper the database never used")
	}
	if err := claim(t, db, other, "rasa"); !errors.Is(err, names.ErrUnavailable) {
		t.Fatalf("claim under the wrong pepper: %v", err)
	}
	for _, key := range []string{"", "fictional-short"} {
		closed, err := names.Open(context.Background(), db, key)
		if err != nil || closed.Ready() {
			t.Fatalf("pepper %q: ready=%v err=%v", key, closed.Ready(), err)
		}
	}
	again, err := names.Open(context.Background(), db, sharedKey)
	if err != nil || !again.Ready() {
		t.Fatalf("reopen with the bound pepper: ready=%v err=%v", again.Ready(), err)
	}
	if err := claim(t, db, again, "rasa"); !errors.Is(err, names.ErrTaken) {
		t.Fatalf("name claimed before must stay taken: %v", err)
	}
}

func TestClaimTimesKeepOnlyTheDay(t *testing.T) {
	db, claims := openClaims(t)
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback()
	if err := claims.Claim(context.Background(), tx, "rasa", time.Date(2026, 12, 13, 17, 42, 9, 5, time.UTC)); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	var claimedAt time.Time
	if err := db.QueryRow(`SELECT claimed_at FROM sesame_name_claims`).Scan(&claimedAt); err != nil {
		t.Fatalf("read: %v", err)
	}
	if !claimedAt.Equal(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("claimed_at = %v, want the start of the day", claimedAt)
	}
}
