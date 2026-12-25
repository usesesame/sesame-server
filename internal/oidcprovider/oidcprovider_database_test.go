package oidcprovider_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/oidcprovider"
	"usesesame.app/backend/internal/testdb"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newPKCEPair(t *testing.T) (string, string) {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("random verifier: %v", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge
}

func newTestProvider(t *testing.T, backend oidcprovider.Backend, issuer string, clock *testClock, options ...func(*oidcprovider.Config)) *oidcprovider.Provider {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	var cryptoKey [32]byte
	if _, err := rand.Read(cryptoKey[:]); err != nil {
		t.Fatalf("generate crypto key: %v", err)
	}
	pepper := make([]byte, 32)
	if _, err := rand.Read(pepper); err != nil {
		t.Fatalf("generate pepper: %v", err)
	}
	config := oidcprovider.Config{
		Issuer:                issuer,
		LoginBaseURL:          issuer + "/oauth/login",
		SigningKey:            priv,
		SigningKeyID:          "fictional-key-1",
		SubjectPepper:         pepper,
		CryptoKey:             cryptoKey,
		AllowInsecureLoopback: strings.HasPrefix(issuer, "http://"),
		Clients: []oidcprovider.ClientConfig{
			{
				ID:           "sesame-mail",
				RedirectURIs: []string{"https://mail.example.invalid/auth/callback"},
				SecretHash:   oidcprovider.HashSecret("fictional-mail-secret-1234567890"),
			},
			{
				ID:           "sesame-notes",
				RedirectURIs: []string{"https://notes.example.invalid/auth/callback"},
				SecretHash:   oidcprovider.HashSecret("fictional-notes-secret-1234567890"),
			},
			{
				ID:           "sesame-mail-public",
				RedirectURIs: []string{"https://mail.example.invalid/public-callback"},
			},
		},
		Backend: backend,
		Now:     clock.Now,
	}
	for _, option := range options {
		option(&config)
	}
	provider, err := oidcprovider.New(config)
	if err != nil {
		t.Fatalf("new oidc provider: %v", err)
	}
	return provider
}

func seedVerifiedAccount(t *testing.T, store *accounts.PostgresStore, label string) (string, string, string) {
	t.Helper()
	ctx := context.Background()
	email := label + "-" + randomHex(t, 6) + "@example.test"
	hash, err := accounts.HashPassword("fictional-oidc-password-1234")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	_, tokenHash, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatalf("session token: %v", err)
	}
	user, err := store.Register(ctx, email, hash, tokenHash, time.Now().UTC().Add(24*time.Hour))
	if err != nil {
		t.Fatalf("register account: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET email_verified_at = NOW() WHERE id = $1`, user.ID); err != nil {
		t.Fatalf("verify account: %v", err)
	}
	var sessionID string
	if err := store.DB().QueryRowContext(ctx, `SELECT id FROM sesame_sessions WHERE token_hash = $1`, tokenHash).Scan(&sessionID); err != nil {
		t.Fatalf("load session id: %v", err)
	}
	return user.ID, email, sessionID
}

func randomHex(t *testing.T, n int) string {
	t.Helper()
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return strings.ToLower(base64.RawURLEncoding.EncodeToString(buf))
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	IDToken      string `json:"id_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	Error        string `json:"error"`
}

func startAndApproveAuthCode(t *testing.T, provider *oidcprovider.Provider, clientID, redirectURI, scope, challenge, accountID, sessionID string, gen int64) (string, string) {
	t.Helper()
	query := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"response_type":         {"code"},
		"scope":                 {scope},
		"state":                 {"fictional-state-123"},
		"nonce":                 {"fictional-nonce-456"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	req := httptest.NewRequest(http.MethodGet, oidcprovider.PathAuthorize+"?"+query.Encode(), nil)
	rec := httptest.NewRecorder()
	provider.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("authorize status = %d, body = %s", rec.Code, rec.Body.String())
	}
	loginLoc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse login redirect: %v", err)
	}
	authReqID := loginLoc.Query().Get("id")
	if authReqID == "" {
		t.Fatalf("missing auth request id in location %q", rec.Header().Get("Location"))
	}
	callbackURL, err := provider.ApproveAuthRequest(context.Background(), authReqID, accountID, sessionID, gen, time.Now().UTC())
	if err != nil {
		t.Fatalf("approve auth request: %v", err)
	}
	cbReq := httptest.NewRequest(http.MethodGet, callbackURL, nil)
	cbRec := httptest.NewRecorder()
	provider.Handler().ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusFound {
		t.Fatalf("callback status = %d, body = %s", cbRec.Code, cbRec.Body.String())
	}
	cbLoc, err := url.Parse(cbRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse callback redirect: %v", err)
	}
	code := cbLoc.Query().Get("code")
	if code == "" {
		t.Fatalf("missing code in callback location %q", cbRec.Header().Get("Location"))
	}
	return authReqID, code
}

func exchangeCode(provider *oidcprovider.Provider, clientID, clientSecret, redirectURI, code, verifier string) (int, tokenResponse) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	}
	if clientSecret == "" {
		form.Set("client_id", clientID)
	}
	req := httptest.NewRequest(http.MethodPost, oidcprovider.PathGrant, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if clientSecret != "" {
		req.SetBasicAuth(clientID, clientSecret)
	}
	rec := httptest.NewRecorder()
	provider.Handler().ServeHTTP(rec, req)
	var out tokenResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func exchangeRefresh(provider *oidcprovider.Provider, clientID, clientSecret, refreshToken string, scopes ...string) (int, tokenResponse) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
	}
	if len(scopes) > 0 {
		form.Set("scope", strings.Join(scopes, " "))
	}
	if clientSecret == "" {
		form.Set("client_id", clientID)
	}
	req := httptest.NewRequest(http.MethodPost, oidcprovider.PathGrant, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if clientSecret != "" {
		req.SetBasicAuth(clientID, clientSecret)
	}
	rec := httptest.NewRecorder()
	provider.Handler().ServeHTTP(rec, req)
	var out tokenResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func introspectToken(provider *oidcprovider.Provider, clientID, clientSecret, token string) map[string]any {
	form := url.Values{"token": {token}}
	req := httptest.NewRequest(http.MethodPost, oidcprovider.PathIntrospect, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(clientID, clientSecret)
	rec := httptest.NewRecorder()
	provider.Handler().ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func revokeToken(provider *oidcprovider.Provider, clientID, clientSecret, token, hint string) int {
	form := url.Values{"token": {token}}
	if hint != "" {
		form.Set("token_type_hint", hint)
	}
	req := httptest.NewRequest(http.MethodPost, oidcprovider.PathRevoke, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(clientID, clientSecret)
	rec := httptest.NewRecorder()
	provider.Handler().ServeHTTP(rec, req)
	return rec.Code
}

func TestOIDCRedirectURIPKCEStateNonceAndCORS(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &testClock{now: time.Now().UTC()}
	provider := newTestProvider(t, oidcprovider.NewPostgresBackend(store.DB()), "https://account.example.invalid", clock)
	accountID, _, sessionID := seedVerifiedAccount(t, store, "redirect-pkce")
	_, challenge := newPKCEPair(t)

	for _, path := range []string{oidcprovider.PathDiscovery, oidcprovider.PathKeys, oidcprovider.PathAuthorize} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Origin", "https://evil.example.invalid")
		rec := httptest.NewRecorder()
		provider.Handler().ServeHTTP(rec, req)
		if rec.Header().Get("Access-Control-Allow-Origin") != "" || rec.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("unexpected CORS headers on %s: ACAO=%q ACAC=%q", path, rec.Header().Get("Access-Control-Allow-Origin"), rec.Header().Get("Access-Control-Allow-Credentials"))
		}
	}

	discReq := httptest.NewRequest(http.MethodGet, oidcprovider.PathDiscovery, nil)
	discRec := httptest.NewRecorder()
	provider.Handler().ServeHTTP(discRec, discReq)
	var disc map[string]any
	if err := json.Unmarshal(discRec.Body.Bytes(), &disc); err != nil {
		t.Fatalf("decode discovery: %v", err)
	}
	if endSession, _ := disc["end_session_endpoint"].(string); endSession != disc["issuer"].(string)+oidcprovider.PathEndSession {
		t.Fatalf("end_session_endpoint = %q, want the issuer's %s", endSession, oidcprovider.PathEndSession)
	}
	if _, hasDevice := disc["device_authorization_endpoint"]; hasDevice {
		t.Fatal("discovery advertised unimplemented device_authorization_endpoint")
	}
	if subjects, _ := disc["subject_types_supported"].([]any); len(subjects) != 1 || subjects[0] != "pairwise" {
		t.Fatalf("subject_types_supported = %v, want [pairwise]", disc["subject_types_supported"])
	}

	badRedirects := []string{
		"https://mail.example.invalid/auth/callback/",
		"https://mail.example.invalid/auth/callback?extra=1",
		"http://mail.example.invalid/auth/callback",
		"https://evil.example.invalid/auth/callback",
	}
	for _, bad := range badRedirects {
		q := url.Values{
			"client_id":             {"sesame-mail"},
			"redirect_uri":          {bad},
			"response_type":         {"code"},
			"scope":                 {"openid"},
			"state":                 {"fictional-state"},
			"nonce":                 {"fictional-nonce"},
			"code_challenge":        {challenge},
			"code_challenge_method": {"S256"},
		}
		req := httptest.NewRequest(http.MethodGet, oidcprovider.PathAuthorize+"?"+q.Encode(), nil)
		rec := httptest.NewRecorder()
		provider.Handler().ServeHTTP(rec, req)
		if rec.Code == http.StatusFound && strings.HasPrefix(rec.Header().Get("Location"), "https://account.example.invalid/oauth/login") {
			t.Fatalf("redirect %q unexpectedly accepted", bad)
		}
	}

	for _, tc := range []struct {
		name   string
		values url.Values
	}{
		{
			name: "missing pkce on confidential client",
			values: url.Values{
				"client_id":     {"sesame-mail"},
				"redirect_uri":  {"https://mail.example.invalid/auth/callback"},
				"response_type": {"code"},
				"scope":         {"openid"},
				"state":         {"fictional-state"},
				"nonce":         {"fictional-nonce"},
			},
		},
		{
			name: "plain pkce rejected",
			values: url.Values{
				"client_id":             {"sesame-mail"},
				"redirect_uri":          {"https://mail.example.invalid/auth/callback"},
				"response_type":         {"code"},
				"scope":                 {"openid"},
				"state":                 {"fictional-state"},
				"nonce":                 {"fictional-nonce"},
				"code_challenge":        {challenge},
				"code_challenge_method": {"plain"},
			},
		},
		{
			name: "malformed short code_challenge rejected cleanly",
			values: url.Values{
				"client_id":             {"sesame-mail"},
				"redirect_uri":          {"https://mail.example.invalid/auth/callback"},
				"response_type":         {"code"},
				"scope":                 {"openid"},
				"state":                 {"fictional-state"},
				"nonce":                 {"fictional-nonce"},
				"code_challenge":        {"short"},
				"code_challenge_method": {"S256"},
			},
		},
		{
			name: "missing state rejected",
			values: url.Values{
				"client_id":             {"sesame-mail"},
				"redirect_uri":          {"https://mail.example.invalid/auth/callback"},
				"response_type":         {"code"},
				"scope":                 {"openid"},
				"nonce":                 {"fictional-nonce"},
				"code_challenge":        {challenge},
				"code_challenge_method": {"S256"},
			},
		},
		{
			name: "missing nonce rejected",
			values: url.Values{
				"client_id":             {"sesame-mail"},
				"redirect_uri":          {"https://mail.example.invalid/auth/callback"},
				"response_type":         {"code"},
				"scope":                 {"openid"},
				"state":                 {"fictional-state"},
				"code_challenge":        {challenge},
				"code_challenge_method": {"S256"},
			},
		},
		{
			name: "oversized state rejected cleanly",
			values: url.Values{
				"client_id":             {"sesame-mail"},
				"redirect_uri":          {"https://mail.example.invalid/auth/callback"},
				"response_type":         {"code"},
				"scope":                 {"openid"},
				"state":                 {strings.Repeat("s", 600)},
				"nonce":                 {"fictional-nonce"},
				"code_challenge":        {challenge},
				"code_challenge_method": {"S256"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, oidcprovider.PathAuthorize+"?"+tc.values.Encode(), nil)
			rec := httptest.NewRecorder()
			provider.Handler().ServeHTTP(rec, req)
			if rec.Code >= http.StatusInternalServerError {
				t.Fatalf("%s returned server error %d: %s", tc.name, rec.Code, rec.Body.String())
			}
			loc := rec.Header().Get("Location")
			if strings.HasPrefix(loc, "https://account.example.invalid/oauth/login") {
				t.Fatalf("%s unexpectedly reached login redirect %q", tc.name, loc)
			}
			if !strings.Contains(loc, "error=invalid_request") {
				t.Fatalf("%s expected invalid_request redirect, got status=%d loc=%q body=%q", tc.name, rec.Code, loc, rec.Body.String())
			}
		})
	}

	verifier, challenge2 := newPKCEPair(t)
	_, code := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid", challenge2, accountID, sessionID, 0)
	badStatus, badResp := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code, verifier+"wrong")
	if badStatus == http.StatusOK || badResp.AccessToken != "" {
		t.Fatalf("wrong PKCE verifier succeeded: status=%d", badStatus)
	}
	retryStatus, retryResp := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code, verifier)
	if retryStatus == http.StatusOK || retryResp.AccessToken != "" {
		t.Fatal("authorization code remained usable after failed PKCE attempt")
	}

	vSub, cSub := newPKCEPair(t)
	_, subCode := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid", cSub, accountID, sessionID, 0)
	wrongClientSt, _ := exchangeCode(provider, "sesame-notes", "fictional-notes-secret-1234567890", "https://mail.example.invalid/auth/callback", subCode, vSub)
	if wrongClientSt == http.StatusOK {
		t.Fatal("cross-client code substitution succeeded")
	}
	afterSubSt, _ := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", subCode, vSub)
	if afterSubSt == http.StatusOK {
		t.Fatal("code stayed valid after cross-client substitution attempt")
	}
}

func TestOIDCAuthCodeReplayConcurrentRaceAndRevocation(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &testClock{now: time.Now().UTC()}
	provider := newTestProvider(t, oidcprovider.NewPostgresBackend(store.DB()), "https://account.example.invalid", clock)
	accountID, _, sessionID := seedVerifiedAccount(t, store, "code-replay")
	verifier, challenge := newPKCEPair(t)
	_, code := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid offline_access", challenge, accountID, sessionID, 0)

	status, first := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code, verifier)
	if status != http.StatusOK || first.AccessToken == "" || first.RefreshToken == "" {
		t.Fatalf("first code exchange failed: status=%d err=%s", status, first.Error)
	}
	if _, err := provider.VerifyAccessToken(context.Background(), first.AccessToken, "sesame-mail"); err != nil {
		t.Fatalf("first access token should verify: %v", err)
	}

	replayStatus, replay := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code, verifier)
	if replayStatus == http.StatusOK || replay.AccessToken != "" {
		t.Fatalf("replayed auth code succeeded: status=%d", replayStatus)
	}
	if _, err := provider.VerifyAccessToken(context.Background(), first.AccessToken, "sesame-mail"); err == nil {
		t.Fatal("replayed auth code did not revoke previously issued access token")
	}
	refStatus, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", first.RefreshToken)
	if refStatus == http.StatusOK {
		t.Fatal("replayed auth code did not revoke previously issued refresh token")
	}

	verifier2, challenge2 := newPKCEPair(t)
	_, code2 := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid offline_access", challenge2, accountID, sessionID, 0)
	const workers = 6
	var wg sync.WaitGroup
	start := make(chan struct{})
	wins := make(chan tokenResponse, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			st, tok := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code2, verifier2)
			if st == http.StatusOK && tok.AccessToken != "" {
				wins <- tok
			}
		}()
	}
	close(start)
	wg.Wait()
	close(wins)
	if len(wins) > 1 {
		t.Fatalf("concurrent auth code race minted %d token sets, want at most 1", len(wins))
	}
	for win := range wins {
		if _, err := provider.VerifyAccessToken(context.Background(), win.AccessToken, "sesame-mail"); err == nil {
			t.Fatal("concurrent replay race did not revoke winning access token")
		}
		if st, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", win.RefreshToken); st == http.StatusOK {
			t.Fatal("concurrent replay race did not revoke winning refresh token")
		}
	}

	for _, tc := range []struct {
		name string
		hint string
		use  string
	}{
		{name: "revoke refresh with refresh hint", hint: "refresh_token", use: "refresh"},
		{name: "revoke refresh without hint", hint: "", use: "refresh"},
		{name: "revoke access token", hint: "access_token", use: "access"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, c := newPKCEPair(t)
			_, cd := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid offline_access", c, accountID, sessionID, 0)
			st, tok := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", cd, v)
			if st != http.StatusOK {
				t.Fatalf("exchange failed: %d", st)
			}
			target := tok.RefreshToken
			if tc.use == "access" {
				target = tok.AccessToken
			}
			if otherSt := revokeToken(provider, "sesame-notes", "fictional-notes-secret-1234567890", target, tc.hint); otherSt != http.StatusOK {
				t.Fatalf("cross-client revoke status = %d", otherSt)
			}
			if _, err := provider.VerifyAccessToken(context.Background(), tok.AccessToken, "sesame-mail"); err != nil {
				t.Fatalf("cross-client revoke killed another client's token: %v", err)
			}
			if ownSt := revokeToken(provider, "sesame-mail", "fictional-mail-secret-1234567890", target, tc.hint); ownSt != http.StatusOK {
				t.Fatalf("revoke status = %d", ownSt)
			}
			if _, err := provider.VerifyAccessToken(context.Background(), tok.AccessToken, "sesame-mail"); err == nil {
				t.Fatalf("%s did not revoke access token", tc.name)
			}
			if refSt, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tok.RefreshToken); refSt == http.StatusOK {
				t.Fatalf("%s did not revoke refresh token", tc.name)
			}
		})
	}
}

func TestOIDCAudiencePairwiseSubjectAndEntitlements(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &testClock{now: time.Now().UTC()}
	provider := newTestProvider(t, oidcprovider.NewPostgresBackend(store.DB()), "https://account.example.invalid", clock)
	accountID, _, sessionID := seedVerifiedAccount(t, store, "pairwise")
	if _, err := store.DB().ExecContext(context.Background(), `
		INSERT INTO sesame_licences (id, account_id, product, status, source, expires_at)
		VALUES ($1, $2, 'mail', 'active', 'manual', $3)
	`, "lic-mail-"+randomHex(t, 6), accountID, clock.Now().Add(24*time.Hour)); err != nil {
		t.Fatalf("insert mail licence: %v", err)
	}

	v1, c1 := newPKCEPair(t)
	_, code1 := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid email sesame:products", c1, accountID, sessionID, 0)
	st1, tok1 := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code1, v1)
	if st1 != http.StatusOK {
		t.Fatalf("mail exchange failed: %d", st1)
	}
	verifiedMail, err := provider.VerifyAccessToken(context.Background(), tok1.AccessToken, "sesame-mail")
	if err != nil {
		t.Fatalf("verify mail token: %v", err)
	}
	if verifiedMail.Subject == accountID || !strings.HasPrefix(verifiedMail.Subject, "sub_") {
		t.Fatalf("subject %q leaked raw account id %q", verifiedMail.Subject, accountID)
	}
	if len(verifiedMail.Entitlements) != 1 || verifiedMail.Entitlements[0] != "mail" {
		t.Fatalf("entitlements = %v, want [mail]", verifiedMail.Entitlements)
	}

	if _, err := provider.VerifyAccessToken(context.Background(), tok1.AccessToken, "sesame-notes"); err == nil {
		t.Fatal("mail token verified for wrong audience sesame-notes")
	}
	wrongIntrospect := introspectToken(provider, "sesame-notes", "fictional-notes-secret-1234567890", tok1.AccessToken)
	if active, _ := wrongIntrospect["active"].(bool); active {
		t.Fatal("introspection returned active=true for wrong audience")
	}
	rightIntrospect := introspectToken(provider, "sesame-mail", "fictional-mail-secret-1234567890", tok1.AccessToken)
	if active, _ := rightIntrospect["active"].(bool); !active {
		t.Fatalf("introspection returned active=false for owning audience: %v", rightIntrospect)
	}

	v2, c2 := newPKCEPair(t)
	_, code2 := startAndApproveAuthCode(t, provider, "sesame-notes", "https://notes.example.invalid/auth/callback", "openid", c2, accountID, sessionID, 0)
	st2, tok2 := exchangeCode(provider, "sesame-notes", "fictional-notes-secret-1234567890", "https://notes.example.invalid/auth/callback", code2, v2)
	if st2 != http.StatusOK {
		t.Fatalf("notes exchange failed: %d", st2)
	}
	verifiedNotes, err := provider.VerifyAccessToken(context.Background(), tok2.AccessToken, "sesame-notes")
	if err != nil {
		t.Fatalf("verify notes token: %v", err)
	}
	if verifiedNotes.Subject == verifiedMail.Subject {
		t.Fatalf("pairwise subject collided across apps: %q", verifiedNotes.Subject)
	}
}

func TestOIDCRefreshRotationConcurrencyScopeCapSuspensionAndSessionRevoke(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &testClock{now: time.Now().UTC()}
	provider := newTestProvider(t, oidcprovider.NewPostgresBackend(store.DB()), "https://account.example.invalid", clock)
	accountID, _, sessionID := seedVerifiedAccount(t, store, "refresh-reuse")

	v1, c1 := newPKCEPair(t)
	_, code1 := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid offline_access", c1, accountID, sessionID, 0)
	st1, tok1 := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code1, v1)
	if st1 != http.StatusOK {
		t.Fatalf("initial exchange failed: %d", st1)
	}

	escSt, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tok1.RefreshToken, "openid", "email")
	if escSt == http.StatusOK {
		t.Fatal("refresh token scope escalation succeeded")
	}

	crossRefSt, _ := exchangeRefresh(provider, "sesame-notes", "fictional-notes-secret-1234567890", tok1.RefreshToken)
	if crossRefSt == http.StatusOK {
		t.Fatal("cross-client refresh token substitution succeeded")
	}

	st2, tok2 := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tok1.RefreshToken)
	if st2 != http.StatusOK || tok2.RefreshToken == "" || tok2.RefreshToken == tok1.RefreshToken {
		t.Fatalf("refresh rotation failed: status=%d", st2)
	}

	reuseSt, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tok1.RefreshToken)
	if reuseSt == http.StatusOK {
		t.Fatal("reusing rotated refresh token succeeded")
	}
	afterReuseSt, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tok2.RefreshToken)
	if afterReuseSt == http.StatusOK {
		t.Fatal("refresh token family was not revoked after reuse detection")
	}
	if _, err := provider.VerifyAccessToken(context.Background(), tok2.AccessToken, "sesame-mail"); err == nil {
		t.Fatal("access token in family was not revoked after reuse detection")
	}

	vRace, cRace := newPKCEPair(t)
	_, codeRace := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid offline_access", cRace, accountID, sessionID, 0)
	stRace, tokRace := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", codeRace, vRace)
	if stRace != http.StatusOK {
		t.Fatalf("race setup exchange failed: %d", stRace)
	}
	const workers = 6
	var wg sync.WaitGroup
	start := make(chan struct{})
	wins := make(chan tokenResponse, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			st, tok := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tokRace.RefreshToken)
			if st == http.StatusOK && tok.RefreshToken != "" {
				wins <- tok
			}
		}()
	}
	close(start)
	wg.Wait()
	close(wins)
	if len(wins) > 1 {
		t.Fatalf("concurrent refresh race minted %d rotations, want at most 1", len(wins))
	}
	for win := range wins {
		if st, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", win.RefreshToken); st == http.StatusOK {
			t.Fatal("concurrent refresh race did not revoke winning refresh token")
		}
	}

	v3, c3 := newPKCEPair(t)
	_, code3 := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid offline_access", c3, accountID, sessionID, 0)
	st3, tok3 := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code3, v3)
	if st3 != http.StatusOK {
		t.Fatalf("second session exchange failed: %d", st3)
	}
	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = $1`, accountID); err != nil {
		t.Fatalf("suspend account: %v", err)
	}
	if _, err := provider.VerifyAccessToken(context.Background(), tok3.AccessToken, "sesame-mail"); err == nil {
		t.Fatal("access token remained valid after account suspension")
	}
	if st, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tok3.RefreshToken); st == http.StatusOK {
		t.Fatal("refresh token remained valid after account suspension")
	}
	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_accounts SET suspended_at = NULL WHERE id = $1`, accountID); err != nil {
		t.Fatalf("unsuspend account: %v", err)
	}

	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_accounts SET security_generation = security_generation + 1 WHERE id = $1`, accountID); err != nil {
		t.Fatalf("bump security_generation: %v", err)
	}
	if _, err := provider.VerifyAccessToken(context.Background(), tok3.AccessToken, "sesame-mail"); err == nil {
		t.Fatal("access token remained valid after password change security_generation bump")
	}
	if st, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tok3.RefreshToken); st == http.StatusOK {
		t.Fatal("refresh token remained valid after password change security_generation bump")
	}
	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_accounts SET security_generation = security_generation - 1 WHERE id = $1`, accountID); err != nil {
		t.Fatalf("restore security_generation: %v", err)
	}

	if err := store.DeleteSessionForAccount(context.Background(), accountID, sessionID); err != nil {
		t.Fatalf("delete session for account: %v", err)
	}
	if _, err := provider.VerifyAccessToken(context.Background(), tok3.AccessToken, "sesame-mail"); err == nil {
		t.Fatal("access token remained valid after single-session revocation")
	}
	if st, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tok3.RefreshToken); st == http.StatusOK {
		t.Fatal("refresh token remained valid after single-session revocation")
	}
}

func TestOIDCExpirationAbsoluteCapAndSessionLogoutBeforeExchange(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &testClock{now: time.Now().UTC()}
	provider := newTestProvider(t, oidcprovider.NewPostgresBackend(store.DB()), "https://account.example.invalid", clock)
	accountID, _, sessionID := seedVerifiedAccount(t, store, "expiry")

	v1, c1 := newPKCEPair(t)
	_, code1 := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid", c1, accountID, sessionID, 0)
	clock.Advance(oidcprovider.DefaultAuthRequestTTL + time.Minute)
	expiredCodeSt, _ := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code1, v1)
	if expiredCodeSt == http.StatusOK {
		t.Fatal("expired auth code succeeded")
	}

	v2, c2 := newPKCEPair(t)
	_, code2 := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid offline_access", c2, accountID, sessionID, 0)
	st2, tok2 := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code2, v2)
	if st2 != http.StatusOK {
		t.Fatalf("fresh exchange failed: %d", st2)
	}
	clock.Advance(oidcprovider.DefaultAccessTokenTTL + time.Minute)
	if _, err := provider.VerifyAccessToken(context.Background(), tok2.AccessToken, "sesame-mail"); err == nil {
		t.Fatal("expired access token verified")
	}

	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_sessions SET expires_at = $2 WHERE id = $1`, sessionID, clock.Now().Add(180*24*time.Hour)); err != nil {
		t.Fatalf("extend session for absolute cap check: %v", err)
	}
	curRefresh := tok2.RefreshToken
	for i := 0; i < 4; i++ {
		clock.Advance(20 * 24 * time.Hour)
		st, nextTok := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", curRefresh)
		if st != http.StatusOK || nextTok.RefreshToken == "" {
			t.Fatalf("sliding refresh %d before absolute cap failed: status=%d", i+1, st)
		}
		curRefresh = nextTok.RefreshToken
	}
	clock.Advance(15 * 24 * time.Hour)
	if st, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", curRefresh); st == http.StatusOK {
		t.Fatal("refresh token succeeded past absolute 90-day lifetime cap")
	}

	accountID2, _, sessionID2 := seedVerifiedAccount(t, store, "logout-before-code")
	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_sessions SET expires_at = $2 WHERE id = $1`, sessionID2, clock.Now().Add(time.Hour)); err != nil {
		t.Fatalf("align logout-before-code session clock: %v", err)
	}
	v3, c3 := newPKCEPair(t)
	_, code3 := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid", c3, accountID2, sessionID2, 0)
	if err := store.DeleteSessionForAccount(context.Background(), accountID2, sessionID2); err != nil {
		t.Fatalf("sign out session: %v", err)
	}
	logoutSt, _ := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code3, v3)
	if logoutSt == http.StatusOK {
		t.Fatal("auth code exchanged after backing session logged out")
	}
}

func TestOIDCAccessTokenRevokedOnAdminRevokeSuspendAndSessionExpiry(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	adminStore, err := admin.Open(context.Background(), testdb.URL(t), make([]byte, 32))
	if err != nil {
		t.Fatalf("open admin store: %v", err)
	}
	t.Cleanup(func() { _ = adminStore.Close() })

	clock := &testClock{now: time.Now().UTC()}
	provider := newTestProvider(t, oidcprovider.NewPostgresBackend(store.DB()), "https://account.example.invalid", clock)
	actor := admin.Account{Email: "operator@example.test", Role: "super_admin"}

	accRevoke, _, sessRevoke := seedVerifiedAccount(t, store, "admin-revoke")
	v1, c1 := newPKCEPair(t)
	_, code1 := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid offline_access", c1, accRevoke, sessRevoke, 0)
	st1, tok1 := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code1, v1)
	if st1 != http.StatusOK {
		t.Fatalf("admin revoke setup failed: %d", st1)
	}
	if err := adminStore.RevokeUserSessions(context.Background(), actor, accRevoke, "fictional-ip-hash"); err != nil {
		t.Fatalf("admin revoke sessions: %v", err)
	}
	if _, err := provider.VerifyAccessToken(context.Background(), tok1.AccessToken, "sesame-mail"); err == nil {
		t.Fatal("access token remained valid after admin RevokeUserSessions")
	}
	if st, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tok1.RefreshToken); st == http.StatusOK {
		t.Fatal("refresh token remained valid after admin RevokeUserSessions")
	}

	accSuspend, _, sessSuspend := seedVerifiedAccount(t, store, "admin-suspend")
	v2, c2 := newPKCEPair(t)
	_, code2 := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid offline_access", c2, accSuspend, sessSuspend, 0)
	st2, tok2 := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code2, v2)
	if st2 != http.StatusOK {
		t.Fatalf("admin suspend setup failed: %d", st2)
	}
	if err := adminStore.SetSuspended(context.Background(), actor, accSuspend, true, "abuse review", "fictional-ip-hash"); err != nil {
		t.Fatalf("admin suspend: %v", err)
	}
	if err := adminStore.SetSuspended(context.Background(), actor, accSuspend, false, "", "fictional-ip-hash"); err != nil {
		t.Fatalf("admin unsuspend: %v", err)
	}
	if _, err := provider.VerifyAccessToken(context.Background(), tok2.AccessToken, "sesame-mail"); err == nil {
		t.Fatal("old access token revived after suspend and unsuspend")
	}
	if st, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tok2.RefreshToken); st == http.StatusOK {
		t.Fatal("old refresh token revived after suspend and unsuspend")
	}

	accDelAll, _, sessDelAll := seedVerifiedAccount(t, store, "delete-all-sessions")
	v3, c3 := newPKCEPair(t)
	_, code3 := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid", c3, accDelAll, sessDelAll, 0)
	st3, tok3 := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code3, v3)
	if st3 != http.StatusOK {
		t.Fatalf("delete-all setup failed: %d", st3)
	}
	if err := store.DeleteAccountSessions(context.Background(), accDelAll); err != nil {
		t.Fatalf("DeleteAccountSessions: %v", err)
	}
	if _, err := provider.VerifyAccessToken(context.Background(), tok3.AccessToken, "sesame-mail"); err == nil {
		t.Fatal("access token remained valid after DeleteAccountSessions")
	}

	accExp, _, sessExp := seedVerifiedAccount(t, store, "natural-session-expiry")
	v4, c4 := newPKCEPair(t)
	_, code4 := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid", c4, accExp, sessExp, 0)
	st4, tok4 := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code4, v4)
	if st4 != http.StatusOK {
		t.Fatalf("session expiry setup failed: %d", st4)
	}
	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_sessions SET expires_at = $2 WHERE id = $1`, sessExp, clock.Now().Add(-time.Second)); err != nil {
		t.Fatalf("expire backing session: %v", err)
	}
	if _, err := provider.VerifyAccessToken(context.Background(), tok4.AccessToken, "sesame-mail"); err == nil {
		t.Fatal("access token remained valid after backing session expired naturally")
	}
}

