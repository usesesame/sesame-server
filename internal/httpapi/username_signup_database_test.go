package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/names"
	"usesesame.app/backend/internal/testdb"
)

const usernameTestPepper = "fictional-username-pepper-0123456789abcdef"

func newUsernameEnv(t *testing.T, mode string, workBits int, withNames bool) *preHijackEnv {
	t.Helper()
	store := testdb.Open(t, accounts.Open)
	lockDatabaseTests(t, store.DB())
	wa, err := webauthn.New(&webauthn.Config{RPID: passkeyTestRP, RPDisplayName: "Fictional account", RPOrigins: []string{preHijackOrigin}})
	if err != nil {
		t.Fatalf("configure passkeys: %v", err)
	}
	var claims *names.Claims
	if withNames {
		claims = openTestNames(t, store.DB())
	}
	seed := time.Now().UnixNano()
	env := &preHijackEnv{
		store:    store,
		db:       store.DB(),
		emails:   &preHijackEmails{links: map[string]string{}, bodies: map[string]string{}, db: store.DB()},
		ipPrefix: fmt.Sprintf("10.%d.%d.", byte(seed>>20), byte(seed>>4)),
	}
	env.config = Config{
		Accounts: store, AllowedOrigin: preHijackOrigin, WebBaseURL: preHijackOrigin,
		RegistrationMode: mode, RegisterWorkBits: workBits, EmailSender: env.emails, Passkeys: wa,
		SessionDuration: time.Hour, RecentAuthDuration: 10 * time.Minute,
		AdminIPPepper: usernameTestPepper, Names: claims, TwoStep: testTwoStepSealer(t, 7),
	}
	env.handler = New(env.config)
	t.Cleanup(func() {
		if err := forgetClientRateLimits(env.db, usernameTestPepper, numberedAddresses(env.ipPrefix, atomic.LoadInt64(&env.ipCounter))...); err != nil {
			t.Error(err)
		}
	})
	return env
}

func uniqueUsername(label string) string {
	return fmt.Sprintf("fictional-%s-%d", label, time.Now().UnixNano()%1000000000)
}

func (c *preHijackClient) requestFrom(address, method, path string, body any) *httptest.ResponseRecorder {
	c.t.Helper()
	saved := c.env.handler
	c.env.handler = http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		request.RemoteAddr = address
		saved.ServeHTTP(response, request)
	})
	defer func() { c.env.handler = saved }()
	return c.request(method, path, body)
}

func usernameSignUpBody(username string, extra map[string]any) map[string]any {
	body := map[string]any{
		"username": username, "password": ownerPassword,
		"termsAccepted": true, "termsVersion": termsVersion,
		"privacyAcknowledged": true, "privacyVersion": privacyVersion,
	}
	for key, value := range extra {
		body[key] = value
	}
	return body
}

type usernameSignUpResult struct {
	User struct {
		ID            string `json:"id"`
		Username      string `json:"username"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"emailVerified"`
		Ready         bool   `json:"ready"`
	} `json:"user"`
	RecoveryCode string `json:"recoveryCode"`
}

func (e *preHijackEnv) signUpWithUsername(t *testing.T, client *preHijackClient, username string) usernameSignUpResult {
	t.Helper()
	created := client.request(http.MethodPost, "/v1/auth/register", usernameSignUpBody(username, nil))
	if created.Code != http.StatusCreated {
		t.Fatalf("username sign-up = %d: %s", created.Code, created.Body.String())
	}
	var result usernameSignUpResult
	decodeBody(t, created, &result)
	e.deleteAccountOnCleanup(t, result.User.ID)
	return result
}

