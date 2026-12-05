package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"usesesame.app/backend/internal/accounts"
)

func (c *preHijackClient) confirmWithPassword(t *testing.T, password string) *httptest.ResponseRecorder {
	t.Helper()
	return c.request(http.MethodPost, "/v1/account/reauthenticate", map[string]any{"password": password})
}

func (c *preHijackClient) mustConfirmWithPassword(t *testing.T) {
	t.Helper()
	if confirmed := c.confirmWithPassword(t, ownerPassword); confirmed.Code != http.StatusNoContent {
		t.Fatalf("password confirmation status = %d: %s", confirmed.Code, confirmed.Body.String())
	}
}

func (c *preHijackClient) changeEmail(address string) *httptest.ResponseRecorder {
	return c.request(http.MethodPost, "/v1/account/email/change/request", map[string]any{"newEmail": address})
}

func (c *preHijackClient) createDesktopLink() *httptest.ResponseRecorder {
	return c.request(http.MethodPost, "/v1/account/desktop-link", nil)
}

func (c *preHijackClient) beginPasskeyRegistration() *httptest.ResponseRecorder {
	return c.request(http.MethodPost, "/v1/account/passkey/register/begin", nil)
}

func (e *preHijackEnv) confirmedAt(t *testing.T, client *preHijackClient) (bool, string) {
	t.Helper()
	cookie := client.cookies[sessionCookieName]
	if cookie == nil {
		t.Fatal("client has no session cookie")
	}
	tokenHash := sha256.Sum256([]byte(cookie.Value))
	var confirmed *string
	if err := e.db.QueryRowContext(context.Background(), `SELECT confirmed_at::text FROM sesame_sessions WHERE token_hash = $1`, tokenHash[:]).Scan(&confirmed); err != nil {
		t.Fatalf("read session confirmation: %v", err)
	}
	if confirmed == nil {
		return false, ""
	}
	return true, *confirmed
}

func (e *preHijackEnv) ageConfirmation(t *testing.T, client *preHijackClient, interval string) {
	t.Helper()
	tokenHash := sha256.Sum256([]byte(client.cookies[sessionCookieName].Value))
	if _, err := e.db.ExecContext(context.Background(), `UPDATE sesame_sessions SET confirmed_at = confirmed_at - $2::interval WHERE token_hash = $1`, tokenHash[:], interval); err != nil {
		t.Fatalf("age session confirmation: %v", err)
	}
}

func (e *preHijackEnv) setupAccount(t *testing.T, label string) (*preHijackClient, string) {
	t.Helper()
	email := e.uniqueEmail(label)
	client := newPreHijackClient(t, e)
	accountID, _ := e.registerAccount(t, client, email)
	e.verifyOwner(t, client, email)
	return client, accountID
}

func requireConfirmationRefusal(t *testing.T, name string, response *httptest.ResponseRecorder) {
	t.Helper()
	if response.Code != http.StatusForbidden || errorCode(t, response) != "confirmation_required" {
		t.Fatalf("%s without a confirmation = %d: %s", name, response.Code, response.Body.String())
	}
}

func TestFreshSignInAloneCannotMakeAccountChanges(t *testing.T) {
	env := newPreHijackEnv(t)
	client, accountID, _ := env.verifiedOwner(t, "fresh")

	requireConfirmationRefusal(t, "email change", client.changeEmail(env.uniqueEmail("moved")))
	requireConfirmationRefusal(t, "desktop link", client.createDesktopLink())
	requireConfirmationRefusal(t, "passkey registration", client.beginPasskeyRegistration())

	if count := env.countRows(t, `SELECT COUNT(*) FROM sesame_account_tokens WHERE account_id = $1 AND purpose = 'change_email'`, accountID); count != 0 {
		t.Fatalf("email change tokens = %d, want 0", count)
	}
	if count := env.countRows(t, `SELECT COUNT(*) FROM sesame_desktop_link_codes WHERE account_id = $1`, accountID); count != 0 {
		t.Fatalf("desktop links = %d, want 0", count)
	}
	if count := env.countRows(t, `SELECT COUNT(*) FROM sesame_webauthn_sessions WHERE account_id = $1`, accountID); count != 0 {
		t.Fatalf("passkey ceremonies = %d, want 0", count)
	}
}