func TestOIDCSelfHostedSQLiteCustomIssuerConcurrencyAndPurge(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var snapMu sync.RWMutex
	snapshot := oidcprovider.AccountSnapshot{
		ID:                 "selfhost-owner-1",
		Email:              "owner@selfhost.test",
		EmailVerified:      true,
		SecurityGeneration: 1,
		ActiveProducts:     []string{"mail", "sync"},
	}
	backend, err := oidcprovider.NewSQLiteBackend(db, func(_ context.Context, id string) (oidcprovider.AccountSnapshot, error) {
		snapMu.RLock()
		defer snapMu.RUnlock()
		if id != snapshot.ID {
			return oidcprovider.AccountSnapshot{}, oidcprovider.ErrAccountIneligible
		}
		return snapshot, nil
	})
	if err != nil {
		t.Fatalf("new sqlite backend: %v", err)
	}
	if err := backend.Init(context.Background()); err != nil {
		t.Fatalf("init sqlite backend: %v", err)
	}

	clock := &testClock{now: time.Now().UTC()}
	customIssuer := "http://127.0.0.1:9443"
	provider := newTestProvider(t, backend, customIssuer, clock)

	discReq := httptest.NewRequest(http.MethodGet, oidcprovider.PathDiscovery, nil)
	discRec := httptest.NewRecorder()
	provider.Handler().ServeHTTP(discRec, discReq)
	if discRec.Code != http.StatusOK {
		t.Fatalf("discovery status = %d", discRec.Code)
	}
	var discovery map[string]any
	if err := json.Unmarshal(discRec.Body.Bytes(), &discovery); err != nil {
		t.Fatalf("decode discovery: %v", err)
	}
	if discovery["issuer"] != customIssuer {
		t.Fatalf("discovery issuer = %v, want %s", discovery["issuer"], customIssuer)
	}
	if strings.Contains(discRec.Body.String(), "account.usesesame.app") {
		t.Fatal("self-hosted discovery unexpectedly referenced account.usesesame.app")
	}

	v, c := newPKCEPair(t)
	_, code := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid email offline_access sesame:products", c, snapshot.ID, "selfhost-sess-1", snapshot.SecurityGeneration)
	st, tok := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code, v)
	if st != http.StatusOK {
		t.Fatalf("self-host token exchange failed: %d", st)
	}
	for session, want := range map[string]bool{"selfhost-sess-1": true, "selfhost-sess-9": false} {
		if opened, err := backend.SessionHasOpenedClient(context.Background(), session, "sesame-mail"); err != nil || opened != want {
			t.Fatalf("session %s opened = %v, %v", session, opened, err)
		}
	}
	if opened, err := backend.SessionHasOpenedClient(context.Background(), "selfhost-sess-1", "sesame-other"); err != nil || opened {
		t.Fatalf("another client opened = %v, %v", opened, err)
	}
	verified, err := provider.VerifyAccessToken(context.Background(), tok.AccessToken, "sesame-mail")
	if err != nil {
		t.Fatalf("verify self-host token: %v", err)
	}
	if verified.Subject == snapshot.ID {
		t.Fatal("self-host subject leaked internal account id")
	}

	const workers = 6
	var wg sync.WaitGroup
	start := make(chan struct{})
	wins := make(chan tokenResponse, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rotSt, rotTok := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tok.RefreshToken)
			if rotSt == http.StatusOK && rotTok.RefreshToken != "" {
				wins <- rotTok
			}
		}()
	}
	close(start)
	wg.Wait()
	close(wins)
	if len(wins) > 1 {
		t.Fatalf("sqlite concurrent refresh minted %d rotations, want at most 1", len(wins))
	}
	for win := range wins {
		if st, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", win.RefreshToken); st == http.StatusOK {
			t.Fatal("sqlite concurrent refresh race did not revoke family")
		}
	}

	v2, c2 := newPKCEPair(t)
	_, code2 := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid offline_access", c2, snapshot.ID, "selfhost-sess-2", snapshot.SecurityGeneration)
	st2, tok2 := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code2, v2)
	if st2 != http.StatusOK {
		t.Fatalf("second sqlite exchange failed: %d", st2)
	}
	if revokeSt := revokeToken(provider, "sesame-mail", "fictional-mail-secret-1234567890", tok2.RefreshToken, "refresh_token"); revokeSt != http.StatusOK {
		t.Fatalf("sqlite revoke status = %d", revokeSt)
	}
	if _, err := provider.VerifyAccessToken(context.Background(), tok2.AccessToken, "sesame-mail"); err == nil {
		t.Fatal("sqlite revoke did not revoke access token")
	}

	clock.Advance(oidcprovider.DefaultAbsoluteRefreshTTL + time.Hour)
	if err := backend.PurgeExpired(context.Background(), clock.Now()); err != nil {
		t.Fatalf("sqlite purge expired: %v", err)
	}
	var remaining int
	if err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM sesame_selfhost_oidc_auth_requests) + (SELECT COUNT(*) FROM sesame_selfhost_oidc_refresh_tokens) + (SELECT COUNT(*) FROM sesame_selfhost_oidc_access_tokens)`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining sqlite rows: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("sqlite purge left %d expired rows", remaining)
	}
}
