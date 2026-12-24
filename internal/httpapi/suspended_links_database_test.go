package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
)

const suspendedLinkPassword = "fictional-suspended-link-password"

func (e *preHijackEnv) suspend(t *testing.T, accountID, subject string) {
	t.Helper()
	e.mustExec(t, `UPDATE sesame_accounts SET suspended_at = NOW() - INTERVAL '1 minute', suspended_reason = 'abuse', security_generation = security_generation + 1 WHERE id = $1`, accountID)
	e.mustExec(t, `DELETE FROM sesame_sessions WHERE account_id = $1`, accountID)
	if subject != "" {
		e.recordSuspensionStatement(t, accountID, subject, "0 seconds")
	}
}

func (e *preHijackEnv) mustExec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := e.db.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func (e *preHijackEnv) signInState(t *testing.T, accountID string) string {
	t.Helper()
	var state string
	if err := e.db.QueryRowContext(context.Background(), `
		SELECT concat_ws(' ', password_hash, email, email_verified_at, security_generation,
			(SELECT COUNT(*) FROM sesame_sessions WHERE account_id = $1),
			(SELECT COUNT(*) FROM sesame_webauthn_credentials WHERE account_id = $1),
			(SELECT string_agg(purpose || COALESCE(used_at::text, ' unused'), ',' ORDER BY purpose, token_hash) FROM sesame_account_tokens WHERE account_id = $1))
		FROM sesame_accounts WHERE id = $1`, accountID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	return state
}

func confirmReset(client *preHijackClient, token string) *httptest.ResponseRecorder {
	return client.request(http.MethodPost, "/v1/auth/password/recovery/confirm", map[string]any{"token": token, "newPassword": suspendedLinkPassword})
}

func confirmVerification(client *preHijackClient, token string) *httptest.ResponseRecorder {
	return client.request(http.MethodPost, "/v1/auth/email/verification/confirm", map[string]any{"token": token})
}

func TestAResetLinkOfASuspendedAccountShowsTheStatementAndKeepsTheLink(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	_, accountID, email := env.verifiedOwner(t, "suspended-reset")
	env.seedPasskey(t, accountID)
	visitor := newPreHijackClient(t, env)
	if asked := visitor.request(http.MethodPost, "/v1/auth/password/recovery/request", map[string]any{"email": email}); asked.Code != http.StatusAccepted {
		t.Fatalf("reset request = %d: %s", asked.Code, asked.Body.String())
	}
	token := env.emails.token(t, "recover-password", email)
	env.suspend(t, accountID, "")
	before := env.signInState(t, accountID)

	bare := confirmReset(visitor, token)
	if bare.Code != http.StatusLocked || errorCode(t, bare) != "account_suspended" || suspendedStatementSubject(t, bare) != "" {
		t.Fatalf("a link without a statement = %d: %s", bare.Code, bare.Body.String())
	}
	env.recordSuspensionStatement(t, accountID, "Fictional current statement", "0 seconds")
	for attempt := 0; attempt < 2; attempt++ {
		locked := confirmReset(visitor, token)
		if locked.Code != http.StatusLocked || errorCode(t, locked) != "account_suspended" || suspendedStatementSubject(t, locked) != "Fictional current statement" {
			t.Fatalf("link use %d = %d: %s", attempt, locked.Code, locked.Body.String())
		}
	}
	if visitor.cookies[sessionCookieName] != nil {
		t.Fatal("a suspended account got a session")
	}
	if after := env.signInState(t, accountID); after != before {
		t.Fatalf("the link changed the account from %q to %q", before, after)
	}

	env.mustExec(t, `UPDATE sesame_accounts SET suspended_at = NULL, suspended_reason = NULL WHERE id = $1`, accountID)
	if reset := confirmReset(visitor, token); reset.Code != http.StatusOK {
		t.Fatalf("the same link after the suspension = %d: %s", reset.Code, reset.Body.String())
	}
}

func TestADeadResetLinkSaysNothingAboutTheSuspension(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	_, accountID, email := env.verifiedOwner(t, "suspended-dead")
	visitor := newPreHijackClient(t, env)
	visitor.request(http.MethodPost, "/v1/auth/password/recovery/request", map[string]any{"email": email})
	token := env.emails.token(t, "recover-password", email)
	unknown := confirmReset(visitor, strings.Repeat("u", 43))
	if unknown.Code != http.StatusBadRequest || errorCode(t, unknown) != "recovery_expired" {
		t.Fatalf("an unknown token = %d: %s", unknown.Code, unknown.Body.String())
	}
	env.suspend(t, accountID, "Fictional current statement")
	for state, query := range map[string]string{
		"used":    `UPDATE sesame_account_tokens SET used_at = NOW(), expires_at = NOW() + INTERVAL '1 hour' WHERE account_id = $1 AND purpose = 'recover_password' AND token_hash = $2`,
		"expired": `UPDATE sesame_account_tokens SET used_at = NULL, expires_at = NOW() - INTERVAL '1 second' WHERE account_id = $1 AND purpose = 'recover_password' AND token_hash = $2`,
		"other":   `UPDATE sesame_account_tokens SET used_at = NULL, expires_at = NOW() + INTERVAL '1 hour', purpose = 'verify_email' WHERE account_id = $1 AND token_hash = $2`,
	} {
		env.mustExec(t, query, accountID, accounts.HashSessionToken(token))
		dead := confirmReset(visitor, token)
		if dead.Code != unknown.Code || dead.Body.String() != unknown.Body.String() || len(dead.Header()) != len(unknown.Header()) {
			t.Fatalf("a dead link (%s) = %d: %s", state, dead.Code, dead.Body.String())
		}
		env.mustExec(t, `UPDATE sesame_account_tokens SET purpose = 'recover_password' WHERE token_hash = $1`, accounts.HashSessionToken(token))
	}
}

func TestALinkUsedUpDuringTheSuspensionStaysDead(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	_, accountID, email := env.verifiedOwner(t, "suspended-race")
	visitor := newPreHijackClient(t, env)
	visitor.request(http.MethodPost, "/v1/auth/password/recovery/request", map[string]any{"email": email})
	token := env.emails.token(t, "recover-password", email)
	first, err := env.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback()
	if _, err := first.ExecContext(t.Context(), `UPDATE sesame_accounts SET suspended_at = NOW(), suspended_reason = 'abuse' WHERE id = $1`, accountID); err != nil {
		t.Fatal(err)
	}
	if _, err := first.ExecContext(t.Context(), `UPDATE sesame_account_tokens SET used_at = NOW() WHERE token_hash = $1`, accounts.HashSessionToken(token)); err != nil {
		t.Fatal(err)
	}
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- confirmReset(visitor, token) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var waiting int
		if err := env.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE 'SELECT id FROM sesame_accounts WHERE id = $1 FOR NO KEY UPDATE%'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second use never waited for the first")
		}
	}
	if err := first.Commit(); err != nil {
		t.Fatal(err)
	}
	if late := <-answered; late.Code != http.StatusBadRequest || errorCode(t, late) != "recovery_expired" {
		t.Fatalf("a link used up meanwhile = %d: %s", late.Code, late.Body.String())
	}
}

