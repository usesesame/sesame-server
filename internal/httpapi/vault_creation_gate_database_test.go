package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/syncsvc"
	"usesesame.app/backend/internal/syncsvc/memstore"
	"usesesame.app/backend/internal/syncsvc/pgstore"
	"usesesame.app/backend/internal/testdb"
)

func waitForAWaitingAdvisoryLock(t *testing.T, db *sql.DB, finished <-chan *httptest.ResponseRecorder) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case result := <-finished:
			return result, false
		default:
		}
		var waiting bool
		if err := db.QueryRowContext(context.Background(), `SELECT EXISTS (
			SELECT 1 FROM pg_locks
			WHERE locktype = 'advisory' AND NOT granted AND mode = 'ShareLock' AND objsubid = 1
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND ((classid::bigint << 32) | objid::bigint) = hashtextextended('sesame-sync3-vault-creation', 0)
		)`).Scan(&waiting); err != nil {
			t.Fatalf("read pg_locks: %v", err)
		}
		if waiting {
			return nil, true
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no vault insert ever waited on the vault creation gate")
	return nil, false
}

type failingVaultCheckStorage struct {
	*memstore.Store
}

func (failingVaultCheckStorage) AnyVault(context.Context) (bool, error) {
	return false, errors.New("fictional vault check outage")
}