func (e *preHijackEnv) accountsNamed(t *testing.T, username string) int {
	t.Helper()
	var count int
	if err := e.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_accounts WHERE username = $1`, username).Scan(&count); err != nil {
		t.Fatalf("count accounts: %v", err)
	}
	return count
}

func TestUsernameSignUpSignsInAndShowsTheCodeOnce(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	client := newPreHijackClient(t, env)
	username := uniqueUsername("signup")
	result := env.signUpWithUsername(t, client, username)

	if result.User.Username != username || result.User.Email != "" || !result.User.Ready || result.User.EmailVerified {
		t.Fatalf("signed-up user = %+v", result.User)
	}
	if _, ok := accounts.HashRecoveryCode(result.RecoveryCode); !ok || len(result.RecoveryCode) != 29 {
		t.Fatalf("recovery code %q is not 25 characters in five groups", result.RecoveryCode)
	}
	if client.cookies[sessionCookieName] == nil || client.cookies[knownBrowserCookieBase] == nil {
		t.Fatalf("sign-up set cookies %v, want a session and a known browser", client.cookies)
	}
	me := client.request(http.MethodGet, "/v1/auth/me", nil)
	if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), `"username":"`+username+`"`) {
		t.Fatalf("me after sign-up = %d: %s", me.Code, me.Body.String())
	}
	bootstrap := client.request(http.MethodGet, "/v1/account/bootstrap", nil)
	if bootstrap.Code != http.StatusOK || !strings.Contains(bootstrap.Body.String(), `"recoveryCodeSet":true`) {
		t.Fatalf("bootstrap after sign-up = %d: %s", bootstrap.Code, bootstrap.Body.String())
	}
	plain := strings.ReplaceAll(result.RecoveryCode, "-", "")
	for name, body := range map[string]string{"me": me.Body.String(), "bootstrap": bootstrap.Body.String()} {
		if strings.Contains(body, result.RecoveryCode) || strings.Contains(body, plain) {
			t.Fatalf("%s repeats the recovery code: %s", name, body)
		}
	}
	var stored []byte
	if err := env.db.QueryRowContext(context.Background(), `SELECT recovery_code_hash FROM sesame_accounts WHERE id = $1`, result.User.ID).Scan(&stored); err != nil {
		t.Fatalf("read stored code: %v", err)
	}
	if strings.Contains(string(stored), plain) || len(stored) != 32 {
		t.Fatalf("the stored recovery code is not a 32-byte hash: %q", stored)
	}

	again := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/register", usernameSignUpBody(strings.ToUpper(username)+" ", nil))
	if again.Code != http.StatusConflict || errorCode(t, again) != "username_taken" {
		t.Fatalf("sign-up with the same name in capitals = %d: %s", again.Code, again.Body.String())
	}
	for _, refused := range []struct {
		name string
		body map[string]any
		code string
	}{
		{"reserved name", usernameSignUpBody("admin", nil), "invalid_username"},
		{"one letter", usernameSignUpBody("r", nil), "invalid_username"},
		{"space inside", usernameSignUpBody("fictional name", nil), "invalid_username"},
		{"both fields", usernameSignUpBody(uniqueUsername("both"), map[string]any{"email": "both@example.invalid"}), "invalid_registration"},
	} {
		response := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/register", refused.body)
		if response.Code != http.StatusBadRequest || errorCode(t, response) != refused.code {
			t.Fatalf("%s = %d: %s", refused.name, response.Code, response.Body.String())
		}
		if name, _ := refused.body["username"].(string); env.accountsNamed(t, strings.ToLower(name)) != 0 {
			t.Fatalf("%s created an account", refused.name)
		}
	}
}

func TestUsernameSignUpNeedsNameClaimsButEmailSignInDoesNot(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, false)
	username := uniqueUsername("closed")
	response := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/register", usernameSignUpBody(username, nil))
	if response.Code != http.StatusServiceUnavailable || errorCode(t, response) != "names_unavailable" {
		t.Fatalf("sign-up with closed claims = %d: %s", response.Code, response.Body.String())
	}
	if env.accountsNamed(t, username) != 0 {
		t.Fatal("sign-up with closed claims created an account")
	}
	_, _, email := env.verifiedOwner(t, "closed-claims")
	signedIn := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/login", map[string]any{"email": email, "password": ownerPassword})
	if signedIn.Code != http.StatusOK {
		t.Fatalf("email sign-in with closed claims = %d: %s", signedIn.Code, signedIn.Body.String())
	}
}

func TestUsernameSignUpInInviteModeTakesOnlyAnUnboundInvite(t *testing.T) {
	env := newUsernameEnv(t, "invite", WorkProofOff, true)
	seed := func(code string, email any) {
		hash := accounts.HashSessionToken(code)
		if _, err := env.db.ExecContext(context.Background(), `
			INSERT INTO sesame_beta_invites (code_hash, email, max_uses, expires_at) VALUES ($1, $2, 1, NOW() + INTERVAL '1 hour')
		`, hash, email); err != nil {
			t.Fatalf("seed invite: %v", err)
		}
		t.Cleanup(func() {
			_, _ = env.db.ExecContext(context.Background(), `DELETE FROM sesame_beta_invites WHERE code_hash = $1`, hash)
		})
	}
	bound := fmt.Sprintf("fictional-bound-invite-%d", time.Now().UnixNano())
	open := fmt.Sprintf("fictional-open-invite-%d", time.Now().UnixNano())
	seed(bound, "invited@example.invalid")
	seed(open, nil)

	for name, extra := range map[string]map[string]any{
		"no invite":    nil,
		"bound invite": {"inviteCode": bound},
	} {
		username := uniqueUsername("invite")
		response := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/register", usernameSignUpBody(username, extra))
		if response.Code != http.StatusForbidden || errorCode(t, response) != "registration_not_eligible" {
			t.Fatalf("%s = %d: %s", name, response.Code, response.Body.String())
		}
		if env.accountsNamed(t, username) != 0 {
			t.Fatalf("%s created an account", name)
		}
	}
	username := uniqueUsername("invited")
	created := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/register", usernameSignUpBody(username, map[string]any{"inviteCode": open}))
	if created.Code != http.StatusCreated {
		t.Fatalf("sign-up with an unbound invite = %d: %s", created.Code, created.Body.String())
	}
	var result usernameSignUpResult
	decodeBody(t, created, &result)
	env.deleteAccountOnCleanup(t, result.User.ID)
	reused := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/register", usernameSignUpBody(uniqueUsername("reused"), map[string]any{"inviteCode": open}))
	if reused.Code != http.StatusForbidden {
		t.Fatalf("a used invite = %d: %s", reused.Code, reused.Body.String())
	}
}

func TestOneAddressMakesTwentySignUpAttemptsADay(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	client := newPreHijackClient(t, env)
	address := env.nextAddress()
	outdatedTerms := map[string]any{"termsVersion": "fictional-old-terms"}
	for attempt := range 20 {
		if _, err := env.db.Exec(`DELETE FROM sesame_rate_limits WHERE key LIKE 'register:client:%'`); err != nil {
			t.Fatal(err)
		}
		if tried := client.requestFrom(address, http.MethodPost, "/v1/auth/register", usernameSignUpBody(uniqueUsername("daily"), outdatedTerms)); tried.Code != http.StatusBadRequest {
			t.Fatalf("attempt %d = %d: %s", attempt+1, tried.Code, tried.Body.String())
		}
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_rate_limits WHERE key LIKE 'register:client:%'`); err != nil {
		t.Fatal(err)
	}
	username := uniqueUsername("daily")
	refused := client.requestFrom(address, http.MethodPost, "/v1/auth/register", usernameSignUpBody(username, nil))
	if refused.Code != http.StatusTooManyRequests || env.accountsNamed(t, username) != 0 {
		t.Fatalf("attempt 21 = %d: %s", refused.Code, refused.Body.String())
	}
	byEmail := client.requestFrom(address, http.MethodPost, "/v1/auth/register", map[string]any{
		"email": env.uniqueEmail("daily"), "password": ownerPassword,
		"termsAccepted": true, "termsVersion": termsVersion, "privacyAcknowledged": true, "privacyVersion": privacyVersion,
	})
	if byEmail.Code != http.StatusTooManyRequests {
		t.Fatalf("an email sign-up after the limit = %d: %s", byEmail.Code, byEmail.Body.String())
	}
	env.signUpWithUsername(t, newPreHijackClient(t, env), username)
}

