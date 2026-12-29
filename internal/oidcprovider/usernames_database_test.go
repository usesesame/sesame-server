package oidcprovider_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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

func seedOIDCAccount(t *testing.T, store *accounts.PostgresStore, username, email string, emailVerified bool) (string, string) {
	t.Helper()
	ctx := context.Background()
	accountID := randomHex(t, 16)
	var name, contact any
	if username != "" {
		name = username
	}
	if email != "" {
		contact = email
	}
	if _, err := store.DB().ExecContext(ctx, `
		INSERT INTO sesame_accounts (id, username, email, password_hash, email_verified_at)
		VALUES ($1, $2, $3, 'fictional-oidc-hash', CASE WHEN $4::boolean THEN NOW() ELSE NULL END)
	`, accountID, name, contact, emailVerified); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		_, _ = store.DB().ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, accountID)
	})
	_, tokenHash, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatalf("session token: %v", err)
	}
	if err := store.CreateSession(ctx, accountID, 0, tokenHash, time.Now().UTC().Add(time.Hour), "Browser"); err != nil {
		t.Fatalf("create session: %v", err)
	}
	var sessionID string
	if err := store.DB().QueryRowContext(ctx, `SELECT id FROM sesame_sessions WHERE token_hash = $1`, tokenHash).Scan(&sessionID); err != nil {
		t.Fatalf("load session id: %v", err)
	}
	return accountID, sessionID
}

func authorizeOnly(t *testing.T, provider *oidcprovider.Provider, challenge string) string {
	t.Helper()
	query := url.Values{
		"client_id":             {"sesame-mail"},
		"redirect_uri":          {"https://mail.example.invalid/auth/callback"},
		"response_type":         {"code"},
		"scope":                 {"openid email"},
		"state":                 {"fictional-state-789"},
		"nonce":                 {"fictional-nonce-789"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	rec := httptest.NewRecorder()
	provider.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, oidcprovider.PathAuthorize+"?"+query.Encode(), nil))
	location, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || location.Query().Get("id") == "" {
		t.Fatalf("authorize status = %d, location %q", rec.Code, rec.Header().Get("Location"))
	}
	return location.Query().Get("id")
}

func idTokenClaims(t *testing.T, token string) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("id token has %d parts", len(parts))
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode id token: %v", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatalf("parse id token: %v", err)
	}
	return claims
}

func userinfoClaims(t *testing.T, provider *oidcprovider.Provider, accessToken string) map[string]any {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, oidcprovider.PathUserInfo, nil)
	request.Header.Set("Authorization", "Bearer "+accessToken)
	rec := httptest.NewRecorder()
	provider.Handler().ServeHTTP(rec, request)
	if rec.Code != http.StatusOK {
		t.Fatalf("userinfo status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var claims map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &claims); err != nil {
		t.Fatalf("parse userinfo: %v", err)
	}
	return claims
}

func TestOIDCSignsInAUsernameAccountWithoutSendingAnEmail(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &testClock{now: time.Now().UTC()}
	provider := newTestProvider(t, oidcprovider.NewPostgresBackend(store.DB()), "https://account.example.invalid", clock)

	for _, tc := range []struct {
		name  string
		email string
	}{
		{name: "no contact address"},
		{name: "an unverified contact address", email: "oidc-contact-" + randomHex(t, 4) + "@example.invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accountID, sessionID := seedOIDCAccount(t, store, "fictional-oidc-"+randomHex(t, 4), tc.email, false)
			verifier, challenge := newPKCEPair(t)
			_, code := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid email offline_access", challenge, accountID, sessionID, 0)
			status, tokens := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code, verifier)
			if status != http.StatusOK {
				t.Fatalf("exchange status = %d, error %q", status, tokens.Error)
			}
			for source, claims := range map[string]map[string]any{
				"id token":      idTokenClaims(t, tokens.IDToken),
				"userinfo":      userinfoClaims(t, provider, tokens.AccessToken),
				"introspection": introspectToken(provider, "sesame-mail", "fictional-mail-secret-1234567890", tokens.AccessToken),
			} {
				if _, ok := claims["email"]; ok {
					t.Fatalf("%s carries an email for a username account: %v", source, claims)
				}
				if _, ok := claims["email_verified"]; ok {
					t.Fatalf("%s carries email_verified for a username account: %v", source, claims)
				}
			}
			if tokens.RefreshToken == "" {
				t.Fatal("no refresh token was issued")
			}
			status, refreshed := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tokens.RefreshToken)
			if status != http.StatusOK || refreshed.AccessToken == "" {
				t.Fatalf("refresh status = %d, error %q", status, refreshed.Error)
			}
		})
	}
}

