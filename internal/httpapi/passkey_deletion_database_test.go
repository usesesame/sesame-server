package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
)

func (e *syncHostEnv) removePassword(accountID string) {
	e.t.Helper()
	if _, err := e.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET password_hash = '' WHERE id = $1`, accountID); err != nil {
		e.t.Fatal(err)
	}
}

func (e *syncHostEnv) deleteWithPassword(session, password string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.web(http.MethodPost, "/v1/account/delete", session, map[string]string{"password": password})
}

func (e *syncHostEnv) expectDeletionRefused(name, accountID string, answer *httptest.ResponseRecorder, status int, code string) {
	e.t.Helper()
	if answer.Code != status || errorCode(e.t, answer) != code {
		e.t.Fatalf("%s: delete = %d %s, want %d %s", name, answer.Code, answer.Body.String(), status, code)
	}
	if accountCount(e.t, e.db, accountID) != 1 || vaultCount(e.t, e.db, accountID) != 1 {
		e.t.Fatalf("%s: a refused deletion removed the account or its vault", name)
	}
}

func (e *syncHostEnv) accountWithAVault(id, vault string) syncHostAccount {
	e.t.Helper()
	account := e.newAccount(id, true)
	if created := e.createVault(account, vault); created.Code != http.StatusCreated {
		e.t.Fatalf("create vault: %d %s", created.Code, created.Body.String())
	}
	return account
}

func TestAnAccountWithoutAPasswordDeletesAfterAFreshConfirmation(t *testing.T) {
	env := newBillingEnv(t)
	account := env.accountWithAVault("passkey-delete-a", "vaultPasskeyDelete001")
	env.removePassword(account.id)
	session := env.webSession(account.id)

	for name, password := range map[string]string{"empty": "", "made up": "fictional made-up password"} {
		env.expectDeletionRefused(name, account.id, env.deleteWithPassword(session, password), http.StatusForbidden, "confirmation_required")
	}

	env.confirmSession(session)
	if deleted := env.deleteWithPassword(session, ""); deleted.Code != http.StatusNoContent {
		t.Fatalf("confirmed delete = %d %s", deleted.Code, deleted.Body.String())
	}
	if accountCount(t, env.db, account.id) != 0 || vaultCount(t, env.db, account.id) != 0 {
		t.Fatal("the account or its vault survived deletion")
	}
}

func TestAStaleUsedOrBorrowedConfirmationDeletesNothing(t *testing.T) {
	env := newBillingEnv(t)
	account := env.accountWithAVault("passkey-delete-b", "vaultPasskeyDelete002")
	env.removePassword(account.id)
	confirmed, other := env.webSession(account.id), env.webSession(account.id)
	stranger := env.newAccount("passkey-delete-c", true)
	strangerSession := env.webSession(stranger.id)

	env.confirmSession(strangerSession)
	env.expectDeletionRefused("another account's confirmation", account.id, env.deleteWithPassword(confirmed, ""), http.StatusForbidden, "confirmation_required")

	env.confirmSession(confirmed)
	env.expectDeletionRefused("another session's confirmation", account.id, env.deleteWithPassword(other, ""), http.StatusForbidden, "confirmation_required")

	if used, err := env.accounts.ConsumeSessionConfirmation(context.Background(), accounts.HashSessionToken(confirmed), time.Now().UTC(), sessionConfirmationTTL); err != nil || !used {
		t.Fatalf("use the confirmation: %v %v", used, err)
	}
	env.expectDeletionRefused("a used confirmation", account.id, env.deleteWithPassword(confirmed, ""), http.StatusForbidden, "confirmation_required")

	env.confirmSession(confirmed)
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_sessions SET confirmed_at = $2 WHERE token_hash = $1`,
		accounts.HashSessionToken(confirmed), time.Now().UTC().Add(-sessionConfirmationTTL-time.Second)); err != nil {
		t.Fatal(err)
	}
	env.expectDeletionRefused("an expired confirmation", account.id, env.deleteWithPassword(confirmed, ""), http.StatusForbidden, "confirmation_required")
}

func TestAConfirmationNeverReplacesAPasswordThatExists(t *testing.T) {
	env := newBillingEnv(t)
	account := env.accountWithAVault("passkey-delete-d", "vaultPasskeyDelete003")
	env.setDeletionPassword(account.id)
	session := env.webSession(account.id)
	env.confirmSession(session)
	for name, password := range map[string]string{"empty": "", "wrong": "fictional wrong password"} {
		env.expectDeletionRefused(name, account.id, env.deleteWithPassword(session, password), http.StatusUnauthorized, "invalid_credentials")
	}
	if deleted := env.deleteThroughTheRoute(account.id, session); deleted.Code != http.StatusNoContent {
		t.Fatalf("delete with the password = %d %s", deleted.Code, deleted.Body.String())
	}
}
