package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type loginNetwork struct {
	env    *preHijackEnv
	prefix string
	used   []string
}

func newLoginNetwork(t *testing.T, env *preHijackEnv) *loginNetwork {
	t.Helper()
	seed := time.Now().UnixNano()
	network := &loginNetwork{env: env, prefix: fmt.Sprintf("2001:db8:%x:", uint16(seed>>8))}
	t.Cleanup(network.forgetClientLimits)
	return network
}

func (n *loginNetwork) address(subnet int, host int) string {
	return fmt.Sprintf("[%s%x::%x]:40000", n.prefix, subnet, host)
}

func (n *loginNetwork) forgetClientLimits() {
	_ = forgetClientRateLimits(n.env.db, "", n.used...)
}

func (n *loginNetwork) login(t *testing.T, remoteAddr, email, password string) *httptest.ResponseRecorder {
	t.Helper()
	return n.post(t, "/v1/auth/login", remoteAddr, map[string]any{"email": email, "password": password}, nil)
}

func (n *loginNetwork) loginFromBrowser(t *testing.T, remoteAddr, email, password string, browser *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	return n.post(t, "/v1/auth/login", remoteAddr, map[string]any{"email": email, "password": password}, browser)
}

func (n *loginNetwork) post(t *testing.T, path, remoteAddr string, body map[string]any, browser *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	n.used = append(n.used, remoteAddr)
	_ = forgetClientRateLimits(n.env.db, "", remoteAddr)
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(encoded))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", preHijackOrigin)
	request.Header.Set("X-Sesame-CSRF", "login-budget-csrf")
	request.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "login-budget-csrf"})
	if browser != nil {
		request.AddCookie(&http.Cookie{Name: browser.Name, Value: browser.Value})
	}
	request.RemoteAddr = remoteAddr
	response := httptest.NewRecorder()
	n.env.handler.ServeHTTP(response, request)
	return response
}

func TestWrongPasswordsFromOneAddressDoNotLockOutAnother(t *testing.T) {
	env := newPreHijackEnv(t)
	network := newLoginNetwork(t, env)
	email := env.uniqueEmail("login-budget")
	env.registerAccount(t, newPreHijackClient(t, env), email)
	stranger := network.address(1, 1)
	strangerNeighbour := network.address(1, 2)
	owner := network.address(2, 1)

	for attempt := 1; attempt <= identityGuessLimit; attempt++ {
		if response := network.login(t, stranger, email, "fictional-wrong-password"); response.Code != http.StatusUnauthorized {
			t.Fatalf("wrong password %d status = %d: %s", attempt, response.Code, response.Body.String())
		}
	}
	if response := network.login(t, stranger, email, "fictional-wrong-password"); response.Code != http.StatusTooManyRequests {
		t.Fatalf("wrong password %d status = %d, want 429", identityGuessLimit+1, response.Code)
	}

	signedIn := network.login(t, owner, email, "fictional-attacker-password")
	if signedIn.Code != http.StatusOK {
		t.Fatalf("the owner's sign-in from another address status = %d: %s", signedIn.Code, signedIn.Body.String())
	}
	if user := decodeResponseUser(t, signedIn); user.Email != email {
		t.Fatalf("signed in as %q, want %q", user.Email, email)
	}

	if response := network.login(t, stranger, email, "fictional-attacker-password"); response.Code != http.StatusTooManyRequests {
		t.Fatalf("the refused address with the right password status = %d, want 429", response.Code)
	}
	if response := network.login(t, strangerNeighbour, email, "fictional-attacker-password"); response.Code != http.StatusTooManyRequests {
		t.Fatalf("another address in the refused /64 status = %d, want 429", response.Code)
	}
}

func knownBrowserEnv(t *testing.T) *preHijackEnv {
	t.Helper()
	base := newPreHijackEnv(t)
	env := *base
	env.handler = New(Config{
		Accounts: env.store, AllowedOrigin: preHijackOrigin, WebBaseURL: preHijackOrigin,
		RegistrationMode: "public", RegisterWorkBits: WorkProofOff, EmailSender: env.emails,
		SessionDuration: time.Hour, RecentAuthDuration: 10 * time.Minute, AdminIPPepper: knownBrowserTestPepper,
	})
	return &env
}