func TestOIDCRefusesAnUnverifiedEmailAccount(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &testClock{now: time.Now().UTC()}
	backend := oidcprovider.NewPostgresBackend(store.DB())
	provider := newTestProvider(t, backend, "https://account.example.invalid", clock)
	accountID, sessionID := seedOIDCAccount(t, store, "", "oidc-unverified-"+randomHex(t, 4)+"@example.invalid", false)

	_, challenge := newPKCEPair(t)
	requestID := authorizeOnly(t, provider, challenge)
	if _, err := provider.ApproveAuthRequest(context.Background(), requestID, accountID, sessionID, 0, time.Now().UTC()); err == nil {
		t.Fatal("an unverified email account approved a sign-in")
	}
	if _, err := backend.LookupAccountSnapshot(context.Background(), accountID, clock.Now()); !errors.Is(err, oidcprovider.ErrAccountIneligible) {
		t.Fatalf("snapshot = %v, want ineligible", err)
	}
}

func TestOIDCTokensStopWorkingWhenTheAccountIsNoLongerReady(t *testing.T) {
	store := testdb.Open(t, accounts.Open)
	clock := &testClock{now: time.Now().UTC()}
	provider := newTestProvider(t, oidcprovider.NewPostgresBackend(store.DB()), "https://account.example.invalid", clock)
	accountID, sessionID := seedOIDCAccount(t, store, "", "oidc-unready-"+randomHex(t, 4)+"@example.invalid", true)

	verifier, challenge := newPKCEPair(t)
	_, code := startAndApproveAuthCode(t, provider, "sesame-mail", "https://mail.example.invalid/auth/callback", "openid email offline_access", challenge, accountID, sessionID, 0)
	status, tokens := exchangeCode(provider, "sesame-mail", "fictional-mail-secret-1234567890", "https://mail.example.invalid/auth/callback", code, verifier)
	if status != http.StatusOK {
		t.Fatalf("exchange status = %d, error %q", status, tokens.Error)
	}
	if _, err := store.DB().ExecContext(context.Background(), `UPDATE sesame_accounts SET email_verified_at = NULL WHERE id = $1`, accountID); err != nil {
		t.Fatalf("clear verification: %v", err)
	}
	request := httptest.NewRequest(http.MethodGet, oidcprovider.PathUserInfo, nil)
	request.Header.Set("Authorization", "Bearer "+tokens.AccessToken)
	rec := httptest.NewRecorder()
	provider.Handler().ServeHTTP(rec, request)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "access token is invalid or revoked") {
		t.Fatalf("userinfo for an account that is not ready = %d: %s", rec.Code, rec.Body.String())
	}
	if active, _ := introspectToken(provider, "sesame-mail", "fictional-mail-secret-1234567890", tokens.AccessToken)["active"].(bool); active {
		t.Fatal("introspection called the token active for an account that is not ready")
	}
	if status, _ := exchangeRefresh(provider, "sesame-mail", "fictional-mail-secret-1234567890", tokens.RefreshToken); status == http.StatusOK {
		t.Fatal("refresh worked for an account that is not ready")
	}
}