func TestWrongPasswordSetsNoConfirmation(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, _ := env.verifiedOwner(t, "wrong")
	if refused := client.confirmWithPassword(t, "fictional-wrong-password"); refused.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d: %s", refused.Code, refused.Body.String())
	}
	if confirmed, _ := env.confirmedAt(t, client); confirmed {
		t.Fatal("a wrong password left a confirmation on the session")
	}
	requireConfirmationRefusal(t, "desktop link", client.createDesktopLink())
}

func TestConfirmationExpiresAfterFiveMinutes(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, _ := env.verifiedOwner(t, "stale")
	client.mustConfirmWithPassword(t)
	env.ageConfirmation(t, client, "5 minutes 1 second")
	requireConfirmationRefusal(t, "desktop link", client.createDesktopLink())

	client.mustConfirmWithPassword(t)
	env.ageConfirmation(t, client, "4 minutes 50 seconds")
	if created := client.createDesktopLink(); created.Code != http.StatusCreated {
		t.Fatalf("desktop link inside the window = %d: %s", created.Code, created.Body.String())
	}
}

func TestConfirmationCoversOneChange(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, _ := env.verifiedOwner(t, "once")
	client.mustConfirmWithPassword(t)
	if created := client.createDesktopLink(); created.Code != http.StatusCreated {
		t.Fatalf("first desktop link = %d: %s", created.Code, created.Body.String())
	}
	if confirmed, _ := env.confirmedAt(t, client); confirmed {
		t.Fatal("the confirmation was not used up")
	}
	requireConfirmationRefusal(t, "second desktop link", client.createDesktopLink())
	requireConfirmationRefusal(t, "email change", client.changeEmail(env.uniqueEmail("after")))
}

func TestParallelChangesShareOneConfirmation(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, _ := env.verifiedOwner(t, "race")
	client.mustConfirmWithPassword(t)
	cookies := make([]*http.Cookie, 0, len(client.cookies))
	for _, cookie := range client.cookies {
		cookies = append(cookies, cookie)
	}
	const attempts = 8
	codes := make([]int, attempts)
	start := make(chan struct{})
	var wait sync.WaitGroup
	for index := range attempts {
		wait.Add(1)
		go func() {
			defer wait.Done()
			request := httptest.NewRequest(http.MethodPost, "/v1/account/desktop-link", nil)
			request.RemoteAddr = env.nextAddress()
			request.Header.Set("Origin", preHijackOrigin)
			request.Header.Set("X-Sesame-CSRF", "pre-hijack-csrf")
			request.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "pre-hijack-csrf"})
			for _, cookie := range cookies {
				request.AddCookie(cookie)
			}
			<-start
			response := httptest.NewRecorder()
			env.handler.ServeHTTP(response, request)
			codes[index] = response.Code
		}()
	}
	close(start)
	wait.Wait()
	created := 0
	for _, code := range codes {
		switch code {
		case http.StatusCreated:
			created++
		case http.StatusForbidden:
		default:
			t.Fatalf("parallel desktop link codes = %v", codes)
		}
	}
	if created != 1 {
		t.Fatalf("parallel desktop links created = %d, want exactly 1, codes %v", created, codes)
	}
}

func TestConfirmationBelongsToOneSession(t *testing.T) {
	env := newPreHijackEnv(t)
	first, _, email := env.verifiedOwner(t, "two-sessions")
	second := newPreHijackClient(t, env)
	if signedIn := second.request(http.MethodPost, "/v1/auth/login", map[string]any{"email": email, "password": ownerPassword}); signedIn.Code != http.StatusOK {
		t.Fatalf("second sign-in status = %d: %s", signedIn.Code, signedIn.Body.String())
	}
	first.mustConfirmWithPassword(t)
	requireConfirmationRefusal(t, "desktop link on the other session", second.createDesktopLink())
	if created := first.createDesktopLink(); created.Code != http.StatusCreated {
		t.Fatalf("desktop link on the confirmed session = %d: %s", created.Code, created.Body.String())
	}
}

