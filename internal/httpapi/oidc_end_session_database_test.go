package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/oidcprovider"
	"usesesame.app/backend/internal/testdb"
)

const (
	endSessionIssuer     = "https://account.example.invalid"
	endSessionKeyID      = "fictional-end-session-key"
	endSessionPostLogout = "https://mail.example.invalid/"
)

type endSessionEnv struct {
	handler http.Handler
	store   *accounts.PostgresStore
	priv    ed25519.PrivateKey
	pepper  []byte
}

type failingSessionStore struct {
	*accounts.PostgresStore
	lookupErr error
	deleteErr error
}

func (s failingSessionStore) UserBySession(ctx context.Context, tokenHash []byte) (accounts.User, error) {
	if s.lookupErr != nil {
		return accounts.User{}, s.lookupErr
	}
	return s.PostgresStore.UserBySession(ctx, tokenHash)
}

func (s failingSessionStore) DeleteSession(ctx context.Context, tokenHash []byte) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	return s.PostgresStore.DeleteSession(ctx, tokenHash)
}

func newEndSessionEnv(t *testing.T, store *accounts.PostgresStore, wrap func(*accounts.PostgresStore) accounts.Store) endSessionEnv {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("signing key: %v", err)
	}
	var cryptoKey [32]byte
	if _, err := rand.Read(cryptoKey[:]); err != nil {
		t.Fatalf("crypto key: %v", err)
	}
	pepper := make([]byte, 32)
	if _, err := rand.Read(pepper); err != nil {
		t.Fatalf("pepper: %v", err)
	}
	provider, err := oidcprovider.New(oidcprovider.Config{
		Issuer:        endSessionIssuer,
		LoginBaseURL:  endSessionIssuer + "/oauth/login",
		SigningKey:    priv,
		SigningKeyID:  endSessionKeyID,
		SubjectPepper: pepper,
		CryptoKey:     cryptoKey,
		Clients: []oidcprovider.ClientConfig{
			{
				ID:                     "sesame-mail",
				RedirectURIs:           []string{"https://mail.example.invalid/callback"},
				PostLogoutRedirectURIs: []string{endSessionPostLogout},
			},
			{
				ID:           "sesame-other",
				RedirectURIs: []string{"https://other.example.invalid/callback"},
			},
		},
		Backend: oidcprovider.NewPostgresBackend(store.DB()),
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}
	var accountStore accounts.Store = store
	if wrap != nil {
		accountStore = wrap(store)
	}
	handler := New(Config{
		DeploymentProfile: DeploymentProfileProject,
		AllowedOrigin:     endSessionIssuer,
		MailOrigin:        "https://mail.example.invalid",
		WebBaseURL:        endSessionIssuer,
		SessionSecure:     true,
		Accounts:          accountStore,
		OIDC:              provider,
	})
	return endSessionEnv{handler: handler, store: store, priv: priv, pepper: pepper}
}

type signedInTokens struct {
	AccessToken  string `json:"access_token"`
	IDToken      string `json:"id_token"`
	RefreshToken string `json:"refresh_token"`
}

func (e endSessionEnv) signIn(t *testing.T, cookies []*http.Cookie, csrf string) (accessToken, idToken string) {
	t.Helper()
	tokens := e.signInWithScope(t, cookies, csrf, "openid email")
	return tokens.AccessToken, tokens.IDToken
}

