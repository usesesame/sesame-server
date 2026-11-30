package pgstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"usesesame.app/backend/internal/syncsvc"
)

func gateTestVault(id, owner string) syncsvc.Vault {
	now := time.Unix(1_800_000_000, 0).UTC()
	return syncsvc.Vault{ID: id, OwnerKey: owner, HeadIndex: 1, Epoch: 1, CreatedAt: now, UpdatedAt: now}
}

func TestPausingVaultCreationWaitsForAnInsertInFlightAndThenSeesIt(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()
	inserted := make(chan struct{})
	commit := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- store.Update(ctx, func(tx syncsvc.Tx) error {
			if err := tx.InsertVault(gateTestVault(testVaultID, "owner-gate-in-flight")); err != nil {
				return err
			}
			close(inserted)
			<-commit
			return nil
		})
	}()
	<-inserted
	paused := make(chan func(), 1)
	pauseErr := make(chan error, 1)
	go func() {
		release, err := store.PauseVaultCreation(ctx)
		pauseErr <- err
		paused <- release
	}()
	select {
	case <-paused:
		t.Fatal("the pause was granted while a vault insert was still in flight")
	case <-time.After(300 * time.Millisecond):
	}
	close(commit)
	if err := <-done; err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := <-pauseErr; err != nil {
		t.Fatalf("pause: %v", err)
	}
	release := <-paused
	defer release()
	if exists, err := store.AnyVault(ctx); err != nil || !exists {
		t.Fatalf("after the pause the committed vault = %v, %v, want it seen", exists, err)
	}
}

func TestAVaultInsertWaitsWhileCreationIsPaused(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()
	release, err := store.PauseVaultCreation(ctx)
	if err != nil {
		t.Fatalf("pause: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- store.Update(ctx, func(tx syncsvc.Tx) error {
			return tx.InsertVault(gateTestVault(testVaultID, "owner-gate-paused"))
		})
	}()
	select {
	case err := <-done:
		release()
		t.Fatalf("a vault was inserted while creation was paused: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if exists, err := store.AnyVault(ctx); err != nil || exists {
		t.Fatalf("while paused the vault table = %v, %v, want empty", exists, err)
	}
	release()
	release()
	if err := <-done; err != nil {
		t.Fatalf("insert after release: %v", err)
	}
	second, err := store.PauseVaultCreation(ctx)
	if err != nil {
		t.Fatalf("pause after release: %v", err)
	}
	second()
}

func TestPausingVaultCreationGivesUpAfterItsWait(t *testing.T) {
	store, db := newTestStore(t)
	ctx := context.Background()
	holder, err := store.PauseVaultCreation(ctx)
	if err != nil {
		t.Fatalf("first pause: %v", err)
	}
	defer holder()
	waiting := &Store{db: db, gateWait: 100 * time.Millisecond}
	started := time.Now()
	if release, err := waiting.PauseVaultCreation(ctx); err == nil {
		release()
		t.Fatal("a second pause was granted while the first was held")
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("the second pause waited %v, want about its 100ms wait", elapsed)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if release, err := store.PauseVaultCreation(cancelled); err == nil {
		release()
		t.Fatal("a pause was granted on a cancelled context")
	}
}

func TestAPauseCancelledWhileWaitingHoldsNoLock(t *testing.T) {
	store, db := newTestStore(t)
	ctx := context.Background()
	holder, err := store.PauseVaultCreation(ctx)
	if err != nil {
		t.Fatalf("first pause: %v", err)
	}
	patient := &Store{db: db, gateWait: 30 * time.Second}
	waiting, cancel := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() {
		release, err := patient.PauseVaultCreation(waiting)
		if err == nil {
			release()
		}
		result <- err
	}()
	time.Sleep(150 * time.Millisecond)
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("a pause cancelled while waiting was still granted")
		}
		if !errors.Is(err, context.Canceled) {
			t.Logf("cancelled pause error: %v", err)
		}
	case <-time.After(5 * time.Second):
		holder()
		t.Fatal("a pause kept waiting after its context was cancelled")
	}
	holder()
	quick := &Store{db: db, gateWait: 2 * time.Second}
	again, err := quick.PauseVaultCreation(ctx)
	if err != nil {
		t.Fatalf("a pause after the cancelled wait and the release: %v", err)
	}
	again()
}