func TestRevokedSessionLosesItsConfirmation(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, _ := env.verifiedOwner(t, "revoked")
	client.mustConfirmWithPassword(t)
	stolen := client.cookies[sessionCookieName]
	if revoked := client.request(http.MethodDelete, "/v1/account/sessions", nil); revoked.Code != http.StatusNoContent {
		t.Fatalf("sign out everywhere status = %d: %s", revoked.Code, revoked.Body.String())
	}
	thief := newPreHijackClient(t, env)
	thief.cookies[sessionCookieName] = stolen
	if late := thief.createDesktopLink(); late.Code != http.StatusUnauthorized {
		t.Fatalf("desktop link on a revoked session = %d: %s", late.Code, late.Body.String())
	}
}

func TestInvalidEmailChangeKeepsTheConfirmation(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, email := env.verifiedOwner(t, "invalid")
	client.mustConfirmWithPassword(t)
	for _, address := range []string{email, "not an address", ""} {
		if refused := client.changeEmail(address); refused.Code != http.StatusBadRequest {
			t.Fatalf("email change to %q = %d: %s", address, refused.Code, refused.Body.String())
		}
	}
	if confirmed, _ := env.confirmedAt(t, client); !confirmed {
		t.Fatal("an invalid email change used up the confirmation")
	}
	if accepted := client.changeEmail(env.uniqueEmail("valid")); accepted.Code != http.StatusAccepted {
		t.Fatalf("valid email change after refusals = %d: %s", accepted.Code, accepted.Body.String())
	}
}

func TestAccountWithoutCredentialsCanOnlySetOneUp(t *testing.T) {
	env := newPreHijackEnv(t)
	client, accountID := env.setupAccount(t, "setup")
	if refused := client.confirmWithPassword(t, "fictional-attacker-password"); refused.Code != http.StatusUnauthorized {
		t.Fatalf("password confirmation on an account with no password = %d: %s", refused.Code, refused.Body.String())
	}
	requireConfirmationRefusal(t, "email change", client.changeEmail(env.uniqueEmail("setup-moved")))
	requireConfirmationRefusal(t, "desktop link", client.createDesktopLink())
	if begin := client.beginPasskeyRegistration(); begin.Code != http.StatusOK {
		t.Fatalf("first passkey registration = %d: %s", begin.Code, begin.Body.String())
	}
	if count := env.countRows(t, `SELECT COUNT(*) FROM sesame_webauthn_sessions WHERE account_id = $1`, accountID); count != 1 {
		t.Fatalf("passkey ceremonies = %d, want 1", count)
	}
}

func (e *preHijackEnv) passkeyAssertion(t *testing.T, client *preHijackClient, passkey testPasskey, counter uint32, sign bool) map[string]any {
	t.Helper()
	ceremony := client.cookies[passkeyCeremonyCookie]
	if ceremony == nil {
		t.Fatal("passkey check did not set a ceremony cookie")
	}
	ceremonyID, err := base64.RawURLEncoding.DecodeString(ceremony.Value)
	if err != nil {
		t.Fatalf("decode ceremony cookie: %v", err)
	}
	var data []byte
	if err := e.db.QueryRowContext(context.Background(), `SELECT data FROM sesame_webauthn_sessions WHERE id = $1`, ceremonyID).Scan(&data); err != nil {
		t.Fatalf("read passkey ceremony: %v", err)
	}
	var session webauthn.SessionData
	if err := json.Unmarshal(data, &session); err != nil {
		t.Fatalf("decode passkey ceremony: %v", err)
	}
	clientData, err := json.Marshal(map[string]any{"type": "webauthn.get", "challenge": session.Challenge, "origin": preHijackOrigin, "crossOrigin": false})
	if err != nil {
		t.Fatal(err)
	}
	rpHash := sha256.Sum256([]byte(passkeyTestRP))
	authenticatorData := append([]byte(nil), rpHash[:]...)
	authenticatorData = append(authenticatorData, 0x05)
	authenticatorData = binary.BigEndian.AppendUint32(authenticatorData, counter)
	clientHash := sha256.Sum256(clientData)
	signature := ed25519.Sign(passkey.private, append(append([]byte(nil), authenticatorData...), clientHash[:]...))
	if !sign {
		signature[0] ^= 0xff
	}
	return map[string]any{
		"id":    base64.RawURLEncoding.EncodeToString(passkey.id),
		"rawId": base64.RawURLEncoding.EncodeToString(passkey.id),
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientData),
			"authenticatorData": base64.RawURLEncoding.EncodeToString(authenticatorData),
			"signature":         base64.RawURLEncoding.EncodeToString(signature),
		},
	}
}

