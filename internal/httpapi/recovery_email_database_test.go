package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"usesesame.app/backend/internal/accounts"
)

var contactCodePattern = regexp.MustCompile(`\b[0-9]{6}\b`)

func (e *preHijackEmails) contactCode(t *testing.T, address string) string {
	t.Helper()
	e.mu.Lock()
	body, sent := e.bodies["contact-code\x00"+strings.ToLower(address)]
	e.mu.Unlock()
	if !sent {
		t.Fatalf("no confirmation code was mailed to %s", address)
	}
	code := contactCodePattern.FindString(body)
	if code == "" {
		t.Fatalf("the code mail for %s has no code: %q", address, body)
	}
	return code
}

func (e *preHijackEmails) sent(kind, address string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, sent := e.bodies[kind+"\x00"+strings.ToLower(address)]
	return sent
}

func (e *preHijackEmails) body(kind, address string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.bodies[kind+"\x00"+strings.ToLower(address)]
}

func (e *preHijackEmails) forget() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.links = map[string]string{}
	e.bodies = map[string]string{}
}

func (c *preHijackClient) startRecoveryEmail(address string) *httptest.ResponseRecorder {
	return c.request(http.MethodPost, "/v1/account/recovery-email", map[string]any{"email": address})
}

func (c *preHijackClient) confirmRecoveryEmail(code string) *httptest.ResponseRecorder {
	return c.request(http.MethodPost, "/v1/account/recovery-email/confirm", map[string]any{"code": code})
}

func (e *preHijackEnv) recoveryEmailOf(t *testing.T, accountID string) (string, bool) {
	t.Helper()
	var email string
	var verified bool
	if err := e.db.QueryRowContext(context.Background(), `SELECT COALESCE(email, ''), email_verified_at IS NOT NULL FROM sesame_accounts WHERE id = $1`, accountID).Scan(&email, &verified); err != nil {
		t.Fatalf("read recovery email: %v", err)
	}
	return email, verified
}

func (e *preHijackEnv) pendingContactCodes(t *testing.T, accountID string) int {
	t.Helper()
	return e.countRows(t, `SELECT COUNT(*) FROM sesame_contact_codes WHERE account_id = $1`, accountID)
}

func (c *preHijackClient) noticeKinds(t *testing.T) []string {
	t.Helper()
	listed := c.request(http.MethodGet, "/v1/account/notices", nil)
	if listed.Code != http.StatusOK {
		t.Fatalf("notices = %d: %s", listed.Code, listed.Body.String())
	}
	var payload struct {
		Notices []accounts.Notice `json:"notices"`
	}
	decodeBody(t, listed, &payload)
	kinds := make([]string, 0, len(payload.Notices))
	for _, notice := range payload.Notices {
		kinds = append(kinds, notice.Kind)
	}
	return kinds
}

