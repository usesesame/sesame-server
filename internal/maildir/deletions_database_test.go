package maildir_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/maildir"
	"usesesame.app/backend/internal/testdb"
)

func deletionFor(t *testing.T, svc *maildir.Service, address string) (maildir.Deletion, bool) {
	t.Helper()
	after := ""
	for range 1000 {
		page, err := svc.ListDeletions(context.Background(), after)
		if err != nil {
			t.Fatalf("list deletions: %v", err)
		}
		if len(page.Deletions) == 0 {
			return maildir.Deletion{}, false
		}
		for _, deletion := range page.Deletions {
			if deletion.Address == address {
				return deletion, true
			}
			after = deletion.ID
		}
	}
	t.Fatal("the deletion pages never end")
	return maildir.Deletion{}, false
}

func startWithoutDeletions(t *testing.T, store *accounts.PostgresStore) {
	t.Helper()
	forget := func() {
		if _, err := store.DB().ExecContext(context.Background(), `DELETE FROM sesame_mail_deletions`); err != nil {
			t.Errorf("clear mail deletions: %v", err)
		}
	}
	forget()
	t.Cleanup(forget)
}

func deletionService(t *testing.T) (*accounts.PostgresStore, *maildir.Service, *fakeDNS) {
	t.Helper()
	store := testdb.Open(t, accounts.Open)
	dns := newFakeDNS()
	clock := &fakeClock{now: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)}
	svc := newTestService(t, store, clock, dns)
	startWithoutDeletions(t, store)
	return store, svc, dns
}