func TestSignInUsesOneNamePerAccount(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	username := uniqueUsername("signin")
	env.signUpWithUsername(t, newPreHijackClient(t, env), username)

	signedIn := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/login", map[string]any{"username": strings.ToUpper(username), "password": ownerPassword})
	if signedIn.Code != http.StatusOK || !strings.Contains(signedIn.Body.String(), `"username":"`+username+`"`) {
		t.Fatalf("sign-in by username = %d: %s", signedIn.Code, signedIn.Body.String())
	}

	owner, ownerID, email := env.verifiedOwner(t, "chooser")
	owner.mustConfirmWithPassword(t)
	chosenName := uniqueUsername("chosen")
	chosen := owner.request(http.MethodPost, "/v1/account/username", map[string]any{"username": chosenName})
	if chosen.Code != http.StatusOK {
		t.Fatalf("choose a username = %d: %s", chosen.Code, chosen.Body.String())
	}
	byEmail := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/login", map[string]any{"email": email, "password": ownerPassword})
	if byEmail.Code != http.StatusUnauthorized || errorCode(t, byEmail) != "invalid_credentials" {
		t.Fatalf("sign-in by email after choosing a username = %d: %s", byEmail.Code, byEmail.Body.String())
	}
	byName := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/login", map[string]any{"username": chosenName, "password": ownerPassword})
	if byName.Code != http.StatusOK || decodeResponseUser(t, byName).ID != ownerID {
		t.Fatalf("sign-in by the chosen name = %d: %s", byName.Code, byName.Body.String())
	}
	both := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/login", map[string]any{"username": chosenName, "email": email, "password": ownerPassword})
	if both.Code != http.StatusUnauthorized || errorCode(t, both) != "invalid_credentials" {
		t.Fatalf("sign-in with both fields = %d: %s", both.Code, both.Body.String())
	}

	calls := countPasswordWork(t)
	unknown := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/login", map[string]any{"username": uniqueUsername("nobody"), "password": ownerPassword})
	if calls.dummies != 1 || calls.verifies != 0 {
		t.Fatalf("an unknown name spent %d dummy and %d real checks, want 1 and 0", calls.dummies, calls.verifies)
	}
	wrong := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/login", map[string]any{"username": username, "password": "fictional-wrong-password"})
	if calls.verifies != 1 {
		t.Fatalf("a wrong password spent %d real checks, want 1", calls.verifies)
	}
	if unknown.Code != wrong.Code || unknown.Code != http.StatusUnauthorized || unknown.Body.String() != wrong.Body.String() {
		t.Fatalf("unknown name %d %s differs from wrong password %d %s", unknown.Code, unknown.Body.String(), wrong.Code, wrong.Body.String())
	}
}