func wrongCode(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func (e *preHijackEnv) setRecoveryEmail(t *testing.T, client *preHijackClient, address string) {
	t.Helper()
	client.mustConfirmWithPassword(t)
	if started := client.startRecoveryEmail(address); started.Code != http.StatusAccepted {
		t.Fatalf("start recovery email = %d: %s", started.Code, started.Body.String())
	}
	if confirmed := client.confirmRecoveryEmail(e.emails.contactCode(t, address)); confirmed.Code != http.StatusOK {
		t.Fatalf("confirm recovery email = %d: %s", confirmed.Code, confirmed.Body.String())
	}
}

func TestARecoveryEmailNeedsAConfirmationAndItsCode(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	client := newPreHijackClient(t, env)
	result := env.signUpWithUsername(t, client, uniqueUsername("contact"))
	first := env.uniqueEmail("contact-first")

	requireConfirmationRefusal(t, "setting a recovery email", client.startRecoveryEmail(first))
	if env.emails.sent("contact-code", first) {
		t.Fatal("a code was mailed without a confirmation")
	}
	client.mustConfirmWithPassword(t)
	if started := client.startRecoveryEmail(first); started.Code != http.StatusAccepted {
		t.Fatalf("start = %d: %s", started.Code, started.Body.String())
	}
	code := env.emails.contactCode(t, first)
	for _, bad := range []string{wrongCode(code), "12345", "abcdef"} {
		if refused := client.confirmRecoveryEmail(bad); refused.Code != http.StatusBadRequest || errorCode(t, refused) != "invalid_code" {
			t.Fatalf("code %q = %d: %s", bad, refused.Code, refused.Body.String())
		}
	}
	if email, _ := env.recoveryEmailOf(t, result.User.ID); email != "" {
		t.Fatalf("a refused code set the email to %q", email)
	}
	confirmed := client.confirmRecoveryEmail(code)
	if confirmed.Code != http.StatusOK {
		t.Fatalf("confirm = %d: %s", confirmed.Code, confirmed.Body.String())
	}
	if user := decodeResponseUser(t, confirmed); user.Email != first || !user.EmailVerified {
		t.Fatalf("confirmed user = %+v", user)
	}
	if again := client.confirmRecoveryEmail(code); again.Code != http.StatusBadRequest {
		t.Fatalf("a used code = %d: %s", again.Code, again.Body.String())
	}
	if pending := env.pendingContactCodes(t, result.User.ID); pending != 0 {
		t.Fatalf("%d codes are still pending", pending)
	}
	if !env.emails.sent("security-recovery-email", first) {
		t.Fatal("the new recovery address did not hear about the change")
	}

	env.emails.forget()
	second := env.uniqueEmail("contact-second")
	env.setRecoveryEmail(t, client, second)
	if !env.emails.sent("security-recovery-email", first) || !env.emails.sent("security-recovery-email", second) {
		t.Fatal("the old and new addresses were not both told about the change")
	}

	env.emails.forget()
	requireConfirmationRefusal(t, "removing the recovery email", client.request(http.MethodDelete, "/v1/account/recovery-email", nil))
	client.mustConfirmWithPassword(t)
	if removed := client.request(http.MethodDelete, "/v1/account/recovery-email", nil); removed.Code != http.StatusOK {
		t.Fatalf("remove = %d: %s", removed.Code, removed.Body.String())
	}
	if email, verified := env.recoveryEmailOf(t, result.User.ID); email != "" || verified {
		t.Fatalf("after removal the account has %q verified %v", email, verified)
	}
	if !strings.Contains(env.emails.body("security-recovery-email", second), "removed") {
		t.Fatal("the removed address was not told")
	}
	client.mustConfirmWithPassword(t)
	if none := client.request(http.MethodDelete, "/v1/account/recovery-email", nil); none.Code != http.StatusNotFound {
		t.Fatalf("removing a missing recovery email = %d: %s", none.Code, none.Body.String())
	}
	if kinds := client.noticeKinds(t); len(kinds) != 3 || kinds[0] != "security-recovery-email" {
		t.Fatalf("notices after two changes and a removal = %v", kinds)
	}
}

func TestAContactCodeEndsAfterFiveWrongTriesOrWhenItExpires(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	client := newPreHijackClient(t, env)
	result := env.signUpWithUsername(t, client, uniqueUsername("tries"))
	address := env.uniqueEmail("tries")
	client.mustConfirmWithPassword(t)
	if started := client.startRecoveryEmail(address); started.Code != http.StatusAccepted {
		t.Fatalf("start = %d: %s", started.Code, started.Body.String())
	}
	code := env.emails.contactCode(t, address)
	for try := 1; try <= 5; try++ {
		if refused := client.confirmRecoveryEmail(wrongCode(code)); refused.Code != http.StatusBadRequest {
			t.Fatalf("wrong try %d = %d: %s", try, refused.Code, refused.Body.String())
		}
	}
	if pending := env.pendingContactCodes(t, result.User.ID); pending != 0 {
		t.Fatalf("%d codes survive five wrong tries", pending)
	}
	if late := client.confirmRecoveryEmail(code); late.Code != http.StatusBadRequest {
		t.Fatalf("the right code after five wrong tries = %d: %s", late.Code, late.Body.String())
	}

	client.mustConfirmWithPassword(t)
	if started := client.startRecoveryEmail(address); started.Code != http.StatusAccepted {
		t.Fatalf("second start = %d: %s", started.Code, started.Body.String())
	}
	code = env.emails.contactCode(t, address)
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_contact_codes SET expires_at = NOW() - INTERVAL '1 second' WHERE account_id = $1`, result.User.ID); err != nil {
		t.Fatal(err)
	}
	if expired := client.confirmRecoveryEmail(code); expired.Code != http.StatusBadRequest {
		t.Fatalf("an expired code = %d: %s", expired.Code, expired.Body.String())
	}
	if email, _ := env.recoveryEmailOf(t, result.User.ID); email != "" {
		t.Fatalf("a refused code set %q", email)
	}
}

func TestAContactCodeWorksOnlyForItsAccountAndSecurityState(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	owner := newPreHijackClient(t, env)
	ownerName := uniqueUsername("state")
	ownerResult := env.signUpWithUsername(t, owner, ownerName)
	other := newPreHijackClient(t, env)
	otherResult := env.signUpWithUsername(t, other, uniqueUsername("other"))

	ownerAddress := env.uniqueEmail("state-owner")
	owner.mustConfirmWithPassword(t)
	if started := owner.startRecoveryEmail(ownerAddress); started.Code != http.StatusAccepted {
		t.Fatalf("owner start = %d: %s", started.Code, started.Body.String())
	}
	otherAddress := env.uniqueEmail("state-other")
	other.mustConfirmWithPassword(t)
	if started := other.startRecoveryEmail(otherAddress); started.Code != http.StatusAccepted {
		t.Fatalf("other start = %d: %s", started.Code, started.Body.String())
	}
	crossedCode := env.emails.contactCode(t, otherAddress)
	if crossedCode == env.emails.contactCode(t, ownerAddress) {
		crossedCode = crossedCode[:len(crossedCode)-1] + string(rune('0'+(crossedCode[len(crossedCode)-1]-'0'+1)%10))
	}
	if crossed := owner.confirmRecoveryEmail(crossedCode); crossed.Code != http.StatusBadRequest {
		t.Fatalf("another account's code = %d: %s", crossed.Code, crossed.Body.String())
	}
	if email, _ := env.recoveryEmailOf(t, otherResult.User.ID); email != "" {
		t.Fatalf("the other account got %q", email)
	}

	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET security_generation = security_generation + 1 WHERE id = $1`, ownerResult.User.ID); err != nil {
		t.Fatal(err)
	}
	again := newPreHijackClient(t, env)
	if signedIn := again.request(http.MethodPost, "/v1/auth/login", map[string]any{"username": ownerName, "password": ownerPassword}); signedIn.Code != http.StatusOK {
		t.Fatalf("sign in again = %d: %s", signedIn.Code, signedIn.Body.String())
	}
	if stale := again.confirmRecoveryEmail(env.emails.contactCode(t, ownerAddress)); stale.Code != http.StatusBadRequest {
		t.Fatalf("a code from before a security change = %d: %s", stale.Code, stale.Body.String())
	}
	if email, _ := env.recoveryEmailOf(t, ownerResult.User.ID); email != "" {
		t.Fatalf("a stale code set %q", email)
	}
}