func TestAVerificationLinkOfASuspendedAccountKeepsThePasswordAndTheLink(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	email := env.uniqueEmail("suspended-verify")
	accountID, _ := env.registerAccount(t, newPreHijackClient(t, env), email)
	token := env.emails.token(t, "verify-email", email)
	env.suspend(t, accountID, "Fictional current statement")
	before := env.signInState(t, accountID)
	visitor := newPreHijackClient(t, env)

	if locked := confirmVerification(visitor, token); locked.Code != http.StatusLocked || suspendedStatementSubject(t, locked) != "Fictional current statement" {
		t.Fatalf("a verification link of a suspended account = %d: %s", locked.Code, locked.Body.String())
	}
	if unknown := confirmVerification(visitor, strings.Repeat("u", 43)); unknown.Code != http.StatusBadRequest || errorCode(t, unknown) != "verification_expired" {
		t.Fatalf("an unknown token = %d: %s", unknown.Code, unknown.Body.String())
	}
	if visitor.cookies[sessionCookieName] != nil || env.signInState(t, accountID) != before {
		t.Fatalf("the link signed in or changed the account from %q to %q", before, env.signInState(t, accountID))
	}
	env.mustExec(t, `UPDATE sesame_accounts SET suspended_at = NULL, suspended_reason = NULL WHERE id = $1`, accountID)
	if verified := confirmVerification(visitor, token); verified.Code != http.StatusOK {
		t.Fatalf("the same link after the suspension = %d: %s", verified.Code, verified.Body.String())
	}
}

func TestAVerificationLinkEndsOnceTheSuspendedAccountHasAUsername(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	email := env.uniqueEmail("suspended-named")
	accountID, _ := env.registerAccount(t, newPreHijackClient(t, env), email)
	token := env.emails.token(t, "verify-email", email)
	env.mustExec(t, `UPDATE sesame_accounts SET username = $2 WHERE id = $1`, accountID, uniqueUsername("named"))
	env.suspend(t, accountID, "Fictional current statement")
	if dead := confirmVerification(newPreHijackClient(t, env), token); dead.Code != http.StatusBadRequest || errorCode(t, dead) != "verification_expired" {
		t.Fatalf("a retired verification link = %d: %s", dead.Code, dead.Body.String())
	}
}

func TestAnEmailChangeLinkFromBeforeTheSuspensionStaysExpired(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	client, accountID, _ := env.verifiedOwner(t, "suspended-change")
	client.mustConfirmWithPassword(t)
	address := env.uniqueEmail("suspended-change-new")
	if asked := client.changeEmail(address); asked.Code != http.StatusAccepted {
		t.Fatalf("email change request = %d: %s", asked.Code, asked.Body.String())
	}
	token := env.emails.token(t, "change-email", address)
	env.suspend(t, accountID, "Fictional current statement")
	before := env.signInState(t, accountID)
	dead := newPreHijackClient(t, env).request(http.MethodPost, "/v1/account/email/change/confirm", map[string]any{"token": token})
	if dead.Code != http.StatusBadRequest || errorCode(t, dead) != "email_change_expired" || env.signInState(t, accountID) != before {
		t.Fatalf("an email change of a suspended account = %d: %s", dead.Code, dead.Body.String())
	}
}