func (e endSessionEnv) signInWithScope(t *testing.T, cookies []*http.Cookie, csrf, scope string) signedInTokens {
	t.Helper()
	rawVerifier := make([]byte, 32)
	if _, err := rand.Read(rawVerifier); err != nil {
		t.Fatalf("verifier: %v", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(rawVerifier)
	sum := sha256.Sum256([]byte(verifier))
	query := url.Values{
		"client_id":             {"sesame-mail"},
		"redirect_uri":          {"https://mail.example.invalid/callback"},
		"response_type":         {"code"},
		"scope":                 {scope},
		"state":                 {"fictional-state"},
		"nonce":                 {"fictional-nonce"},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	rec := e.serve(httptest.NewRequest(http.MethodGet, oidcprovider.PathAuthorize+"?"+query.Encode(), nil), nil)
	if rec.Code != http.StatusFound {
		t.Fatalf("authorize status = %d: %s", rec.Code, rec.Body.String())
	}
	loginLoc, _ := url.Parse(rec.Header().Get("Location"))
	approve := httptest.NewRequest(http.MethodPost, "/v1/account/oidc/approve", bytes.NewBufferString(`{"requestId":"`+loginLoc.Query().Get("id")+`"}`))
	approve.Header.Set("Content-Type", "application/json")
	approve.Header.Set("Origin", endSessionIssuer)
	approve.Header.Set("X-Sesame-CSRF", csrf)
	rec = e.serve(approve, cookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve status = %d: %s", rec.Code, rec.Body.String())
	}
	var approved struct {
		RedirectURL string `json:"redirectUrl"`
	}
	decodeBody(t, rec, &approved)
	callback, _ := url.Parse(approved.RedirectURL)
	rec = e.serve(httptest.NewRequest(http.MethodGet, callback.Path+"?"+callback.RawQuery, nil), cookies)
	if rec.Code != http.StatusFound {
		t.Fatalf("callback status = %d: %s", rec.Code, rec.Body.String())
	}
	codeLoc, _ := url.Parse(rec.Header().Get("Location"))
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {codeLoc.Query().Get("code")},
		"redirect_uri":  {"https://mail.example.invalid/callback"},
		"code_verifier": {verifier},
		"client_id":     {"sesame-mail"},
	}
	tokenReq := httptest.NewRequest(http.MethodPost, oidcprovider.PathGrant, strings.NewReader(form.Encode()))
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = e.serve(tokenReq, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("token status = %d: %s", rec.Code, rec.Body.String())
	}
	var tokens signedInTokens
	decodeBody(t, rec, &tokens)
	if tokens.AccessToken == "" || tokens.IDToken == "" {
		t.Fatalf("missing tokens: %+v", tokens)
	}
	return tokens
}

func (e endSessionEnv) serve(request *http.Request, cookies []*http.Cookie) *httptest.ResponseRecorder {
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, request)
	return rec
}

func (e endSessionEnv) endSession(params url.Values, cookies []*http.Cookie) *httptest.ResponseRecorder {
	return e.serve(httptest.NewRequest(http.MethodGet, oidcprovider.PathEndSession+"?"+params.Encode(), nil), cookies)
}

func (e endSessionEnv) tokenWorks(accessToken string) bool {
	request := httptest.NewRequest(http.MethodGet, oidcprovider.PathUserInfo, nil)
	request.Header.Set("Authorization", "Bearer "+accessToken)
	return e.serve(request, nil).Code == http.StatusOK
}

func (e endSessionEnv) sessionExists(t *testing.T, cookies []*http.Cookie) bool {
	t.Helper()
	_, err := e.store.UserBySession(context.Background(), accounts.HashSessionToken(cookies[0].Value))
	if err != nil && !errors.Is(err, accounts.ErrNotFound) {
		t.Fatalf("session lookup: %v", err)
	}
	return err == nil
}

func signIDToken(t *testing.T, key ed25519.PrivateKey, claims map[string]any) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", endSessionKeyID))
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	payload, _ := json.Marshal(claims)
	signed, err := signer.Sign(payload)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	compact, err := signed.CompactSerialize()
	if err != nil {
		t.Fatalf("serialize: %v", err)
	}
	return compact
}

func clearsSessionCookie(rec *httptest.ResponseRecorder) bool {
	for _, cookie := range rec.Result().Cookies() {
		if strings.HasSuffix(cookie.Name, sessionCookieName) && cookie.MaxAge < 0 {
			return true
		}
	}
	return false
}