func TestARecoveryEmailInUseElsewhereIsRefusedAtConfirm(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	emailOwner := newPreHijackClient(t, env)
	signInAddress := env.uniqueEmail("taken-signin")
	emailAccountID, _ := env.registerAccount(t, emailOwner, signInAddress)
	env.deleteAccountOnCleanup(t, emailAccountID)

	verifiedOwner := newPreHijackClient(t, env)
	env.signUpWithUsername(t, verifiedOwner, uniqueUsername("taken-first"))
	recoveryAddress := env.uniqueEmail("taken-recovery")
	env.setRecoveryEmail(t, verifiedOwner, recoveryAddress)

	client := newPreHijackClient(t, env)
	result := env.signUpWithUsername(t, client, uniqueUsername("taken"))
	for _, address := range []string{signInAddress, strings.ToUpper(recoveryAddress)} {
		client.mustConfirmWithPassword(t)
		if started := client.startRecoveryEmail(address); started.Code != http.StatusAccepted {
			t.Fatalf("start %s = %d: %s", address, started.Code, started.Body.String())
		}
		refused := client.confirmRecoveryEmail(env.emails.contactCode(t, strings.ToLower(address)))
		if refused.Code != http.StatusConflict || errorCode(t, refused) != "email_unavailable" {
			t.Fatalf("confirm %s = %d: %s", address, refused.Code, refused.Body.String())
		}
		if email, verified := env.recoveryEmailOf(t, result.User.ID); email != "" || verified {
			t.Fatalf("a refused address left %q verified %v", email, verified)
		}
	}
}