func (c *preHijackClient) beginPasskeyConfirmation(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	return c.request(http.MethodPost, "/v1/account/reauthenticate/passkey/begin", nil)
}

func (c *preHijackClient) finishPasskeyConfirmation(body map[string]any) *httptest.ResponseRecorder {
	return c.request(http.MethodPost, "/v1/account/reauthenticate/passkey/finish", body)
}

func passkeyOnlyAccount(t *testing.T, env *preHijackEnv, label string) (*preHijackClient, string, testPasskey) {
	t.Helper()
	client, accountID := env.setupAccount(t, label)
	passkey := env.registerPasskey(t, client, accountID)
	return client, accountID, passkey
}

func TestPasskeyOnlyAccountConfirmsWithItsPasskey(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, passkey := passkeyOnlyAccount(t, env, "passkey-only")
	requireConfirmationRefusal(t, "email change", client.changeEmail(env.uniqueEmail("passkey-moved")))

	begin := client.beginPasskeyConfirmation(t)
	if begin.Code != http.StatusOK {
		t.Fatalf("passkey check begin = %d: %s", begin.Code, begin.Body.String())
	}
	var options protocol.CredentialAssertion
	decodeBody(t, begin, &options)
	if options.Response.UserVerification != protocol.VerificationRequired {
		t.Fatalf("passkey check user verification = %q, want required", options.Response.UserVerification)
	}
	if len(options.Response.AllowedCredentials) != 1 || string(options.Response.AllowedCredentials[0].CredentialID) != string(passkey.id) {
		t.Fatalf("passkey check offers %d credentials, want only the account's own", len(options.Response.AllowedCredentials))
	}
	finished := client.finishPasskeyConfirmation(env.passkeyAssertion(t, client, passkey, 2, true))
	if finished.Code != http.StatusNoContent {
		t.Fatalf("passkey check finish = %d: %s", finished.Code, finished.Body.String())
	}
	if accepted := client.changeEmail(env.uniqueEmail("passkey-moved")); accepted.Code != http.StatusAccepted {
		t.Fatalf("email change after the passkey check = %d: %s", accepted.Code, accepted.Body.String())
	}
}

func TestPasskeyConfirmationRefusesBadAssertions(t *testing.T) {
	env := newPreHijackEnv(t)
	cases := []struct {
		name    string
		counter uint32
		sign    bool
		code    string
	}{
		{"bad signature", 2, false, "passkey_confirmation_failed"},
		{"counter that did not move", 1, true, "passkey_clone_warning"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			client, _, passkey := passkeyOnlyAccount(t, env, "bad-assertion")
			if begin := client.beginPasskeyConfirmation(t); begin.Code != http.StatusOK {
				t.Fatalf("passkey check begin = %d: %s", begin.Code, begin.Body.String())
			}
			refused := client.finishPasskeyConfirmation(env.passkeyAssertion(t, client, passkey, testCase.counter, testCase.sign))
			if refused.Code != http.StatusUnauthorized || errorCode(t, refused) != testCase.code {
				t.Fatalf("passkey check with a %s = %d: %s", testCase.name, refused.Code, refused.Body.String())
			}
			if confirmed, _ := env.confirmedAt(t, client); confirmed {
				t.Fatalf("a %s left a confirmation on the session", testCase.name)
			}
		})
	}
}

func TestPasskeyConfirmationNeedsItsOwnCeremony(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, passkey := passkeyOnlyAccount(t, env, "ceremony")
	if missing := client.finishPasskeyConfirmation(map[string]any{}); missing.Code != http.StatusBadRequest || errorCode(t, missing) != "passkey_ceremony_expired" {
		t.Fatalf("passkey check with no ceremony = %d: %s", missing.Code, missing.Body.String())
	}

	other, _, _ := passkeyOnlyAccount(t, env, "other-ceremony")
	if begin := other.beginPasskeyConfirmation(t); begin.Code != http.StatusOK {
		t.Fatalf("other account passkey check begin = %d: %s", begin.Code, begin.Body.String())
	}
	client.cookies[passkeyCeremonyCookie] = other.cookies[passkeyCeremonyCookie]
	if mismatch := client.finishPasskeyConfirmation(map[string]any{}); mismatch.Code != http.StatusBadRequest || errorCode(t, mismatch) != "passkey_ceremony_mismatch" {
		t.Fatalf("passkey check with another account's ceremony = %d: %s", mismatch.Code, mismatch.Body.String())
	}

	client.mustBeginRegistrationCeremony(t)
	if refused := client.finishPasskeyConfirmation(env.passkeyAssertion(t, client, passkey, 2, true)); refused.Code != http.StatusBadRequest || errorCode(t, refused) != "passkey_ceremony_mismatch" {
		t.Fatalf("passkey check with a registration ceremony = %d: %s", refused.Code, refused.Body.String())
	}
	env.clearConfirmation(t, client)
	if confirmed, _ := env.confirmedAt(t, client); confirmed {
		t.Fatal("a mismatched ceremony left a confirmation on the session")
	}
}

