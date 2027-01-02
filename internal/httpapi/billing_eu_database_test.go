package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCheckoutOffersOnlyTheYearlyPriceAndAsksForTheBillingAddress(t *testing.T) {
	env := newBillingEnv(t)
	_, session := env.verifiedAccount("billing-eu-yearly")
	for _, interval := range []string{"monthly", "weekly", ""} {
		refused := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": interval})
		if refused.Code != http.StatusBadRequest || !strings.Contains(refused.Body.String(), "billing_interval_not_offered") {
			t.Fatalf("a %q checkout = %d %s", interval, refused.Code, refused.Body.String())
		}
	}
	if env.stripe.count(http.MethodPost, "/v1/checkout/sessions") != 0 {
		t.Fatalf("a refused interval reached Stripe")
	}
	started := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	if started.Code != http.StatusOK {
		t.Fatalf("a yearly checkout = %d %s", started.Code, started.Body.String())
	}
	form := env.stripe.requests[len(env.stripe.requests)-1].Form
	if form.Get("line_items[0][price]") != "price_fictionalYearly" || form.Get("billing_address_collection") != "required" || form.Get("payment_method_types[0]") != "card" || form.Has("managed_payments[enabled]") {
		t.Fatalf("the checkout session = %v", form)
	}
}

func TestAPurchaseWithABillingAddressOutsideTheEUGetsNoSyncAndIsRefunded(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("billing-eu-outside")
	started := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	var body struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(started.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	checkout := body.URL[strings.LastIndex(body.URL, "/")+1:]
	env.stripe.setCountry(checkout, "GB")
	env.stripe.setSubscription("sub_eu_outside", fakeSubscription{Status: "active", Account: account.id, Customer: "cus_eu_outside", PeriodEnd: time.Now().UTC().Add(365 * 24 * time.Hour), LatestInvoice: "in_eu_outside", Price: "price_fictionalYearly"})
	env.stripe.completeCheckout(checkout, "sub_eu_outside")
	if done := env.webhook("evt_eu_outside", "checkout.session.completed", "checkout.session", checkout, "", time.Now()); done.Code != http.StatusOK {
		t.Fatalf("checkout webhook = %d %s", done.Code, done.Body.String())
	}
	if env.paidForSync(account) || env.stripe.status("sub_eu_outside") != "canceled" || !env.stripe.refundedFor("in_eu_outside") {
		t.Fatalf("a purchase from outside the EU kept Sync or was not cancelled and refunded")
	}
	if state := env.web(http.MethodGet, "/v1/account/billing", session, nil); !strings.Contains(state.Body.String(), `"state":"none"`) || !strings.Contains(state.Body.String(), `"refusedAt"`) {
		t.Fatalf("the billing state after the refusal = %s", state.Body.String())
	}
}

func TestAMonthlySubscriptionStillEntitlesAndReportsItsInterval(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("billing-eu-monthly-kept")
	env.subscribe(account, session, "sub_eu_monthly_kept")
	if !env.paidForSync(account) {
		t.Fatalf("a monthly subscription lost Sync")
	}
	if state := env.web(http.MethodGet, "/v1/account/billing", session, nil); !strings.Contains(state.Body.String(), `"interval":"monthly"`) {
		t.Fatalf("the state of a monthly subscription = %s", state.Body.String())
	}
}

func TestTheRefusalStateFlipsWhenTheQueueFinishesTheRefund(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("billing-eu-flip")
	started := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	var body struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(started.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	checkout := body.URL[strings.LastIndex(body.URL, "/")+1:]
	env.stripe.setCountry(checkout, "US")
	env.stripe.setSubscription("sub_eu_flip", fakeSubscription{Status: "active", Account: account.id, Customer: "cus_eu_flip", PeriodEnd: time.Now().UTC().Add(365 * 24 * time.Hour), LatestInvoice: "in_eu_flip", Price: "price_fictionalYearly"})
	env.stripe.completeCheckout(checkout, "sub_eu_flip")
	env.stripe.refundsDown.Store(true)
	if done := env.webhook("evt_eu_flip", "checkout.session.completed", "checkout.session", checkout, "", time.Now()); done.Code != http.StatusOK {
		t.Fatalf("webhook = %d", done.Code)
	}
	if state := env.web(http.MethodGet, "/v1/account/billing", session, nil); !strings.Contains(state.Body.String(), `"refusalPending":true`) {
		t.Fatalf("the state while the refund waits = %s", state.Body.String())
	}
	env.stripe.refundsDown.Store(false)
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 minute'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.billing.RunPendingCancels(context.Background(), env.client, 10); err != nil {
		t.Fatal(err)
	}
	if state := env.web(http.MethodGet, "/v1/account/billing", session, nil); !strings.Contains(state.Body.String(), `"refusalPending":false`) {
		t.Fatalf("the state after the queue refunded = %s", state.Body.String())
	}
}