func TestEmailAccountsKeepTheEmailChangeAndUsernameAccountsTheRecoveryEmail(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	emailClient, _, _ := env.verifiedOwner(t, "contact-email")
	emailClient.mustConfirmWithPassword(t)
	for name, response := range map[string]*httptest.ResponseRecorder{
		"start":   emailClient.startRecoveryEmail(env.uniqueEmail("contact-email-new")),
		"confirm": emailClient.confirmRecoveryEmail("123456"),
		"remove":  emailClient.request(http.MethodDelete, "/v1/account/recovery-email", nil),
	} {
		if response.Code != http.StatusConflict || errorCode(t, response) != "email_account" {
			t.Fatalf("%s on an email account = %d: %s", name, response.Code, response.Body.String())
		}
	}

	client := newPreHijackClient(t, env)
	env.signUpWithUsername(t, client, uniqueUsername("contact-change"))
	client.mustConfirmWithPassword(t)
	if changed := client.changeEmail(env.uniqueEmail("contact-change")); changed.Code != http.StatusConflict || errorCode(t, changed) != "username_account" {
		t.Fatalf("email change on a username account = %d: %s", changed.Code, changed.Body.String())
	}
}

func TestSignUpCanStartARecoveryEmail(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	refusedName := uniqueUsername("signup-bad-email")
	refused := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/register", usernameSignUpBody(refusedName, map[string]any{"recoveryEmail": "not an address"}))
	if refused.Code != http.StatusBadRequest || errorCode(t, refused) != "invalid_email" || env.accountsNamed(t, refusedName) != 0 {
		t.Fatalf("sign-up with a bad recovery email = %d: %s", refused.Code, refused.Body.String())
	}

	client := newPreHijackClient(t, env)
	username := uniqueUsername("signup-email")
	address := env.uniqueEmail("signup-email")
	created := client.request(http.MethodPost, "/v1/auth/register", usernameSignUpBody(username, map[string]any{"recoveryEmail": address}))
	if created.Code != http.StatusCreated || !strings.Contains(created.Body.String(), `"recoveryEmailSent":true`) {
		t.Fatalf("sign-up with a recovery email = %d: %s", created.Code, created.Body.String())
	}
	user := decodeResponseUser(t, created)
	env.deleteAccountOnCleanup(t, user.ID)
	if email, _ := env.recoveryEmailOf(t, user.ID); email != "" {
		t.Fatalf("sign-up set %q before the code was entered", email)
	}
	if confirmed := client.confirmRecoveryEmail(env.emails.contactCode(t, address)); confirmed.Code != http.StatusOK {
		t.Fatalf("confirm after sign-up = %d: %s", confirmed.Code, confirmed.Body.String())
	}
	if email, verified := env.recoveryEmailOf(t, user.ID); email != address || !verified {
		t.Fatalf("after confirm the account has %q verified %v", email, verified)
	}
}

func requestRecoveryByName(client *preHijackClient, address, username string) *httptest.ResponseRecorder {
	if address == "" {
		return client.request(http.MethodPost, "/v1/auth/password/recovery/request", map[string]any{"username": username})
	}
	return client.requestFrom(address, http.MethodPost, "/v1/auth/password/recovery/request", map[string]any{"username": username})
}

