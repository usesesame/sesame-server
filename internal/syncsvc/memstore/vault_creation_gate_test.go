package memstore

import (
	"context"
	"testing"
	"time"

	"usesesame.app/backend/internal/syncsvc"
)

func TestAVaultInsertWaitsWhileCreationIsPausedAndTheCheckStillAnswers(t *testing.T) {
	store := New()
	ctx := context.Background()
	release, err := store.PauseVaultCreation(ctx)
	if err != nil {
		t.Fatalf("pause: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		now := time.Unix(1_800_000_000, 0).UTC()
		done <- store.Update(ctx, func(tx syncsvc.Tx) error {
			return tx.InsertVault(syncsvc.Vault{ID: "vault-gate-memstore", OwnerKey: "owner-gate-memstore", HeadIndex: 1, Epoch: 1, CreatedAt: now, UpdatedAt: now})
		})
	}()
	select {
	case err := <-done:
		release()
		t.Fatalf("a vault was inserted while creation was paused: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	checked := make(chan bool, 1)
	go func() {
		exists, _ := store.AnyVault(ctx)
		checked <- exists
	}()
	select {
	case exists := <-checked:
		if exists {
			t.Fatal("the vault check saw a vault while creation was paused")
		}
	case <-time.After(2 * time.Second):
		release()
		t.Fatal("the vault check deadlocked against the paused insert")
	}
	release()
	release()
	if err := <-done; err != nil {
		t.Fatalf("insert after release: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if release, err := store.PauseVaultCreation(cancelled); err == nil {
		release()
		t.Fatal("a pause was granted on a cancelled context")
	}
}
