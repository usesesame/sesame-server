package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/authkit"
)

func testTwoStepSealer(t *testing.T, fill byte) *accounts.TwoStepSealer {
	t.Helper()
	sealer, err := accounts.NewTwoStepSealer(bytes.Repeat([]byte{fill}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return sealer
}

type protectedOwner struct {
	client       *preHijackClient
	accountID    string
	email        string
	username     string
	secret       string
	recoveryCode string
	passkey      testPasskey
}

func (o *protectedOwner) signInBody(password string) map[string]any {
	if o.username != "" {
		return map[string]any{"username": o.username, "password": password}
	}
	return map[string]any{"email": o.email, "password": password}
}

func (e *preHijackEnv) freshCode(t *testing.T, owner *protectedOwner) string {
	t.Helper()
	if _, err := e.db.ExecContext(context.Background(), `UPDATE sesame_account_two_step SET last_used_counter = -1 WHERE account_id = $1`, owner.accountID); err != nil {
		t.Fatal(err)
	}
	return codeNow(t, owner.secret)
}

func codeNow(t *testing.T, secret string) string {
	t.Helper()
	code, ok := authkit.TOTPCode(secret, time.Now())
	if !ok {
		t.Fatal("the authenticator secret is unusable")
	}
	return code
}

func wrongTwoStepCode(t *testing.T, secret string) string {
	t.Helper()
	right := map[string]bool{}
	for offset := -3; offset <= 3; offset++ {
		code, _ := authkit.TOTPCode(secret, time.Now().Add(time.Duration(offset)*30*time.Second))
		right[code] = true
	}
	for _, candidate := range []string{"000000", "111111", "222222", "333333", "444444", "555555", "666666", "777777"} {
		if !right[candidate] {
			return candidate
		}
	}
	t.Fatal("no wrong code left")
	return ""
}

func (e *preHijackEnv) turnOnTwoStep(t *testing.T, owner *protectedOwner) {
	t.Helper()
	owner.client.mustConfirmWithPassword(t)
	begun := owner.client.request(http.MethodPost, "/v1/account/two-step/begin", nil)
	if begun.Code != http.StatusOK {
		t.Fatalf("begin two-step = %d: %s", begun.Code, begun.Body.String())
	}
	var setup struct{ Secret, URI string }
	decodeBody(t, begun, &setup)
	if setup.Secret == "" || !strings.HasPrefix(setup.URI, "otpauth://totp/Sesame") {
		t.Fatalf("two-step setup = %+v", setup)
	}
	confirmed := owner.client.request(http.MethodPost, "/v1/account/two-step/confirm", map[string]any{"code": codeNow(t, setup.Secret)})
	if confirmed.Code != http.StatusOK {
		t.Fatalf("confirm two-step = %d: %s", confirmed.Code, confirmed.Body.String())
	}
	var answer struct {
		RecoveryCode string `json:"recoveryCode"`
	}
	decodeBody(t, confirmed, &answer)
	if answer.RecoveryCode == "" {
		t.Fatal("turning on two-step sign-in gave no recovery code")
	}
	owner.secret, owner.recoveryCode = setup.Secret, answer.RecoveryCode
}

func (e *preHijackEnv) twoStepOwner(t *testing.T, label string) *protectedOwner {
	t.Helper()
	client, accountID, email := e.verifiedOwner(t, label)
	owner := &protectedOwner{client: client, accountID: accountID, email: email}
	client.mustConfirmWithPassword(t)
	owner.passkey = e.registerPasskey(t, client, accountID)
	e.turnOnTwoStep(t, owner)
	return owner
}

func (e *preHijackEnv) removeOwnerPassword(t *testing.T, owner *protectedOwner) {
	t.Helper()
	owner.client.mustConfirmWithPassword(t)
	removed := owner.client.request(http.MethodPost, "/v1/account/password/remove", nil)
	if removed.Code != http.StatusOK {
		t.Fatalf("remove the password = %d: %s", removed.Code, removed.Body.String())
	}
	var answer struct {
		RecoveryCode string `json:"recoveryCode"`
	}
	decodeBody(t, removed, &answer)
	owner.recoveryCode = answer.RecoveryCode
}

func (e *preHijackEnv) passkeyOnlyOwner(t *testing.T, label string) *protectedOwner {
	t.Helper()
	client, accountID, email := e.verifiedOwner(t, label)
	owner := &protectedOwner{client: client, accountID: accountID, email: email}
	client.mustConfirmWithPassword(t)
	owner.passkey = e.registerPasskey(t, client, accountID)
	e.removeOwnerPassword(t, owner)
	return owner
}

func (e *preHijackEnv) twoStepState(t *testing.T, accountID string) string {
	t.Helper()
	method, err := e.store.TwoStepMethod(context.Background(), accountID)
	if err != nil {
		t.Fatal(err)
	}
	return method
}

func (e *preHijackEnv) passkeyCount(t *testing.T, accountID string) int {
	t.Helper()
	return e.countRows(t, `SELECT COUNT(*) FROM sesame_webauthn_credentials WHERE account_id = $1`, accountID)
}

func (c *preHijackClient) signIn(body map[string]any) *httptest.ResponseRecorder {
	return c.request(http.MethodPost, "/v1/auth/login", body)
}

func (c *preHijackClient) secondStep(field, value string) *httptest.ResponseRecorder {
	return c.request(http.MethodPost, "/v1/auth/second-step", map[string]any{field: value})
}

func expectAnswer(t *testing.T, name string, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if response.Code != status || (code != "" && errorCode(t, response) != code) {
		t.Fatalf("%s = %d %s, want %d %s", name, response.Code, response.Body.String(), status, code)
	}
}

func (e *preHijackEnv) waitingForSecondStep(t *testing.T, owner *protectedOwner) *preHijackClient {
	t.Helper()
	client := newPreHijackClient(t, e)
	expectAnswer(t, "sign in with the right password", client.signIn(owner.signInBody(ownerPassword)), http.StatusForbidden, "second_step_required")
	return client
}

func (e *preHijackEnv) signInWithPasskey(t *testing.T, client *preHijackClient, owner *protectedOwner, counter uint32) *httptest.ResponseRecorder {
	t.Helper()
	expectAnswer(t, "begin passkey sign-in", client.request(http.MethodPost, "/v1/auth/passkey/login/begin", nil), http.StatusOK, "")
	assertion := e.passkeyAssertion(t, client, owner.passkey, counter, true)
	handle, err := hex.DecodeString(owner.accountID)
	if err != nil {
		t.Fatal(err)
	}
	assertion["response"].(map[string]any)["userHandle"] = base64.RawURLEncoding.EncodeToString(handle)
	return client.request(http.MethodPost, "/v1/auth/passkey/login/finish", assertion)
}

func TestThePasswordAloneNoLongerSignsIn(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := env.twoStepOwner(t, "second-step")
	client := env.waitingForSecondStep(t, owner)
	if client.cookies[sessionCookieName] != nil {
		t.Fatal("the password alone set a session cookie")
	}
	expectAnswer(t, "account before the code", client.request(http.MethodGet, "/v1/auth/me", nil), http.StatusUnauthorized, "")
	expectAnswer(t, "a code that is not digits", client.secondStep("code", "12ab56"), http.StatusBadRequest, "invalid_code")
	expectAnswer(t, "a wrong code", client.secondStep("code", wrongTwoStepCode(t, owner.secret)), http.StatusUnauthorized, "wrong_code")
	code := env.freshCode(t, owner)
	expectAnswer(t, "the right code with a space", client.secondStep("code", code[:3]+" "+code[3:]), http.StatusOK, "")
	expectAnswer(t, "account after the code", client.request(http.MethodGet, "/v1/auth/me", nil), http.StatusOK, "")
	expectAnswer(t, "passkey sign-in", env.signInWithPasskey(t, newPreHijackClient(t, env), owner, 2), http.StatusOK, "")
}

func TestSignInHidesTwoStepUntilThePasswordIsRight(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := env.twoStepOwner(t, "hidden")
	passkeyOnly := env.passkeyOnlyOwner(t, "hidden-passkey")
	_, _, plain := env.verifiedOwner(t, "hidden-plain")
	var first string
	for _, email := range []string{env.uniqueEmail("nobody"), plain, owner.email, passkeyOnly.email} {
		client := newPreHijackClient(t, env)
		answer := client.signIn(map[string]any{"email": email, "password": "fictional-wrong-password"})
		expectAnswer(t, "sign in with a wrong password", answer, http.StatusUnauthorized, "invalid_credentials")
		if first == "" {
			first = answer.Body.String()
		}
		if answer.Body.String() != first || len(client.cookies) != 0 {
			t.Fatalf("a wrong password told accounts apart: %s, cookies %v", answer.Body.String(), client.cookies)
		}
	}
}

func TestACodeWorksOnce(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := env.twoStepOwner(t, "once-only")
	first, second := env.waitingForSecondStep(t, owner), env.waitingForSecondStep(t, owner)
	code := env.freshCode(t, owner)
	expectAnswer(t, "the first use", first.secondStep("code", code), http.StatusOK, "")
	expectAnswer(t, "the second use", second.secondStep("code", code), http.StatusUnauthorized, "wrong_code")

	const tries = 6
	code = env.freshCode(t, owner)
	results := make([]error, tries)
	start := make(chan struct{})
	var wait sync.WaitGroup
	for index := range tries {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			results[index] = env.store.UseTwoStepCode(context.Background(), env.config.TwoStep, owner.accountID, code, time.Now().UTC())
		}()
	}
	close(start)
	wait.Wait()
	accepted := 0
	for _, err := range results {
		if err == nil {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatalf("one code was accepted %d times at once: %v", accepted, results)
	}
}

func TestCodeGuessesRunOut(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := env.twoStepOwner(t, "guesses")
	wrong := wrongTwoStepCode(t, owner.secret)
	for range 4 {
		expectAnswer(t, "a wrong code at sign-in", env.waitingForSecondStep(t, owner).secondStep("code", wrong), http.StatusUnauthorized, "wrong_code")
	}
	expectAnswer(t, "a wrong code in the open session", owner.client.request(http.MethodPost, "/v1/account/reauthenticate", map[string]any{"password": ownerPassword, "code": wrong}), http.StatusUnauthorized, "wrong_code")
	blocked := env.waitingForSecondStep(t, owner)
	refused := blocked.secondStep("code", env.freshCode(t, owner))
	expectAnswer(t, "the right code after five wrong ones", refused, http.StatusTooManyRequests, "too_many_codes")
	if refused.Header().Get("Retry-After") == "" {
		t.Fatal("the refusal does not say when to try again")
	}

	later := time.Now().UTC()
	guess := func(at time.Time) error {
		return env.store.UseTwoStepCode(context.Background(), env.config.TwoStep, owner.accountID, "abcdef", at)
	}
	guesses := 5
	for ; guesses < 60; guesses++ {
		if guesses%5 == 0 {
			later = later.Add(16 * time.Minute)
		}
		if !errors.Is(guess(later), accounts.ErrTwoStepCodeWrong) {
			break
		}
	}
	if guesses != 30 {
		t.Fatalf("%d guesses were taken in one day, want 30", guesses)
	}
	expectAnswer(t, "the recovery code after the guesses ran out", blocked.secondStep("recoveryCode", owner.recoveryCode), http.StatusOK, "")
}

func TestAnUnfinishedSignInExpiresAndEndsWithASecurityChange(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := env.twoStepOwner(t, "unfinished")
	expectAnswer(t, "a code with no sign-in", newPreHijackClient(t, env).secondStep("code", env.freshCode(t, owner)), http.StatusUnauthorized, "second_step_expired")

	late := env.waitingForSecondStep(t, owner)
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_account_tokens SET expires_at = NOW() - INTERVAL '1 second' WHERE account_id = $1 AND purpose = 'second_step'`, owner.accountID); err != nil {
		t.Fatal(err)
	}
	expectAnswer(t, "a code after ten minutes", late.secondStep("code", env.freshCode(t, owner)), http.StatusUnauthorized, "second_step_expired")

	revoked := env.waitingForSecondStep(t, owner)
	revokedPending := revoked.cookies[secondStepCookie].Value
	if err := env.store.RevokeAllSessions(context.Background(), owner.accountID); err != nil {
		t.Fatal(err)
	}
	expectAnswer(t, "a code after sign out everywhere", revoked.secondStep("code", env.freshCode(t, owner)), http.StatusUnauthorized, "second_step_expired")
	now := time.Now().UTC()
	_, err := env.store.FinishPendingSignIn(context.Background(), accounts.TokenSessionRotation{
		TokenHash: accounts.HashSessionToken(revokedPending), SessionTokenHash: accounts.HashSessionToken("late session"),
		SessionExpiresAt: now.Add(time.Hour), AuthenticatedAt: now,
	})
	if !errors.Is(err, accounts.ErrTokenExpired) {
		t.Fatalf("a sign-in that was checked just before sign out everywhere still finished: %v", err)
	}

	used := env.waitingForSecondStep(t, owner)
	pending := used.cookies[secondStepCookie]
	expectAnswer(t, "the first use", used.secondStep("code", env.freshCode(t, owner)), http.StatusOK, "")
	again := newPreHijackClient(t, env)
	again.cookies[secondStepCookie] = pending
	expectAnswer(t, "the same sign-in again", again.secondStep("code", env.freshCode(t, owner)), http.StatusUnauthorized, "second_step_expired")
}

func (e *preHijackEnv) resetLink(t *testing.T, owner *protectedOwner) string {
	t.Helper()
	expectAnswer(t, "ask for a reset link", newPreHijackClient(t, e).request(http.MethodPost, "/v1/auth/password/recovery/request", map[string]any{"email": owner.email}), http.StatusAccepted, "")
	return e.emails.token(t, "recover-password", owner.email)
}

func (c *preHijackClient) reset(token string, extra map[string]any) *httptest.ResponseRecorder {
	body := map[string]any{"token": token, "newPassword": ownerReplacementWord}
	for key, value := range extra {
		body[key] = value
	}
	return c.request(http.MethodPost, "/v1/auth/password/recovery/confirm", body)
}

func TestTheInboxAloneCannotTakeATwoStepAccount(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := env.twoStepOwner(t, "inbox")
	link := env.resetLink(t, owner)
	thief := newPreHijackClient(t, env)
	expectAnswer(t, "a reset with only the link", thief.reset(link, nil), http.StatusForbidden, "second_step_required")
	expectAnswer(t, "a reset with a wrong code", thief.reset(link, map[string]any{"code": wrongTwoStepCode(t, owner.secret)}), http.StatusUnauthorized, "wrong_code")
	expectAnswer(t, "a reset with a wrong recovery code", thief.reset(link, map[string]any{"recoveryCode": strings.Repeat("Z", 25)}), http.StatusUnauthorized, "invalid_recovery_code")
	if thief.cookies[sessionCookieName] != nil || env.passkeyCount(t, owner.accountID) != 1 || env.twoStepState(t, owner.accountID) != accounts.TwoStepCode {
		t.Fatal("a refused reset changed the account")
	}
	expectAnswer(t, "the owner's session after refused resets", owner.client.request(http.MethodGet, "/v1/auth/me", nil), http.StatusOK, "")
	env.waitingForSecondStep(t, owner)

	expectAnswer(t, "a reset with the code", newPreHijackClient(t, env).reset(link, map[string]any{"code": env.freshCode(t, owner)}), http.StatusOK, "")
	if env.passkeyCount(t, owner.accountID) != 1 || env.twoStepState(t, owner.accountID) != accounts.TwoStepCode {
		t.Fatal("a reset with the code removed the passkey or two-step sign-in")
	}
	expectAnswer(t, "the new password", newPreHijackClient(t, env).signIn(owner.signInBody(ownerReplacementWord)), http.StatusForbidden, "second_step_required")
}

func TestAResetWithTheRecoveryCodeTurnsTwoStepOff(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := env.twoStepOwner(t, "reset-recovery")
	link := env.resetLink(t, owner)
	expectAnswer(t, "a reset with the recovery code", newPreHijackClient(t, env).reset(link, map[string]any{"recoveryCode": owner.recoveryCode}), http.StatusOK, "")
	if env.passkeyCount(t, owner.accountID) != 0 || env.twoStepState(t, owner.accountID) != "" {
		t.Fatal("a reset with the recovery code kept the old passkeys or two-step sign-in")
	}
	expectAnswer(t, "the new password", newPreHijackClient(t, env).signIn(owner.signInBody(ownerReplacementWord)), http.StatusOK, "")
}

func TestTheInboxAloneCannotTakeAPasskeyOnlyAccount(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := env.passkeyOnlyOwner(t, "inbox-passkey")
	link := env.resetLink(t, owner)
	expectAnswer(t, "a reset with only the link", newPreHijackClient(t, env).reset(link, nil), http.StatusForbidden, "recovery_code_required")
	expectAnswer(t, "a reset with a made-up code", newPreHijackClient(t, env).reset(link, map[string]any{"code": "123456"}), http.StatusForbidden, "recovery_code_required")
	if env.passkeyCount(t, owner.accountID) != 1 {
		t.Fatal("a refused reset removed the passkey")
	}
	expectAnswer(t, "a reset with the recovery code", newPreHijackClient(t, env).reset(link, map[string]any{"recoveryCode": owner.recoveryCode}), http.StatusOK, "")
	expectAnswer(t, "the new password", newPreHijackClient(t, env).signIn(owner.signInBody(ownerReplacementWord)), http.StatusOK, "")
}

func TestTheRecoveryCodeSignsInOnceAndTurnsTwoStepOff(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := env.twoStepOwner(t, "lost-phone")
	client, other := env.waitingForSecondStep(t, owner), env.waitingForSecondStep(t, owner)
	expectAnswer(t, "a wrong recovery code", client.secondStep("recoveryCode", strings.Repeat("Z", 25)), http.StatusUnauthorized, "invalid_recovery_code")
	signedIn := client.secondStep("recoveryCode", strings.ToLower(owner.recoveryCode))
	expectAnswer(t, "the recovery code", signedIn, http.StatusOK, "")
	var answer map[string]any
	decodeBody(t, signedIn, &answer)
	if answer["twoStepTurnedOff"] != true || answer["recoveryCode"] != nil {
		t.Fatalf("recovery answer = %v", answer)
	}
	if env.twoStepState(t, owner.accountID) != "" {
		t.Fatal("two-step sign-in is still on after the recovery code was used")
	}
	expectAnswer(t, "the older session", owner.client.request(http.MethodGet, "/v1/auth/me", nil), http.StatusUnauthorized, "")
	expectAnswer(t, "the used recovery code", other.secondStep("recoveryCode", owner.recoveryCode), http.StatusUnauthorized, "second_step_expired")
	if env.emails.bodies["security-two-step-off\x00"+owner.email] == "" {
		t.Fatal("no email said that two-step sign-in was turned off")
	}
}

func TestAStolenSessionCannotWeakenATwoStepAccount(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := env.twoStepOwner(t, "stolen")
	thief := newPreHijackClient(t, env)
	thief.cookies[sessionCookieName] = owner.client.cookies[sessionCookieName]
	requireConfirmationRefusal(t, "turn two-step off", thief.request(http.MethodDelete, "/v1/account/two-step", nil))
	requireConfirmationRefusal(t, "add a passkey", thief.beginPasskeyRegistration())
	requireConfirmationRefusal(t, "remove the password", thief.request(http.MethodPost, "/v1/account/password/remove", nil))
	requireConfirmationRefusal(t, "make a recovery code", thief.request(http.MethodPost, "/v1/account/recovery-code", nil))

	expectAnswer(t, "confirm with only the password", thief.confirmWithPassword(t, ownerPassword), http.StatusForbidden, "second_step_required")
	requireConfirmationRefusal(t, "turn two-step off after only the password", thief.request(http.MethodDelete, "/v1/account/two-step", nil))
	expectAnswer(t, "change the password with only the password", thief.request(http.MethodPost, "/v1/account/password", map[string]any{"currentPassword": ownerPassword, "newPassword": ownerReplacementWord}), http.StatusForbidden, "second_step_required")
	expectAnswer(t, "delete the account with only the password", thief.request(http.MethodPost, "/v1/account/delete", map[string]any{"password": ownerPassword}), http.StatusForbidden, "second_step_required")
	env.waitingForSecondStep(t, owner)

	expectAnswer(t, "confirm with the code", owner.client.request(http.MethodPost, "/v1/account/reauthenticate", map[string]any{"password": ownerPassword, "code": env.freshCode(t, owner)}), http.StatusNoContent, "")
	expectAnswer(t, "turn two-step off", owner.client.request(http.MethodDelete, "/v1/account/two-step", nil), http.StatusNoContent, "")
	expectAnswer(t, "sign in after turning it off", newPreHijackClient(t, env).signIn(owner.signInBody(ownerPassword)), http.StatusOK, "")
	if env.countRows(t, `SELECT COUNT(*) FROM sesame_accounts WHERE id = $1 AND recovery_code_hash IS NOT NULL`, owner.accountID) != 0 {
		t.Fatal("an email account kept a recovery code nothing asks for")
	}
}

func TestAPasswordChangeWithTheCodeKeepsTwoStepOn(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := env.twoStepOwner(t, "change")
	expectAnswer(t, "change the password", owner.client.request(http.MethodPost, "/v1/account/password", map[string]any{"currentPassword": ownerPassword, "newPassword": ownerReplacementWord, "code": env.freshCode(t, owner)}), http.StatusOK, "")
	expectAnswer(t, "the new password", newPreHijackClient(t, env).signIn(owner.signInBody(ownerReplacementWord)), http.StatusForbidden, "second_step_required")

	expectAnswer(t, "confirm with the code", owner.client.request(http.MethodPost, "/v1/account/reauthenticate", map[string]any{"password": ownerReplacementWord, "code": env.freshCode(t, owner)}), http.StatusNoContent, "")
	back := map[string]any{"currentPassword": ownerReplacementWord, "newPassword": ownerPassword}
	expectAnswer(t, "change the password after a confirmation", owner.client.request(http.MethodPost, "/v1/account/password", back), http.StatusOK, "")
	again := map[string]any{"currentPassword": ownerPassword, "newPassword": ownerReplacementWord}
	expectAnswer(t, "a second change on the same confirmation", owner.client.request(http.MethodPost, "/v1/account/password", again), http.StatusForbidden, "second_step_required")
}

func TestTurningTwoStepOnNeedsAWorkingCodeAndAConfirmation(t *testing.T) {
	env := newPreHijackEnv(t)
	client, accountID, email := env.verifiedOwner(t, "setup-code")
	owner := &protectedOwner{client: client, accountID: accountID, email: email}
	other := newPreHijackClient(t, env)
	expectAnswer(t, "another browser", other.signIn(owner.signInBody(ownerPassword)), http.StatusOK, "")

	requireConfirmationRefusal(t, "begin", client.request(http.MethodPost, "/v1/account/two-step/begin", nil))
	expectAnswer(t, "confirm before begin", client.request(http.MethodPost, "/v1/account/two-step/confirm", map[string]any{"code": "123456"}), http.StatusBadRequest, "setup_expired")
	client.mustConfirmWithPassword(t)
	var setup struct{ Secret string }
	begun := client.request(http.MethodPost, "/v1/account/two-step/begin", nil)
	decodeBody(t, begun, &setup)
	expectAnswer(t, "a wrong code", client.request(http.MethodPost, "/v1/account/two-step/confirm", map[string]any{"code": wrongTwoStepCode(t, setup.Secret)}), http.StatusUnauthorized, "wrong_code")
	expectAnswer(t, "sign in while setup is unfinished", newPreHijackClient(t, env).signIn(owner.signInBody(ownerPassword)), http.StatusOK, "")

	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_account_two_step SET started_at = NOW() - INTERVAL '31 minutes' WHERE account_id = $1`, accountID); err != nil {
		t.Fatal(err)
	}
	expectAnswer(t, "a code after half an hour", client.request(http.MethodPost, "/v1/account/two-step/confirm", map[string]any{"code": codeNow(t, setup.Secret)}), http.StatusBadRequest, "setup_expired")

	env.turnOnTwoStep(t, owner)
	expectAnswer(t, "the other browser", other.request(http.MethodGet, "/v1/auth/me", nil), http.StatusUnauthorized, "")
	expectAnswer(t, "this browser", client.request(http.MethodGet, "/v1/auth/me", nil), http.StatusOK, "")
	var sealed []byte
	if err := env.db.QueryRowContext(context.Background(), `SELECT sealed_secret FROM sesame_account_two_step WHERE account_id = $1`, accountID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(owner.secret)) {
		t.Fatal("the authenticator secret is stored in a readable form")
	}
	client.request(http.MethodPost, "/v1/account/reauthenticate", map[string]any{"password": ownerPassword, "code": env.freshCode(t, owner)})
	expectAnswer(t, "begin while it is on", client.request(http.MethodPost, "/v1/account/two-step/begin", nil), http.StatusConflict, "two_step_already_on")
}

func TestPasskeyOnlyNeedsAPasskeyAndEndsWithAPassword(t *testing.T) {
	env := newPreHijackEnv(t)
	client, _, _ := env.verifiedOwner(t, "no-passkey-yet")
	client.mustConfirmWithPassword(t)
	expectAnswer(t, "remove the password with no passkey", client.request(http.MethodPost, "/v1/account/password/remove", nil), http.StatusConflict, "passkey_required")

	owner := env.passkeyOnlyOwner(t, "passkey-only-on")
	expectAnswer(t, "the old password", newPreHijackClient(t, env).signIn(owner.signInBody(ownerPassword)), http.StatusUnauthorized, "invalid_credentials")
	expectAnswer(t, "passkey sign-in", env.signInWithPasskey(t, newPreHijackClient(t, env), owner, 2), http.StatusOK, "")
	env.seedConfirmation(t, owner.client)
	expectAnswer(t, "remove the last passkey", owner.client.request(http.MethodDelete, "/v1/account/passkeys?id="+hex.EncodeToString(owner.passkey.id), nil), http.StatusConflict, "last_sign_in_method")
	env.seedConfirmation(t, owner.client)
	expectAnswer(t, "set a password", owner.client.request(http.MethodPost, "/v1/account/password/setup", map[string]any{"newPassword": ownerPassword}), http.StatusNoContent, "")
	if env.twoStepState(t, owner.accountID) != "" {
		t.Fatal("setting a password left passkey only on")
	}
}

func TestAUsernameAccountCanUseBothOptions(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	client := newPreHijackClient(t, env)
	username := uniqueUsername("two-step")
	created := env.signUpWithUsername(t, client, username)
	owner := &protectedOwner{client: client, accountID: created.User.ID, username: username}
	env.turnOnTwoStep(t, owner)
	expectAnswer(t, "the sign-up recovery code", env.waitingForSecondStep(t, owner).secondStep("recoveryCode", created.RecoveryCode), http.StatusUnauthorized, "invalid_recovery_code")
	rescued := env.waitingForSecondStep(t, owner)
	signedIn := rescued.secondStep("recoveryCode", owner.recoveryCode)
	expectAnswer(t, "the new recovery code", signedIn, http.StatusOK, "")
	var answer struct {
		RecoveryCode string `json:"recoveryCode"`
	}
	decodeBody(t, signedIn, &answer)
	if answer.RecoveryCode == "" || answer.RecoveryCode == owner.recoveryCode {
		t.Fatal("a username account got no replacement recovery code")
	}

	owner.client = rescued
	owner.client.mustConfirmWithPassword(t)
	owner.passkey = env.registerPasskey(t, owner.client, owner.accountID)
	env.removeOwnerPassword(t, owner)
	requireConfirmationRefusal(t, "set a password from an open session", owner.client.request(http.MethodPost, "/v1/account/password/setup", map[string]any{"newPassword": ownerReplacementWord}))
	expectAnswer(t, "recover with the code", recoverWithCode(newPreHijackClient(t, env), username, owner.recoveryCode, ownerReplacementWord), http.StatusOK, "")
	if env.twoStepState(t, owner.accountID) != "" {
		t.Fatal("recovery left passkey only on")
	}
	expectAnswer(t, "the new password", newPreHijackClient(t, env).signIn(owner.signInBody(ownerReplacementWord)), http.StatusOK, "")
}

func TestALostKeyStillLetsPasskeysAndTheRecoveryCodeIn(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := env.twoStepOwner(t, "lost-key")
	code := env.freshCode(t, owner)
	for name, sealer := range map[string]*accounts.TwoStepSealer{"another key": testTwoStepSealer(t, 8), "no key": nil} {
		config := env.config
		config.TwoStep = sealer
		env.handler = New(config)
		expectAnswer(t, "a code with "+name, env.waitingForSecondStep(t, owner).secondStep("code", code), http.StatusServiceUnavailable, "codes_unavailable")
	}
	expectAnswer(t, "passkey sign-in", env.signInWithPasskey(t, newPreHijackClient(t, env), owner, 2), http.StatusOK, "")
	expectAnswer(t, "the recovery code", env.waitingForSecondStep(t, owner).secondStep("recoveryCode", owner.recoveryCode), http.StatusOK, "")
}

func TestAnEmailLinkAloneNeverOpensAProtectedAccount(t *testing.T) {
	env := newPreHijackEnv(t)
	owner := env.twoStepOwner(t, "moved")
	moved := env.uniqueEmail("moved-to")
	expectAnswer(t, "confirm with the code", owner.client.request(http.MethodPost, "/v1/account/reauthenticate", map[string]any{"password": ownerPassword, "code": env.freshCode(t, owner)}), http.StatusNoContent, "")
	expectAnswer(t, "ask for an email change", owner.client.changeEmail(moved), http.StatusAccepted, "")
	reader := newPreHijackClient(t, env)
	expectAnswer(t, "open the change link", reader.request(http.MethodPost, "/v1/account/email/change/confirm", map[string]any{"token": env.emails.token(t, "change-email", moved)}), http.StatusOK, "")
	if reader.cookies[sessionCookieName] != nil {
		t.Fatal("the change link signed its reader in")
	}
	if env.passkeyCount(t, owner.accountID) != 1 || env.twoStepState(t, owner.accountID) != accounts.TwoStepCode {
		t.Fatal("an email change removed the passkey or two-step sign-in")
	}

	token, tokenHash, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.CreateEmailVerification(context.Background(), owner.accountID, tokenHash, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	expectAnswer(t, "an old verification link", reader.request(http.MethodPost, "/v1/auth/email/verification/confirm", map[string]any{"token": token}), http.StatusBadRequest, "verification_expired")
}

type accountsChangedMidway struct {
	*accounts.PostgresStore
	afterGate, beforePasswordChange, beforeDeletion func()
	gateReads                                       *int
}

func (s accountsChangedMidway) TwoStepMethod(ctx context.Context, accountID string) (string, error) {
	method, err := s.PostgresStore.TwoStepMethod(ctx, accountID)
	if *s.gateReads++; *s.gateReads == 2 && s.afterGate != nil {
		s.afterGate()
	}
	return method, err
}

func (s accountsChangedMidway) ChangePasswordAndRotateSession(ctx context.Context, input accounts.PasswordRotation) error {
	s.beforePasswordChange()
	return s.PostgresStore.ChangePasswordAndRotateSession(ctx, input)
}

func (s accountsChangedMidway) DeleteAccount(ctx context.Context, accountID string, expectedGeneration int64) error {
	if s.beforeDeletion != nil {
		s.beforeDeletion()
	}
	return s.PostgresStore.DeleteAccount(ctx, accountID, expectedGeneration)
}

func TestAPasswordChangeStopsWhenTwoStepIsTurnedOnMeanwhile(t *testing.T) {
	env := newPreHijackEnv(t)
	client, accountID, email := env.verifiedOwner(t, "change-race")
	owner := &protectedOwner{client: client, accountID: accountID, email: email}
	other := newPreHijackClient(t, env)
	expectAnswer(t, "sign in elsewhere", other.signIn(owner.signInBody(ownerPassword)), http.StatusOK, "")

	untouched := env.handler
	racing := env.config
	racing.Accounts = accountsChangedMidway{PostgresStore: env.store, gateReads: new(int), beforePasswordChange: func() {
		env.handler = untouched
		env.turnOnTwoStep(t, owner)
	}}
	env.handler = New(racing)
	change := map[string]any{"currentPassword": ownerPassword, "newPassword": ownerReplacementWord}
	expectAnswer(t, "change the password while two-step starts", other.request(http.MethodPost, "/v1/account/password", change), http.StatusUnauthorized, "session_expired")

	expectAnswer(t, "the new password", newPreHijackClient(t, env).signIn(owner.signInBody(ownerReplacementWord)), http.StatusUnauthorized, "invalid_credentials")
	expectAnswer(t, "the old password", newPreHijackClient(t, env).signIn(owner.signInBody(ownerPassword)), http.StatusForbidden, "second_step_required")
	expectAnswer(t, "the owner's browser", owner.client.request(http.MethodGet, "/v1/account/access", nil), http.StatusOK, "")
}

func (e *syncHostEnv) startTwoStep(t *testing.T, accountID string) {
	t.Helper()
	ctx := context.Background()
	store := e.accounts
	sealer := testTwoStepSealer(t, 7)
	secret, err := authkit.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := sealer.Seal(accountID, secret)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	generation := sessionGeneration(t, store, accountID)
	if err := store.BeginTwoStep(ctx, accountID, generation, sealed, now); err != nil {
		t.Fatal(err)
	}
	_, sessionHash, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ConfirmTwoStep(ctx, sealer, codeNow(t, secret), accounts.ProtectionStart{
		AccountID: accountID, ExpectedGeneration: generation, RecoveryCodeHash: bytes.Repeat([]byte{3}, 32),
		SessionTokenHash: sessionHash, SessionExpiresAt: now.Add(time.Hour), SessionLabel: "Browser", AuthenticatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAccountDeletionStopsWhenTwoStepIsTurnedOnMeanwhile(t *testing.T) {
	env := newSyncHostEnv(t)
	for name, test := range map[string]struct {
		account, vault, code string
		status, vaultsLeft   int
		midway               func(accountsChangedMidway, func()) accountsChangedMidway
	}{
		"before anything is deleted": {
			account: "acct-delete-two-step-a", vault: "vault-two-step-race-01", status: http.StatusUnauthorized, code: "session_expired", vaultsLeft: 1,
			midway: func(store accountsChangedMidway, turnOn func()) accountsChangedMidway {
				store.afterGate = turnOn
				return store
			},
		},
		"before the account is deleted": {
			account: "acct-delete-two-step-b", vault: "vault-two-step-race-02", status: http.StatusServiceUnavailable, code: "account_delete_unavailable", vaultsLeft: 0,
			midway: func(store accountsChangedMidway, turnOn func()) accountsChangedMidway {
				store.beforeDeletion = turnOn
				return store
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			owner := env.newAccount(test.account, true)
			if created := env.createVault(owner, test.vault); created.Code != http.StatusCreated {
				t.Fatalf("create a vault = %d: %s", created.Code, created.Body.String())
			}
			response := env.deleteAccountWith(t, env.api.config.Sync, env.api.config.SyncOwnerPepper, owner.id, func(store accounts.Store) accounts.Store {
				return test.midway(accountsChangedMidway{PostgresStore: store.(*accounts.PostgresStore), gateReads: new(int)}, func() { env.startTwoStep(t, owner.id) })
			})
			expectAnswer(t, "delete the account", response, test.status, test.code)
			if accountCount(t, env.db, owner.id) != 1 {
				t.Fatal("the account was deleted without the second step")
			}
			if left := vaultCount(t, env.db, owner.id); left != test.vaultsLeft {
				t.Fatalf("vaults left = %d, want %d", left, test.vaultsLeft)
			}
		})
	}
}
