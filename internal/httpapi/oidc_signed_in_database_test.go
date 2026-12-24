package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/oidcprovider"
)

const (
	signedInMailRedirect = "https://mail.example.invalid/auth/callback"
	signedInVerifier     = "fictional-verifier-for-an-already-signed-in-browser"
)

type signedInEnv struct {
	handler http.Handler
	store   *accounts.PostgresStore
}

func newSignedInEnv(t *testing.T) signedInEnv {
	t.Helper()
	handler, store, _, _ := newMailHTTPTestEnv(t)
	return signedInEnv{handler: handler, store: store}
}

func (e signedInEnv) get(path string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	recorder := httptest.NewRecorder()
	e.handler.ServeHTTP(recorder, request)
	return recorder
}

func authorizePath(changes url.Values) string {
	sum := sha256.Sum256([]byte(signedInVerifier))
	query := url.Values{
		"client_id":             {"sesame-mail"},
		"redirect_uri":          {signedInMailRedirect},
		"response_type":         {"code"},
		"scope":                 {"openid email offline_access"},
		"state":                 {"fictional-signed-in-state"},
		"nonce":                 {"fictional-signed-in-nonce"},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	for name, values := range changes {
		query[name] = values
	}
	return oidcprovider.PathAuthorize + "?" + query.Encode()
}

func (e signedInEnv) destination(t *testing.T, changes url.Values, cookies []*http.Cookie) *url.URL {
	t.Helper()
	recorder := e.get(authorizePath(changes), cookies)
	if recorder.Code != http.StatusFound {
		t.Fatalf("authorize status = %d: %s", recorder.Code, recorder.Body.String())
	}
	location, err := url.Parse(recorder.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse location: %v", err)
	}
	return location
}

func (e signedInEnv) approvedRequests(t *testing.T, id string) int {
	t.Helper()
	var count int
	if err := e.store.DB().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_oidc_auth_requests WHERE id = $1 AND (done OR account_id IS NOT NULL)`, id).Scan(&count); err != nil {
		t.Fatalf("count approved: %v", err)
	}
	return count
}

func (e signedInEnv) signInEvents(t *testing.T, accountID string) int {
	t.Helper()
	var count int
	if err := e.store.DB().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sesame_account_events WHERE account_id = $1 AND event_type = 'oidc_sign_in'`, accountID).Scan(&count); err != nil {
		t.Fatalf("count events: %v", err)
	}
	return count
}