func TestPasswordRecoveryByNameQueuesMailOnlyForAVerifiedAddress(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	stranger := newPreHijackClient(t, env)

	noEmail := uniqueUsername("byname-none")
	env.signUpWithUsername(t, newPreHijackClient(t, env), noEmail)
	unverified := uniqueUsername("byname-unverified")
	unverifiedResult := env.signUpWithUsername(t, newPreHijackClient(t, env), unverified)
	unverifiedAddress := env.uniqueEmail("byname-unverified")
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET email = $2 WHERE id = $1`, unverifiedResult.User.ID, unverifiedAddress); err != nil {
		t.Fatal(err)
	}
	suspended := uniqueUsername("byname-suspended")
	suspendedClient := newPreHijackClient(t, env)
	suspendedResult := env.signUpWithUsername(t, suspendedClient, suspended)
	suspendedAddress := env.uniqueEmail("byname-suspended")
	env.setRecoveryEmail(t, suspendedClient, suspendedAddress)
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = $1`, suspendedResult.User.ID); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{uniqueUsername("byname-unknown"), noEmail, unverified, suspended} {
		if answered := requestRecoveryByName(stranger, env.nextAddress(), name); answered.Code != http.StatusAccepted || answered.Body.Len() != 0 {
			t.Fatalf("recovery for %s = %d: %s", name, answered.Code, answered.Body.String())
		}
	}
	if env.emails.sent("recover-password", unverifiedAddress) {
		t.Fatalf("a recovery link went to %s", unverifiedAddress)
	}
	if !env.emails.sent("recover-password", suspendedAddress) {
		t.Fatal("a suspended account was handled unlike an active one")
	}

	owner := newPreHijackClient(t, env)
	ownerName := uniqueUsername("byname-owner")
	ownerResult := env.signUpWithUsername(t, owner, ownerName)
	ownerAddress := env.uniqueEmail("byname-owner")
	env.setRecoveryEmail(t, owner, ownerAddress)
	if answered := requestRecoveryByName(stranger, env.nextAddress(), strings.ToUpper(ownerName)); answered.Code != http.StatusAccepted || answered.Body.Len() != 0 {
		t.Fatalf("recovery for the owner = %d: %s", answered.Code, answered.Body.String())
	}
	token := env.emails.token(t, "recover-password", ownerAddress)
	reset := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/password/recovery/confirm", map[string]any{"token": token, "newPassword": ownerReplacementWord})
	if reset.Code != http.StatusOK {
		t.Fatalf("reset with the link = %d: %s", reset.Code, reset.Body.String())
	}
	if decodeResponseUser(t, reset).ID != ownerResult.User.ID {
		t.Fatal("the link reset another account")
	}
}

func TestChangingTheRecoveryEmailEndsPendingRecoveryLinks(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	owner := newPreHijackClient(t, env)
	ownerName := uniqueUsername("pending")
	env.signUpWithUsername(t, owner, ownerName)
	first := env.uniqueEmail("pending-first")
	env.setRecoveryEmail(t, owner, first)

	if answered := requestRecoveryByName(newPreHijackClient(t, env), env.nextAddress(), ownerName); answered.Code != http.StatusAccepted {
		t.Fatalf("recovery = %d", answered.Code)
	}
	beforeChange := env.emails.token(t, "recover-password", first)
	env.setRecoveryEmail(t, owner, env.uniqueEmail("pending-second"))
	if reset := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/password/recovery/confirm", map[string]any{"token": beforeChange, "newPassword": ownerReplacementWord}); reset.Code == http.StatusOK {
		t.Fatal("a link sent to the old recovery email still works")
	}

	if answered := requestRecoveryByName(newPreHijackClient(t, env), env.nextAddress(), ownerName); answered.Code != http.StatusAccepted {
		t.Fatalf("second recovery = %d", answered.Code)
	}
	beforeRemoval := env.emails.token(t, "recover-password", env.recoveryAddressOf(t, ownerName))
	owner.mustConfirmWithPassword(t)
	if removed := owner.request(http.MethodDelete, "/v1/account/recovery-email", nil); removed.Code != http.StatusOK {
		t.Fatalf("remove = %d: %s", removed.Code, removed.Body.String())
	}
	if reset := newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/password/recovery/confirm", map[string]any{"token": beforeRemoval, "newPassword": ownerReplacementWord}); reset.Code == http.StatusOK {
		t.Fatal("a link sent before the recovery email was removed still works")
	}
}

