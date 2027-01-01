package accounts

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

func seedSyncLicence(t *testing.T, db *sql.DB, id, accountID, source, status string, expiresAt, graceEndsAt *time.Time) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `
		INSERT INTO sesame_licences (id, account_id, product, status, source, expires_at, grace_ends_at)
		VALUES ($1, $2, 'sync', $3, $4, $5, $6)
	`, id, accountID, status, source, expiresAt, graceEndsAt); err != nil {
		t.Fatalf("seed licence %s: %v", id, err)
	}
}

func moveSyncLicence(t *testing.T, db *sql.DB, id, status string, graceEndsAt *time.Time) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `UPDATE sesame_licences SET status = $2, grace_ends_at = $3 WHERE id = $1`, id, status, graceEndsAt); err != nil {
		t.Fatalf("move licence %s to %s: %v", id, status, err)
	}
}

func TestSyncIsFreeForEveryConfirmedAccount(t *testing.T) {
	store, db := lifecycleTestStore(t)
	ctx := context.Background()
	past := time.Now().UTC().Add(-time.Hour)
	future := time.Now().UTC().Add(time.Hour)

	cases := []struct {
		name      string
		verify    bool
		suspended bool
		seed      func(accountID string)
		allowed   bool
	}{
		{name: "no licence", verify: true, allowed: true},
		{name: "a licence whose end has passed", verify: true, seed: func(id string) {
			seedSyncLicence(t, db, id+"-l", id, "billing", "active", &past, nil)
		}, allowed: true},
		{name: "an unpaid licence after its grace period", verify: true, seed: func(id string) {
			seedSyncLicence(t, db, id+"-l", id, "billing", "grace_period", &future, &past)
		}, allowed: true},
		{name: "a revoked licence", verify: true, seed: func(id string) {
			seedSyncLicence(t, db, id+"-l", id, "manual", "active", nil, nil)
			moveSyncLicence(t, db, id+"-l", "revoked", nil)
		}, allowed: true},
		{name: "an unverified email with an active licence", seed: func(id string) {
			seedSyncLicence(t, db, id+"-l", id, "manual", "active", nil, nil)
		}},
		{name: "a suspended account", verify: true, suspended: true},
	}
	for index, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			accountID := "acct-sync-access-" + string(rune('a'+index))
			seedSecurityAccount(t, db, accountID, tc.verify)
			if tc.suspended {
				if _, err := db.ExecContext(ctx, `UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = $1`, accountID); err != nil {
					t.Fatal(err)
				}
			}
			if tc.seed != nil {
				tc.seed(accountID)
			}
			allowed, err := store.SyncAllowed(ctx, accountID)
			if err != nil || allowed != tc.allowed {
				t.Fatalf("SyncAllowed = %v, %v, want %v", allowed, err, tc.allowed)
			}
		})
	}
}

func TestFreeSyncGivesNoPaidProduct(t *testing.T) {
	store, db := lifecycleTestStore(t)
	seedSecurityAccount(t, db, "acct-sync-no-product", true)
	products, err := store.ActiveProducts(context.Background(), "acct-sync-no-product")
	if err != nil || len(products) != 0 {
		t.Fatalf("active products = %v, %v", products, err)
	}
}

func TestSyncForAnUnknownAccountIsNotFound(t *testing.T) {
	store, _ := lifecycleTestStore(t)
	if _, err := store.SyncAllowed(context.Background(), "acct-sync-access-missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SyncAllowed for a missing account = %v, want ErrNotFound", err)
	}
}

func TestOnlyOneLiveSyncLicencePerSourceCanExist(t *testing.T) {
	_, db := lifecycleTestStore(t)
	seedSecurityAccount(t, db, "acct-sync-one-live", true)
	seedSyncLicence(t, db, "acct-sync-one-live-a", "acct-sync-one-live", "billing", "active", nil, nil)
	if _, err := db.ExecContext(context.Background(), `
		INSERT INTO sesame_licences (id, account_id, product, status, source) VALUES ('acct-sync-one-live-b', 'acct-sync-one-live', 'sync', 'active', 'billing')
	`); err == nil {
		t.Fatalf("a second live billing licence was accepted")
	}
	seedSyncLicence(t, db, "acct-sync-one-live-c", "acct-sync-one-live", "manual", "active", nil, nil)
	moveSyncLicence(t, db, "acct-sync-one-live-a", "expired", nil)
	seedSyncLicence(t, db, "acct-sync-one-live-d", "acct-sync-one-live", "billing", "active", nil, nil)
}

func TestEntitlementEventsRecordTheReasonAndEveryChangeOfEnd(t *testing.T) {
	_, db := lifecycleTestStore(t)
	ctx := context.Background()
	seedSecurityAccount(t, db, "acct-sync-events", true)
	first := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT set_config('sesame.entitlement_reason', 'fictional_reason', true)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sesame_licences (id, account_id, product, status, source, expires_at) VALUES ('acct-sync-events-l', 'acct-sync-events', 'sync', 'active', 'billing', $1)`, first); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sesame_licences SET expires_at = $2 WHERE id = $1`, "acct-sync-events-l", first.Add(30*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sesame_licences SET receipt_reference = 'unrelated' WHERE id = $1`, "acct-sync-events-l"); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, `SELECT COALESCE(from_status, ''), to_status, reason FROM sesame_entitlement_events WHERE licence_id = 'acct-sync-events-l' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var from, to, reason string
		if err := rows.Scan(&from, &to, &reason); err != nil {
			t.Fatal(err)
		}
		got = append(got, from+">"+to+":"+reason)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{">active:fictional_reason", "active>active:"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("entitlement events = %v, want %v", got, want)
	}
}
