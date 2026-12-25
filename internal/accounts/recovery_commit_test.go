package accounts

import (
	"fmt"
	"testing"
	"time"

	"usesesame.app/backend/internal/testdb"
)

func TestARecoveryRequestCommitsAWriteWhetherOrNotTheAccountExists(t *testing.T) {
	store := testdb.Open(t, Open)
	id := fmt.Sprintf("recovery-commit-%d", time.Now().UnixNano())
	if _, err := store.db.ExecContext(t.Context(), `INSERT INTO sesame_accounts (id, email, password_hash) VALUES ($1, $1 || '@example.invalid', 'fictional-hash')`, id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = store.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, id) })
	for _, account := range []struct {
		id    string
		found bool
	}{{id, true}, {"recovery-commit-nobody", false}} {
		tx, err := store.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		_, hash, err := NewSessionToken()
		if err != nil {
			t.Fatal(err)
		}
		if err := replaceRecoveryTokenTx(t.Context(), tx, account.id, account.found, hash, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		var writes bool
		var tokens int
		if err := tx.QueryRowContext(t.Context(), `SELECT pg_current_xact_id_if_assigned() IS NOT NULL, (SELECT COUNT(*) FROM sesame_account_tokens WHERE account_id = $1)`, account.id).Scan(&writes, &tokens); err != nil {
			t.Fatal(err)
		}
		if !writes || (tokens == 1) != account.found {
			t.Fatalf("found %v: commits a write %v, holds %d tokens", account.found, writes, tokens)
		}
	}
}

func TestTheCommitForAMissingAccountNeedsNoSpecialDatabaseRight(t *testing.T) {
	store := testdb.Open(t, Open)
	tx, err := store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), `SET LOCAL ROLE pg_monitor`); err != nil {
		t.Fatal(err)
	}
	if err := CommitLikeAWrite(t.Context(), tx); err != nil {
		t.Fatalf("a role with no special rights cannot answer a reset request: %v", err)
	}
}