func (c *preHijackClient) mustBeginRegistrationCeremony(t *testing.T) {
	t.Helper()
	c.env.seedConfirmation(t, c)
	if begin := c.beginPasskeyRegistration(); begin.Code != http.StatusOK {
		t.Fatalf("passkey registration begin = %d: %s", begin.Code, begin.Body.String())
	}
}

func (e *preHijackEnv) clearConfirmation(t *testing.T, client *preHijackClient) {
	t.Helper()
	if _, err := e.db.ExecContext(context.Background(), `UPDATE sesame_sessions SET confirmed_at = NULL WHERE token_hash = $1`, accounts.HashSessionToken(client.cookies[sessionCookieName].Value)); err != nil {
		t.Fatalf("clear session confirmation: %v", err)
	}
}

func (e *preHijackEnv) seedConfirmation(t *testing.T, client *preHijackClient) {
	t.Helper()
	tokenHash := sha256.Sum256([]byte(client.cookies[sessionCookieName].Value))
	if _, err := e.db.ExecContext(context.Background(), `UPDATE sesame_sessions SET confirmed_at = NOW() WHERE token_hash = $1`, tokenHash[:]); err != nil {
		t.Fatalf("seed session confirmation: %v", err)
	}
}

func TestPasskeyConfirmationNeedsAPasskeyAndASession(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, _ := env.verifiedOwner(t, "no-passkey")
	if refused := client.beginPasskeyConfirmation(t); refused.Code != http.StatusBadRequest || errorCode(t, refused) != "passkey_not_found" {
		t.Fatalf("passkey check on an account with no passkey = %d: %s", refused.Code, refused.Body.String())
	}
	stranger := newPreHijackClient(t, env)
	if refused := stranger.beginPasskeyConfirmation(t); refused.Code != http.StatusUnauthorized {
		t.Fatalf("passkey check with no session = %d: %s", refused.Code, refused.Body.String())
	}
	if !strings.Contains(stranger.finishPasskeyConfirmation(map[string]any{}).Body.String(), "error") {
		t.Fatal("passkey check finish with no session did not answer with an error")
	}
}

func (c *preHijackClient) setupPassword(password string) *httptest.ResponseRecorder {
	return c.request(http.MethodPost, "/v1/account/password/setup", map[string]any{"newPassword": password})
}

func TestPasskeyOnlyAccountConfirmsBeforeAddingAPassword(t *testing.T) {
	env := newPreHijackEnv(t)
	client, accountID, passkey := passkeyOnlyAccount(t, env, "passkey-password")
	passwordStored := func() bool {
		return env.countRows(t, `SELECT COUNT(*) FROM sesame_accounts WHERE id = $1 AND password_hash <> ''`, accountID) == 1
	}
	requireConfirmationRefusal(t, "password setup", client.setupPassword("fictional-stolen-cookie-password"))
	if passwordStored() {
		t.Fatal("a session without a confirmation set a password")
	}
	if invalid := client.setupPassword("short"); invalid.Code != http.StatusBadRequest {
		t.Fatalf("short password setup = %d: %s", invalid.Code, invalid.Body.String())
	}

	if begin := client.beginPasskeyConfirmation(t); begin.Code != http.StatusOK {
		t.Fatalf("passkey check begin = %d: %s", begin.Code, begin.Body.String())
	}
	if finished := client.finishPasskeyConfirmation(env.passkeyAssertion(t, client, passkey, 2, true)); finished.Code != http.StatusNoContent {
		t.Fatalf("passkey check finish = %d: %s", finished.Code, finished.Body.String())
	}
	if set := client.setupPassword("fictional-owner-chosen-password"); set.Code != http.StatusNoContent {
		t.Fatalf("password setup after the passkey check = %d: %s", set.Code, set.Body.String())
	}
	if !passwordStored() {
		t.Fatal("the confirmed password setup stored nothing")
	}
}

