package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/oidcprovider"
)

func (e *preHijackEnv) usernameClient(t *testing.T, username, email string) (*preHijackClient, string) {
	t.Helper()
	ctx := context.Background()
	accountID := fmt.Sprintf("%032x", time.Now().UnixNano())
	var contact any
	if email != "" {
		contact = email
	}
	if _, err := e.db.ExecContext(ctx, `
		INSERT INTO sesame_accounts (id, username, email, password_hash, beta_access, beta_granted_at)
		VALUES ($1, $2, $3, 'fictional-http-hash', TRUE, NOW())
	`, accountID, username, contact); err != nil {
		t.Fatalf("seed username account: %v", err)
	}
	e.deleteAccountOnCleanup(t, accountID)
	token, tokenHash, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatalf("session token: %v", err)
	}
	if err := e.store.CreateSession(ctx, accountID, 0, tokenHash, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatalf("create session: %v", err)
	}
	client := newPreHijackClient(t, e)
	client.cookies[sessionCookieName] = &http.Cookie{Name: sessionCookieName, Value: token}
	return client, accountID
}

func TestUsernameAccountUsesTheAccountRoutesWithNoEmail(t *testing.T) {
	env := newPreHijackEnv(t)
	client, accountID := env.usernameClient(t, fmt.Sprintf("fictional-http-%d", time.Now().UnixNano()%100000), "")

	me := client.request(http.MethodGet, "/v1/auth/me", nil)
	if me.Code != http.StatusOK {
		t.Fatalf("me = %d: %s", me.Code, me.Body.String())
	}
	var body struct {
		User map[string]any `json:"user"`
	}
	if err := json.Unmarshal(me.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if body.User["ready"] != true || body.User["username"] == nil {
		t.Fatalf("me user = %v", body.User)
	}
	if _, ok := body.User["email"]; ok {
		t.Fatalf("me user has an email field: %v", body.User)
	}

	access := client.request(http.MethodGet, "/v1/account/access", nil)
	var accessBody map[string]any
	if err := json.Unmarshal(access.Body.Bytes(), &accessBody); err != nil || access.Code != http.StatusOK {
		t.Fatalf("access = %d: %s", access.Code, access.Body.String())
	}
	if accessBody["ready"] != true || accessBody["downloadsAllowed"] != true {
		t.Fatalf("access = %v", accessBody)
	}

	requireConfirmationRefusal(t, "desktop link", client.createDesktopLink())

	resend := client.request(http.MethodPost, "/v1/auth/email/verification/request", nil)
	if resend.Code != http.StatusAccepted {
		t.Fatalf("verification request = %d: %s", resend.Code, resend.Body.String())
	}
	if tokens := env.countRows(t, `SELECT COUNT(*) FROM sesame_account_tokens WHERE account_id = $1`, accountID); tokens != 0 {
		t.Fatalf("verification tokens = %d, want 0", tokens)
	}
}

func TestUsernameAccountGetsNoVerificationLinkForItsContactAddress(t *testing.T) {
	env := newPreHijackEnv(t)
	contact := env.uniqueEmail("contact")
	client, accountID := env.usernameClient(t, fmt.Sprintf("fictional-contact-%d", time.Now().UnixNano()%100000), contact)

	resend := client.request(http.MethodPost, "/v1/auth/email/verification/request", nil)
	if resend.Code != http.StatusAccepted {
		t.Fatalf("verification request = %d: %s", resend.Code, resend.Body.String())
	}
	if tokens := env.countRows(t, `SELECT COUNT(*) FROM sesame_account_tokens WHERE account_id = $1`, accountID); tokens != 0 {
		t.Fatalf("verification tokens = %d, want 0", tokens)
	}
	env.emails.mu.Lock()
	link := env.emails.links["verify-email\x00"+strings.ToLower(contact)]
	env.emails.mu.Unlock()
	if link != "" {
		t.Fatalf("a verification link went to the contact address: %q", link)
	}
}

type browserAddresses struct {
	prefix string
	count  atomic.Int64
}

func newBrowserAddresses(t *testing.T, db *sql.DB) *browserAddresses {
	t.Helper()
	seed := time.Now().UnixNano()
	addresses := &browserAddresses{prefix: fmt.Sprintf("10.%d.%d.", byte(seed>>24), byte(seed>>12))}
	t.Cleanup(func() {
		if err := forgetClientRateLimits(db, "", numberedAddresses(addresses.prefix, addresses.count.Load())...); err != nil {
			t.Error(err)
		}
	})
	return addresses
}

func (a *browserAddresses) next() string {
	return a.prefix + strconv.FormatInt(a.count.Add(1), 10) + ":40000"
}

func oidcBrowserSession(t *testing.T, handler http.Handler, store *accounts.PostgresStore, addresses *browserAddresses, username, email string) ([]*http.Cookie, string) {
	t.Helper()
	ctx := context.Background()
	accountID := fmt.Sprintf("%032x", time.Now().UnixNano())
	var name, contact any
	if username != "" {
		name = username
	}
	if email != "" {
		contact = email
	}
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO sesame_accounts (id, username, email, password_hash) VALUES ($1, $2, $3, 'fictional-oidc-http-hash')`, accountID, name, contact); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, accountID)
	})
	token, tokenHash, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatalf("session token: %v", err)
	}
	if err := store.CreateSession(ctx, accountID, 0, tokenHash, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatalf("create session: %v", err)
	}
	csrfRequest := httptest.NewRequest(http.MethodGet, "/v1/auth/csrf", nil)
	csrfRequest.Header.Set("Origin", "https://account.example.invalid")
	csrfRequest.RemoteAddr = addresses.next()
	csrfResponse := httptest.NewRecorder()
	handler.ServeHTTP(csrfResponse, csrfRequest)
	var csrf struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(csrfResponse.Body.Bytes(), &csrf); err != nil || csrfResponse.Code != http.StatusOK {
		t.Fatalf("csrf = %d: %s", csrfResponse.Code, csrfResponse.Body.String())
	}
	return append([]*http.Cookie{{Name: "__Host-" + sessionCookieName, Value: token}}, csrfResponse.Result().Cookies()...), csrf.Token
}

func oidcBrowserStep(handler http.Handler, addresses *browserAddresses, method, path, body string, cookies []*http.Cookie, csrf string) *httptest.ResponseRecorder {
	var request *http.Request
	if body == "" {
		request = httptest.NewRequest(method, path, nil)
	} else {
		request = httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Origin", "https://account.example.invalid")
	request.RemoteAddr = addresses.next()
	if csrf != "" {
		request.Header.Set("X-Sesame-CSRF", csrf)
	}
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func startOIDCRequest(t *testing.T, handler http.Handler, addresses *browserAddresses) string {
	t.Helper()
	query := url.Values{
		"client_id":             {"sesame-mail"},
		"redirect_uri":          {"https://mail.example.invalid/auth/callback"},
		"response_type":         {"code"},
		"scope":                 {"openid email"},
		"state":                 {"fictional-browser-state"},
		"nonce":                 {"fictional-browser-nonce"},
		"code_challenge":        {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"},
		"code_challenge_method": {"S256"},
	}
	request := httptest.NewRequest(http.MethodGet, oidcprovider.PathAuthorize+"?"+query.Encode(), nil)
	request.RemoteAddr = addresses.next()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	location, err := url.Parse(response.Header().Get("Location"))
	if err != nil || location.Query().Get("id") == "" {
		t.Fatalf("authorize = %d, location %q", response.Code, response.Header().Get("Location"))
	}
	return location.Query().Get("id")
}

func TestUsernameAccountCompletesAppSignInInTheBrowser(t *testing.T) {
	handler, store, _ := newOIDCHTTPTestEnv(t)
	addresses := newBrowserAddresses(t, store.DB())
	cookies, csrf := oidcBrowserSession(t, handler, store, addresses, fmt.Sprintf("fictional-browser-%d", time.Now().UnixNano()%100000), "")
	requestID := startOIDCRequest(t, handler, addresses)

	if inspect := oidcBrowserStep(handler, addresses, http.MethodGet, "/v1/account/oidc/requests/"+requestID, "", cookies, ""); inspect.Code != http.StatusOK {
		t.Fatalf("inspect = %d: %s", inspect.Code, inspect.Body.String())
	}
	approve := oidcBrowserStep(handler, addresses, http.MethodPost, "/v1/account/oidc/approve", `{"requestId":"`+requestID+`"}`, cookies, csrf)
	if approve.Code != http.StatusOK {
		t.Fatalf("approve = %d: %s", approve.Code, approve.Body.String())
	}
	var approved struct {
		RedirectURL string `json:"redirectUrl"`
	}
	decodeBody(t, approve, &approved)
	callbackURL, err := url.Parse(approved.RedirectURL)
	if err != nil {
		t.Fatalf("parse callback: %v", err)
	}
	callback := oidcBrowserStep(handler, addresses, http.MethodGet, callbackURL.Path+"?"+callbackURL.RawQuery, "", cookies, "")
	if callback.Code != http.StatusFound {
		t.Fatalf("callback = %d: %s", callback.Code, callback.Body.String())
	}
}

func TestUnverifiedEmailAccountCannotStartAppSignInInTheBrowser(t *testing.T) {
	handler, store, _ := newOIDCHTTPTestEnv(t)
	addresses := newBrowserAddresses(t, store.DB())
	cookies, csrf := oidcBrowserSession(t, handler, store, addresses, "", fmt.Sprintf("browser-unverified-%d@example.invalid", time.Now().UnixNano()))
	requestID := startOIDCRequest(t, handler, addresses)

	if inspect := oidcBrowserStep(handler, addresses, http.MethodGet, "/v1/account/oidc/requests/"+requestID, "", cookies, ""); inspect.Code != http.StatusForbidden || errorCode(t, inspect) != "email_verification_required" {
		t.Fatalf("inspect = %d: %s", inspect.Code, inspect.Body.String())
	}
	if approve := oidcBrowserStep(handler, addresses, http.MethodPost, "/v1/account/oidc/approve", `{"requestId":"`+requestID+`"}`, cookies, csrf); approve.Code != http.StatusForbidden || errorCode(t, approve) != "email_verification_required" {
		t.Fatalf("approve = %d: %s", approve.Code, approve.Body.String())
	}
	if callback := oidcBrowserStep(handler, addresses, http.MethodGet, oidcprovider.PathCallback+"?id="+url.QueryEscape(requestID), "", cookies, ""); callback.Code != http.StatusForbidden || errorCode(t, callback) != "oidc_account_ineligible" {
		t.Fatalf("callback = %d: %s", callback.Code, callback.Body.String())
	}
}

func TestUsernameAccountCanOpenCheckoutButAnUnverifiedAccountCannot(t *testing.T) {
	env := newBillingEnv(t)
	named := env.newAccount("billing-username-checkout", false)
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET username = $2, email = NULL, beta_access = TRUE WHERE id = $1`, named.id, fmt.Sprintf("fictional-pay-%d", time.Now().UnixNano()%100000)); err != nil {
		t.Fatalf("make a username account: %v", err)
	}
	if checkout := env.web(http.MethodPost, "/v1/account/billing/checkout", env.webSession(named.id), map[string]string{"interval": "yearly"}); checkout.Code != http.StatusOK {
		t.Fatalf("username checkout = %d %s", checkout.Code, checkout.Body.String())
	}
	unverified := env.newAccount("billing-unverified-checkout", false)
	checkout := env.web(http.MethodPost, "/v1/account/billing/checkout", env.webSession(unverified.id), map[string]string{"interval": "yearly"})
	if checkout.Code != http.StatusForbidden || !strings.Contains(checkout.Body.String(), "email_verification_required") {
		t.Fatalf("unverified checkout = %d %s", checkout.Code, checkout.Body.String())
	}
}