func TestTheKnownBrowserCookieIsBoundToTheSignInName(t *testing.T) {
	service := knownBrowserTestAPI(knownBrowserTestPepper, true)
	now := time.Now()
	emailUser := accounts.User{ID: "fictional-account-9", Email: "owner@example.invalid", SecurityGeneration: 2}
	recorder := httptest.NewRecorder()
	service.rememberBrowser(recorder, emailUser, now)
	emailCookie := recorder.Result().Cookies()[0]

	namedUser := emailUser
	namedUser.Username = "fictional-owner"
	if _, ok := service.knownBrowserFor(requestWithCookie(emailCookie), namedUser.Username, now); ok {
		t.Fatal("a cookie made for the email opened for the username")
	}
	recorder = httptest.NewRecorder()
	service.rememberBrowser(recorder, namedUser, now)
	nameCookie := recorder.Result().Cookies()[0]
	if browser, ok := service.knownBrowserFor(requestWithCookie(nameCookie), namedUser.Username, now); !ok || !browser.belongsTo(namedUser) {
		t.Fatal("a cookie made after the choice did not open for the username")
	}
	if _, ok := service.knownBrowserFor(requestWithCookie(nameCookie), emailUser.Email, now); ok {
		t.Fatal("a cookie made for the username opened for the email")
	}
}

func remembersTheBrowser(response *httptest.ResponseRecorder) bool {
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == knownBrowserCookieBase && cookie.Value != "" && cookie.MaxAge > 0 {
			return true
		}
	}
	return false
}

func recoverWithCode(client *preHijackClient, username, code, password string) *httptest.ResponseRecorder {
	return client.request(http.MethodPost, "/v1/auth/recovery-code/confirm", map[string]any{"username": username, "code": code, "newPassword": password})
}

func TestARecoveryCodeGetsTheOwnerBackInOnce(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	owner := newPreHijackClient(t, env)
	username := uniqueUsername("recover")
	result := env.signUpWithUsername(t, owner, username)
	other := env.signUpWithUsername(t, newPreHijackClient(t, env), uniqueUsername("other"))

	for name, attempt := range map[string]*httptest.ResponseRecorder{
		"wrong code":           recoverWithCode(newPreHijackClient(t, env), username, strings.Repeat("Z", 25), ownerReplacementWord),
		"another account code": recoverWithCode(newPreHijackClient(t, env), username, other.RecoveryCode, ownerReplacementWord),
		"unknown name":         recoverWithCode(newPreHijackClient(t, env), uniqueUsername("nobody"), result.RecoveryCode, ownerReplacementWord),
		"malformed code":       recoverWithCode(newPreHijackClient(t, env), username, "not-a-code", ownerReplacementWord),
	} {
		if attempt.Code != http.StatusUnauthorized || errorCode(t, attempt) != "invalid_recovery_code" {
			t.Fatalf("%s = %d: %s", name, attempt.Code, attempt.Body.String())
		}
	}
	if signedIn := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/login", map[string]any{"username": username, "password": ownerPassword}); signedIn.Code != http.StatusOK {
		t.Fatalf("refused recoveries changed the password: %d", signedIn.Code)
	}

	rescuer := newPreHijackClient(t, env)
	recovered := recoverWithCode(rescuer, " "+strings.ToUpper(username), strings.ToLower(result.RecoveryCode), ownerReplacementWord)
	if recovered.Code != http.StatusOK || !remembersTheBrowser(recovered) {
		t.Fatalf("recovery = %d, remembered %v: %s", recovered.Code, remembersTheBrowser(recovered), recovered.Body.String())
	}
	var payload struct {
		RecoveryCode         string `json:"recoveryCode"`
		OtherSessionsRevoked bool   `json:"otherSessionsRevoked"`
	}
	decodeBody(t, recovered, &payload)
	if payload.RecoveryCode == "" || payload.RecoveryCode == result.RecoveryCode || !payload.OtherSessionsRevoked {
		t.Fatalf("recovery answer = %+v", payload)
	}
	if me := owner.request(http.MethodGet, "/v1/auth/me", nil); me.Code != http.StatusUnauthorized {
		t.Fatalf("the old session after recovery = %d", me.Code)
	}
	if me := rescuer.request(http.MethodGet, "/v1/auth/me", nil); me.Code != http.StatusOK {
		t.Fatalf("the new session after recovery = %d", me.Code)
	}
	if old := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/login", map[string]any{"username": username, "password": ownerPassword}); old.Code != http.StatusUnauthorized {
		t.Fatalf("the old password after recovery = %d", old.Code)
	}
	if replay := recoverWithCode(newPreHijackClient(t, env), username, result.RecoveryCode, ownerPassword); replay.Code != http.StatusUnauthorized {
		t.Fatalf("the used code again = %d: %s", replay.Code, replay.Body.String())
	}
	if next := recoverWithCode(newPreHijackClient(t, env), username, payload.RecoveryCode, ownerPassword); next.Code != http.StatusOK {
		t.Fatalf("the replacement code = %d: %s", next.Code, next.Body.String())
	}
}