func (n *loginNetwork) spendLoginCeilingExceptOne(t *testing.T, email, pepper string, spent int) {
	t.Helper()
	key := identityBudgetKey("login", email, pepper)
	for attempt := spent + 1; attempt < identityCeilingLimit; attempt++ {
		allowed, _, err := n.env.store.ConsumeRateLimit(context.Background(), key, identityCeilingLimit, identityCeilingWindow)
		if err != nil || !allowed {
			t.Fatalf("spending sign-in attempt %d: allowed = %v, error = %v", attempt, allowed, err)
		}
	}
}

func registeredBrowser(t *testing.T, env *preHijackEnv, email string) *http.Cookie {
	t.Helper()
	client := newPreHijackClient(t, env)
	env.registerAccount(t, client, email)
	browser := client.cookies[knownBrowserCookieBase]
	if browser == nil {
		t.Fatal("signing in did not remember the browser")
	}
	return browser
}

func TestAKnownBrowserSignsInAfterStrangersSpendTheEmailCeiling(t *testing.T) {
	env := knownBrowserEnv(t)
	network := newLoginNetwork(t, env)
	email := env.uniqueEmail("login-ceiling")
	owner := registeredBrowser(t, env, email)
	other := env.uniqueEmail("login-ceiling-other")
	otherBrowser := registeredBrowser(t, env, other)
	spentByRegistration := 1

	next := 0
	fresh := func() string {
		next++
		return network.address(next, 1)
	}
	network.spendLoginCeilingExceptOne(t, email, knownBrowserTestPepper, spentByRegistration)
	if response := network.login(t, fresh(), email, "fictional-wrong-password"); response.Code != http.StatusUnauthorized {
		t.Fatalf("the last wrong password within the ceiling = %d: %s", response.Code, response.Body.String())
	}
	refused := network.login(t, fresh(), email, "fictional-attacker-password")
	if refused.Code != http.StatusTooManyRequests || refused.Header().Get("Retry-After") == "" {
		t.Fatalf("a new browser with the right password after the ceiling = %d %v: %s", refused.Code, refused.Header(), refused.Body.String())
	}
	if response := network.loginFromBrowser(t, fresh(), email, "fictional-attacker-password", otherBrowser); response.Code != http.StatusTooManyRequests {
		t.Fatalf("a browser known for another email skipped the ceiling: %d %s", response.Code, response.Body.String())
	}

	signedIn := network.loginFromBrowser(t, fresh(), email, "fictional-attacker-password", owner)
	if signedIn.Code != http.StatusOK {
		t.Fatalf("the owner's known browser after the ceiling = %d: %s", signedIn.Code, signedIn.Body.String())
	}
	if user := decodeResponseUser(t, signedIn); user.Email != email {
		t.Fatalf("signed in as %q, want %q", user.Email, email)
	}

	for attempt := 1; attempt <= identityGuessLimit-1; attempt++ {
		if response := network.loginFromBrowser(t, fresh(), email, "fictional-wrong-password", owner); response.Code != http.StatusUnauthorized {
			t.Fatalf("known browser wrong password %d = %d: %s", attempt, response.Code, response.Body.String())
		}
	}
	if response := network.loginFromBrowser(t, fresh(), email, "fictional-attacker-password", owner); response.Code != http.StatusTooManyRequests {
		t.Fatalf("a known browser past its own guess budget = %d: %s", response.Code, response.Body.String())
	}

	if response := network.login(t, fresh(), other, "fictional-attacker-password"); response.Code != http.StatusOK {
		t.Fatalf("another email from a fresh address status = %d: %s", response.Code, response.Body.String())
	}
}

func TestAFailedSignInDoesNotRememberTheBrowser(t *testing.T) {
	env := knownBrowserEnv(t)
	network := newLoginNetwork(t, env)
	email := env.uniqueEmail("login-remember")
	registeredBrowser(t, env, email)
	for _, attempt := range []struct{ email, password string }{
		{email, "fictional-wrong-password"},
		{env.uniqueEmail("login-remember-missing"), "fictional-attacker-password"},
	} {
		response := network.login(t, network.address(1, 1), attempt.email, attempt.password)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("failed sign-in = %d: %s", response.Code, response.Body.String())
		}
		for _, cookie := range response.Result().Cookies() {
			if strings.Contains(cookie.Name, knownBrowserCookieBase) {
				t.Fatalf("a failed sign-in set %+v", cookie)
			}
		}
	}
}

