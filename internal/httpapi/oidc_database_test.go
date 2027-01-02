package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/oidcprovider"
	"usesesame.app/backend/internal/testdb"
)

func newOIDCHTTPTestEnv(t *testing.T) (http.Handler, *accounts.PostgresStore, *oidcprovider.Provider) {
	t.Helper()
	store := testdb.Open(t, accounts.Open)
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate signing key: %v", err)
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
		Issuer:        "https://account.example.invalid",
		LoginBaseURL:  "https://account.example.invalid/oauth/login",
		SigningKey:    priv,
		SigningKeyID:  "fictional-http-key-1",
		SubjectPepper: pepper,
		CryptoKey:     cryptoKey,
		Clients: []oidcprovider.ClientConfig{
			{
				ID:           "sesame-mail",
				RedirectURIs: []string{"https://mail.example.invalid/auth/callback"},
				SecretHash:   oidcprovider.HashSecret("fictional-mail-http-secret-12345"),
			},
			{
				ID:           "sesame-other",
				RedirectURIs: []string{"https://other.example.invalid/auth/callback"},
				SecretHash:   oidcprovider.HashSecret("fictional-other-http-secret-12345"),
			},
		},
		Backend: oidcprovider.NewPostgresBackend(store.DB()),
	})
	if err != nil {
		t.Fatalf("new oidc provider: %v", err)
	}
	handler := New(Config{
		DeploymentProfile: DeploymentProfileProject,
		AllowedOrigin:     "https://account.example.invalid",
		MailOrigin:        "https://mail.example.invalid",
		WebBaseURL:        "https://account.example.invalid",
		SessionSecure:     true,
		Accounts:          store,
		OIDC:              provider,
	})
	return handler, store, provider
}

func seedSessionCookies(t *testing.T, handler http.Handler, store *accounts.PostgresStore, label string) (string, string, []*http.Cookie, string) {
	t.Helper()
	ctx := context.Background()
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("rand: %v", err)
	}
	email := label + "-" + base64.RawURLEncoding.EncodeToString(raw) + "@example.test"
	hash, err := accounts.HashPassword("fictional-http-oidc-pw-1234")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	token, tokenHash, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatalf("session token: %v", err)
	}
	user, err := store.Register(ctx, email, hash, tokenHash, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := store.DB().ExecContext(ctx, `UPDATE sesame_accounts SET email_verified_at = NOW(), mail_invited = TRUE WHERE id = $1`, user.ID); err != nil {
		t.Fatalf("verify: %v", err)
	}
	csrfReq := httptest.NewRequest(http.MethodGet, "/v1/auth/csrf", nil)
	csrfReq.Header.Set("Origin", "https://account.example.invalid")
	csrfRec := httptest.NewRecorder()
	handler.ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusOK {
		t.Fatalf("csrf status = %d", csrfRec.Code)
	}
	var csrfBody struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(csrfRec.Body.Bytes(), &csrfBody); err != nil {
		t.Fatalf("decode csrf: %v", err)
	}
	cookies := append([]*http.Cookie{{Name: "__Host-" + sessionCookieName, Value: token}}, csrfRec.Result().Cookies()...)
	return user.ID, email, cookies, csrfBody.Token
}