func TestUnverifiedEmailAccountCannotLinkADesktop(t *testing.T) {
	env := newPreHijackEnv(t)
	client := newPreHijackClient(t, env)
	accountID, _ := env.registerAccount(t, client, env.uniqueEmail("desktop-unverified"))
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET beta_access = TRUE WHERE id = $1`, accountID); err != nil {
		t.Fatalf("grant beta: %v", err)
	}
	if confirmed := client.confirmWithPassword(t, "fictional-attacker-password"); confirmed.Code != http.StatusNoContent {
		t.Fatalf("confirm = %d: %s", confirmed.Code, confirmed.Body.String())
	}
	denied := client.createDesktopLink()
	if denied.Code != http.StatusForbidden || errorCode(t, denied) != "account_access_required" {
		t.Fatalf("desktop link = %d: %s", denied.Code, denied.Body.String())
	}
	if codes := env.countRows(t, `SELECT COUNT(*) FROM sesame_desktop_link_codes WHERE account_id = $1`, accountID); codes != 0 {
		t.Fatalf("desktop link codes = %d, want 0", codes)
	}
}

func TestUsernameAccountBootstrapShowsNoContactVerificationMail(t *testing.T) {
	env := newPreHijackEnv(t)
	contact := env.uniqueEmail("bootstrap-contact")
	client, _ := env.usernameClient(t, fmt.Sprintf("fictional-boot-%d", time.Now().UnixNano()%100000), contact)
	clear := func() {
		_, _ = env.db.ExecContext(context.Background(), `DELETE FROM sesame_email_outbox WHERE to_email = $1`, contact)
	}
	t.Cleanup(clear)
	if _, err := env.db.ExecContext(context.Background(), `
		INSERT INTO sesame_email_outbox (kind, to_email, action_url, expires_at, status, attempts, error_message, created_at, updated_at)
		VALUES ('verify-email', $1, 'sealed:fictional-link', NOW() + INTERVAL '1 day', 'failed', 3, 'fictional smtp failure', NOW() + INTERVAL '1 second', NOW() + INTERVAL '1 second')
	`, contact); err != nil {
		t.Fatalf("seed outbox row: %v", err)
	}
	bootstrap := client.request(http.MethodGet, "/v1/account/bootstrap", nil)
	if bootstrap.Code != http.StatusOK {
		t.Fatalf("bootstrap = %d: %s", bootstrap.Code, bootstrap.Body.String())
	}
	if strings.Contains(bootstrap.Body.String(), "verificationEmail") {
		t.Fatalf("bootstrap shows a verification email for a username account: %s", bootstrap.Body.String())
	}
}