func TestRecoveryCodeGuessesAreLimitedBeforeTheCodeIsCompared(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	username := uniqueUsername("guessed")
	result := env.signUpWithUsername(t, newPreHijackClient(t, env), username)
	guesser := newPreHijackClient(t, env)
	address := env.nextAddress()
	confirm := func(code string) *httptest.ResponseRecorder {
		if err := forgetClientRateLimits(env.db, usernameTestPepper, address); err != nil {
			t.Fatal(err)
		}
		return guesser.requestFrom(address, http.MethodPost, "/v1/auth/recovery-code/confirm", map[string]any{"username": username, "code": code, "newPassword": ownerReplacementWord})
	}
	for attempt := 1; attempt <= identityGuessLimit; attempt++ {
		if guess := confirm(strings.Repeat("Y", 25)); guess.Code != http.StatusUnauthorized {
			t.Fatalf("wrong code %d = %d: %s", attempt, guess.Code, guess.Body.String())
		}
	}
	limited := confirm(result.RecoveryCode)
	if limited.Code != http.StatusTooManyRequests {
		t.Fatalf("the right code after the guess limit = %d: %s", limited.Code, limited.Body.String())
	}
	if other := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/recovery-code/confirm", map[string]any{"username": username, "code": strings.Repeat("Y", 25), "newPassword": ownerReplacementWord}); other.Code != http.StatusUnauthorized {
		t.Fatalf("another client after one client's guess limit = %d: %s", other.Code, other.Body.String())
	}
	if signedIn := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/login", map[string]any{"username": username, "password": ownerPassword}); signedIn.Code != http.StatusOK {
		t.Fatalf("a limited recovery changed the password: %d", signedIn.Code)
	}
}

func TestANewRecoveryCodeNeedsAConfirmationAndEndsTheOldOne(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	client := newPreHijackClient(t, env)
	username := uniqueUsername("replace")
	result := env.signUpWithUsername(t, client, username)

	requireConfirmationRefusal(t, "a new recovery code", client.request(http.MethodPost, "/v1/account/recovery-code", nil))
	client.mustConfirmWithPassword(t)
	replaced := client.request(http.MethodPost, "/v1/account/recovery-code", nil)
	if replaced.Code != http.StatusOK {
		t.Fatalf("new recovery code = %d: %s", replaced.Code, replaced.Body.String())
	}
	var payload struct {
		RecoveryCode string `json:"recoveryCode"`
	}
	decodeBody(t, replaced, &payload)
	if payload.RecoveryCode == "" || payload.RecoveryCode == result.RecoveryCode {
		t.Fatalf("replacement code = %q", payload.RecoveryCode)
	}
	if old := recoverWithCode(newPreHijackClient(t, env), username, result.RecoveryCode, ownerReplacementWord); old.Code != http.StatusUnauthorized {
		t.Fatalf("the replaced code = %d: %s", old.Code, old.Body.String())
	}
	if fresh := recoverWithCode(newPreHijackClient(t, env), username, payload.RecoveryCode, ownerReplacementWord); fresh.Code != http.StatusOK {
		t.Fatalf("the new code = %d: %s", fresh.Code, fresh.Body.String())
	}
}

func TestAnEmailAccountIsRefusedARecoveryCodeBeforeItsConfirmationIsUsed(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	owner, ownerID, _ := env.verifiedOwner(t, "emailcode")
	owner.mustConfirmWithPassword(t)
	refused := owner.request(http.MethodPost, "/v1/account/recovery-code", nil)
	if refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "email_account") {
		t.Fatalf("a recovery code for an email account = %d: %s", refused.Code, refused.Body.String())
	}
	var set bool
	if err := env.db.QueryRowContext(context.Background(), `SELECT recovery_code_hash IS NOT NULL FROM sesame_accounts WHERE id = $1`, ownerID).Scan(&set); err != nil || set {
		t.Fatalf("the refused request stored a recovery code: %v %v", set, err)
	}
	chosen := owner.request(http.MethodPost, "/v1/account/username", map[string]any{"username": uniqueUsername("emailcode")})
	if chosen.Code != http.StatusOK {
		t.Fatalf("choosing a username after the refusal = %d, so the refusal used the confirmation: %s", chosen.Code, chosen.Body.String())
	}
}