func TestOIDCEndSessionEndsOnlyTheMatchingBrowserSession(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	env := newEndSessionEnv(t, store, nil)
	aliceID, _, aliceCookies, aliceCSRF := seedSessionCookies(t, env.handler, store, "end-alice")
	_, _, bobCookies, bobCSRF := seedSessionCookies(t, env.handler, store, "end-bob")
	aliceAccess, aliceIDToken := env.signIn(t, aliceCookies, aliceCSRF)
	bobAccess, _ := env.signIn(t, bobCookies, bobCSRF)
	aliceSubject := oidcprovider.PairwiseSubject(env.pepper, "sesame-mail", aliceID)

	disc := env.serve(httptest.NewRequest(http.MethodGet, oidcprovider.PathDiscovery, nil), nil)
	var discovery map[string]any
	decodeBody(t, disc, &discovery)
	if discovery["end_session_endpoint"] != endSessionIssuer+oidcprovider.PathEndSession {
		t.Fatalf("end_session_endpoint = %v", discovery["end_session_endpoint"])
	}

	stillSignedIn := func(t *testing.T) {
		t.Helper()
		if !env.sessionExists(t, aliceCookies) || !env.tokenWorks(aliceAccess) {
			t.Fatal("alice was signed out")
		}
		if !env.sessionExists(t, bobCookies) || !env.tokenWorks(bobAccess) {
			t.Fatal("bob was signed out")
		}
	}

	t.Run("no hint ends nothing and goes to the sign-in page", func(t *testing.T) {
		rec := env.endSession(url.Values{"client_id": {"sesame-mail"}, "post_logout_redirect_uri": {endSessionPostLogout}}, aliceCookies)
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != endSessionPostLogout {
			t.Fatalf("status = %d location = %q", rec.Code, rec.Header().Get("Location"))
		}
		rec = env.endSession(url.Values{}, aliceCookies)
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != endSessionIssuer+"/login" {
			t.Fatalf("default status = %d location = %q", rec.Code, rec.Header().Get("Location"))
		}
		if clearsSessionCookie(rec) {
			t.Fatal("cookie cleared without a hint")
		}
		stillSignedIn(t)
	})

	t.Run("malformed or foreign hints are refused", func(t *testing.T) {
		_, otherKey, _ := ed25519.GenerateKey(rand.Reader)
		now := time.Now().Unix()
		forged := signIDToken(t, otherKey, map[string]any{"iss": endSessionIssuer, "sub": aliceSubject, "aud": []string{"sesame-mail"}, "azp": "sesame-mail", "iat": now, "exp": now + 600})
		wrongIssuer := signIDToken(t, env.priv, map[string]any{"iss": "https://evil.example.invalid", "sub": aliceSubject, "aud": []string{"sesame-mail"}, "azp": "sesame-mail", "iat": now, "exp": now + 600})
		for name, hint := range map[string]string{"garbage": "not-a-token", "other key": forged, "other issuer": wrongIssuer} {
			rec := env.endSession(url.Values{"id_token_hint": {hint}, "post_logout_redirect_uri": {endSessionPostLogout}}, aliceCookies)
			if rec.Code == http.StatusFound || clearsSessionCookie(rec) {
				t.Fatalf("%s: status = %d location = %q", name, rec.Code, rec.Header().Get("Location"))
			}
		}
		stillSignedIn(t)
	})

	t.Run("unregistered redirect and mismatched client are refused", func(t *testing.T) {
		for name, params := range map[string]url.Values{
			"evil redirect":   {"id_token_hint": {aliceIDToken}, "post_logout_redirect_uri": {"https://evil.example.invalid/"}},
			"near redirect":   {"id_token_hint": {aliceIDToken}, "post_logout_redirect_uri": {"https://mail.example.invalid/x"}},
			"other client id": {"id_token_hint": {aliceIDToken}, "client_id": {"sesame-other"}, "post_logout_redirect_uri": {endSessionPostLogout}},
		} {
			rec := env.endSession(params, aliceCookies)
			if rec.Code == http.StatusFound || clearsSessionCookie(rec) {
				t.Fatalf("%s: status = %d location = %q", name, rec.Code, rec.Header().Get("Location"))
			}
		}
		stillSignedIn(t)
	})

	t.Run("hint for alice with bob's cookie or no cookie ends nothing", func(t *testing.T) {
		params := url.Values{"id_token_hint": {aliceIDToken}, "post_logout_redirect_uri": {endSessionPostLogout}}
		for name, cookies := range map[string][]*http.Cookie{"bob cookie": bobCookies, "no cookie": nil, "dead cookie": {{Name: "__Host-" + sessionCookieName, Value: "fictional-dead-session-token"}}} {
			rec := env.endSession(params, cookies)
			if rec.Code != http.StatusFound || rec.Header().Get("Location") != endSessionPostLogout || clearsSessionCookie(rec) {
				t.Fatalf("%s: status = %d location = %q", name, rec.Code, rec.Header().Get("Location"))
			}
		}
		stillSignedIn(t)
	})

	t.Run("matching hint and cookie end the session and its tokens", func(t *testing.T) {
		rec := env.endSession(url.Values{"id_token_hint": {aliceIDToken}, "post_logout_redirect_uri": {endSessionPostLogout}, "state": {"fictional-logout-state"}}, aliceCookies)
		if rec.Code != http.StatusFound {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Location") != endSessionPostLogout+"?state=fictional-logout-state" {
			t.Fatalf("location = %q", rec.Header().Get("Location"))
		}
		if !clearsSessionCookie(rec) {
			t.Fatal("session cookie was not cleared")
		}
		if env.sessionExists(t, aliceCookies) {
			t.Fatal("alice's web session survived")
		}
		if env.tokenWorks(aliceAccess) {
			t.Fatal("alice's mail access token still works")
		}
		if !env.sessionExists(t, bobCookies) || !env.tokenWorks(bobAccess) {
			t.Fatal("bob was signed out")
		}
	})
}