func TestEveryAccountDeletionRecordsItsMailbox(t *testing.T) {
	store, svc, _ := deletionService(t)
	ctx := context.Background()

	for _, by := range []string{"person", "staff"} {
		accountID := seedAccount(t, store, "gone-"+by, true, true)
		mailbox, _, err := openMailbox(t, svc, store, accountID, "gone-"+by)
		if err != nil {
			t.Fatalf("activate: %v", err)
		}
		kept, err := svc.ClaimAlias(ctx, accountID, "gone-alias-"+by, "alias.example.test")
		if err != nil {
			t.Fatalf("alias: %v", err)
		}
		disabled, err := svc.ClaimAlias(ctx, accountID, "gone-old-"+by, "alias.example.test")
		if err != nil {
			t.Fatalf("second alias: %v", err)
		}
		if err := svc.DisableAlias(ctx, accountID, disabled.ID); err != nil {
			t.Fatalf("disable alias: %v", err)
		}
		if _, found := deletionFor(t, svc, mailbox.PrimaryAddress); found {
			t.Fatalf("%s: a live mailbox has a deletion", by)
		}
		before := time.Now().Add(-time.Minute)
		if by == "person" {
			var generation int64
			if err = store.DB().QueryRowContext(ctx, `SELECT security_generation FROM sesame_accounts WHERE id = $1`, accountID).Scan(&generation); err == nil {
				err = store.DeleteAccount(ctx, accountID, generation)
			}
		} else {
			_, err = store.DB().ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1`, accountID)
		}
		if err != nil {
			t.Fatalf("%s delete: %v", by, err)
		}
		deletion, found := deletionFor(t, svc, mailbox.PrimaryAddress)
		if !found {
			t.Fatalf("%s: the deletion of an account with a mailbox recorded nothing", by)
		}
		if want := []string{kept.Address, disabled.Address}; !slices.Equal(deletion.Aliases, want) {
			t.Fatalf("%s: aliases %v, want %v", by, deletion.Aliases, want)
		}
		if deletion.DeletedAt.Before(before) || deletion.DeletedAt.After(time.Now().Add(time.Minute)) {
			t.Fatalf("%s: deleted at %v", by, deletion.DeletedAt)
		}
	}
}

func TestAnAccountWithoutAMailboxRecordsNoMailDeletion(t *testing.T) {
	store, svc, _ := deletionService(t)
	accountID := seedAccount(t, store, "no-mailbox", true, true)
	if err := testdb.DeleteAccount(context.Background(), store.DB(), accountID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	page, err := svc.ListDeletions(context.Background(), "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(page.Deletions) != 0 || page.Withheld != 0 {
		t.Fatalf("got %+v, want nothing", page)
	}
}

func TestARolledBackDeletionRecordsNoMailDeletion(t *testing.T) {
	store, svc, _ := deletionService(t)
	ctx := context.Background()
	accountID := seedAccount(t, store, "rolled-back", true, true)
	mailbox, _, err := openMailbox(t, svc, store, accountID, "rolled-back")
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	tx, err := store.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1`, accountID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if _, found := deletionFor(t, svc, mailbox.PrimaryAddress); found {
		t.Fatal("a rolled back deletion still removes the mailbox")
	}
}

func TestADeletionWaitsForAnAliasBeingClaimed(t *testing.T) {
	store, svc, _ := deletionService(t)
	ctx := context.Background()
	accountID := seedAccount(t, store, "alias-race", true, true)
	mailbox, _, err := openMailbox(t, svc, store, accountID, "alias-race")
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	claim, err := store.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer claim.Rollback()
	var mailboxID string
	if err := claim.QueryRowContext(ctx, `SELECT id FROM sesame_mail_mailboxes WHERE account_id = $1 FOR UPDATE`, accountID).Scan(&mailboxID); err != nil {
		t.Fatalf("lock mailbox: %v", err)
	}
	connection, err := store.DB().Conn(ctx)
	if err != nil {
		t.Fatalf("connection: %v", err)
	}
	defer connection.Close()
	var backend int
	if err := connection.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&backend); err != nil {
		t.Fatalf("backend: %v", err)
	}
	deleted := make(chan error, 1)
	go func() {
		_, err := connection.ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1`, accountID)
		deleted <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting bool
		if err := store.DB().QueryRowContext(ctx, `SELECT cardinality(pg_blocking_pids($1)) > 0`, backend).Scan(&waiting); err != nil {
			t.Fatalf("lock state: %v", err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the deletion never waited for the alias claim")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := claim.ExecContext(ctx, `
		INSERT INTO sesame_mail_aliases (id, mailbox_id, address, local_part, domain, wkd_hash)
		VALUES ('al_fictional_race_alias', $1, 'late-alias@alias.example.test', 'late-alias', 'alias.example.test', repeat('a', 32))
	`, mailboxID); err != nil {
		t.Fatalf("insert alias: %v", err)
	}
	if err := claim.Commit(); err != nil {
		t.Fatalf("commit alias: %v", err)
	}
	if err := <-deleted; err != nil {
		t.Fatalf("delete: %v", err)
	}
	deletion, found := deletionFor(t, svc, mailbox.PrimaryAddress)
	if !found || !slices.Contains(deletion.Aliases, "late-alias@alias.example.test") {
		t.Fatalf("got %+v found=%v, want the alias claimed during the deletion", deletion, found)
	}
}

func TestADeletionIsWithheldWhileItsAddressIsLive(t *testing.T) {
	store, svc, _ := deletionService(t)
	ctx := context.Background()
	accountID := seedAccount(t, store, "live-again", true, true)
	mailbox, _, err := openMailbox(t, svc, store, accountID, "live-again")
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO sesame_mail_deletions (address) VALUES ($1), ('other-gone@mail.example.test')`, mailbox.PrimaryAddress); err != nil {
		t.Fatalf("insert deletions: %v", err)
	}
	page, err := svc.ListDeletions(ctx, "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if page.Withheld != 1 || len(page.Deletions) != 1 || page.Deletions[0].Address != "other-gone@mail.example.test" {
		t.Fatalf("got %+v, want the live address withheld and the other listed", page)
	}
}

func TestDeletionPagesReachEveryRecord(t *testing.T) {
	store, svc, _ := deletionService(t)
	ctx := context.Background()
	if _, err := store.DB().ExecContext(ctx, `
		INSERT INTO sesame_mail_deletions (address) SELECT 'paged-' || n || '@mail.example.test' FROM generate_series(1, 23) n
	`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	seen := map[string]bool{}
	after := ""
	for range 10 {
		page, err := svc.ListDeletions(ctx, after)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(page.Deletions) == 0 {
			break
		}
		if len(page.Deletions) > 10 {
			t.Fatalf("a page holds %d records", len(page.Deletions))
		}
		for _, deletion := range page.Deletions {
			seen[deletion.Address] = true
			after = deletion.ID
		}
	}
	if len(seen) != 23 {
		t.Fatalf("saw %d of 23 deletions", len(seen))
	}
	if _, err := svc.ListDeletions(ctx, "not an id"); !errors.Is(err, maildir.ErrInvalidInput) {
		t.Fatalf("bad cursor: %v", err)
	}
}

func TestForgettingADeletionLeavesNoAddressBehind(t *testing.T) {
	store, svc, _ := deletionService(t)
	ctx := context.Background()
	accountID := seedAccount(t, store, "forgotten", true, true)
	mailbox, _, err := openMailbox(t, svc, store, accountID, "forgotten")
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if err := testdb.DeleteAccount(ctx, store.DB(), accountID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	deletion, found := deletionFor(t, svc, mailbox.PrimaryAddress)
	if !found {
		t.Fatal("no deletion")
	}
	for range 2 {
		if err := svc.ForgetDeletion(ctx, deletion.ID); err != nil {
			t.Fatalf("forget: %v", err)
		}
	}
	var rows int
	if err := store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_mail_deletions WHERE strpos(sesame_mail_deletions::text, 'forgotten') > 0`).Scan(&rows); err != nil {
		t.Fatalf("count: %v", err)
	}
	if rows != 0 {
		t.Fatal("the address is still stored")
	}
	if err := svc.ForgetDeletion(ctx, "short"); !errors.Is(err, maildir.ErrInvalidInput) {
		t.Fatalf("bad id: %v", err)
	}
}

func TestLeftoverCountsAreExactAndHoldNoNames(t *testing.T) {
	store, svc, _ := deletionService(t)
	ctx := context.Background()
	live := seedAccount(t, store, "count-live", true, true)
	liveBox, _, err := openMailbox(t, svc, store, live, "count-live")
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	suspended := seedAccount(t, store, "count-susp", true, true)
	suspendedBox, _, err := openMailbox(t, svc, store, suspended, "count-susp")
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = $1`, suspended); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO sesame_mail_deletions (address) VALUES ('count-waiting@mail.example.test')`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	counts, err := svc.CountLeftovers(ctx, []string{
		liveBox.PrimaryAddress, strings.ToUpper(suspendedBox.PrimaryAddress), "count-waiting@mail.example.test",
		"count-old@mail.example.test", "Count-Old@mail.example.test", "count-older@mail.example.test",
	})
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if counts != (maildir.Leftovers{Leftover: 2, Waiting: 1}) {
		t.Fatalf("got %+v, want 2 leftover and 1 waiting", counts)
	}
	if _, err := svc.CountLeftovers(ctx, make([]string, maildir.MaxLeftoverAddresses+1)); !errors.Is(err, maildir.ErrInvalidInput) {
		t.Fatalf("oversized list: %v", err)
	}
	if _, err := svc.CountLeftovers(ctx, []string{"no-address"}); !errors.Is(err, maildir.ErrInvalidInput) {
		t.Fatalf("bad address: %v", err)
	}
}