func TestChoosingAUsernameNeedsAConfirmationAndAVerifiedEmail(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	owner, ownerID, email := env.verifiedOwner(t, "choice")
	name := uniqueUsername("choice")

	requireConfirmationRefusal(t, "choosing a username", owner.request(http.MethodPost, "/v1/account/username", map[string]any{"username": name}))
	if env.accountsNamed(t, name) != 0 {
		t.Fatal("an unconfirmed choice set the username")
	}
	owner.mustConfirmWithPassword(t)
	chosen := owner.request(http.MethodPost, "/v1/account/username", map[string]any{"username": name})
	if chosen.Code != http.StatusOK || !remembersTheBrowser(chosen) {
		t.Fatalf("choose = %d, remembered %v: %s", chosen.Code, remembersTheBrowser(chosen), chosen.Body.String())
	}
	var result usernameSignUpResult
	decodeBody(t, chosen, &result)
	if result.User.ID != ownerID || result.User.Username != name || result.User.Email != email || !result.User.EmailVerified || !result.User.Ready {
		t.Fatalf("after the choice: %+v", result.User)
	}
	if _, ok := accounts.HashRecoveryCode(result.RecoveryCode); !ok {
		t.Fatalf("the choice gave no recovery code: %q", result.RecoveryCode)
	}
	env.emails.mu.Lock()
	notice, sent := env.emails.bodies["security-username\x00"+strings.ToLower(email)]
	env.emails.mu.Unlock()
	if !sent || strings.Contains(notice, name) {
		t.Fatalf("the username notice to the verified address: sent %v, body %q", sent, notice)
	}
	owner.mustConfirmWithPassword(t)
	again := owner.request(http.MethodPost, "/v1/account/username", map[string]any{"username": uniqueUsername("again")})
	if again.Code != http.StatusConflict || errorCode(t, again) != "username_already_set" {
		t.Fatalf("a second choice = %d: %s", again.Code, again.Body.String())
	}

	unverified := newPreHijackClient(t, env)
	env.registerAccount(t, unverified, env.uniqueEmail("unproven"))
	unprovenName := uniqueUsername("unproven")
	refused := unverified.request(http.MethodPost, "/v1/account/username", map[string]any{"username": unprovenName})
	if refused.Code != http.StatusForbidden || errorCode(t, refused) != "email_verification_required" {
		t.Fatalf("an unverified account choosing a name = %d: %s", refused.Code, refused.Body.String())
	}
	if env.accountsNamed(t, unprovenName) != 0 {
		t.Fatal("an unverified account got a username")
	}
}

func TestTheNameCheckCostsWorkAndHasItsOwnLimit(t *testing.T) {
	env := newUsernameEnv(t, "public", 8, true)
	taken := uniqueUsername("checked")
	client := newPreHijackClient(t, env)
	for name, body := range map[string]map[string]any{
		"no work":              usernameSignUpBody(uniqueUsername("unpaid"), nil),
		"a name check's proof": usernameSignUpBody(uniqueUsername("repurposed"), map[string]any{"work": solvedWork(t, client, "username-check")}),
	} {
		if refused := client.request(http.MethodPost, "/v1/auth/register", body); refused.Code != http.StatusBadRequest || errorCode(t, refused) != "work_required" {
			t.Fatalf("a username sign-up with %s = %d: %s", name, refused.Code, refused.Body.String())
		}
	}
	created := client.request(http.MethodPost, "/v1/auth/register", usernameSignUpBody(taken, map[string]any{"work": solvedWork(t, client, "register")}))
	if created.Code != http.StatusCreated {
		t.Fatalf("sign-up = %d: %s", created.Code, created.Body.String())
	}
	var result usernameSignUpResult
	decodeBody(t, created, &result)
	env.deleteAccountOnCleanup(t, result.User.ID)

	if invalid := client.request(http.MethodPost, "/v1/auth/username/check", map[string]any{"username": "admin"}); invalid.Code != http.StatusBadRequest || errorCode(t, invalid) != "invalid_username" {
		t.Fatalf("a reserved name = %d: %s", invalid.Code, invalid.Body.String())
	}
	if unpaid := client.request(http.MethodPost, "/v1/auth/username/check", map[string]any{"username": taken}); unpaid.Code != http.StatusBadRequest || errorCode(t, unpaid) != "work_required" {
		t.Fatalf("a check without work = %d: %s", unpaid.Code, unpaid.Body.String())
	}
	for name, want := range map[string]string{taken: `{"available":false}`, uniqueUsername("free"): `{"available":true}`} {
		checked := client.request(http.MethodPost, "/v1/auth/username/check", map[string]any{"username": name, "work": solvedWork(t, client, "username-check")})
		if checked.Code != http.StatusOK || strings.TrimSpace(checked.Body.String()) != want {
			t.Fatalf("check %s = %d: %s, want %s", name, checked.Code, checked.Body.String(), want)
		}
	}
	address := env.nextAddress()
	for i := 0; i < 30; i++ {
		client.requestFrom(address, http.MethodPost, "/v1/auth/username/check", map[string]any{"username": taken})
	}
	if limited := client.requestFrom(address, http.MethodPost, "/v1/auth/username/check", map[string]any{"username": taken, "work": solvedWork(t, client, "username-check")}); limited.Code != http.StatusTooManyRequests {
		t.Fatalf("the 31st check from one client = %d: %s", limited.Code, limited.Body.String())
	}
}