func TestAccountWithoutCredentialsSetsItsFirstPasswordWithoutAConfirmation(t *testing.T) {
	env := newPreHijackEnv(t)
	client, accountID := env.setupAccount(t, "first-password")
	if set := client.setupPassword("fictional-first-password-1"); set.Code != http.StatusNoContent {
		t.Fatalf("first password setup = %d: %s", set.Code, set.Body.String())
	}
	if count := env.countRows(t, `SELECT COUNT(*) FROM sesame_accounts WHERE id = $1 AND password_hash <> ''`, accountID); count != 1 {
		t.Fatal("the first password was not stored")
	}
}

func (c *preHijackClient) deletePasskey(passkey testPasskey) *httptest.ResponseRecorder {
	return c.request(http.MethodDelete, "/v1/account/passkeys?id="+hex.EncodeToString(passkey.id), nil)
}

func (e *preHijackEnv) confirmWithPasskey(t *testing.T, client *preHijackClient, passkey testPasskey, counter uint32) {
	t.Helper()
	if begin := client.beginPasskeyConfirmation(t); begin.Code != http.StatusOK {
		t.Fatalf("passkey check begin = %d: %s", begin.Code, begin.Body.String())
	}
	if finished := client.finishPasskeyConfirmation(e.passkeyAssertion(t, client, passkey, counter, true)); finished.Code != http.StatusNoContent {
		t.Fatalf("passkey check finish = %d: %s", finished.Code, finished.Body.String())
	}
}

func TestAStolenCookieCannotRemoveTheLastPasskeyToReachTheSetupExemption(t *testing.T) {
	env := newPreHijackEnv(t)
	client, accountID, passkey := passkeyOnlyAccount(t, env, "last-passkey")
	requireConfirmationRefusal(t, "passkey removal", client.deletePasskey(passkey))
	requireConfirmationRefusal(t, "password setup", client.setupPassword("fictional-stolen-cookie-password"))

	env.confirmWithPasskey(t, client, passkey, 2)
	if refused := client.deletePasskey(passkey); refused.Code != http.StatusConflict || errorCode(t, refused) != "last_sign_in_method" {
		t.Fatalf("removing the only passkey of a passwordless account = %d: %s", refused.Code, refused.Body.String())
	}
	if count := env.countRows(t, `SELECT COUNT(*) FROM sesame_webauthn_credentials WHERE account_id = $1`, accountID); count != 1 {
		t.Fatalf("passkeys after the refused removal = %d, want 1", count)
	}
	requireConfirmationRefusal(t, "password setup after the refused removal", client.setupPassword("fictional-stolen-cookie-password"))
}

func TestRemovingAPasskeyFromAnAccountWithAPasswordUsesTheConfirmation(t *testing.T) {
	env := newPreHijackEnv(t)
	client, accountID, _ := env.verifiedOwner(t, "passkey-removal")
	client.mustConfirmWithPassword(t)
	passkey := env.registerPasskey(t, client, accountID)
	requireConfirmationRefusal(t, "passkey removal", client.deletePasskey(passkey))
	client.mustConfirmWithPassword(t)
	if removed := client.deletePasskey(passkey); removed.Code != http.StatusNoContent {
		t.Fatalf("passkey removal after the confirmation = %d: %s", removed.Code, removed.Body.String())
	}
	if confirmed, _ := env.confirmedAt(t, client); confirmed {
		t.Fatal("the passkey removal left its confirmation unspent")
	}
}