func (e *preHijackEnv) recoveryAddressOf(t *testing.T, username string) string {
	t.Helper()
	var email string
	if err := e.db.QueryRowContext(context.Background(), `SELECT email FROM sesame_accounts WHERE username = $1`, username).Scan(&email); err != nil {
		t.Fatalf("read recovery address: %v", err)
	}
	return email
}

func TestRecoveryEmailCodesAreLimitedPerAddressAndPerAccount(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	sharedAddress := env.uniqueEmail("budget-shared")
	first := newPreHijackClient(t, env)
	env.signUpWithUsername(t, first, uniqueUsername("budget-first"))
	start := func(client *preHijackClient, address string) *httptest.ResponseRecorder {
		t.Helper()
		client.mustConfirmWithPassword(t)
		return client.startRecoveryEmail(address)
	}
	for sent := 0; sent < identityMailLimit; sent++ {
		if started := start(first, sharedAddress); started.Code != http.StatusAccepted {
			t.Fatalf("code %d = %d: %s", sent, started.Code, started.Body.String())
		}
	}
	second := newPreHijackClient(t, env)
	env.signUpWithUsername(t, second, uniqueUsername("budget-second"))
	env.emails.forget()
	if limited := start(second, sharedAddress); limited.Code != http.StatusTooManyRequests || env.emails.sent("contact-code", sharedAddress) {
		t.Fatalf("another account past the address budget = %d: %s", limited.Code, limited.Body.String())
	}
	otherAddress := env.uniqueEmail("budget-other")
	if limited := start(first, otherAddress); limited.Code != http.StatusTooManyRequests {
		t.Fatalf("the account past its budget = %d: %s", limited.Code, limited.Body.String())
	}
	if allowed := start(second, env.uniqueEmail("budget-own")); allowed.Code != http.StatusAccepted {
		t.Fatalf("a fresh account and address = %d: %s", allowed.Code, allowed.Body.String())
	}
	third := newPreHijackClient(t, env)
	env.signUpWithUsername(t, third, uniqueUsername("budget-third"))
	for sent := 0; sent < identityMailLimit; sent++ {
		if allowed := start(third, otherAddress); allowed.Code != http.StatusAccepted {
			t.Fatalf("code %d to an address a limited account tried = %d: %s", sent, allowed.Code, allowed.Body.String())
		}
	}
}

func TestAKnownBrowserGetsARecoveryLinkAfterStrangersSpendTheNamesBudget(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	owner := newPreHijackClient(t, env)
	ownerName := uniqueUsername("byname-budget")
	env.signUpWithUsername(t, owner, ownerName)
	address := env.uniqueEmail("byname-budget")
	env.setRecoveryEmail(t, owner, address)
	fresh := strangerAddresses(t, env)

	stranger := newPreHijackClient(t, env)
	for spent := 0; spent < identityMailLimit; spent++ {
		if answered := requestRecoveryByName(stranger, fresh(), ownerName); answered.Code != http.StatusAccepted {
			t.Fatalf("stranger request %d = %d", spent, answered.Code)
		}
	}
	env.emails.forget()
	if answered := requestRecoveryByName(stranger, fresh(), ownerName); answered.Code != http.StatusAccepted || env.emails.sent("recover-password", address) {
		t.Fatalf("a stranger past the budget = %d, mailed %v", answered.Code, env.emails.sent("recover-password", address))
	}
	if answered := requestRecoveryByName(owner, "", ownerName); answered.Code != http.StatusAccepted || !env.emails.sent("recover-password", address) {
		t.Fatalf("the known browser = %d, mailed %v", answered.Code, env.emails.sent("recover-password", address))
	}
}

func (e *preHijackEnv) recordNotice(t *testing.T, accountID, kind, subject, age string) {
	t.Helper()
	if _, err := e.db.ExecContext(context.Background(), `
		INSERT INTO sesame_account_notices (account_id, kind, subject, body, created_at) VALUES ($1, $2, $3, 'Fictional statement body.', NOW() - $4::interval)
	`, accountID, kind, subject, age); err != nil {
		t.Fatalf("record notice: %v", err)
	}
}

