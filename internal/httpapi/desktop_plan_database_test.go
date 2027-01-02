package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"usesesame.app/backend/internal/accounts"
)

type desktopAccountAnswer struct {
	Billing  *bool           `json:"billing"`
	Email    string          `json:"email"`
	Username *string         `json:"username"`
	Sync     desktopSyncPlan `json:"sync"`
}

func (e *syncHostEnv) desktopAccountRequest(handler http.Handler, method, token, remote string, headers map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	request := httptest.NewRequest(method, "/v1/desktop/account", nil)
	request.RemoteAddr = remote
	if token != "" {
		request.Header.Set("Authorization", "Sesame "+token)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func (e *syncHostEnv) desktopAccountOf(token string) desktopAccountAnswer {
	e.t.Helper()
	recorder := e.desktopAccountRequest(e.handler, http.MethodGet, token, e.nextIP(), nil)
	if recorder.Code != http.StatusOK {
		e.t.Fatalf("desktop account = %d %s", recorder.Code, recorder.Body.String())
	}
	for _, leaked := range []string{"sub_", "cus_", "price_", "cs_", "password", "hash"} {
		if strings.Contains(recorder.Body.String(), leaked) {
			e.t.Fatalf("the desktop account answer holds %q: %s", leaked, recorder.Body.String())
		}
	}
	var answer desktopAccountAnswer
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		e.t.Fatal(err)
	}
	return answer
}

func TestADesktopReadsThatSyncIsIncludedWithEveryConfirmedAccount(t *testing.T) {
	env := newBillingEnv(t)
	unconfirmed := env.newAccount("desktop-plan-unconfirmed", false)
	free, _ := env.verifiedAccount("desktop-plan-free")
	lapsed, _ := env.verifiedAccount("desktop-plan-lapsed")
	if _, err := env.db.Exec(`INSERT INTO sesame_licences (id, account_id, product, status, source, expires_at) VALUES ($1, $2, 'sync', 'active', 'manual', NOW() - INTERVAL '1 hour')`, lapsed.id+"-l", lapsed.id); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		account syncHostAccount
		state   string
		uploads bool
	}{{unconfirmed, "email_unverified", false}, {free, "included", true}, {lapsed, "included", true}} {
		if state := env.desktopAccountOf(check.account.token).Sync.State; state != check.state {
			t.Fatalf("%s reads %q, want %q", check.account.id, state, check.state)
		}
		if _, _, uploads := env.authenticate("upload", check.account.token, env.nextIP()); uploads != check.uploads {
			t.Fatalf("%s uploads = %v while the desktop reads %q", check.account.id, uploads, check.state)
		}
	}
}