func TestASuspendedAccountCannotRecoverWithItsCode(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	username := uniqueUsername("suspended")
	result := env.signUpWithUsername(t, newPreHijackClient(t, env), username)
	var before string
	if err := env.db.QueryRowContext(context.Background(), `
		UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = $1 RETURNING password_hash
	`, result.User.ID).Scan(&before); err != nil {
		t.Fatalf("suspend: %v", err)
	}

	wrong := recoverWithCode(newPreHijackClient(t, env), username, strings.Repeat("Y", 25), ownerReplacementWord)
	if wrong.Code != http.StatusUnauthorized || errorCode(t, wrong) != "invalid_recovery_code" {
		t.Fatalf("a wrong code for a suspended account = %d: %s", wrong.Code, wrong.Body.String())
	}
	refused := recoverWithCode(newPreHijackClient(t, env), username, result.RecoveryCode, ownerReplacementWord)
	if refused.Code != http.StatusLocked || errorCode(t, refused) != "account_suspended" {
		t.Fatalf("recovery of a suspended account = %d: %s", refused.Code, refused.Body.String())
	}
	var after string
	var sessions int
	if err := env.db.QueryRowContext(context.Background(), `
		SELECT password_hash, (SELECT COUNT(*) FROM sesame_sessions WHERE account_id = $1) FROM sesame_accounts WHERE id = $1
	`, result.User.ID).Scan(&after, &sessions); err != nil {
		t.Fatalf("read account: %v", err)
	}
	if after != before || sessions != 1 {
		t.Fatalf("a refused recovery changed the password %v or left %d sessions", after != before, sessions)
	}
}

func strangerAddresses(t *testing.T, env *preHijackEnv) func() string {
	t.Helper()
	network := newLoginNetwork(t, env)
	t.Cleanup(func() {
		if err := forgetClientRateLimits(env.db, usernameTestPepper, network.used...); err != nil {
			t.Error(err)
		}
	})
	return func() string {
		address := network.address(len(network.used)+1, 1)
		network.used = append(network.used, address)
		return address
	}
}

func TestStrangersCanSpendOnlyTheCeilingOfOneNamesRecoveryCode(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	fresh := strangerAddresses(t, env)
	username := uniqueUsername("ceiling")
	result := env.signUpWithUsername(t, newPreHijackClient(t, env), username)
	otherName := uniqueUsername("ceiling-other")
	other := env.signUpWithUsername(t, newPreHijackClient(t, env), otherName)
	confirm := func(name, code string) *httptest.ResponseRecorder {
		return newPreHijackClient(t, env).requestFrom(fresh(), http.MethodPost, "/v1/auth/recovery-code/confirm", map[string]any{"username": name, "code": code, "newPassword": ownerReplacementWord})
	}

	for attempt := 1; attempt <= identityCeilingLimit; attempt++ {
		if guess := confirm(username, strings.Repeat("Y", 25)); guess.Code != http.StatusUnauthorized {
			t.Fatalf("wrong code %d from a fresh address = %d: %s", attempt, guess.Code, guess.Body.String())
		}
	}
	limited := confirm(username, result.RecoveryCode)
	if limited.Code != http.StatusTooManyRequests || limited.Header().Get("Retry-After") == "" {
		t.Fatalf("the right code after the ceiling = %d %v: %s", limited.Code, limited.Header(), limited.Body.String())
	}
	if recovered := confirm(otherName, other.RecoveryCode); recovered.Code != http.StatusOK {
		t.Fatalf("another name after the ceiling = %d: %s", recovered.Code, recovered.Body.String())
	}
}

