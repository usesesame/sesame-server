package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	adminstore "usesesame.app/backend/internal/admin"
)

type billingFacts struct {
	Billing struct {
		Plan    map[string]any `json:"plan"`
		Refunds []struct {
			Action        string `json:"action"`
			AmountMinor   int64  `json:"amountMinor"`
			RefundPending bool   `json:"refundPending"`
		} `json:"refunds"`
		Invoices []struct {
			ID              string `json:"id"`
			Number          string `json:"number"`
			Status          string `json:"status"`
			AmountPaidMinor int64  `json:"amountPaidMinor"`
			Currency        string `json:"currency"`
		} `json:"invoices"`
		InvoicesUnavailable bool   `json:"invoicesUnavailable"`
		InvoicesProblem     string `json:"invoicesProblem"`
		Subscriptions       []struct {
			Status      string     `json:"status"`
			WithdrawnAt *time.Time `json:"withdrawnAt"`
		} `json:"subscriptions"`
		Refusals []struct {
			RefundPending bool `json:"refundPending"`
		} `json:"refusals"`
	} `json:"billing"`
}

func (e *billingEnv) billingFacts(actor adminstore.Account, accountID string) (*httptest.ResponseRecorder, billingFacts) {
	e.t.Helper()
	recorder := e.adminCall(actor, time.Now().UTC(), http.MethodGet, "/v1/admin/users/"+accountID+"/billing", nil)
	var facts billingFacts
	if recorder.Code == http.StatusOK {
		if err := json.Unmarshal(recorder.Body.Bytes(), &facts); err != nil {
			e.t.Fatalf("billing facts %s: %v", recorder.Body.String(), err)
		}
	}
	return recorder, facts
}

func TestTheConsoleShowsThePlanInvoicesAndRefundsWithoutCardData(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	support := env.seedAdmin("billing-facts-support", adminstore.RoleSupport)
	account, session := env.verifiedAccount("billing-facts-flow")
	env.subscribeAt(account, session, "sub_facts_flow", time.Now().UTC().Add(-30*24*time.Hour))
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", done.Code, done.Body.String())
	}
	recorder, facts := env.billingFacts(support, account.id)
	if recorder.Code != http.StatusOK {
		t.Fatalf("billing facts = %d %s", recorder.Code, recorder.Body.String())
	}
	if facts.Billing.Plan["state"] != "active" || facts.Billing.Plan["startedAt"] == nil || facts.Billing.Plan["currentPeriodEnd"] == nil {
		t.Fatalf("plan = %v", facts.Billing.Plan)
	}
	if len(facts.Billing.Refunds) != 1 || facts.Billing.Refunds[0].Action != "refund_keep" || facts.Billing.Refunds[0].AmountMinor != 1000 || facts.Billing.Refunds[0].RefundPending {
		t.Fatalf("refunds = %+v", facts.Billing.Refunds)
	}
	if len(facts.Billing.Invoices) != 1 || facts.Billing.Invoices[0].Number != "FIC-0001" || facts.Billing.Invoices[0].AmountPaidMinor != 1000 || facts.Billing.InvoicesUnavailable {
		t.Fatalf("invoices = %+v", facts.Billing.Invoices)
	}
	for _, leak := range []string{canaryBillingEmail, canaryName, canaryAddress, canaryCardNumber, "9995", "pi_", "ch_", "cus_"} {
		if strings.Contains(recorder.Body.String(), leak) {
			t.Fatalf("the billing facts hold %q: %s", leak, recorder.Body.String())
		}
	}
	if env.count(`SELECT COUNT(*) FROM sesame_admin_audit_log WHERE action = 'user.billing.read' AND target_id = $1 AND created_at >= $2`, account.id, env.started) != 1 {
		t.Fatalf("the billing read was not audited")
	}
	for _, table := range []string{"sesame_billing_subscriptions", "sesame_billing_customers", "sesame_billing_admin_refunds", "sesame_billing_pending_cancels", "sesame_billing_events"} {
		if env.count(`SELECT COUNT(*) FROM `+table+` AS t WHERE row_to_json(t)::text LIKE '%FIC-0001%'`) != 0 {
			t.Fatalf("an invoice from Stripe was stored in %s", table)
		}
	}
}

