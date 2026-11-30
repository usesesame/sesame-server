package pgstore

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/syncsvc"
)

func TestManyAccountsCreatingVaultsAtOnceAllSucceed(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()
	const creators = 24
	var wait sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, creators)
	for index := range creators {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			owner := fmt.Sprintf("owner-concurrent-%02d", index)
			now := time.Unix(1_800_000_000, 0).UTC()
			errs[index] = store.Update(ctx, func(tx syncsvc.Tx) error {
				if _, err := tx.VaultByOwner(owner); err == nil {
					return syncsvc.ErrVaultExists
				} else if !errors.Is(err, syncsvc.ErrNotFound) {
					return err
				}
				return tx.InsertVault(syncsvc.Vault{ID: fmt.Sprintf("vaultConcurrent%04d", index), OwnerKey: owner, HeadIndex: 1, Epoch: 1, CreatedAt: now, UpdatedAt: now})
			})
		}()
	}
	close(start)
	wait.Wait()
	failed := 0
	for index, err := range errs {
		if err != nil {
			failed++
			t.Logf("creator %d: %v", index, err)
		}
	}
	if failed > 0 {
		t.Fatalf("%d of %d concurrent vault creations failed", failed, creators)
	}
}

func TestRetryDelaysGrowAndStayBounded(t *testing.T) {
	for attempt := 1; attempt < maxUpdateAttempts; attempt++ {
		ceiling := min(maxRetryDelay, time.Duration(4<<attempt)*time.Millisecond)
		for range 200 {
			delay := retryDelay(attempt)
			if delay < time.Millisecond || delay > ceiling+time.Millisecond {
				t.Fatalf("attempt %d delay %v is outside 1ms to %v", attempt, delay, ceiling+time.Millisecond)
			}
		}
	}
	if retryDelay(60) > maxRetryDelay+time.Millisecond {
		t.Fatal("a late attempt waited past the cap")
	}
	seen := map[time.Duration]bool{}
	for range 50 {
		seen[retryDelay(5)] = true
	}
	if len(seen) < 10 {
		t.Fatalf("retry delays are not spread out: %d distinct values in 50", len(seen))
	}
}