func TestActionsThatNeedNoConfirmationClearTheOneTheSessionHolds(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, _ := env.verifiedOwner(t, "leftover")
	for _, action := range []struct {
		name   string
		method string
		path   string
	}{
		{"desktop code cancel", http.MethodDelete, "/v1/account/desktop-link"},
		{"desktop removal", http.MethodDelete, "/v1/account/devices/missing-desktop"},
		{"desktop rename", http.MethodPatch, "/v1/account/devices/missing-desktop"},
		{"synced vault deletion", http.MethodDelete, "/v1/account/sync-vault"},
		{"session revoke", http.MethodDelete, "/v1/account/sessions/missing-session"},
	} {
		client.mustConfirmWithPassword(t)
		var body any
		if action.method == http.MethodPatch {
			body = map[string]any{"name": "Fictional desktop"}
		}
		client.request(action.method, action.path, body)
		if confirmed, _ := env.confirmedAt(t, client); confirmed {
			t.Fatalf("%s left the confirmation for a stolen copy of the cookie", action.name)
		}
	}
}

func TestAPasswordAlreadySetKeepsTheConfirmation(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, _ := env.verifiedOwner(t, "already-set")
	client.mustConfirmWithPassword(t)
	if refused := client.setupPassword("fictional-second-password"); refused.Code != http.StatusConflict || errorCode(t, refused) != "password_already_set" {
		t.Fatalf("setup on an account with a password = %d: %s", refused.Code, refused.Body.String())
	}
	if confirmed, _ := env.confirmedAt(t, client); !confirmed {
		t.Fatal("a refused setup spent the confirmation")
	}
}

func TestBusyPasswordWorkKeepsTheConfirmation(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, passkey := passkeyOnlyAccount(t, env, "busy-setup")
	env.confirmWithPasskey(t, client, passkey, 2)
	installBusyPasswordWork(t)
	if busy := client.setupPassword("fictional-owner-chosen-password"); busy.Code != http.StatusServiceUnavailable {
		t.Fatalf("password setup while password work is busy = %d: %s", busy.Code, busy.Body.String())
	}
	if confirmed, _ := env.confirmedAt(t, client); !confirmed {
		t.Fatal("a busy refusal spent the confirmation")
	}
}

func TestRegistrationFinishRefusesAPasskeyConfirmationCeremony(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, _ := passkeyOnlyAccount(t, env, "ceremony-kind")
	if begin := client.beginPasskeyConfirmation(t); begin.Code != http.StatusOK {
		t.Fatalf("passkey check begin = %d: %s", begin.Code, begin.Body.String())
	}
	finished := client.request(http.MethodPost, "/v1/account/passkey/register/finish", map[string]any{"id": "x"})
	if finished.Code != http.StatusBadRequest || errorCode(t, finished) != "passkey_ceremony_mismatch" {
		t.Fatalf("registration finish with a confirmation ceremony = %d: %s", finished.Code, finished.Body.String())
	}
}

func TestEmailChangeLimitKeepsTheConfirmation(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, _ := env.verifiedOwner(t, "mail-limit")
	target := env.uniqueEmail("mail-limit-target")
	for attempt := range identityMailLimit {
		client.mustConfirmWithPassword(t)
		if accepted := client.changeEmail(target); accepted.Code != http.StatusAccepted {
			t.Fatalf("email change %d = %d: %s", attempt, accepted.Code, accepted.Body.String())
		}
	}
	client.mustConfirmWithPassword(t)
	if limited := client.changeEmail(target); limited.Code != http.StatusTooManyRequests {
		t.Fatalf("email change over the limit = %d: %s", limited.Code, limited.Body.String())
	}
	if confirmed, _ := env.confirmedAt(t, client); !confirmed {
		t.Fatal("a rate limited email change spent the confirmation")
	}
}

func TestRegistrationBeginThatCannotStartKeepsTheConfirmation(t *testing.T) {
	env := newPreHijackEnv(t)
	client, accountID, _ := env.verifiedOwner(t, "begin-broken")
	if _, err := env.db.ExecContext(context.Background(), `INSERT INTO sesame_webauthn_credentials (credential_id, account_id, credential, name) VALUES ($1, $2, '{"id":5}', 'Fictional unreadable passkey')`, []byte("fictional-unreadable-"+accountID), accountID); err != nil {
		t.Fatalf("store an unreadable passkey: %v", err)
	}
	client.mustConfirmWithPassword(t)
	if failed := client.beginPasskeyRegistration(); failed.Code != http.StatusServiceUnavailable {
		t.Fatalf("registration begin with an unreadable passkey = %d: %s", failed.Code, failed.Body.String())
	}
	if confirmed, _ := env.confirmedAt(t, client); !confirmed {
		t.Fatal("a registration that could not start spent the confirmation")
	}
}
