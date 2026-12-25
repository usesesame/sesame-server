package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

func (e *billingEnv) expectPlan(account syncHostAccount, state string) desktopSyncPlan {
	e.t.Helper()
	answer := e.desktopAccountOf(account.token)
	if answer.Email != account.id+"@example.invalid" {
		e.t.Fatalf("email = %q", answer.Email)
	}
	if answer.Sync.State != state {
		e.t.Fatalf("plan state = %q, want %q", answer.Sync.State, state)
	}
	allowedStates := map[string]bool{"active": true, "included": true}
	refusedStates := map[string]bool{"none": true, "ended": true, "email_unverified": true}
	uploads := e.canUpload(account)
	if allowedStates[state] && !uploads || refusedStates[state] && uploads {
		e.t.Fatalf("the desktop reads %q while the upload check says %v", state, uploads)
	}
	return answer.Sync
}

func TestADesktopReadsItsAccountEmailAndEachSyncPlanState(t *testing.T) {
	env := newBillingEnv(t)

	granted := env.newAccount("desktop-plan-granted", true)
	env.expectPlan(granted, "included")

	unverified := env.newAccount("desktop-plan-unverified", false)
	env.expectPlan(unverified, "email_unverified")

	free, freeSession := env.verifiedAccount("desktop-plan-free")
	env.expectPlan(free, "none")
	if started := env.web(http.MethodPost, "/v1/account/billing/checkout", freeSession, map[string]string{"interval": "yearly"}); started.Code != http.StatusOK {
		t.Fatalf("checkout = %d", started.Code)
	}
	env.expectPlan(free, "none")

	paying, payingSession := env.verifiedAccount("desktop-plan-paying")
	env.subscribe(paying, payingSession, "sub_desktop_plan")
	active := env.expectPlan(paying, "active")
	if active.Interval != "monthly" || active.RenewsAt == nil || active.EndsAt != nil || time.Until(*active.RenewsAt) < 29*24*time.Hour {
		t.Fatalf("active plan = %+v", active)
	}

	periodEnd := time.Now().UTC().Add(20 * 24 * time.Hour)
	env.stripe.setSubscription("sub_desktop_plan", fakeSubscription{Status: "active", Account: paying.id, Customer: "cus_desktop_plan", PeriodEnd: periodEnd, CancelAtEnd: true, LatestInvoice: "in_desktop_plan"})
	if recorder := env.webhook("evt_desktop_plan_cancel", "customer.subscription.updated", "subscription", "sub_desktop_plan", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatalf("cancel at period end = %d %s", recorder.Code, recorder.Body.String())
	}
	ending := env.expectPlan(paying, "active")
	if ending.EndsAt == nil || ending.RenewsAt != nil || ending.EndsAt.Sub(periodEnd).Abs() > time.Second {
		t.Fatalf("a plan that ends at the period end = %+v", ending)
	}

	env.stripe.setSubscription("sub_desktop_plan", fakeSubscription{Status: "past_due", Account: paying.id, Customer: "cus_desktop_plan", PeriodEnd: periodEnd, LatestInvoice: "in_desktop_plan"})
	if recorder := env.webhook("evt_desktop_plan_failed", "invoice.payment_failed", "invoice", "in_desktop_plan", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatalf("payment failed = %d %s", recorder.Code, recorder.Body.String())
	}
	due := env.expectPlan(paying, "payment_due")
	if due.GraceEndsAt == nil || time.Until(*due.GraceEndsAt) < 71*time.Hour || !env.canUpload(paying) {
		t.Fatalf("a failed payment inside the grace period = %+v", due)
	}
	if _, err := env.db.Exec(`UPDATE sesame_billing_subscriptions SET first_failure_at = NOW() - INTERVAL '73 hours' WHERE provider_subscription_id = 'sub_desktop_plan'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE sesame_licences SET grace_ends_at = NOW() - INTERVAL '1 hour' WHERE account_id = $1 AND status = 'grace_period'`, paying.id); err != nil {
		t.Fatal(err)
	}
	overdue := env.expectPlan(paying, "payment_due")
	if overdue.GraceEndsAt == nil || time.Until(*overdue.GraceEndsAt) > 0 || env.canUpload(paying) {
		t.Fatalf("a failed payment after the grace period = %+v", overdue)
	}

	env.stripe.setSubscription("sub_desktop_plan", fakeSubscription{Status: "canceled", Account: paying.id, Customer: "cus_desktop_plan", PeriodEnd: time.Now().UTC().Add(-time.Hour), LatestInvoice: "in_desktop_plan"})
	if recorder := env.webhook("evt_desktop_plan_deleted", "customer.subscription.deleted", "subscription", "sub_desktop_plan", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatalf("cancelled = %d %s", recorder.Code, recorder.Body.String())
	}
	env.expectPlan(paying, "ended")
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

func TestAGrantedLicenceBesideAFailedPaymentReadsAsIncluded(t *testing.T) {
	env := newBillingEnv(t)
	tester, session := env.verifiedAccount("desktop-plan-granted-payer")
	if _, err := env.db.Exec(`INSERT INTO sesame_licences (id, account_id, product, status, source) VALUES ($1, $2, 'sync', 'active', 'manual')`, tester.id+"-granted", tester.id); err != nil {
		t.Fatal(err)
	}
	env.subscribe(tester, session, "sub_desktop_granted")
	env.stripe.setSubscription("sub_desktop_granted", fakeSubscription{Status: "past_due", Account: tester.id, Customer: "cus_desktop_granted", PeriodEnd: time.Now().UTC().Add(30 * 24 * time.Hour), LatestInvoice: "in_desktop_granted"})
	if recorder := env.webhook("evt_desktop_granted_failed", "invoice.payment_failed", "invoice", "in_desktop_granted", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatalf("payment failed = %d %s", recorder.Code, recorder.Body.String())
	}
	if _, err := env.db.Exec(`UPDATE sesame_licences SET grace_ends_at = NOW() - INTERVAL '1 hour' WHERE account_id = $1 AND status = 'grace_period'`, tester.id); err != nil {
		t.Fatal(err)
	}
	if !env.canUpload(tester) {
		t.Fatalf("the granted licence stopped allowing Sync")
	}
	env.expectPlan(tester, "included")

	ending := env.newAccount("desktop-plan-grant-ending", true)
	if _, err := env.db.Exec(`UPDATE sesame_licences SET expires_at = NOW() + INTERVAL '7 days' WHERE account_id = $1`, ending.id); err != nil {
		t.Fatal(err)
	}
	if plan := env.expectPlan(ending, "included"); plan.EndsAt == nil || time.Until(*plan.EndsAt) < 6*24*time.Hour {
		t.Fatalf("a grant that ends next week = %+v", plan)
	}
	if plan := env.expectPlan(env.newAccount("desktop-plan-grant-open", true), "included"); plan.EndsAt != nil {
		t.Fatalf("a grant with no end = %+v", plan)
	}
}

func TestOnlyALiveGrantedLicenceHidesAFailedPayment(t *testing.T) {
	env := newBillingEnv(t)
	for _, grant := range []struct {
		name   string
		status string
		expiry string
	}{
		{"expired", "active", "NOW() - INTERVAL '1 hour'"},
		{"revoked", "revoked", "NULL"},
		{"none", "", ""},
	} {
		payer, session := env.verifiedAccount("desktop-plan-grant-" + grant.name)
		if grant.status != "" {
			if _, err := env.db.Exec(`INSERT INTO sesame_licences (id, account_id, product, status, source, expires_at) VALUES ($1, $2, 'sync', $3, 'manual', `+grant.expiry+`)`, payer.id+"-grant", payer.id, grant.status); err != nil {
				t.Fatalf("%s grant: %v", grant.name, err)
			}
		}
		subscription := "sub_desktop_grant_" + grant.name
		env.subscribe(payer, session, subscription)
		env.stripe.setSubscription(subscription, fakeSubscription{Status: "past_due", Account: payer.id, Customer: "cus_desktop_grant_" + grant.name, PeriodEnd: time.Now().UTC().Add(30 * 24 * time.Hour), LatestInvoice: "in_desktop_grant_" + grant.name})
		if recorder := env.webhook("evt_desktop_grant_"+grant.name, "invoice.payment_failed", "invoice", "in_desktop_grant_"+grant.name, "", time.Now()); recorder.Code != http.StatusOK {
			t.Fatalf("%s payment failed = %d %s", grant.name, recorder.Code, recorder.Body.String())
		}
		if plan := env.expectPlan(payer, "payment_due"); plan.GraceEndsAt == nil {
			t.Fatalf("%s grant: no grace end in %+v", grant.name, plan)
		}
	}

	early, earlySession := env.verifiedAccount("desktop-plan-grant-early")
	env.subscribe(early, earlySession, "sub_desktop_grant_early")
	if _, err := env.db.Exec(`UPDATE sesame_billing_subscriptions SET status = 'past_due' WHERE provider_subscription_id = 'sub_desktop_grant_early'`); err != nil {
		t.Fatal(err)
	}
	if !env.canUpload(early) {
		t.Fatalf("an active billing licence stopped uploads")
	}
	env.expectPlan(early, "payment_due")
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

func TestAHostedServiceWithNoBillingStillAnswersFromSyncAccess(t *testing.T) {
	unbilled := newSyncHostEnv(t, func(config *Config) { config.DeploymentProfile = DeploymentProfileProject })
	granted := unbilled.newAccount("desktop-plan-unbilled", true)
	if answer := unbilled.desktopAccountOf(granted.token); answer.Sync.State != "included" || answer.Sync.Interval != "" {
		t.Fatalf("a hosted service with no billing = %+v", answer)
	}
	unverified := unbilled.newAccount("desktop-plan-unbilled-new", false)
	if answer := unbilled.desktopAccountOf(unverified.token); answer.Sync.State != "email_unverified" {
		t.Fatalf("an unverified account with no billing = %+v", answer)
	}
}

type failingDesktopAccountStore struct {
	*accounts.PostgresStore
	failLookup  bool
	failAccess  bool
	failGranted bool
}

func (s *failingDesktopAccountStore) GrantedSyncLicence(ctx context.Context, id string) (bool, *time.Time, error) {
	if s.failGranted {
		return false, nil, errFictionalStoreOutage
	}
	return s.PostgresStore.GrantedSyncLicence(ctx, id)
}

func (s *failingDesktopAccountStore) FindByID(ctx context.Context, id string) (accounts.User, string, error) {
	if s.failLookup {
		return accounts.User{}, "", errFictionalStoreOutage
	}
	return s.PostgresStore.FindByID(ctx, id)
}

func (s *failingDesktopAccountStore) SyncAccess(ctx context.Context, id string) (accounts.SyncAccess, error) {
	if s.failAccess {
		return accounts.SyncAccess{}, errFictionalStoreOutage
	}
	return s.PostgresStore.SyncAccess(ctx, id)
}

func TestTheDesktopAccountRouteSaysUnavailableWhenAReadFails(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("desktop-plan-outage")
	env.subscribe(account, session, "sub_desktop_outage")
	for name, store := range map[string]*failingDesktopAccountStore{
		"the account lookup":  {PostgresStore: env.accounts, failLookup: true},
		"the Sync access":     {PostgresStore: env.accounts, failAccess: true},
		"the granted licence": {PostgresStore: env.accounts, failGranted: true},
	} {
		config := env.config
		config.Accounts = store
		recorder := env.desktopAccountRequest(New(config), http.MethodGet, account.token, env.nextIP(), nil)
		if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), "desktop_account_unavailable") || strings.Contains(recorder.Body.String(), "@") || strings.Contains(recorder.Body.String(), "state") {
			t.Fatalf("%s failing = %d %s", name, recorder.Code, recorder.Body.String())
		}
	}
	if _, err := env.db.Exec(`ALTER TABLE sesame_billing_subscriptions RENAME TO sesame_billing_subscriptions_hidden`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := env.db.Exec(`ALTER TABLE sesame_billing_subscriptions_hidden RENAME TO sesame_billing_subscriptions`); err != nil {
			t.Error(err)
		}
	})
	if recorder := env.desktopAccountRequest(env.handler, http.MethodGet, account.token, env.nextIP(), nil); recorder.Code != http.StatusServiceUnavailable || strings.Contains(recorder.Body.String(), "@") {
		t.Fatalf("the plan read failing = %d %s", recorder.Code, recorder.Body.String())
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