func (e signedInEnv) finish(t *testing.T, callback *url.URL, cookies []*http.Cookie) string {
	t.Helper()
	recorder := e.get(callback.RequestURI(), cookies)
	if recorder.Code != http.StatusFound {
		t.Fatalf("callback status = %d: %s", recorder.Code, recorder.Body.String())
	}
	back, err := url.Parse(recorder.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse mail location: %v", err)
	}
	if got := back.Scheme + "://" + back.Host + back.Path; got != signedInMailRedirect {
		t.Fatalf("callback went to %q", got)
	}
	if back.Query().Get("state") != "fictional-signed-in-state" {
		t.Fatal("callback lost the state")
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {back.Query().Get("code")},
		"redirect_uri":  {signedInMailRedirect},
		"code_verifier": {signedInVerifier},
	}
	request := httptest.NewRequest(http.MethodPost, oidcprovider.PathGrant, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.SetBasicAuth("sesame-mail", prefsMailClientSecret)
	tokenRecorder := httptest.NewRecorder()
	e.handler.ServeHTTP(tokenRecorder, request)
	if tokenRecorder.Code != http.StatusOK {
		t.Fatalf("token status = %d: %s", tokenRecorder.Code, tokenRecorder.Body.String())
	}
	var tokens struct {
		IDToken string `json:"id_token"`
	}
	decodeBody(t, tokenRecorder, &tokens)
	if tokens.IDToken == "" {
		t.Fatal("no ID token came back")
	}
	return tokens.IDToken
}

func (e signedInEnv) skipsConfirm(t *testing.T, id string, cookies []*http.Cookie) bool {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/v1/account/oidc/requests/"+id, nil)
	request.Header.Set("Origin", "https://account.example.invalid")
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	recorder := httptest.NewRecorder()
	e.handler.ServeHTTP(recorder, request)
	var body struct {
		SkipConfirm *bool `json:"skipConfirm"`
	}
	decodeBody(t, recorder, &body)
	if recorder.Code != http.StatusOK || body.SkipConfirm == nil {
		t.Fatalf("request details status = %d", recorder.Code)
	}
	return *body.SkipConfirm
}

func TestSignedInBrowserOpensMailWithoutTheConsentPage(t *testing.T) {
	env := newSignedInEnv(t)
	aliceID, _, aliceCookies, _ := seedSessionCookies(t, env.handler, env.store, "quietalice")
	_, _, bobCookies, _ := seedSessionCookies(t, env.handler, env.store, "quietbob")

	callback := env.destination(t, nil, aliceCookies)
	if callback.Host != "account.example.invalid" || callback.Path != oidcprovider.PathCallback {
		t.Fatalf("signed-in browser was sent to %s", callback)
	}
	for name, cookies := range map[string][]*http.Cookie{"another account": bobCookies, "no session": nil} {
		if recorder := env.get(callback.RequestURI(), cookies); recorder.Code == http.StatusFound {
			t.Fatalf("%s completed Alice's sign-in", name)
		}
	}
	env.finish(t, callback, aliceCookies)
	if events := env.signInEvents(t, aliceID); events != 1 {
		t.Fatalf("first opening recorded %d events", events)
	}

	env.finish(t, env.destination(t, nil, aliceCookies), aliceCookies)
	if events := env.signInEvents(t, aliceID); events != 1 {
		t.Fatalf("reload recorded another event: %d", events)
	}
}

func TestAuthorizeStillAsksWhenTheBrowserCannotAnswer(t *testing.T) {
	env := newSignedInEnv(t)
	ctx := context.Background()
	_, _, ready, _ := seedSessionCookies(t, env.handler, env.store, "asksready")

	change := func(label, statement string) []*http.Cookie {
		id, _, cookies, _ := seedSessionCookies(t, env.handler, env.store, label)
		if _, err := env.store.DB().ExecContext(ctx, statement, id); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		return cookies
	}
	idToken := env.finish(t, env.destination(t, nil, ready), ready)
	forged := []*http.Cookie{{Name: ready[0].Name, Value: strings.Repeat("A", len(ready[0].Value))}}

	cases := map[string]struct {
		changes url.Values
		cookies []*http.Cookie
		asks    bool
	}{
		"no session":         {},
		"forged session":     {cookies: forged},
		"expired session":    {cookies: change("asksexpired", `UPDATE sesame_sessions SET created_at = NOW() - INTERVAL '2 hours', expires_at = NOW() - INTERVAL '1 hour' WHERE account_id = $1`)},
		"suspended account":  {cookies: change("askssuspended", `UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = $1`)},
		"unverified account": {cookies: change("asksunverified", `UPDATE sesame_accounts SET email_verified_at = NULL WHERE id = $1`)},
		"another client": {cookies: ready, changes: url.Values{
			"client_id":    {"sesame-other"},
			"redirect_uri": {"https://other.example.invalid/auth/callback"},
		}},
		"prompt login":   {cookies: ready, changes: url.Values{"prompt": {"login"}}, asks: true},
		"prompt consent": {cookies: ready, changes: url.Values{"prompt": {"consent"}}, asks: true},
		"max age":        {cookies: ready, changes: url.Values{"max_age": {"60"}}, asks: true},
		"login hint":     {cookies: ready, changes: url.Values{"login_hint": {"someone@example.test"}}, asks: true},
		"id token hint":  {cookies: ready, changes: url.Values{"id_token_hint": {idToken}}, asks: true},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			location := env.destination(t, test.changes, test.cookies)
			if location.Path != "/oauth/login" {
				t.Fatalf("sent to %s, want the account page", location)
			}
			if approved := env.approvedRequests(t, location.Query().Get("id")); approved != 0 {
				t.Fatal("the request was approved")
			}
			if test.asks && env.skipsConfirm(t, location.Query().Get("id"), ready) {
				t.Fatal("the account page would continue without asking")
			}
		})
	}
}

func TestSignedInBrowserIsNeverSentToAnUnknownAddress(t *testing.T) {
	env := newSignedInEnv(t)
	_, _, cookies, _ := seedSessionCookies(t, env.handler, env.store, "quietredirect")
	for name, changes := range map[string]url.Values{
		"unknown redirect":      {"redirect_uri": {"https://evil.example.invalid/auth/callback"}},
		"repeated client":       {"client_id": {"sesame-mail", "sesame-other"}, "redirect_uri": {"https://other.example.invalid/auth/callback"}},
		"no proof of the start": {"code_challenge": {""}},
		"plain challenge":       {"code_challenge_method": {"plain"}},
	} {
		t.Run(name, func(t *testing.T) {
			location := env.get(authorizePath(changes), cookies).Header().Get("Location")
			if strings.Contains(location, "evil.example.invalid") || strings.Contains(location, oidcprovider.PathCallback) || strings.Contains(location, "code=") {
				t.Fatalf("sent to %q", location)
			}
		})
	}
}

func TestOnlyMailSkipsTheConfirmPage(t *testing.T) {
	env := newSignedInEnv(t)
	_, _, cookies, _ := seedSessionCookies(t, env.handler, env.store, "firstparty")
	for client, redirect := range map[string]string{"sesame-mail": signedInMailRedirect, "sesame-other": "https://other.example.invalid/auth/callback"} {
		location := env.destination(t, url.Values{"client_id": {client}, "redirect_uri": {redirect}}, nil)
		if skips := env.skipsConfirm(t, location.Query().Get("id"), cookies); skips != (client == "sesame-mail") {
			t.Fatalf("%s: skipConfirm %v", client, skips)
		}
	}
}