func TestOIDCEndSessionAcceptsAnExpiredHint(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	env := newEndSessionEnv(t, store, nil)
	aliceID, _, aliceCookies, _ := seedSessionCookies(t, env.handler, store, "end-expired")
	past := time.Now().Add(-2 * time.Hour).Unix()
	hint := signIDToken(t, env.priv, map[string]any{
		"iss": endSessionIssuer, "sub": oidcprovider.PairwiseSubject(env.pepper, "sesame-mail", aliceID),
		"aud": []string{"sesame-mail"}, "azp": "sesame-mail", "iat": past, "exp": past + 900,
	})
	rec := env.endSession(url.Values{"id_token_hint": {hint}, "post_logout_redirect_uri": {endSessionPostLogout}}, aliceCookies)
	if rec.Code != http.StatusFound || !clearsSessionCookie(rec) || env.sessionExists(t, aliceCookies) {
		t.Fatalf("expired hint: status = %d location = %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestOIDCEndSessionStoreFailures(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	plain := newEndSessionEnv(t, store, nil)
	aliceID, _, aliceCookies, _ := seedSessionCookies(t, plain.handler, store, "end-fail")

	lookupFails := newEndSessionEnv(t, store, func(s *accounts.PostgresStore) accounts.Store {
		return failingSessionStore{PostgresStore: s, lookupErr: errors.New("fictional database outage")}
	})
	now := time.Now().Unix()
	hintFor := func(env endSessionEnv) string {
		return signIDToken(t, env.priv, map[string]any{
			"iss": endSessionIssuer, "sub": oidcprovider.PairwiseSubject(env.pepper, "sesame-mail", aliceID),
			"aud": []string{"sesame-mail"}, "azp": "sesame-mail", "iat": now, "exp": now + 600,
		})
	}
	rec := lookupFails.endSession(url.Values{"id_token_hint": {hintFor(lookupFails)}, "post_logout_redirect_uri": {endSessionPostLogout}}, aliceCookies)
	if rec.Code != http.StatusServiceUnavailable || clearsSessionCookie(rec) {
		t.Fatalf("lookup failure: status = %d", rec.Code)
	}

	deleteFails := newEndSessionEnv(t, store, func(s *accounts.PostgresStore) accounts.Store {
		return failingSessionStore{PostgresStore: s, deleteErr: errors.New("fictional database outage")}
	})
	rec = deleteFails.endSession(url.Values{"id_token_hint": {hintFor(deleteFails)}, "post_logout_redirect_uri": {endSessionPostLogout}}, aliceCookies)
	if rec.Code == http.StatusFound || clearsSessionCookie(rec) {
		t.Fatalf("delete failure: status = %d location = %q", rec.Code, rec.Header().Get("Location"))
	}
	if !plain.sessionExists(t, aliceCookies) {
		t.Fatal("session vanished although the delete failed")
	}
}

func TestAppWithoutASecretRenewsItsAccess(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	env := newEndSessionEnv(t, store, nil)
	_, _, cookies, csrf := seedSessionCookies(t, env.handler, store, "renewpublic")
	tokens := env.signInWithScope(t, cookies, csrf, "openid email profile offline_access")
	if tokens.RefreshToken == "" {
		t.Fatal("no refresh token for offline_access")
	}
	renew := func(refreshToken string) (int, signedInTokens) {
		form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}, "client_id": {"sesame-mail"}}
		request := httptest.NewRequest(http.MethodPost, oidcprovider.PathGrant, strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Origin", "https://mail.example.invalid")
		recorder := env.serve(request, nil)
		var next signedInTokens
		if recorder.Code == http.StatusOK {
			decodeBody(t, recorder, &next)
			if recorder.Header().Get("Access-Control-Allow-Origin") != "https://mail.example.invalid" {
				t.Fatal("Mail cannot read the renewal")
			}
		}
		return recorder.Code, next
	}
	status, next := renew(tokens.RefreshToken)
	if status != http.StatusOK || next.RefreshToken == "" || next.RefreshToken == tokens.RefreshToken || !env.tokenWorks(next.AccessToken) {
		t.Fatalf("renewal status = %d", status)
	}
	if rec := env.endSession(url.Values{"id_token_hint": {tokens.IDToken}}, cookies); rec.Code >= http.StatusBadRequest {
		t.Fatalf("end session status = %d", rec.Code)
	}
	if status, _ := renew(next.RefreshToken); status != http.StatusBadRequest && status != http.StatusUnauthorized {
		t.Fatalf("renewal after sign-out status = %d", status)
	}
}
