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

type totalsProbeStore struct {
	*accounts.PostgresStore
	slowPurge   bool
	purged      int
	totals      int
	liveContext bool
}

func (s *totalsProbeStore) PurgeExpired(ctx context.Context) error {
	s.purged++
	if s.slowPurge {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (s *totalsProbeStore) RecordDailyTotalsNow(ctx context.Context) error {
	s.totals++
	s.liveContext = ctx.Err() == nil
	return errors.New("fictional database outage")
}

func maintenanceKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestAFailedDailyTotalsWriteLeavesTheRestOfMaintenanceRunning(t *testing.T) {
	store := &totalsProbeStore{PostgresStore: testdb.Open(t, accounts.Open)}
	state := httpapi.NewMaintenanceState()
	maintenancePass(context.Background(), store, nil, state, maintenanceKey(t), "fictional-key")
	if store.purged != 1 || store.totals != 1 {
		t.Fatalf("purged %d times and recorded totals %d times, want once each", store.purged, store.totals)
	}
	if state.Snapshot().LastRunAt == nil {
		t.Fatal("the maintenance pass stopped before it finished")
	}
}

func TestTheDailyTotalsGetTheirOwnBudgetAfterTheRestOfMaintenance(t *testing.T) {
	previous := maintenanceBudget
	maintenanceBudget = 20 * time.Millisecond
	t.Cleanup(func() { maintenanceBudget = previous })
	store := &totalsProbeStore{PostgresStore: testdb.Open(t, accounts.Open), slowPurge: true}
	maintenancePass(context.Background(), store, nil, httpapi.NewMaintenanceState(), maintenanceKey(t), "fictional-key")
	if store.totals != 1 || !store.liveContext {
		t.Fatalf("the totals ran %d times, with a live context %v, after the maintenance budget ran out", store.totals, store.liveContext)
	}
}

func TestTheDailyTotalsStopWhenTheServerShutsDown(t *testing.T) {
	store := &totalsProbeStore{PostgresStore: testdb.Open(t, accounts.Open)}
	stopping, stop := context.WithCancel(context.Background())
	stop()
	maintenancePass(stopping, store, nil, httpapi.NewMaintenanceState(), maintenanceKey(t), "fictional-key")
	if store.totals != 1 || store.liveContext {
		t.Fatalf("the totals ran %d times with a live context %v after shutdown began", store.totals, store.liveContext)
	}
}
