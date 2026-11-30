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
			Action      string `json:"action"`
			AmountMinor int64  `json:"amountMinor"`
		} `json:"refunds"`
		Invoices []struct {
			ID              string `json:"id"`
			Number          string `json:"number"`
			Status          string `json:"status"`
			AmountPaidMinor int64  `json:"amountPaidMinor"`
			Currency        string `json:"currency"`
		} `json:"invoices"`
		InvoicesUnavailable bool `json:"invoicesUnavailable"`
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
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "Fictional goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", done.Code, done.Body.String())
	}
	recorder, facts := env.billingFacts(support, account.id)
	if recorder.Code != http.StatusOK {
		t.Fatalf("billing facts = %d %s", recorder.Code, recorder.Body.String())
	}
	if facts.Billing.Plan["state"] != "active" || facts.Billing.Plan["startedAt"] == nil || facts.Billing.Plan["currentPeriodEnd"] == nil {
		t.Fatalf("plan = %v", facts.Billing.Plan)
	}
	if len(facts.Billing.Refunds) != 1 || facts.Billing.Refunds[0].Action != "refund_keep" || facts.Billing.Refunds[0].AmountMinor != 1000 {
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