func TestTheDesktopAccountRouteAnswersOnlyALinkedDesktopAboutItsOwnAccount(t *testing.T) {
	env := newBillingEnv(t)
	alpha := env.newAccount("desktop-plan-alpha", true)
	beta, _ := env.verifiedAccount("desktop-plan-beta")

	for name, token := range map[string]string{"no token": "", "an unknown token": "fictional-unknown-desktop-token"} {
		recorder := env.desktopAccountRequest(env.handler, http.MethodGet, token, env.nextIP(), nil)
		if recorder.Code != http.StatusUnauthorized || strings.Contains(recorder.Body.String(), "@") {
			t.Fatalf("%s = %d %s", name, recorder.Code, recorder.Body.String())
		}
	}
	malformed := httptest.NewRequest(http.MethodGet, "/v1/desktop/account", nil)
	malformed.RemoteAddr = env.nextIP()
	malformed.Header.Set("Authorization", "Bearer "+alpha.token)
	if recorder := httptest.NewRecorder(); func() bool {
		env.handler.ServeHTTP(recorder, malformed)
		return recorder.Code != http.StatusUnauthorized
	}() {
		t.Fatalf("a malformed authorization header = %d", recorder.Code)
	}

	asking := env.desktopAccountRequest(env.handler, http.MethodGet, alpha.token, env.nextIP(), map[string]string{"X-Sesame-Account": beta.id})
	if !strings.Contains(asking.Body.String(), alpha.id+"@example.invalid") || strings.Contains(asking.Body.String(), beta.id) {
		t.Fatalf("a request that names another account = %s", asking.Body.String())
	}
	if answer := env.desktopAccountOf(beta.token); answer.Email != beta.id+"@example.invalid" {
		t.Fatalf("the second desktop read %q", answer.Email)
	}

	if _, err := env.db.Exec(`UPDATE sesame_accounts SET suspended_at = NOW() WHERE id = $1`, alpha.id); err != nil {
		t.Fatal(err)
	}
	if recorder := env.desktopAccountRequest(env.handler, http.MethodGet, alpha.token, env.nextIP(), nil); recorder.Code != http.StatusLocked || strings.Contains(recorder.Body.String(), "@") {
		t.Fatalf("a suspended account = %d %s", recorder.Code, recorder.Body.String())
	}
	if _, err := env.db.Exec(`UPDATE sesame_accounts SET suspended_at = NULL WHERE id = $1`, alpha.id); err != nil {
		t.Fatal(err)
	}

	if _, err := env.db.Exec(`UPDATE sesame_desktop_connections SET expires_at = NOW() - INTERVAL '1 minute' WHERE device_id = $1`, beta.deviceID); err != nil {
		t.Fatal(err)
	}
	if recorder := env.desktopAccountRequest(env.handler, http.MethodGet, beta.token, env.nextIP(), nil); recorder.Code != http.StatusUnauthorized || strings.Contains(recorder.Body.String(), "@") {
		t.Fatalf("an expired desktop = %d %s", recorder.Code, recorder.Body.String())
	}
	if _, err := env.db.Exec(`UPDATE sesame_desktop_connections SET expires_at = NOW() + INTERVAL '1 day' WHERE device_id = $1`, beta.deviceID); err != nil {
		t.Fatal(err)
	}

	if err := env.accounts.RevokeDesktopConnectionForAccount(context.Background(), alpha.id, alpha.deviceID); err != nil {
		t.Fatal(err)
	}
	if recorder := env.desktopAccountRequest(env.handler, http.MethodGet, alpha.token, env.nextIP(), nil); recorder.Code != http.StatusUnauthorized || strings.Contains(recorder.Body.String(), "@") {
		t.Fatalf("a revoked desktop = %d %s", recorder.Code, recorder.Body.String())
	}

	if posted := env.desktopAccountRequest(env.handler, http.MethodPost, beta.token, env.nextIP(), nil); posted.Code != http.StatusMethodNotAllowed {
		t.Fatalf("a POST = %d", posted.Code)
	}

	browser := map[string]string{"Origin": syncHostTestOrigin}
	status := httptest.NewRequest(http.MethodGet, "/v1/desktop/status", nil)
	status.RemoteAddr = env.nextIP()
	status.Header.Set("Authorization", "Sesame "+beta.token)
	status.Header.Set("Origin", syncHostTestOrigin)
	statusAnswer := httptest.NewRecorder()
	env.handler.ServeHTTP(statusAnswer, status)
	fromBrowser := env.desktopAccountRequest(env.handler, http.MethodGet, beta.token, env.nextIP(), browser)
	if fromBrowser.Code != statusAnswer.Code || fromBrowser.Header().Get("Access-Control-Allow-Origin") != statusAnswer.Header().Get("Access-Control-Allow-Origin") || fromBrowser.Header().Get("Access-Control-Allow-Credentials") != statusAnswer.Header().Get("Access-Control-Allow-Credentials") {
		t.Fatalf("a browser request = %d, the status route answers %d", fromBrowser.Code, statusAnswer.Code)
	}
}

func TestTheDesktopAccountRouteHasItsOwnRateLimit(t *testing.T) {
	env := newBillingEnv(t)
	account := env.newAccount("desktop-plan-limit", true)
	statusRemote := env.nextIP()
	for range 60 {
		status := httptest.NewRequest(http.MethodGet, "/v1/desktop/status", nil)
		status.RemoteAddr = statusRemote
		status.Header.Set("Authorization", "Sesame "+account.token)
		recorder := httptest.NewRecorder()
		env.handler.ServeHTTP(recorder, status)
	}
	if recorder := env.desktopAccountRequest(env.handler, http.MethodGet, account.token, statusRemote, nil); recorder.Code != http.StatusOK {
		t.Fatalf("the account route after the status budget was spent = %d %s", recorder.Code, recorder.Body.String())
	}
	remote := env.nextIP()
	for range 60 {
		if recorder := env.desktopAccountRequest(env.handler, http.MethodGet, account.token, remote, nil); recorder.Code != http.StatusOK {
			t.Fatalf("a request inside the limit = %d %s", recorder.Code, recorder.Body.String())
		}
	}
	limited := env.desktopAccountRequest(env.handler, http.MethodGet, account.token, remote, nil)
	if limited.Code != http.StatusTooManyRequests || strings.Contains(limited.Body.String(), "@") {
		t.Fatalf("the 61st request = %d %s", limited.Code, limited.Body.String())
	}
}