func TestAKnownBrowserCanStillAskForRecoveryAfterStrangersSpendIt(t *testing.T) {
	env := knownBrowserEnv(t)
	network := newLoginNetwork(t, env)
	email := env.uniqueEmail("recovery-budget")
	owner := registeredBrowser(t, env, email)
	sent := func() bool {
		env.emails.mu.Lock()
		defer env.emails.mu.Unlock()
		key := "recover-password\x00" + strings.ToLower(email)
		_, ok := env.emails.links[key]
		delete(env.emails.links, key)
		return ok
	}
	recover := func(subnet int, browser *http.Cookie) {
		t.Helper()
		response := network.post(t, "/v1/auth/password/recovery/request", network.address(subnet, 1), map[string]any{"email": email}, browser)
		if response.Code != http.StatusAccepted {
			t.Fatalf("recovery request = %d: %s", response.Code, response.Body.String())
		}
	}

	for attempt := 1; attempt <= identityMailLimit; attempt++ {
		recover(attempt, nil)
		if !sent() {
			t.Fatalf("recovery email %d was not sent", attempt)
		}
	}
	recover(identityMailLimit+1, nil)
	if sent() {
		t.Fatal("a stranger got a recovery email past the email's budget")
	}
	recover(identityMailLimit+2, owner)
	if !sent() {
		t.Fatal("the owner's known browser could not ask for recovery after strangers spent it")
	}
}

func TestAKnownBrowserCookieEndsWhenTheOwnerVerifiesTheEmail(t *testing.T) {
	env := knownBrowserEnv(t)
	network := newLoginNetwork(t, env)
	email := env.uniqueEmail("login-stale-browser")
	attacker := newPreHijackClient(t, env)
	accountID, _ := env.registerAccount(t, attacker, email)
	stale := []*http.Cookie{attacker.cookies[knownBrowserCookieBase]}
	minted := network.login(t, network.address(1, 1), email, "fictional-attacker-password")
	for _, cookie := range minted.Result().Cookies() {
		if strings.Contains(cookie.Name, knownBrowserCookieBase) {
			stale = append(stale, cookie)
		}
	}
	if len(stale) != 2 || stale[0] == nil {
		t.Fatalf("the pre-registrant holds %d known-browser cookies, want 2", len(stale))
	}
	before := env.securityGeneration(t, accountID)

	owner := newPreHijackClient(t, env)
	if verified := owner.request(http.MethodPost, "/v1/auth/email/verification/confirm", map[string]any{"token": env.emails.token(t, "verify-email", email)}); verified.Code != http.StatusOK {
		t.Fatalf("verification = %d: %s", verified.Code, verified.Body.String())
	}
	if after := env.securityGeneration(t, accountID); after == before {
		t.Fatal("verification did not raise the security generation")
	}

	next := 1
	fresh := func() string {
		next++
		return network.address(next, 1)
	}
	network.spendLoginCeilingExceptOne(t, email, knownBrowserTestPepper, len(stale))
	if response := network.login(t, fresh(), email, "fictional-wrong-password"); response.Code != http.StatusUnauthorized {
		t.Fatalf("the last stranger's wrong password within the ceiling = %d: %s", response.Code, response.Body.String())
	}
	if response := network.login(t, fresh(), email, "fictional-wrong-password"); response.Code != http.StatusTooManyRequests {
		t.Fatalf("a stranger past the ceiling = %d: %s", response.Code, response.Body.String())
	}
	for index, cookie := range stale {
		if response := network.loginFromBrowser(t, fresh(), email, "fictional-wrong-password", cookie); response.Code != http.StatusTooManyRequests {
			t.Fatalf("a known-browser cookie %d from before verification skipped the spent ceiling: %d %s", index, response.Code, response.Body.String())
		}
	}

	sent := func() bool {
		env.emails.mu.Lock()
		defer env.emails.mu.Unlock()
		key := "recover-password\x00" + strings.ToLower(email)
		_, ok := env.emails.links[key]
		delete(env.emails.links, key)
		return ok
	}
	for attempt := 1; attempt <= identityMailLimit; attempt++ {
		network.post(t, "/v1/auth/password/recovery/request", fresh(), map[string]any{"email": email}, nil)
		if !sent() {
			t.Fatalf("recovery email %d was not sent", attempt)
		}
	}
	for index, cookie := range stale {
		if response := network.post(t, "/v1/auth/password/recovery/request", fresh(), map[string]any{"email": email}, cookie); response.Code != http.StatusAccepted || sent() {
			t.Fatalf("a known-browser cookie %d from before verification skipped the recovery budget: %d", index, response.Code)
		}
	}
}