func TestTheBillingFactsNeedUsersReadAndAKnownAccount(t *testing.T) {
	env, _ := refundEnv(t, &transactionalRecordingSender{})
	ops := env.seedAdmin("billing-facts-ops", adminstore.RoleOps)
	readonly := env.seedAdmin("billing-facts-readonly", adminstore.RoleReadonly)
	account, _ := env.verifiedAccount("billing-facts-guarded")
	if refused, _ := env.billingFacts(ops, account.id); refused.Code != http.StatusForbidden {
		t.Fatalf("an ops admin = %d", refused.Code)
	}
	request := httptest.NewRequest(http.MethodGet, "/v1/admin/users/"+account.id+"/billing", nil)
	request.RemoteAddr = env.nextIP()
	request.Header.Set("Origin", "https://admin.example.invalid")
	anonymous := httptest.NewRecorder()
	env.handler.ServeHTTP(anonymous, request)
	if anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("no admin session = %d", anonymous.Code)
	}
	if missing, _ := env.billingFacts(readonly, "no-such-account"); missing.Code != http.StatusNotFound {
		t.Fatalf("an unknown account = %d", missing.Code)
	}
	recorder, facts := env.billingFacts(readonly, account.id)
	if recorder.Code != http.StatusOK || facts.Billing.Plan["state"] != "none" || len(facts.Billing.Invoices) != 0 {
		t.Fatalf("an account with no plan = %d %s", recorder.Code, recorder.Body.String())
	}
	if env.stripe.count(http.MethodGet, "/v1/invoices") != 0 {
		t.Fatalf("an account with no customer reached Stripe")
	}
}

func TestStoredBillingFactsStillShowWhenStripeIsDownOrInTheOtherMode(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-facts-outage")
	env.subscribeAt(account, session, "sub_facts_outage", time.Now().UTC().Add(-time.Hour))
	if withdrawn := env.web(http.MethodPost, "/v1/account/billing/withdraw", session, nil); withdrawn.Code != http.StatusAccepted {
		t.Fatalf("withdraw = %d", withdrawn.Code)
	}
	env.stripe.setDown(true)
	recorder, facts := env.billingFacts(admin, account.id)
	if recorder.Code != http.StatusOK || !facts.Billing.InvoicesUnavailable || facts.Billing.Plan["withdrawnAt"] == nil {
		t.Fatalf("billing facts during an outage = %d %s", recorder.Code, recorder.Body.String())
	}
	env.stripe.setDown(false)
	env.stripe.liveInvoices.Store(true)
	if _, facts := env.billingFacts(admin, account.id); !facts.Billing.InvoicesUnavailable || len(facts.Billing.Invoices) != 0 {
		t.Fatalf("invoices of the other mode were shown: %+v", facts.Billing.Invoices)
	}
}

func TestAFailedPaymentShowsWhenItFailedAndWhenGraceEnds(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-facts-due")
	env.subscribe(account, session, "sub_facts_due")
	env.stripe.setSubscription("sub_facts_due", fakeSubscription{Status: "past_due", Account: account.id, Customer: "cus_facts_due", PeriodEnd: time.Now().UTC().Add(30 * 24 * time.Hour), LatestInvoice: "in_facts_due"})
	if hook := env.webhook("evt_facts_due", "invoice.payment_failed", "invoice", "in_facts_due", "", time.Now()); hook.Code != http.StatusOK {
		t.Fatalf("webhook = %d", hook.Code)
	}
	_, facts := env.billingFacts(admin, account.id)
	if facts.Billing.Plan["state"] != "payment_due" || facts.Billing.Plan["firstFailureAt"] == nil || facts.Billing.Plan["graceEndsAt"] == nil {
		t.Fatalf("plan with a failed payment = %v", facts.Billing.Plan)
	}
}

func TestTheAdminSeesEveryWithdrawalAndRefusalAndTheInvoicesOfEachSubscription(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-facts-history")
	env.subscribeAt(account, session, "sub_facts_history_a", time.Now().UTC().Add(-time.Hour))
	if withdrawn := env.web(http.MethodPost, "/v1/account/billing/withdraw", session, nil); withdrawn.Code != http.StatusAccepted {
		t.Fatalf("withdraw = %d", withdrawn.Code)
	}
	if hook := env.webhook("evt_facts_history_a", "customer.subscription.deleted", "subscription", "sub_facts_history_a", "", time.Now()); hook.Code != http.StatusOK {
		t.Fatalf("webhook = %d", hook.Code)
	}
	env.subscribeAt(account, session, "sub_facts_history_b", time.Now().UTC().Add(-time.Minute))
	if _, err := env.db.Exec(`DELETE FROM sesame_billing_customers WHERE account_id = $1`, account.id); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`INSERT INTO sesame_billing_refusals (provider_subscription_id, account_id, livemode, created_at) VALUES ('sub_facts_history_refused', $1, FALSE, NOW() - INTERVAL '40 days')`, account.id); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`INSERT INTO sesame_billing_subscriptions (provider_subscription_id, provider, account_id, livemode, status) VALUES ('sub_facts_history_live', 'stripe', $1, TRUE, 'active')`, account.id); err != nil {
		t.Fatal(err)
	}
	recorder, facts := env.billingFacts(admin, account.id)
	if recorder.Code != http.StatusOK {
		t.Fatalf("billing facts = %d %s", recorder.Code, recorder.Body.String())
	}
	if len(facts.Billing.Subscriptions) != 2 {
		t.Fatalf("subscriptions of this mode = %+v", facts.Billing.Subscriptions)
	}
	withdrawals := 0
	for _, item := range facts.Billing.Subscriptions {
		if item.WithdrawnAt != nil {
			withdrawals++
		}
	}
	if withdrawals != 1 || len(facts.Billing.Refusals) != 1 {
		t.Fatalf("the earlier withdrawal or the old refusal is missing: %s", recorder.Body.String())
	}
	if len(facts.Billing.Invoices) != 2 || facts.Billing.InvoicesUnavailable {
		t.Fatalf("invoices of both subscriptions without a customer row = %+v", facts.Billing.Invoices)
	}
	if facts.Billing.Plan["state"] != "active" || facts.Billing.Plan["withdrawUntil"] == nil {
		t.Fatalf("the current plan = %v", facts.Billing.Plan)
	}
}

