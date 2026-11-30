package pgstore

import (
	"context"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/syncsvc"
)

func TestASerializationConflictIsRetriedAndCounted(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()
	insertTestVault(t, store, testVaultID)
	before := ConflictRetries()
	read := make(chan struct{})
	written := make(chan struct{})
	var once sync.Once
	attempts := 0
	done := make(chan error, 1)
	go func() {
		done <- store.Update(ctx, func(tx syncsvc.Tx) error {
			attempts++
			vault, err := tx.VaultByID(testVaultID)
			if err != nil {
				return err
			}
			once.Do(func() {
				close(read)
				<-written
			})
			vault.HeadIndex++
			return tx.UpdateVault(vault)
		})
	}()
	<-read
	if err := store.Update(ctx, func(tx syncsvc.Tx) error {
		vault, err := tx.VaultByID(testVaultID)
		if err != nil {
			return err
		}
		vault.HeadIndex += 10
		return tx.UpdateVault(vault)
	}); err != nil {
		t.Fatalf("competing update: %v", err)
	}
	close(written)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the conflicted update did not succeed on retry: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the conflicted update never finished")
	}
	if attempts < 2 {
		t.Fatalf("attempts = %d, want a retry after the conflict", attempts)
	}
	if got := ConflictRetries() - before; got < 1 {
		t.Fatalf("conflict retries counted = %d, want at least 1", got)
	}
	var head uint64
	if err := store.View(ctx, func(tx syncsvc.Tx) error {
		vault, err := tx.VaultByID(testVaultID)
		head = vault.HeadIndex
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if head != 12 {
		t.Fatalf("head index = %d, want both updates applied once", head)
	}
}
