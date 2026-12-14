package oidcprovider_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/oidcprovider"
	"usesesame.app/backend/internal/testdb"
)

func signInClaims(t *testing.T, provider *oidcprovider.Provider, accountID, sessionID, scope string) map[string]map[string]any {
	t.Helper()
	verifier, challenge := newPKCEPair(t)
	_, code := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", scope, challenge, accountID, sessionID, 0)
	status, tokens := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code, verifier)
	if status != http.StatusOK {
		t.Fatalf("exchange status = %d, error %q", status, tokens.Error)
	}
	return map[string]map[string]any{
		"id token":      idTokenClaims(t, tokens.IDToken),
		"userinfo":      userinfoClaims(t, provider, tokens.AccessToken),
		"introspection": introspectToken(provider, "sesame-mail", "fictional-mail-secret-1234567890", tokens.AccessToken),
	}
}

func TestPreferredUsernameFollowsTheProfileScopeAndTheUsername(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &testClock{now: time.Now().UTC()}
	backend := oidcprovider.NewPostgresBackend(store.DB())
	provider := newTestProvider(t, backend, "https://account.example.invalid", clock)
	limited := newTestProvider(t, backend, "https://account.example.invalid", clock, func(config *oidcprovider.Config) {
		config.Clients[0].AllowedScopes = []string{oidcprovider.ScopeOpenID, oidcprovider.ScopeEmail}
	})
	listed := newTestProvider(t, backend, "https://account.example.invalid", clock, func(config *oidcprovider.Config) {
		config.Clients[0].AllowedScopes = []string{oidcprovider.ScopeOpenID, oidcprovider.ScopeEmail, oidcprovider.ScopeProfile}
	})

	username := "fictional-pref-" + randomHex(t, 4)
	namedID, namedSession := seedOIDCAccount(t, store, username, "", false)
	emailAddress := "oidc-pref-" + randomHex(t, 4) + "@example.invalid"
	emailID, emailSession := seedOIDCAccount(t, store, "", emailAddress, true)

	for _, tc := range []struct {
		name      string
		provider  *oidcprovider.Provider
		accountID string
		sessionID string
		scope     string
		want      string
		wantEmail string
	}{
		{name: "a username account with the profile scope", provider: provider, accountID: namedID, sessionID: namedSession, scope: "openid email profile", want: username},
		{name: "a username account without the profile scope", provider: provider, accountID: namedID, sessionID: namedSession, scope: "openid email"},
		{name: "an email account with the profile scope", provider: provider, accountID: emailID, sessionID: emailSession, scope: "openid email profile", wantEmail: emailAddress},
		{name: "a client that does not allow the profile scope", provider: limited, accountID: namedID, sessionID: namedSession, scope: "openid email profile"},
		{name: "a client that lists the profile scope", provider: listed, accountID: namedID, sessionID: namedSession, scope: "openid email profile", want: username},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for source, claims := range signInClaims(t, tc.provider, tc.accountID, tc.sessionID, tc.scope) {
				got, present := claims["preferred_username"]
				if tc.want == "" && present {
					t.Fatalf("%s carries preferred_username %v", source, got)
				}
				if tc.want != "" && got != tc.want {
					t.Fatalf("%s preferred_username = %v, want %q", source, got, tc.want)
				}
				if source == "id token" {
					continue
				}
				if email, _ := claims["email"].(string); email != tc.wantEmail {
					t.Fatalf("%s email = %q, want %q", source, email, tc.wantEmail)
				}
			}
		})
	}
}

func TestDiscoveryListsTheProfileScopeAndItsClaim(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &testClock{now: time.Now().UTC()}
	provider := newTestProvider(t, oidcprovider.NewPostgresBackend(store.DB()), "https://account.example.invalid", clock)
	rec := httptest.NewRecorder()
	provider.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, oidcprovider.PathDiscovery, nil))
	var document struct {
		Scopes []string `json:"scopes_supported"`
		Claims []string `json:"claims_supported"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &document); err != nil {
		t.Fatalf("parse discovery: %v", err)
	}
	if !slices.Contains(document.Scopes, "profile") || !slices.Contains(document.Claims, "preferred_username") {
		t.Fatalf("discovery scopes %v, claims %v", document.Scopes, document.Claims)
	}
}