func TestEachInvoiceProblemIsNamed(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-facts-problems")
	env.subscribeAt(account, session, "sub_facts_problems", time.Now().UTC().Add(-time.Hour))
	for _, tc := range []struct {
		name, want string
		set, unset func()
	}{
		{"a refused key", "key_refused", func() { env.stripe.invoicesRefused.Store(true) }, func() { env.stripe.invoicesRefused.Store(false) }},
		{"the other mode", "other_mode", func() { env.stripe.liveInvoices.Store(true) }, func() { env.stripe.liveInvoices.Store(false) }},
		{"a malformed invoice", "invalid", func() { env.stripe.badInvoiceNumbers.Store(true) }, func() { env.stripe.badInvoiceNumbers.Store(false) }},
		{"an outage", "unreachable", func() { env.stripe.setDown(true) }, func() { env.stripe.setDown(false) }},
		{"an unknown subscription", "refused", func() { env.stripe.invoicesMissing.Store(true) }, func() { env.stripe.invoicesMissing.Store(false) }},
		{"a revoked key", "key_refused", func() { env.stripe.invoicesRevoked.Store(true) }, func() { env.stripe.invoicesRevoked.Store(false) }},
		{"an unreadable body", "invalid", func() { env.stripe.invoicesGarbled.Store(true) }, func() { env.stripe.invoicesGarbled.Store(false) }},
	} {
		tc.set()
		_, facts := env.billingFacts(admin, account.id)
		tc.unset()
		if !facts.Billing.InvoicesUnavailable || facts.Billing.InvoicesProblem != tc.want || facts.Billing.Plan["state"] != "active" {
			t.Fatalf("%s gave %q", tc.name, facts.Billing.InvoicesProblem)
		}
	}
}

func TestASlowStripeKeepsTheStoredFactsWithinTheBudget(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-facts-slow")
	env.subscribeAt(account, session, "sub_facts_slow", time.Now().UTC().Add(-time.Hour))
	env.stripe.invoiceDelay.Store(int64(10 * time.Second))
	started := time.Now()
	recorder, facts := env.billingFacts(admin, account.id)
	env.stripe.invoiceDelay.Store(0)
	if recorder.Code != http.StatusOK || !facts.Billing.InvoicesUnavailable || time.Since(started) > 8*time.Second {
		t.Fatalf("a slow Stripe = %d after %s: %s", recorder.Code, time.Since(started), recorder.Body.String())
	}
}

func TestReadingBillingFactsHasABudgetPerAdmin(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, _ := env.verifiedAccount("billing-facts-budget")
	if _, err := env.db.Exec(`DELETE FROM sesame_rate_limits WHERE key LIKE '%admin-billing-read%'`); err != nil {
		t.Fatal(err)
	}
	last := 0
	for range 61 {
		recorder, _ := env.billingFacts(admin, account.id)
		last = recorder.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("the 61st read in a minute = %d", last)
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_rate_limits WHERE key LIKE '%admin-billing-read%'`); err != nil {
		t.Fatal(err)
	}
}

func TestTheCurrentPlansInvoicesAreAlwaysListed(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-facts-current-first")
	env.subscribeAt(account, session, "sub_facts_current", time.Now().UTC().Add(-time.Hour))
	if _, err := env.db.Exec(`UPDATE sesame_billing_subscriptions SET updated_at = NOW() - INTERVAL '30 days' WHERE provider_subscription_id = 'sub_facts_current'`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"sub_facts_old_a", "sub_facts_old_b", "sub_facts_old_c"} {
		if _, err := env.db.Exec(`INSERT INTO sesame_billing_subscriptions (provider_subscription_id, provider, account_id, livemode, status) VALUES ($1, 'stripe', $2, FALSE, 'canceled')`, id, account.id); err != nil {
			t.Fatal(err)
		}
	}
	_, facts := env.billingFacts(admin, account.id)
	if len(facts.Billing.Invoices) != 1 || facts.Billing.InvoicesUnavailable {
		t.Fatalf("the current plan's invoice is missing: %+v %s", facts.Billing.Invoices, facts.Billing.InvoicesProblem)
	}
}