func (e *preHijackEnv) recordSuspensionStatement(t *testing.T, accountID, subject, age string) {
	t.Helper()
	if _, err := e.db.ExecContext(context.Background(), `
		INSERT INTO sesame_account_notices (account_id, kind, subject, body, suspension_reason, created_at)
		VALUES ($1, 'statement-of-reasons', $2, 'Fictional statement body.', 'abuse', NOW() - $3::interval)
	`, accountID, subject, age); err != nil {
		t.Fatalf("record suspension statement: %v", err)
	}
}

func suspendedStatementSubject(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var payload struct {
		Statement *accounts.Notice `json:"statement"`
	}
	decodeBody(t, response, &payload)
	if payload.Statement == nil {
		return ""
	}
	return payload.Statement.Subject
}

func TestASuspendedAccountSeesItsStatementOnlyAfterTheRightPassword(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	username := uniqueUsername("statement")
	result := env.signUpWithUsername(t, newPreHijackClient(t, env), username)
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET suspended_at = NOW() - INTERVAL '1 minute', suspended_reason = 'abuse' WHERE id = $1`, result.User.ID); err != nil {
		t.Fatal(err)
	}
	env.recordSuspensionStatement(t, result.User.ID, "Fictional earlier statement", "1 hour")
	env.recordNotice(t, result.User.ID, "security-sign-in", "Fictional sign-in notice", "0 seconds")
	signIn := func(password string) *httptest.ResponseRecorder {
		return newPreHijackClient(t, env).request(http.MethodPost, "/v1/auth/login", map[string]any{"username": username, "password": password})
	}

	if wrong := signIn("fictional-wrong-password"); wrong.Code != http.StatusUnauthorized || strings.Contains(wrong.Body.String(), "statement") {
		t.Fatalf("a wrong password for a suspended account = %d: %s", wrong.Code, wrong.Body.String())
	}
	if old := signIn(ownerPassword); old.Code != http.StatusLocked || suspendedStatementSubject(t, old) != "" {
		t.Fatalf("a statement from before the suspension was shown: %d %s", old.Code, old.Body.String())
	}
	env.recordSuspensionStatement(t, result.User.ID, "Fictional current statement", "0 seconds")
	if locked := signIn(ownerPassword); locked.Code != http.StatusLocked || suspendedStatementSubject(t, locked) != "Fictional current statement" {
		t.Fatalf("the right password for a suspended account = %d: %s", locked.Code, locked.Body.String())
	}
	if byCode := recoverWithCode(newPreHijackClient(t, env), username, result.RecoveryCode, ownerReplacementWord); byCode.Code != http.StatusLocked || suspendedStatementSubject(t, byCode) != "Fictional current statement" {
		t.Fatalf("the right recovery code for a suspended account = %d: %s", byCode.Code, byCode.Body.String())
	}
	if wrongCode := recoverWithCode(newPreHijackClient(t, env), username, strings.Repeat("Y", 25), ownerReplacementWord); wrongCode.Code != http.StatusUnauthorized || strings.Contains(wrongCode.Body.String(), "statement") {
		t.Fatalf("a wrong code for a suspended account = %d: %s", wrongCode.Code, wrongCode.Body.String())
	}
}

func TestNoticesAreListedOnlyToTheirAccount(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	owner := newPreHijackClient(t, env)
	ownerResult := env.signUpWithUsername(t, owner, uniqueUsername("notices"))
	other := newPreHijackClient(t, env)
	env.signUpWithUsername(t, other, uniqueUsername("notices-other"))
	env.recordNotice(t, ownerResult.User.ID, "security-sign-in", "Fictional owner notice", "0 seconds")

	if kinds := owner.noticeKinds(t); len(kinds) != 1 {
		t.Fatalf("owner notices = %v", kinds)
	}
	if kinds := other.noticeKinds(t); len(kinds) != 0 {
		t.Fatalf("another account sees %v", kinds)
	}
	if anonymous := newPreHijackClient(t, env).request(http.MethodGet, "/v1/account/notices", nil); anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("notices without a session = %d: %s", anonymous.Code, anonymous.Body.String())
	}
}
