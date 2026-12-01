package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/httpapi"
	"usesesame.app/backend/internal/testdb"
)

type failingTotalsStore struct {
	*accounts.PostgresStore
	purged int
	totals int
}

func (s *failingTotalsStore) PurgeExpired(context.Context) error {
	s.purged++
	return nil
}

func (s *failingTotalsStore) RecordDailyTotals(context.Context, time.Time) error {
	s.totals++
	return errors.New("fictional database outage")
}

func TestAFailedDailyTotalsWriteLeavesTheRestOfMaintenanceRunning(t *testing.T) {
	store := &failingTotalsStore{PostgresStore: testdb.Open(t, accounts.Open)}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	state := httpapi.NewMaintenanceState()
	runMaintenanceOnce(context.Background(), store, nil, state, key, "fictional-key")
	if store.purged != 1 || store.totals != 1 {
		t.Fatalf("purged %d times and recorded totals %d times, want once each", store.purged, store.totals)
	}
	if state.Snapshot().LastRunAt == nil {
		t.Fatal("the maintenance pass stopped before it finished")
	}
}