func TestAKnownBrowserRecoversWithTheCodeAfterStrangersSpendTheCeiling(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	fresh := strangerAddresses(t, env)
	username := uniqueUsername("known-recover")
	ownerClient := newPreHijackClient(t, env)
	created := env.signUpWithUsername(t, ownerClient, username)
	owner := ownerClient.cookies[knownBrowserCookieBase]
	if owner == nil {
		t.Fatal("a username sign-up did not remember the browser")
	}
	confirm := func(code string, browser *http.Cookie) *httptest.ResponseRecorder {
		client := newPreHijackClient(t, env)
		if browser != nil {
			client.cookies[browser.Name] = browser
		}
		return client.requestFrom(fresh(), http.MethodPost, "/v1/auth/recovery-code/confirm", map[string]any{"username": username, "code": code, "newPassword": ownerReplacementWord})
	}

	for attempt := 1; attempt <= identityCeilingLimit; attempt++ {
		if guess := confirm(strings.Repeat("Y", 25), nil); guess.Code != http.StatusUnauthorized {
			t.Fatalf("wrong code %d from a fresh address = %d: %s", attempt, guess.Code, guess.Body.String())
		}
	}
	if refused := confirm(created.RecoveryCode, nil); refused.Code != http.StatusTooManyRequests {
		t.Fatalf("a new browser with the right code after the ceiling = %d: %s", refused.Code, refused.Body.String())
	}
	signIn := func(password string) *httptest.ResponseRecorder {
		client := newPreHijackClient(t, env)
		client.cookies[owner.Name] = owner
		return client.requestFrom(fresh(), http.MethodPost, "/v1/auth/login", map[string]any{"username": username, "password": password})
	}
	for attempt := 1; attempt <= identityGuessLimit; attempt++ {
		if wrong := signIn("fictional-wrong-password"); wrong.Code != http.StatusUnauthorized {
			t.Fatalf("known browser wrong password %d = %d: %s", attempt, wrong.Code, wrong.Body.String())
		}
	}
	if limited := signIn(ownerPassword); limited.Code != http.StatusTooManyRequests {
		t.Fatalf("a known browser past its sign-in budget = %d: %s", limited.Code, limited.Body.String())
	}
	recovered := confirm(created.RecoveryCode, owner)
	if recovered.Code != http.StatusOK || decodeResponseUser(t, recovered).ID != created.User.ID {
		t.Fatalf("the owner's known browser after the ceiling = %d: %s", recovered.Code, recovered.Body.String())
	}
	var renewed *http.Cookie
	for _, cookie := range recovered.Result().Cookies() {
		if cookie.Name == knownBrowserCookieBase {
			renewed = cookie
		}
	}
	if renewed == nil {
		t.Fatal("the recovery did not renew the known-browser cookie")
	}
	for attempt := 1; attempt <= identityGuessLimit; attempt++ {
		if guess := confirm(strings.Repeat("Y", 25), renewed); guess.Code != http.StatusUnauthorized {
			t.Fatalf("known browser wrong code %d = %d: %s", attempt, guess.Code, guess.Body.String())
		}
	}
	if limited := confirm(strings.Repeat("Y", 25), renewed); limited.Code != http.StatusTooManyRequests {
		t.Fatalf("a known browser past its own guess budget = %d: %s", limited.Code, limited.Body.String())
	}
}

func TestAKnownBrowserSignsInByUsernameAfterStrangersSpendTheCeiling(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	fresh := strangerAddresses(t, env)
	username := uniqueUsername("known")
	ownerClient := newPreHijackClient(t, env)
	created := env.signUpWithUsername(t, ownerClient, username)
	owner := ownerClient.cookies[knownBrowserCookieBase]
	if owner == nil {
		t.Fatal("a username sign-up did not remember the browser")
	}
	login := func(password string, browser *http.Cookie) *httptest.ResponseRecorder {
		client := newPreHijackClient(t, env)
		if browser != nil {
			client.cookies[browser.Name] = browser
		}
		return client.requestFrom(fresh(), http.MethodPost, "/v1/auth/login", map[string]any{"username": username, "password": password})
	}

	for attempt := 1; attempt <= identityCeilingLimit; attempt++ {
		if response := login("fictional-wrong-password", nil); response.Code != http.StatusUnauthorized {
			t.Fatalf("wrong password %d from a fresh address = %d: %s", attempt, response.Code, response.Body.String())
		}
	}
	if refused := login(ownerPassword, nil); refused.Code != http.StatusTooManyRequests {
		t.Fatalf("a new browser with the right password after the ceiling = %d: %s", refused.Code, refused.Body.String())
	}
	signedIn := login(ownerPassword, owner)
	if signedIn.Code != http.StatusOK || decodeResponseUser(t, signedIn).ID != created.User.ID {
		t.Fatalf("the owner's known browser after the ceiling = %d: %s", signedIn.Code, signedIn.Body.String())
	}
}