func newFailingVaultCheckSyncService(t *testing.T) *syncsvc.Service {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	service, err := syncsvc.New(failingVaultCheckStorage{Store: memstore.New()}, syncsvc.Config{ReceiptKey: key})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func TestAccountDeletionWithoutAPepperStopsWhenTheVaultCheckFailsAfterTheGate(t *testing.T) {
	env := newSyncHostEnv(t)
	alpha := env.newAccount("acct-delete-gate-check-down", true)
	response := env.deleteAccountWithPepperAs(t, newFailingVaultCheckSyncService(t), "", alpha.id)
	if response.Code != http.StatusServiceUnavailable || response.Header().Get("Retry-After") != "" || errorCode(t, response) != "account_delete_unavailable" {
		t.Fatalf("delete with the vault check down after the gate = %d %s", response.Code, response.Body.String())
	}
	if accountCount(t, env.db, alpha.id) != 1 {
		t.Fatal("the account was deleted although the vault check failed")
	}
}

func TestAdminUserDeleteWithoutAPepperStopsWhenTheVaultCheckFailsAfterTheGate(t *testing.T) {
	testdb.URL(t)
	env, actor, token := newAdminDeleteEnvWithPepper(t, newFailingVaultCheckSyncService(t), "")
	env.seedAccount(t, "acct-admin-delete-gate-down", "admin-delete-gate-down-user@example.invalid")
	response := adminSessionRequest(t, env, token, http.MethodDelete, "/v1/admin/users/acct-admin-delete-gate-down", nil)
	if response.Code != http.StatusServiceUnavailable || response.Header().Get("Retry-After") != "" || errorCode(t, response) != "admin_action_unavailable" {
		t.Fatalf("admin delete with the vault check down after the gate = %d %s", response.Code, response.Body.String())
	}
	if accountCount(t, env.db, "acct-admin-delete-gate-down") != 1 {
		t.Fatal("an admin delete removed the account although the vault check failed")
	}
	if count := countAdminAudit(t, env, "user.delete", actor.ID); count != 0 {
		t.Fatalf("user.delete audit rows after a refused delete = %d", count)
	}
}

type accountsDuringDelete struct {
	*accounts.PostgresStore
	during func()
}

func (s accountsDuringDelete) DeleteAccount(ctx context.Context, accountID string, expectedGeneration int64) error {
	s.during()
	return s.PostgresStore.DeleteAccount(ctx, accountID, expectedGeneration)
}

func TestAccountDeletionWithoutAPepperKeepsAVaultCreatedDuringItFromOutlivingTheAccount(t *testing.T) {
	env := newSyncHostEnv(t)
	alpha := env.newAccount("acct-delete-gate-race", true)
	created := make(chan *httptest.ResponseRecorder, 1)
	finishedEarly := false
	response := env.deleteAccountWith(t, env.api.config.Sync, "", alpha.id, func(store accounts.Store) accounts.Store {
		return accountsDuringDelete{PostgresStore: store.(*accounts.PostgresStore), during: func() {
			go func() { created <- env.createVault(alpha, "vault-delete-gate-0001") }()
			if result, waited := waitForAWaitingAdvisoryLock(t, env.db, created); !waited {
				finishedEarly = true
				created <- result
			}
		}}
	})
	if response.Code != http.StatusNoContent {
		t.Fatalf("delete without a pepper = %d %s", response.Code, response.Body.String())
	}
	var result *httptest.ResponseRecorder
	select {
	case result = <-created:
	case <-time.After(15 * time.Second):
		t.Fatal("the vault creation never finished after the deletion released it")
	}
	if finishedEarly {
		t.Fatalf("a vault was created while the account was being deleted: %d %s", result.Code, result.Body.String())
	}
	if result.Code != http.StatusCreated {
		t.Fatalf("the vault creation that waited on the gate answered %d %s, want 201 and a cleanup", result.Code, result.Body.String())
	}
	if accountCount(t, env.db, alpha.id) != 0 {
		t.Fatal("the account survived deletion")
	}
	if count := vaultCount(t, env.db, alpha.id); count != 0 {
		t.Fatalf("a vault created during the deletion outlived the account: %d vaults, create answered %d %s", count, result.Code, result.Body.String())
	}
}

func TestAdminUserDeleteWithoutAPepperWaitsForAVaultBeingCreatedAndKeepsTheAccount(t *testing.T) {
	syncStore := testdb.Open(t, accounts.Open)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	store := pgstore.New(syncStore.DB())
	service, err := syncsvc.New(store, syncsvc.Config{ReceiptKey: key})
	if err != nil {
		t.Fatal(err)
	}
	env, actor, token := newAdminDeleteEnvWithPepper(t, service, "")
	env.seedAccount(t, "acct-admin-delete-gate", "admin-delete-gate-user@example.invalid")
	clearGateVault := func() {
		if _, err := syncStore.DB().ExecContext(context.Background(), `DELETE FROM sesame_sync3_vaults WHERE id = 'vault-admin-delete-gate'`); err != nil {
			t.Fatalf("clear the gate test vault: %v", err)
		}
	}
	clearGateVault()
	t.Cleanup(clearGateVault)

	inserted := make(chan struct{})
	commit := make(chan struct{})
	insertDone := make(chan error, 1)
	go func() {
		now := time.Now().UTC()
		insertDone <- store.Update(context.Background(), func(tx syncsvc.Tx) error {
			if err := tx.InsertVault(syncsvc.Vault{ID: "vault-admin-delete-gate", OwnerKey: syncOwnerKey(syncOwnerTestPepper, "acct-admin-delete-gate"), HeadIndex: 1, Epoch: 1, CreatedAt: now, UpdatedAt: now}); err != nil {
				return err
			}
			close(inserted)
			<-commit
			return nil
		})
	}()
	select {
	case <-inserted:
	case err := <-insertDone:
		t.Fatalf("the in-flight vault insert ended before it was held: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the in-flight vault insert never started")
	}
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		answered <- adminSessionRequest(t, env, token, http.MethodDelete, "/v1/admin/users/acct-admin-delete-gate", nil)
	}()
	select {
	case response := <-answered:
		close(commit)
		<-insertDone
		t.Fatalf("the admin delete answered while a vault insert was in flight: %d %s", response.Code, response.Body.String())
	case <-time.After(400 * time.Millisecond):
	}
	close(commit)
	if err := <-insertDone; err != nil {
		t.Fatalf("insert: %v", err)
	}
	response := <-answered
	if response.Code != http.StatusServiceUnavailable || errorCode(t, response) != "admin_action_unavailable" {
		t.Fatalf("admin delete after the vault appeared = %d %s", response.Code, response.Body.String())
	}
	if accountCount(t, env.db, "acct-admin-delete-gate") != 1 || vaultCount(t, env.db, "acct-admin-delete-gate") != 1 {
		t.Fatal("the admin delete removed the account or the vault")
	}
	if count := countAdminAudit(t, env, "user.delete", actor.ID); count != 0 {
		t.Fatalf("user.delete audit rows after a refused delete = %d", count)
	}
}

func TestAccountDeletionWithAPepperTakesNoGate(t *testing.T) {
	env := newSyncHostEnv(t)
	alpha := env.newAccount("acct-delete-gate-pepper", true)
	release, err := env.api.config.Sync.PauseVaultCreation(context.Background())
	if err != nil {
		t.Fatalf("pause: %v", err)
	}
	defer release()
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- env.deleteAccountAs(t, env.api.config.Sync, alpha.id) }()
	select {
	case response := <-answered:
		if response.Code != http.StatusNoContent {
			t.Fatalf("delete with a pepper while creation is paused = %d %s", response.Code, response.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a deletion with a usable pepper waited on the vault creation gate")
	}
}
