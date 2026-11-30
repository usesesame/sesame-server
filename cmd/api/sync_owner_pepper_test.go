package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"

	"usesesame.app/backend/internal/httpapi"
	"usesesame.app/backend/internal/syncsvc"
	"usesesame.app/backend/internal/syncsvc/memstore"
)

const (
	firstTestPepper  = "fictional-owner-pepper-first-0123456789"
	secondTestPepper = "fictional-owner-pepper-second-012345678"
)

type failingOwnerKeyBinder struct{}

func (failingOwnerKeyBinder) BindOwnerKeyCheck(context.Context, string) error {
	return errors.New("fictional database outage")
}

func (failingOwnerKeyBinder) HasVaults(context.Context) (bool, error) {
	return false, errors.New("fictional database outage")
}

type mismatchedOwnerKeyBinder struct{}

func (mismatchedOwnerKeyBinder) BindOwnerKeyCheck(context.Context, string) error {
	return syncsvc.ErrOwnerKeyMismatch
}

func (mismatchedOwnerKeyBinder) HasVaults(context.Context) (bool, error) {
	return false, errors.New("fictional database outage")
}

func newPepperTestService(t *testing.T) *syncsvc.Service {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	service, err := syncsvc.New(memstore.New(), syncsvc.Config{ReceiptKey: key})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func TestOpenSyncOwnerPepperBindsTheFirstPepperAndClosesSyncForAnother(t *testing.T) {
	service := newPepperTestService(t)
	ctx := context.Background()
	short := strings.Repeat("s", httpapi.SyncOwnerPepperMinimumLength-1)
	for name, pepper := range map[string]string{"missing": "", "too short": short} {
		got, err := openSyncOwnerPepper(ctx, service, pepper)
		if err != nil || got != pepper {
			t.Fatalf("%s pepper = %q, %v", name, got, err)
		}
	}
	got, err := openSyncOwnerPepper(ctx, service, firstTestPepper)
	if err != nil || got != firstTestPepper {
		t.Fatalf("first usable pepper = %q, %v; a missing or short pepper must not have bound first", got, err)
	}
	got, err = openSyncOwnerPepper(ctx, service, firstTestPepper)
	if err != nil || got != firstTestPepper {
		t.Fatalf("the same pepper on restart = %q, %v", got, err)
	}
	got, err = openSyncOwnerPepper(ctx, service, secondTestPepper)
	if err != nil || got != "" {
		t.Fatalf("a different pepper = %q, %v; want Sync closed", got, err)
	}
}

func TestOpenSyncOwnerPepperStopsTheStartWhenTheCheckCannotBeRead(t *testing.T) {
	for name, binder := range map[string]syncOwnerKeyBinder{
		"bind fails":                      failingOwnerKeyBinder{},
		"vault count fails on a mismatch": mismatchedOwnerKeyBinder{},
	} {
		got, err := openSyncOwnerPepper(context.Background(), binder, firstTestPepper)
		if err == nil || got != "" {
			t.Fatalf("%s: %q, %v; want an error and no pepper", name, got, err)
		}
	}
}
