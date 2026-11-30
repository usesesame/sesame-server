package syncsvc_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"usesesame.app/backend/internal/syncsvc"
	"usesesame.app/backend/internal/syncsvc/memstore"
)

type storageWithoutOwnerKeyCheck struct {
	inner *memstore.Store
}

func (s storageWithoutOwnerKeyCheck) Update(ctx context.Context, fn func(syncsvc.Tx) error) error {
	return s.inner.Update(ctx, fn)
}

func (s storageWithoutOwnerKeyCheck) View(ctx context.Context, fn func(syncsvc.Tx) error) error {
	return s.inner.View(ctx, fn)
}

func newOwnerKeyCheckService(t *testing.T, storage syncsvc.Storage) *syncsvc.Service {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	service, err := syncsvc.New(storage, syncsvc.Config{ReceiptKey: key})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func TestOwnerKeyCheckBindsTheFirstSecretAndRefusesAnother(t *testing.T) {
	service := newOwnerKeyCheckService(t, memstore.New())
	ctx := context.Background()
	if err := service.BindOwnerKeyCheck(ctx, ""); !errors.Is(err, syncsvc.ErrInvalid) {
		t.Fatalf("an empty check = %v", err)
	}
	if err := service.BindOwnerKeyCheck(ctx, "fictional-check-first"); err != nil {
		t.Fatalf("first bind = %v", err)
	}
	if err := service.BindOwnerKeyCheck(ctx, "fictional-check-first"); err != nil {
		t.Fatalf("the same check again = %v", err)
	}
	if err := service.BindOwnerKeyCheck(ctx, "fictional-check-other"); !errors.Is(err, syncsvc.ErrOwnerKeyMismatch) {
		t.Fatalf("another check = %v, want a mismatch", err)
	}
	if err := service.BindOwnerKeyCheck(ctx, "fictional-check-first"); err != nil {
		t.Fatalf("a refused check replaced the bound one: %v", err)
	}
}

func TestHasVaultsReportsWhetherAnyVaultIsStored(t *testing.T) {
	store := memstore.New()
	service := newOwnerKeyCheckService(t, store)
	ctx := context.Background()
	if exists, err := service.HasVaults(ctx); err != nil || exists {
		t.Fatalf("empty store = %v, %v", exists, err)
	}
	now := time.Now().UTC()
	if err := store.Update(ctx, func(tx syncsvc.Tx) error {
		return tx.InsertVault(syncsvc.Vault{ID: "vault-fixture-0001", OwnerKey: "owner-fixture-0001", HeadIndex: 1, Epoch: 1, CreatedAt: now, UpdatedAt: now})
	}); err != nil {
		t.Fatal(err)
	}
	if exists, err := service.HasVaults(ctx); err != nil || !exists {
		t.Fatalf("store with a vault = %v, %v", exists, err)
	}
}

func TestOwnerKeyCheckFailsClosedOnStorageThatCannotCheck(t *testing.T) {
	service := newOwnerKeyCheckService(t, storageWithoutOwnerKeyCheck{inner: memstore.New()})
	if err := service.BindOwnerKeyCheck(context.Background(), "fictional-check-first"); !errors.Is(err, syncsvc.ErrOwnerKeyCheckUnsupported) {
		t.Fatalf("bind = %v", err)
	}
	if _, err := service.HasVaults(context.Background()); !errors.Is(err, syncsvc.ErrOwnerKeyCheckUnsupported) {
		t.Fatalf("HasVaults = %v", err)
	}
}
