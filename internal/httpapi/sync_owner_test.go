package httpapi

import (
	"crypto/ed25519"
	"strings"
	"testing"

	"usesesame.app/backend/internal/syncsvc"
	"usesesame.app/backend/internal/syncsvc/memstore"
)

const syncOwnerTestPepper = "owner-pepper-for-tests-0123456789abcdef"

func TestSyncOwnerKeyDoesNotRevealTheAccount(t *testing.T) {
	account := "account-fixture-0001"
	key := syncOwnerKey(syncOwnerTestPepper, account)
	if strings.Contains(key, account) || len(key) != 43 {
		t.Fatalf("owner key = %q", key)
	}
	if key != syncOwnerKey(syncOwnerTestPepper, account) {
		t.Fatal("the owner key changed between calls")
	}
	if key == syncOwnerKey(syncOwnerTestPepper, "account-fixture-0002") {
		t.Fatal("two accounts share an owner key")
	}
	if key == syncOwnerKey(syncOwnerTestPepper+"x", account) {
		t.Fatal("a different pepper gave the same owner key")
	}
}

func TestSyncStaysClosedWithoutAUsableOwnerPepper(t *testing.T) {
	_, receiptKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	service, err := syncsvc.New(memstore.New(), syncsvc.Config{ReceiptKey: receiptKey})
	if err != nil {
		t.Fatal(err)
	}
	for name, pepper := range map[string]string{
		"missing":   "",
		"too short": strings.Repeat("a", SyncOwnerPepperMinimumLength-1),
	} {
		if (&api{config: Config{Sync: service, SyncOwnerPepper: pepper}}).syncHandler() != nil {
			t.Fatalf("Sync opened with a %s pepper", name)
		}
	}
	if (&api{config: Config{Sync: service, SyncOwnerPepper: syncOwnerTestPepper}}).syncHandler() == nil {
		t.Fatal("Sync stayed closed with a usable pepper")
	}
}

func TestSyncOwnerKeyCheckIsNeverAnOwnerKey(t *testing.T) {
	check := SyncOwnerKeyCheck(syncOwnerTestPepper)
	if len(check) != 43 || strings.Contains(check, syncOwnerTestPepper) {
		t.Fatalf("check = %q", check)
	}
	for _, account := range []string{"", "check-v1", "-check-v1", "account-fixture-0001"} {
		if check == syncOwnerKey(syncOwnerTestPepper, account) {
			t.Fatalf("the check equals the owner key of %q", account)
		}
	}
	if check == SyncOwnerKeyCheck(syncOwnerTestPepper+"x") {
		t.Fatal("a different pepper gave the same check")
	}
}
