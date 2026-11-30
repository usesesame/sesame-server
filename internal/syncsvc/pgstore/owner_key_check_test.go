package pgstore

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/syncsvc"
)

func TestOwnerKeyCheckKeepsTheFirstBoundValue(t *testing.T) {
	store, db := newTestStore(t)
	ctx := context.Background()
	bound, err := store.BindOwnerKeyCheck(ctx, "fictional-check-first")
	if err != nil || bound != "fictional-check-first" {
		t.Fatalf("first bind = %q, %v", bound, err)
	}
	var created time.Time
	if err := db.QueryRowContext(ctx, `SELECT created_at FROM sesame_sync3_owner_key_check`).Scan(&created); err != nil {
		t.Fatal(err)
	}
	for _, check := range []string{"fictional-check-first", "fictional-check-other"} {
		bound, err = store.BindOwnerKeyCheck(ctx, check)
		if err != nil || bound != "fictional-check-first" {
			t.Fatalf("bind %q = %q, %v; want the first value kept", check, bound, err)
		}
	}
	var rows int
	var after time.Time
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*), MAX(created_at) FROM sesame_sync3_owner_key_check`).Scan(&rows, &after); err != nil {
		t.Fatal(err)
	}
	if rows != 1 || !after.Equal(created) {
		t.Fatalf("check table = %d rows created %v, want one row created %v", rows, after, created)
	}
}

func TestOwnerKeyCheckLetsOnlyOneOfManyConcurrentSecretsBind(t *testing.T) {
	store, _ := newTestStore(t)
	const starters = 12
	var wait sync.WaitGroup
	results := make([]string, starters)
	errs := make([]error, starters)
	start := make(chan struct{})
	for index := range starters {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			results[index], errs[index] = store.BindOwnerKeyCheck(context.Background(), fmt.Sprintf("fictional-check-%02d", index))
		}()
	}
	close(start)
	wait.Wait()
	winners := 0
	for index := range starters {
		if errs[index] != nil {
			t.Fatalf("starter %d: %v", index, errs[index])
		}
		if results[index] != results[0] {
			t.Fatalf("starters read different bound values: %q and %q", results[0], results[index])
		}
		if results[index] == fmt.Sprintf("fictional-check-%02d", index) {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("%d starters bound their value, want exactly one", winners)
	}
}

func TestAnyVaultSeesAStoredVault(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()
	if exists, err := store.AnyVault(ctx); err != nil || exists {
		t.Fatalf("empty table = %v, %v", exists, err)
	}
	now := time.Now().UTC()
	if err := store.Update(ctx, func(tx syncsvc.Tx) error {
		return tx.InsertVault(syncsvc.Vault{ID: testVaultID, OwnerKey: "owner-fixture-0001", HeadIndex: 1, Epoch: 1, CreatedAt: now, UpdatedAt: now})
	}); err != nil {
		t.Fatal(err)
	}
	if exists, err := store.AnyVault(ctx); err != nil || !exists {
		t.Fatalf("table with a vault = %v, %v", exists, err)
	}
}