func TestTheDesktopAccountRouteExistsOnlyOnTheHostedService(t *testing.T) {
	operator := newSyncHostEnv(t)
	account := operator.newAccount("desktop-plan-operator", true)
	if recorder := operator.desktopAccountRequest(operator.handler, http.MethodGet, account.token, operator.nextIP(), nil); recorder.Code != http.StatusNotFound || strings.Contains(recorder.Body.String(), "@") {
		t.Fatalf("the operator profile = %d %s", recorder.Code, recorder.Body.String())
	}
}

type failingDesktopAccountStore struct {
	*accounts.PostgresStore
	failLookup bool
	failAccess bool
}

func (s *failingDesktopAccountStore) FindByID(ctx context.Context, id string) (accounts.User, string, error) {
	if s.failLookup {
		return accounts.User{}, "", errFictionalStoreOutage
	}
	return s.PostgresStore.FindByID(ctx, id)
}

func (s *failingDesktopAccountStore) SyncAllowed(ctx context.Context, id string) (bool, error) {
	if s.failAccess {
		return false, errFictionalStoreOutage
	}
	return s.PostgresStore.SyncAllowed(ctx, id)
}

func TestTheDesktopAccountRouteSaysUnavailableWhenAReadFails(t *testing.T) {
	env := newBillingEnv(t)
	account, _ := env.verifiedAccount("desktop-plan-outage")
	for name, store := range map[string]*failingDesktopAccountStore{
		"the account lookup": {PostgresStore: env.accounts, failLookup: true},
		"the Sync access":    {PostgresStore: env.accounts, failAccess: true},
	} {
		config := env.config
		config.Accounts = store
		recorder := env.desktopAccountRequest(New(config), http.MethodGet, account.token, env.nextIP(), nil)
		if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), "desktop_account_unavailable") || strings.Contains(recorder.Body.String(), "@") || strings.Contains(recorder.Body.String(), "state") {
			t.Fatalf("%s failing = %d %s", name, recorder.Code, recorder.Body.String())
		}
	}
}

func TestTheDesktopAccountAnswerNamesAUsernameAccountAndOnlyItsConfirmedEmail(t *testing.T) {
	env := newBillingEnv(t)
	email := env.newAccount("desktop-plan-email", true)
	named := env.newAccount("desktop-plan-named", true)
	if answer := env.desktopAccountOf(email.token); answer.Username != nil || answer.Email != email.id+"@example.invalid" {
		t.Fatalf("an email account read username %v and email %q", answer.Username, answer.Email)
	}
	if _, err := env.db.Exec(`UPDATE sesame_accounts SET username = 'desktop-named', email_verified_at = NULL WHERE id = $1`, named.id); err != nil {
		t.Fatal(err)
	}
	answer := env.desktopAccountOf(named.token)
	if answer.Username == nil || *answer.Username != "desktop-named" || answer.Email != "" {
		t.Fatalf("a username account with an unconfirmed email read username %v and email %q", answer.Username, answer.Email)
	}
	if _, err := env.db.Exec(`UPDATE sesame_accounts SET email_verified_at = NOW() WHERE id = $1`, named.id); err != nil {
		t.Fatal(err)
	}
	answer = env.desktopAccountOf(named.token)
	if answer.Username == nil || *answer.Username != "desktop-named" || answer.Email != named.id+"@example.invalid" {
		t.Fatalf("a username account with a confirmed email read username %v and email %q", answer.Username, answer.Email)
	}
}

func TestADesktopReadsWhetherBillingIsOn(t *testing.T) {
	t.Run("on", func(t *testing.T) {
		env := newBillingEnv(t)
		account := env.newAccount("desktop-billing-on", true)
		if answer := env.desktopAccountOf(account.token); answer.Billing == nil || !*answer.Billing {
			t.Fatalf("billing with payments on = %v, want true", answer.Billing)
		}
	})
	t.Run("off", func(t *testing.T) {
		env := newSyncHostEnv(t, func(config *Config) { config.DeploymentProfile = DeploymentProfileProject })
		account := env.newAccount("desktop-billing-off", true)
		if answer := env.desktopAccountOf(account.token); answer.Billing == nil || *answer.Billing {
			t.Fatalf("billing with payments off = %v, want false", answer.Billing)
		}
	})
}
