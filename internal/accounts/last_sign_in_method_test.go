package accounts

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
)

func seedPasskeys(t *testing.T, store *PostgresStore, accountID, passwordHash string, count int) [][]byte {
	t.Helper()
	ctx := context.Background()
	clearFixtureAccount(t, store.DB(), accountID)
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash, email_verified_at) VALUES ($1, $2, $3, NOW())`, accountID, accountID+"@example.invalid", passwordHash); err != nil {
		t.Fatalf("create account: %v", err)
	}
	ids := make([][]byte, 0, count)
	for index := range count {
		id := bytes.Repeat([]byte{byte(0x40 + index)}, 16)
		if err := store.AddCredential(ctx, accountID, id, []byte(`{"id":"ZmljdGlvbmFs"}`), "Fictional passkey"); err != nil {
			t.Fatalf("add passkey: %v", err)
		}
		ids = append(ids, id)
	}
	return ids
}

func TestAPasswordlessAccountKeepsItsLastPasskey(t *testing.T) {
	store, _ := lifecycleTestStore(t)
	ctx := context.Background()
	ids := seedPasskeys(t, store, "acct-last-passkey", "", 2)
	if removed, err := store.DeleteCredential(ctx, "acct-last-passkey", ids[0]); err != nil || !removed {
		t.Fatalf("delete the first of two passkeys = %v, %v", removed, err)
	}
	if removed, err := store.DeleteCredential(ctx, "acct-last-passkey", ids[1]); !errors.Is(err, ErrLastSignInMethod) || removed {
		t.Fatalf("delete the last passkey = %v, %v, want ErrLastSignInMethod", removed, err)
	}
	if removed, err := store.DeleteCredential(ctx, "acct-last-passkey", bytes.Repeat([]byte{0x7f}, 16)); err != nil || removed {
		t.Fatalf("delete an unknown passkey = %v, %v, want not found", removed, err)
	}
	if required, err := store.CredentialSetupRequired(ctx, "acct-last-passkey"); err != nil || required {
		t.Fatalf("setup required after the refused delete = %v, %v", required, err)
	}
}

func TestAnAccountWithAPasswordCanRemoveEveryPasskey(t *testing.T) {
	store, _ := lifecycleTestStore(t)
	ids := seedPasskeys(t, store, "acct-password-passkey", "fictional-hash", 1)
	if removed, err := store.DeleteCredential(context.Background(), "acct-password-passkey", ids[0]); err != nil || !removed {
		t.Fatalf("delete the only passkey of an account with a password = %v, %v", removed, err)
	}
}

func TestParallelDeletesLeaveAPasswordlessAccountOnePasskey(t *testing.T) {
	store, db := lifecycleTestStore(t)
	for round := range 20 {
		ids := seedPasskeys(t, store, "acct-parallel-passkeys", "", 6)
		start := make(chan struct{})
		var wait sync.WaitGroup
		results := make([]error, len(ids))
		for index, id := range ids {
			wait.Add(1)
			go func() {
				defer wait.Done()
				<-start
				_, results[index] = store.DeleteCredential(context.Background(), "acct-parallel-passkeys", id)
			}()
		}
		close(start)
		wait.Wait()
		var left int
		if err := db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_webauthn_credentials WHERE account_id = 'acct-parallel-passkeys'`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left != 1 {
			t.Fatalf("round %d: passkeys left after parallel deletes = %d, results %v, want 1", round, left, results)
		}
	}
}