func TestOIDCHTTPEndToEndSecurityBoundaries(t *testing.T) {
	handler, store, provider := newOIDCHTTPTestEnv(t)
	aliceID, aliceEmail, aliceCookies, aliceCSRF := seedSessionCookies(t, handler, store, "alice")
	_, _, bobCookies, _ := seedSessionCookies(t, handler, store, "bob")

	discReq := httptest.NewRequest(http.MethodGet, oidcprovider.PathDiscovery, nil)
	discReq.Header.Set("Origin", "https://evil.example.invalid")
	discRec := httptest.NewRecorder()
	handler.ServeHTTP(discRec, discReq)
	if discRec.Code != http.StatusOK {
		t.Fatalf("discovery status = %d", discRec.Code)
	}
	if discRec.Header().Get("Access-Control-Allow-Origin") != "" || discRec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("discovery reflected cross-origin CORS headers: ACAO=%q ACAC=%q", discRec.Header().Get("Access-Control-Allow-Origin"), discRec.Header().Get("Access-Control-Allow-Credentials"))
	}

	rawVerifier := make([]byte, 32)
	if _, err := rand.Read(rawVerifier); err != nil {
		t.Fatalf("verifier: %v", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(rawVerifier)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authQuery := url.Values{
		"client_id":             {"sesame-mail"},
		"redirect_uri":          {"https://mail.example.invalid/auth/callback"},
		"response_type":         {"code"},
		"scope":                 {"openid email offline_access"},
		"state":                 {"fictional-http-state"},
		"nonce":                 {"fictional-http-nonce"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	authReq := httptest.NewRequest(http.MethodGet, oidcprovider.PathAuthorize+"?"+authQuery.Encode(), nil)
	authRec := httptest.NewRecorder()
	handler.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusFound {
		t.Fatalf("authorize status = %d: %s", authRec.Code, authRec.Body.String())
	}
	loginLoc, err := url.Parse(authRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse login redirect: %v", err)
	}
	requestID := loginLoc.Query().Get("id")

	unapprovedCB := httptest.NewRequest(http.MethodGet, oidcprovider.PathCallback+"?id="+url.QueryEscape(requestID), nil)
	for _, c := range aliceCookies {
		unapprovedCB.AddCookie(c)
	}
	unapprovedCBRec := httptest.NewRecorder()
	handler.ServeHTTP(unapprovedCBRec, unapprovedCB)
	if unapprovedCBRec.Code == http.StatusFound {
		t.Fatal("interrupted unapproved sign-in unexpectedly completed callback")
	}

	inspectReq := httptest.NewRequest(http.MethodGet, "/v1/account/oidc/requests/"+requestID, nil)
	inspectReq.Header.Set("Origin", "https://account.example.invalid")
	for _, c := range aliceCookies {
		inspectReq.AddCookie(c)
	}
	inspectRec := httptest.NewRecorder()
	handler.ServeHTTP(inspectRec, inspectReq)
	if inspectRec.Code != http.StatusOK {
		t.Fatalf("inspect status = %d: %s", inspectRec.Code, inspectRec.Body.String())
	}

	badOriginApprove := httptest.NewRequest(http.MethodPost, "/v1/account/oidc/approve", bytes.NewBufferString(`{"requestId":"`+requestID+`"}`))
	badOriginApprove.Header.Set("Origin", "https://evil.example.invalid")
	badOriginApprove.Header.Set("X-Sesame-CSRF", aliceCSRF)
	for _, c := range aliceCookies {
		badOriginApprove.AddCookie(c)
	}
	badOriginRec := httptest.NewRecorder()
	handler.ServeHTTP(badOriginRec, badOriginApprove)
	if badOriginRec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin approve status = %d, want 403", badOriginRec.Code)
	}

	approveReq := httptest.NewRequest(http.MethodPost, "/v1/account/oidc/approve", bytes.NewBufferString(`{"requestId":"`+requestID+`"}`))
	approveReq.Header.Set("Content-Type", "application/json")
	approveReq.Header.Set("Origin", "https://account.example.invalid")
	approveReq.Header.Set("X-Sesame-CSRF", aliceCSRF)
	for _, c := range aliceCookies {
		approveReq.AddCookie(c)
	}
	approveRec := httptest.NewRecorder()
	handler.ServeHTTP(approveRec, approveReq)
	if approveRec.Code != http.StatusOK {
		t.Fatalf("approve status = %d: %s", approveRec.Code, approveRec.Body.String())
	}
	var approveBody struct {
		RedirectURL string `json:"redirectUrl"`
	}
	decodeBody(t, approveRec, &approveBody)
	parsedCB, err := url.Parse(approveBody.RedirectURL)
	if err != nil {
		t.Fatalf("parse callback url: %v", err)
	}
	cbPath := parsedCB.Path + "?" + parsedCB.RawQuery

	bobCBReq := httptest.NewRequest(http.MethodGet, cbPath, nil)
	bobCBReq.Header.Set("Origin", "https://evil.example.invalid")
	for _, c := range bobCookies {
		bobCBReq.AddCookie(c)
	}
	bobCBRec := httptest.NewRecorder()
	handler.ServeHTTP(bobCBRec, bobCBReq)
	if bobCBRec.Code != http.StatusForbidden {
		t.Fatalf("login-CSRF callback by Bob status = %d, want 403", bobCBRec.Code)
	}
	if bobCBRec.Header().Get("Access-Control-Allow-Origin") != "" || bobCBRec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatal("callback reflected cross-origin CORS headers")
	}

	aliceCBReq := httptest.NewRequest(http.MethodGet, cbPath, nil)
	for _, c := range aliceCookies {
		aliceCBReq.AddCookie(c)
	}
	aliceCBRec := httptest.NewRecorder()
	handler.ServeHTTP(aliceCBRec, aliceCBReq)
	if aliceCBRec.Code != http.StatusFound {
		t.Fatalf("Alice callback status = %d: %s", aliceCBRec.Code, aliceCBRec.Body.String())
	}
	dupCBReq := httptest.NewRequest(http.MethodGet, cbPath, nil)
	for _, c := range aliceCookies {
		dupCBReq.AddCookie(c)
	}
	dupCBRec := httptest.NewRecorder()
	handler.ServeHTTP(dupCBRec, dupCBReq)
	if dupCBRec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate callback status = %d, want 400 (loc=%q body=%q)", dupCBRec.Code, dupCBRec.Header().Get("Location"), dupCBRec.Body.String())
	}

	codeLoc, err := url.Parse(aliceCBRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse code redirect: %v", err)
	}
	code := codeLoc.Query().Get("code")

	tokenForm := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {"https://mail.example.invalid/auth/callback"},
		"code_verifier": {verifier},
	}
	tokenReq := httptest.NewRequest(http.MethodPost, oidcprovider.PathGrant, strings.NewReader(tokenForm.Encode()))
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenReq.Header.Set("Origin", "https://evil.example.invalid")
	tokenReq.SetBasicAuth("sesame-mail", "fictional-mail-http-secret-12345")
	tokenRec := httptest.NewRecorder()
	handler.ServeHTTP(tokenRec, tokenReq)
	if tokenRec.Code != http.StatusOK {
		t.Fatalf("token status = %d: %s", tokenRec.Code, tokenRec.Body.String())
	}
	if tokenRec.Header().Get("Access-Control-Allow-Origin") != "" || tokenRec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatal("token endpoint reflected cross-origin CORS headers")
	}
	var tokenBody struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	decodeBody(t, tokenRec, &tokenBody)

	desktopReq := httptest.NewRequest(http.MethodGet, "/v1/desktop/status", nil)
	desktopReq.Header.Set("Authorization", "Sesame "+tokenBody.AccessToken)
	desktopRec := httptest.NewRecorder()
	handler.ServeHTTP(desktopRec, desktopReq)
	if desktopRec.Code == http.StatusOK {
		t.Fatal("OIDC access token was accepted on desktop route")
	}

	uiReq := httptest.NewRequest(http.MethodGet, oidcprovider.PathUserInfo, nil)
	uiReq.Header.Set("Authorization", "Bearer "+tokenBody.AccessToken)
	uiRec := httptest.NewRecorder()
	handler.ServeHTTP(uiRec, uiReq)
	if uiRec.Code != http.StatusOK {
		t.Fatalf("userinfo status = %d: %s", uiRec.Code, uiRec.Body.String())
	}
	var uiBody struct {
		Sub           string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
	}
	decodeBody(t, uiRec, &uiBody)
	if uiBody.Email != aliceEmail || !uiBody.EmailVerified || uiBody.Sub == aliceID || !strings.HasPrefix(uiBody.Sub, "sub_") {
		t.Fatalf("unexpected userinfo: %+v", uiBody)
	}

	if _, err := provider.VerifyAccessToken(context.Background(), tokenBody.AccessToken, "sesame-mail"); err != nil {
		t.Fatalf("verify access token: %v", err)
	}

	logoutReq := httptest.NewRequest(http.MethodPost, "/v1/auth/logout", nil)
	logoutReq.Header.Set("Origin", "https://account.example.invalid")
	logoutReq.Header.Set("X-Sesame-CSRF", aliceCSRF)
	for _, c := range aliceCookies {
		logoutReq.AddCookie(c)
	}
	logoutRec := httptest.NewRecorder()
	handler.ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d: %s", logoutRec.Code, logoutRec.Body.String())
	}

	uiAfterLogout := httptest.NewRequest(http.MethodGet, oidcprovider.PathUserInfo, nil)
	uiAfterLogout.Header.Set("Authorization", "Bearer "+tokenBody.AccessToken)
	uiAfterLogoutRec := httptest.NewRecorder()
	handler.ServeHTTP(uiAfterLogoutRec, uiAfterLogout)
	if uiAfterLogoutRec.Code == http.StatusOK {
		t.Fatal("userinfo stayed active after POST /v1/auth/logout")
	}

	disabledHandler := New(Config{
		DeploymentProfile: DeploymentProfileProject,
		AllowedOrigin:     "https://account.example.invalid",
		Accounts:          store,
	})
	discDisabled := httptest.NewRequest(http.MethodGet, oidcprovider.PathDiscovery, nil)
	discDisabledRec := httptest.NewRecorder()
	disabledHandler.ServeHTTP(discDisabledRec, discDisabled)
	if discDisabledRec.Code != http.StatusNotFound {
		t.Fatalf("disabled oidc discovery status = %d, want 404", discDisabledRec.Code)
	}

	mailDisc := httptest.NewRequest(http.MethodGet, oidcprovider.PathDiscovery, nil)
	mailDisc.Header.Set("Origin", "https://mail.example.invalid")
	mailDiscRec := httptest.NewRecorder()
	handler.ServeHTTP(mailDiscRec, mailDisc)
	if mailDiscRec.Code != http.StatusOK || mailDiscRec.Header().Get("Access-Control-Allow-Origin") != "https://mail.example.invalid" || mailDiscRec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("mail origin discovery CORS mismatch: status=%d allow=%q creds=%q", mailDiscRec.Code, mailDiscRec.Header().Get("Access-Control-Allow-Origin"), mailDiscRec.Header().Get("Access-Control-Allow-Credentials"))
	}

	mailTokenOpt := httptest.NewRequest(http.MethodOptions, oidcprovider.PathGrant, nil)
	mailTokenOpt.Header.Set("Origin", "https://mail.example.invalid")
	mailTokenOptRec := httptest.NewRecorder()
	handler.ServeHTTP(mailTokenOptRec, mailTokenOpt)
	if mailTokenOptRec.Code != http.StatusNoContent || mailTokenOptRec.Header().Get("Access-Control-Allow-Origin") != "https://mail.example.invalid" || mailTokenOptRec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("mail origin token preflight mismatch: status=%d allow=%q creds=%q", mailTokenOptRec.Code, mailTokenOptRec.Header().Get("Access-Control-Allow-Origin"), mailTokenOptRec.Header().Get("Access-Control-Allow-Credentials"))
	}

	introspectOpt := httptest.NewRequest(http.MethodOptions, oidcprovider.PathIntrospect, nil)
	introspectOpt.Header.Set("Origin", "https://mail.example.invalid")
	introspectOptRec := httptest.NewRecorder()
	handler.ServeHTTP(introspectOptRec, introspectOpt)
	if introspectOptRec.Code != http.StatusForbidden {
		t.Fatalf("introspect preflight status = %d, want 403", introspectOptRec.Code)
	}

	evilTokenOpt := httptest.NewRequest(http.MethodOptions, oidcprovider.PathGrant, nil)
	evilTokenOpt.Header.Set("Origin", "https://evil.example.invalid")
	evilTokenOptRec := httptest.NewRecorder()
	handler.ServeHTTP(evilTokenOptRec, evilTokenOpt)
	if evilTokenOptRec.Code != http.StatusForbidden {
		t.Fatalf("evil origin token preflight status = %d, want 403", evilTokenOptRec.Code)
	}

	callbackOpt := httptest.NewRequest(http.MethodOptions, oidcprovider.PathCallback, nil)
	callbackOpt.Header.Set("Origin", "https://mail.example.invalid")
	callbackOptRec := httptest.NewRecorder()
	handler.ServeHTTP(callbackOptRec, callbackOpt)
	if callbackOptRec.Code != http.StatusForbidden {
		t.Fatalf("callback preflight status = %d, want 403", callbackOptRec.Code)
	}
}
