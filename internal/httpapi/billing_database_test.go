package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/billing"
)

const webhookRejectedBody = `{"error":{"code":"webhook_rejected","message":"The webhook was not accepted."}}`

func TestTheWebhookRefusesEveryBadSignatureWithOneFixedAnswer(t *testing.T) {
	env := newBillingEnv(t)
	body := []byte(`{"id":"evt_sig","object":"event","type":"customer.subscription.updated","livemode":false,"data":{"object":{"id":"sub_sig","object":"subscription"}}}`)
	now := time.Now()
	for name, header := range map[string]string{
		"missing header":   "",
		"wrong secret":     signWebhook("whsec_otherFictionalSecret", now, body),
		"old timestamp":    signWebhook(canaryWebhookSecret, now.Add(-10*time.Minute), body),
		"future timestamp": signWebhook(canaryWebhookSecret, now.Add(10*time.Minute), body),
		"v0 only":          strings.Replace(signWebhook(canaryWebhookSecret, now, body), "v1=", "v0=", 1),
	} {
		recorder := env.postWebhook(body, header)
		if recorder.Code != http.StatusBadRequest || strings.TrimSpace(recorder.Body.String()) != webhookRejectedBody {
			t.Fatalf("%s = %d %s", name, recorder.Code, recorder.Body.String())
		}
	}
	changed := append(bytes.Clone(body[:len(body)-1]), ' ')
	if recorder := env.postWebhook(changed, signWebhook(canaryWebhookSecret, now, body)); recorder.Code != http.StatusBadRequest {
		t.Fatalf("a changed body = %d", recorder.Code)
	}
	live := []byte(strings.Replace(string(body), `"livemode":false`, `"livemode":true`, 1))
	if recorder := env.postWebhook(live, signWebhook(canaryWebhookSecret, now, live)); recorder.Code != http.StatusBadRequest || strings.TrimSpace(recorder.Body.String()) != webhookRejectedBody {
		t.Fatalf("a live event on a test server = %d %s", recorder.Code, recorder.Body.String())
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/billing/stripe/webhook", bytes.NewReader(body))
	request.Header.Set("Stripe-Signature", signWebhook(canaryWebhookSecret, now, body))
	request.Header.Set("Origin", syncHostTestOrigin)
	request.RemoteAddr = env.nextIP()
	fromBrowser := httptest.NewRecorder()
	env.handler.ServeHTTP(fromBrowser, request)
	if fromBrowser.Code != http.StatusForbidden || fromBrowser.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("a browser post to the webhook = %d", fromBrowser.Code)
	}
	huge := make([]byte, 300*1024)
	if recorder := env.postWebhook(huge, signWebhook(canaryWebhookSecret, now, huge)); recorder.Code != http.StatusBadRequest {
		t.Fatalf("an oversized body = %d", recorder.Code)
	}
	if len(env.stripe.requests) != 0 || env.count(`SELECT COUNT(*) FROM sesame_billing_events`) != 0 {
		t.Fatalf("a refused webhook reached Stripe or the database")
	}
	if valid := env.postWebhook(body, signWebhook(canaryWebhookSecret, now, body)); valid.Code != http.StatusOK {
		t.Fatalf("a valid webhook for an unknown subscription = %d %s", valid.Code, valid.Body.String())
	}
}

func (e *billingEnv) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestCheckoutGrantsSyncOnlyFromStripesCurrentAnswer(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("billing-http-flow")
	if env.paidForSync(account) {
		t.Fatalf("a beta account uploads before paying")
	}
	if state := env.web(http.MethodGet, "/v1/account/billing", session, nil); state.Code != http.StatusOK || !strings.Contains(state.Body.String(), `"state":"none"`) {
		t.Fatalf("billing state before checkout = %d %s", state.Code, state.Body.String())
	}
	unpaid := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	if unpaid.Code != http.StatusOK {
		t.Fatalf("checkout = %d %s", unpaid.Code, unpaid.Body.String())
	}
	if expired := env.webhook("evt_expired", "checkout.session.expired", "checkout.session", "cs_test_fake1", `,"subscription":"sub_claimed","status":"complete"`, time.Now()); expired.Code != http.StatusOK {
		t.Fatalf("expired checkout webhook = %d", expired.Code)
	}
	if env.paidForSync(account) || env.count(`SELECT COUNT(*) FROM sesame_licences WHERE account_id = $1`, account.id) != 0 {
		t.Fatalf("a checkout that was never paid granted Sync")
	}

	env.subscribe(account, session, "sub_flow")
	if !env.paidForSync(account) {
		t.Fatalf("a paid subscription does not upload")
	}
	state := env.web(http.MethodGet, "/v1/account/billing", session, nil)
	if !strings.Contains(state.Body.String(), `"state":"active"`) || !strings.Contains(state.Body.String(), `"interval":"monthly"`) || strings.Contains(state.Body.String(), "sub_") || strings.Contains(state.Body.String(), "cus_") || strings.Contains(state.Body.String(), "price_") {
		t.Fatalf("billing state = %s", state.Body.String())
	}
	if again := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"}); again.Code != http.StatusConflict {
		t.Fatalf("a second checkout with a live subscription = %d", again.Code)
	}

	fetches := env.stripe.count(http.MethodGet, "/v1/subscriptions/")
	if replay := env.webhook("evt_done_sub_flow", "checkout.session.completed", "checkout.session", "cs_test_fake2", "", time.Now()); replay.Code != http.StatusOK {
		t.Fatalf("a replayed event = %d", replay.Code)
	}
	if env.stripe.count(http.MethodGet, "/v1/subscriptions/") != fetches {
		t.Fatalf("a replayed event was applied again")
	}

	env.stripe.setSubscription("sub_flow", fakeSubscription{Status: "canceled", Account: account.id, Customer: "cus_flow", PeriodEnd: time.Now().UTC().Add(30 * 24 * time.Hour)})
	if lying := env.webhook("evt_lying", "customer.subscription.updated", "subscription", "sub_flow", `,"status":"active","current_period_end":4102444800,"metadata":{"sesame_account":"`+account.id+`"}`, time.Now()); lying.Code != http.StatusOK {
		t.Fatalf("event = %d", lying.Code)
	}
	if env.paidForSync(account) {
		t.Fatalf("an event body that says active granted Sync while Stripe says canceled")
	}
	if replay := env.webhook("evt_done_sub_flow", "checkout.session.completed", "checkout.session", "cs_test_fake2", "", time.Now()); replay.Code != http.StatusOK || env.paidForSync(account) {
		t.Fatalf("a replay of the paid event after the cancel restored Sync")
	}
	if state := env.web(http.MethodGet, "/v1/account/billing", session, nil); !strings.Contains(state.Body.String(), `"state":"ended"`) {
		t.Fatalf("billing state after the cancel = %s", state.Body.String())
	}
	if portal := env.web(http.MethodPost, "/v1/account/billing/portal", session, nil); portal.Code != http.StatusOK || !strings.Contains(portal.Body.String(), "https://billing.stripe.com/p/session/bps_flow") {
		t.Fatalf("portal = %d %s", portal.Code, portal.Body.String())
	}
	if fresh := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"}); fresh.Code != http.StatusOK {
		t.Fatalf("a checkout after the cancel = %d", fresh.Code)
	}
	last := env.stripe.requests[len(env.stripe.requests)-1]
	if last.Form.Get("customer") != "cus_flow" || last.Form.Get("customer_email") != "" {
		t.Fatalf("the later checkout did not reuse the customer: %v", last.Form)
	}
}

func TestNobodyCanPayForSyncWhileItIsFree(t *testing.T) {
	env := newBillingEnv(t)
	_, session := env.verifiedAccount("billing-sync-is-free")
	env.makeSyncFree()
	refused := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	if refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), `"sync_is_free"`) {
		t.Fatalf("checkout for free Sync = %d %s", refused.Code, refused.Body.String())
	}
	if calls := env.stripe.count(http.MethodPost, "/v1/checkout/sessions"); calls != 0 {
		t.Fatalf("the refused checkout reached Stripe %d times", calls)
	}
}

func TestOnlyAnAvailablePlanWithAYearlyPriceIsSold(t *testing.T) {
	for name, test := range map[string]struct {
		plan adminstore.Plan
		sold bool
	}{
		"sold":                       {adminstore.Plan{Price: "1.00", AnnualPrice: "10.00", Billing: "monthly", Available: true}, true},
		"yearly price is zero":       {adminstore.Plan{Price: "1.00", AnnualPrice: "0", Billing: "monthly", Available: true}, false},
		"yearly price is zero cents": {adminstore.Plan{Price: "1.00", AnnualPrice: "0.00", Billing: "monthly", Available: true}, false},
		"no yearly price":            {adminstore.Plan{Price: "1.00", Billing: "monthly", Available: true}, false},
		"no billing":                 {adminstore.Plan{Price: "1.00", AnnualPrice: "10.00", Billing: "none", Available: true}, false},
		"not available":              {adminstore.Plan{Price: "1.00", AnnualPrice: "10.00", Billing: "monthly"}, false},
	} {
		if sold := planIsSold(test.plan); sold != test.sold {
			t.Errorf("%s: sold = %v, want %v", name, sold, test.sold)
		}
	}
}

func TestEventsInReverseOrderEndInStripesCurrentState(t *testing.T) {
	env := newBillingEnv(t)
	account, _ := env.verifiedAccount("billing-http-order")
	env.stripe.setSubscription("sub_order", fakeSubscription{Status: "canceled", Account: account.id, Customer: "cus_order", PeriodEnd: time.Now().UTC().Add(time.Hour)})
	for index, eventType := range []string{"customer.subscription.deleted", "customer.subscription.updated", "customer.subscription.created"} {
		if recorder := env.webhook("evt_order_"+string(rune('a'+index)), eventType, "subscription", "sub_order", `,"status":"active"`, time.Now()); recorder.Code != http.StatusOK {
			t.Fatalf("%s = %d", eventType, recorder.Code)
		}
	}
	if env.paidForSync(account) {
		t.Fatalf("out of order events left Sync on")
	}
}

func TestAForgedAccountInTheEventBodyCannotGrantOrMoveASubscription(t *testing.T) {
	env := newBillingEnv(t)
	alpha, alphaSession := env.verifiedAccount("billing-http-forge-a")
	bravo, _ := env.verifiedAccount("billing-http-forge-b")
	env.subscribe(alpha, alphaSession, "sub_forge")
	forged := `,"client_reference_id":"` + bravo.id + `","metadata":{"sesame_account":"` + bravo.id + `"},"subscription":"sub_forge"`
	if recorder := env.webhook("evt_forge_1", "customer.subscription.updated", "subscription", "sub_forge", forged, time.Now()); recorder.Code != http.StatusOK {
		t.Fatalf("forged = %d", recorder.Code)
	}
	if env.paidForSync(bravo) || !env.paidForSync(alpha) {
		t.Fatalf("a forged body moved Sync")
	}
	env.stripe.setSubscription("sub_forge", fakeSubscription{Status: "active", Account: bravo.id, Customer: "cus_forge", PeriodEnd: time.Now().UTC().Add(30 * 24 * time.Hour)})
	if recorder := env.webhook("evt_forge_2", "customer.subscription.updated", "subscription", "sub_forge", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatalf("moved = %d", recorder.Code)
	}
	if env.paidForSync(bravo) {
		t.Fatalf("a subscription bound to alpha was moved to bravo")
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_forge' AND account_id = $1`, alpha.id) != 1 {
		t.Fatalf("the binding changed")
	}
}

func TestTwoPaidCheckoutsLeaveOneLiveSubscription(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("billing-http-twice")
	first := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	if _, err := env.db.ExecContext(context.Background(), `INSERT INTO sesame_billing_checkout_generations (account_id, generation) VALUES ($1, 1) ON CONFLICT (account_id) DO UPDATE SET generation = sesame_billing_checkout_generations.generation + 1`, account.id); err != nil {
		t.Fatal(err)
	}
	second := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	if first.Code != http.StatusOK || second.Code != http.StatusOK || first.Body.String() == second.Body.String() {
		t.Fatalf("two open checkouts = %d %d", first.Code, second.Code)
	}
	for index, subscription := range []string{"sub_twice_a", "sub_twice_b"} {
		env.stripe.setSubscription(subscription, fakeSubscription{Status: "active", Account: account.id, Customer: "cus_twice", PeriodEnd: time.Now().UTC().Add(30 * 24 * time.Hour), LatestInvoice: "in_" + subscription})
		checkout := "cs_test_fake" + string(rune('1'+index))
		env.stripe.completeCheckout(checkout, subscription)
		if recorder := env.webhook("evt_twice_"+subscription, "checkout.session.completed", "checkout.session", checkout, "", time.Now()); recorder.Code != http.StatusOK {
			t.Fatalf("webhook = %d %s", recorder.Code, recorder.Body.String())
		}
	}
	if env.stripe.status("sub_twice_b") != "canceled" || env.stripe.status("sub_twice_a") != "active" {
		t.Fatalf("both subscriptions stayed live")
	}
	if env.stripe.count(http.MethodPost, "/v1/refunds") != 1 || !env.stripe.refundedFor("in_sub_twice_b") {
		t.Fatalf("the second subscription was not refunded")
	}
	if !env.paidForSync(account) {
		t.Fatalf("the first subscription lost Sync")
	}
}

func TestAFailedPaymentGivesThreeDaysThenPaymentDueAndPayingRestoresSync(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("billing-http-past-due")
	env.subscribe(account, session, "sub_due")
	env.stripe.setSubscription("sub_due", fakeSubscription{Status: "past_due", Account: account.id, Customer: "cus_due", PeriodEnd: time.Now().UTC().Add(30 * 24 * time.Hour), LatestInvoice: "in_due"})
	if recorder := env.webhook("evt_due_1", "invoice.payment_failed", "invoice", "in_due", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatalf("payment failed = %d %s", recorder.Code, recorder.Body.String())
	}
	if !env.paidForSync(account) {
		t.Fatalf("Sync stopped on the first failure")
	}
	var grace time.Time
	if err := env.db.QueryRow(`SELECT grace_ends_at FROM sesame_licences WHERE account_id = $1 AND status = 'grace_period'`, account.id).Scan(&grace); err != nil {
		t.Fatal(err)
	}
	if until := time.Until(grace); until < 71*time.Hour || until > 73*time.Hour {
		t.Fatalf("the grace period ends in %v, want 3 days", until)
	}
	if recorder := env.webhook("evt_due_2", "invoice.payment_failed", "invoice", "in_due", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatal(recorder.Code)
	}
	var again time.Time
	if err := env.db.QueryRow(`SELECT grace_ends_at FROM sesame_licences WHERE account_id = $1 AND status = 'grace_period'`, account.id).Scan(&again); err != nil || !again.Equal(grace) {
		t.Fatalf("a second failure moved the grace end: %v %v", again, err)
	}
	if state := env.web(http.MethodGet, "/v1/account/billing", session, nil); !strings.Contains(state.Body.String(), `"state":"payment_due"`) || !strings.Contains(state.Body.String(), "graceEndsAt") {
		t.Fatalf("billing state = %s", state.Body.String())
	}
	if _, err := env.db.Exec(`UPDATE sesame_billing_subscriptions SET first_failure_at = NOW() - INTERVAL '73 hours' WHERE provider_subscription_id = 'sub_due'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE sesame_licences SET grace_ends_at = NOW() - INTERVAL '1 hour' WHERE account_id = $1 AND status = 'grace_period'`, account.id); err != nil {
		t.Fatal(err)
	}
	for operation := range syncLimits {
		if recorder, _, ok := env.authenticate(operation, account.token, env.nextIP()); !ok {
			t.Fatalf("%s stopped after an unpaid subscription: %d %s", operation, recorder.Code, recorder.Body.String())
		}
	}
	if env.paidForSync(account) {
		t.Fatalf("the Sync licence outlived its grace period")
	}
	env.stripe.setSubscription("sub_due", fakeSubscription{Status: "active", Account: account.id, Customer: "cus_due", PeriodEnd: time.Now().UTC().Add(30 * 24 * time.Hour), LatestInvoice: "in_due"})
	if recorder := env.webhook("evt_due_paid", "invoice.paid", "invoice", "in_due", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatal(recorder.Code)
	}
	if !env.paidForSync(account) {
		t.Fatalf("paying again did not restore Sync")
	}
}

func TestARefundOrADisputeEndsSyncAndCancelsAtStripe(t *testing.T) {
	env := newBillingEnv(t)
	refunded, refundedSession := env.verifiedAccount("billing-http-refund")
	disputed, disputedSession := env.verifiedAccount("billing-http-dispute")
	env.subscribe(refunded, refundedSession, "sub_refund")
	env.subscribe(disputed, disputedSession, "sub_dispute")
	env.stripe.mu.Lock()
	env.stripe.charges["ch_refund"] = fakeCharge{PaymentIntent: "pi_refund", Refunded: 100, Full: true}
	env.stripe.charges["ch_partial"] = fakeCharge{PaymentIntent: "pi_refund", Refunded: 40}
	env.stripe.charges["ch_old"] = fakeCharge{PaymentIntent: "pi_old", Refunded: 100, Full: true}
	env.stripe.payments["pi_old"] = "in_refund_old"
	env.stripe.invoices["in_refund_old"] = "sub_refund"
	env.stripe.payments["pi_refund"] = "in_refund"
	env.stripe.disputes["dp_dispute"] = "pi_dispute"
	env.stripe.payments["pi_dispute"] = "in_dispute"
	env.stripe.mu.Unlock()
	if recorder := env.webhook("evt_partial", "charge.refunded", "charge", "ch_partial", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatalf("partial refund = %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := env.webhook("evt_old_refund", "charge.refunded", "charge", "ch_old", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatalf("old invoice refund = %d %s", recorder.Code, recorder.Body.String())
	}
	env.stripe.mu.Lock()
	env.stripe.disputeStatus = map[string]string{"dp_dispute": "won"}
	env.stripe.mu.Unlock()
	if recorder := env.webhook("evt_closed", "charge.dispute.closed", "dispute", "dp_dispute", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatalf("closed dispute = %d %s", recorder.Code, recorder.Body.String())
	}
	if !env.paidForSync(refunded) || !env.paidForSync(disputed) || env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != 0 {
		t.Fatalf("a partial refund, a refund of an older invoice or a dispute closed for the seller ended Sync")
	}
	if recorder := env.webhook("evt_refund", "charge.refunded", "charge", "ch_refund", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := env.webhook("evt_won_resent", "charge.dispute.created", "dispute", "dp_dispute", "", time.Now()); recorder.Code != http.StatusOK || env.stripe.status("sub_dispute") != "active" {
		t.Fatalf("a re-sent dispute event for a won dispute cancelled the subscription: %d", recorder.Code)
	}
	env.stripe.mu.Lock()
	env.stripe.disputeStatus = map[string]string{"dp_dispute": "needs_response"}
	env.stripe.mu.Unlock()
	if recorder := env.webhook("evt_dispute", "charge.dispute.created", "dispute", "dp_dispute", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatalf("dispute = %d %s", recorder.Code, recorder.Body.String())
	}
	for _, check := range []struct {
		account      syncHostAccount
		subscription string
	}{{refunded, "sub_refund"}, {disputed, "sub_dispute"}} {
		if env.paidForSync(check.account) || env.stripe.status(check.subscription) != "canceled" {
			t.Fatalf("%s kept Sync or was not cancelled at Stripe", check.subscription)
		}
	}
	if env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != 2 {
		t.Fatalf("Stripe saw %d cancels, want 2", env.stripe.count(http.MethodDelete, "/v1/subscriptions/"))
	}
}

func TestAFailedFetchAnswers500AndIsNotRecorded(t *testing.T) {
	env := newBillingEnv(t)
	account, _ := env.verifiedAccount("billing-http-outage")
	env.stripe.setSubscription("sub_outage", fakeSubscription{Status: "active", Account: account.id, Customer: "cus_outage", PeriodEnd: time.Now().UTC().Add(time.Hour)})
	env.stripe.setDown(true)
	if recorder := env.webhook("evt_outage", "customer.subscription.created", "subscription", "sub_outage", "", time.Now()); recorder.Code != http.StatusInternalServerError {
		t.Fatalf("an outage = %d", recorder.Code)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_events WHERE provider_event_id = 'evt_outage'`) != 0 {
		t.Fatalf("an event whose fetch failed was recorded")
	}
	env.stripe.setDown(false)
	if recorder := env.webhook("evt_outage", "customer.subscription.created", "subscription", "sub_outage", "", time.Now()); recorder.Code != http.StatusOK || !env.paidForSync(account) {
		t.Fatalf("the redelivery = %d", recorder.Code)
	}
}

func TestDeletingAnAccountCancelsAtStripeOrLeavesAPendingCancel(t *testing.T) {
	env := newBillingEnv(t)
	reachable, reachableSession := env.verifiedAccount("billing-http-delete-up")
	env.subscribe(reachable, reachableSession, "sub_delete_up")
	if deleted := env.deleteAccountAs(t, env.api.config.Sync, reachable.id); deleted.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", deleted.Code, deleted.Body.String())
	}
	if env.stripe.status("sub_delete_up") != "canceled" {
		t.Fatalf("deleting the account did not cancel at Stripe")
	}

	down, downSession := env.verifiedAccount("billing-http-delete-down")
	env.subscribe(down, downSession, "sub_delete_down")
	env.stripe.setDown(true)
	if deleted := env.deleteAccountAs(t, env.api.config.Sync, down.id); deleted.Code != http.StatusNoContent {
		t.Fatalf("delete with Stripe down = %d %s", deleted.Code, deleted.Body.String())
	}
	if env.count(`SELECT COUNT(*) FROM sesame_accounts WHERE id = $1`, down.id) != 0 {
		t.Fatalf("the account was kept")
	}
	var row string
	if err := env.db.QueryRow(`SELECT row_to_json(pending)::text FROM sesame_billing_pending_cancels AS pending WHERE provider_subscription_id = 'sub_delete_down'`).Scan(&row); err != nil {
		t.Fatalf("no pending cancel: %v", err)
	}
	if strings.Contains(row, down.id) || strings.Contains(row, "cus_") || strings.Contains(row, "@") {
		t.Fatalf("the pending cancel holds account data: %s", row)
	}
	env.stripe.setDown(false)
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 second'`); err != nil {
		t.Fatal(err)
	}
	if done, err := env.billing.RunPendingCancels(context.Background(), env.client, 10); err != nil || done != 1 || env.stripe.status("sub_delete_down") != "canceled" {
		t.Fatalf("the later run = %d %v", done, err)
	}

	admin := env.seedAdmin("billing-http-super", "super")
	removed, removedSession := env.verifiedAccount("billing-http-delete-admin")
	env.subscribe(removed, removedSession, "sub_delete_admin")
	if deleted := env.adminCall(admin, time.Now().UTC(), http.MethodDelete, "/v1/admin/users/"+removed.id, nil); deleted.Code != http.StatusNoContent {
		t.Fatalf("admin delete = %d %s", deleted.Code, deleted.Body.String())
	}
	if env.stripe.status("sub_delete_admin") != "canceled" {
		t.Fatalf("an administrator's deletion did not cancel at Stripe")
	}

	suspended, suspendedSession := env.verifiedAccount("billing-http-suspend")
	env.subscribe(suspended, suspendedSession, "sub_suspend")
	if recorder := env.adminCall(env.seedAdmin("billing-http-support", "support"), time.Now().UTC(), http.MethodPost, "/v1/admin/users/"+suspended.id+"/suspend", map[string]string{"reason": "abuse"}); recorder.Code != http.StatusNoContent {
		t.Fatalf("suspend = %d %s", recorder.Code, recorder.Body.String())
	}
	if env.stripe.status("sub_suspend") != "active" {
		t.Fatalf("suspension cancelled the subscription")
	}
}

type refusingTransport struct{ t *testing.T }

func (r refusingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	r.t.Errorf("an outbound request was made to %s", request.URL.Host)
	return nil, errors.New("outbound requests are refused in this test")
}

func TestNoBillingRouteOrOutboundCallWithoutBillingOrUnderTheOperatorProfile(t *testing.T) {
	previous := http.DefaultTransport
	http.DefaultTransport = refusingTransport{t: t}
	t.Cleanup(func() { http.DefaultTransport = previous })
	fake := newFakeStripe(t)
	for name, option := range map[string]func(*Config){
		"project without a key": func(config *Config) { config.DeploymentProfile = DeploymentProfileProject },
		"operator with a Stripe client": func(config *Config) {
			config.DeploymentProfile = DeploymentProfileOperator
			config.Stripe = fake.client(t)
		},
	} {
		t.Run(name, func(t *testing.T) {
			env := newSyncHostEnv(t, option, func(config *Config) {
				config.Billing = billing.NewStore(config.Accounts.(*accounts.PostgresStore).DB())
			})
			for _, route := range []struct{ method, path string }{
				{http.MethodPost, "/v1/billing/stripe/webhook"}, {http.MethodPost, "/v1/account/billing/checkout"},
				{http.MethodPost, "/v1/account/billing/portal"}, {http.MethodGet, "/v1/account/billing"},
				{http.MethodGet, "/v1/admin/users/someone/billing"}, {http.MethodGet, "/v1/admin/users/someone/billing/refund"}, {http.MethodPost, "/v1/admin/users/someone/billing/refund"},
			} {
				if recorder := env.web(route.method, route.path, "", map[string]string{}); recorder.Code != http.StatusNotFound {
					t.Fatalf("%s %s = %d", route.method, route.path, recorder.Code)
				}
			}
			account := env.newAccount("billing-off-"+strings.ReplaceAll(name, " ", "-"), true)
			if _, err := env.db.Exec(`INSERT INTO sesame_billing_subscriptions (provider_subscription_id, provider, account_id, livemode, status) VALUES ($1, 'stripe', $2, FALSE, 'active')`, "sub_off_"+strings.ReplaceAll(name, " ", "_"), account.id); err != nil {
				t.Fatal(err)
			}
			env.api.config.Billing = billing.NewStore(env.db)
			if deleted := env.deleteAccountAs(t, env.api.config.Sync, account.id); deleted.Code != http.StatusNoContent {
				t.Fatalf("delete = %d %s", deleted.Code, deleted.Body.String())
			}
			if n := countRows(t, env, `SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE provider_subscription_id = $1`, "sub_off_"+strings.ReplaceAll(name, " ", "_")); n != 1 {
				t.Fatalf("deletion with billing off kept %d pending cancels", n)
			}
			if _, err := env.db.Exec(`DELETE FROM sesame_billing_pending_cancels`); err != nil {
				t.Fatal(err)
			}
		})
	}
	if len(fake.requests) != 0 {
		t.Fatalf("Stripe was called %d times while billing was off", len(fake.requests))
	}
}

func countRows(t *testing.T, env *syncHostEnv, query string, args ...any) int {
	t.Helper()
	var n int
	if err := env.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTheCanaryValuesNeverReachTheLogsOrTheDatabase(t *testing.T) {
	var captured, plain bytes.Buffer
	previous := slog.Default()
	previousWriter, previousFlags := log.Writer(), log.Flags()
	log.SetOutput(&plain)
	slog.SetDefault(slog.New(slog.NewTextHandler(&captured, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetOutput(previousWriter)
		log.SetFlags(previousFlags)
	})
	env := newBillingEnv(t)
	var bodies []string
	env.bodies = &bodies
	account, session := env.verifiedAccount("billing-http-canary")
	env.subscribe(account, session, "sub_canary")
	if portal := env.web(http.MethodPost, "/v1/account/billing/portal", session, nil); portal.Code != http.StatusOK {
		t.Fatalf("portal = %d", portal.Code)
	}
	env.stripe.setSubscription("sub_canary", fakeSubscription{Status: "past_due", Account: account.id, Customer: "cus_canary", PeriodEnd: time.Now().UTC().Add(time.Hour), LatestInvoice: "in_canary"})
	if recorder := env.webhook("evt_canary_failed", "invoice.payment_failed", "invoice", "in_canary", `,"customer_email":"`+canaryBillingEmail+`","payment_method_details":{"card":{"number":"`+canaryCardNumber+`"}}`, time.Now()); recorder.Code != http.StatusOK {
		t.Fatal(recorder.Code)
	}
	env.postWebhook([]byte(`{"id":"evt_canary_bad"}`), signWebhook("whsec_wrongFictional", time.Now(), []byte(`{}`)))
	env.stripe.setDown(true)
	env.webhook("evt_canary_down", "invoice.paid", "invoice", "in_canary", "", time.Now())
	env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	env.stripe.setDown(false)

	env.billing.MaintainOnce(context.Background(), env.client)
	billingAdmin := env.seedAdmin("billing-http-canary-admin", adminstore.RoleBilling)
	licensed, _ := env.verifiedAccount("billing-http-canary-licence")
	if granted := env.adminCall(billingAdmin, time.Now().UTC(), http.MethodPost, "/v1/admin/users/"+licensed.id+"/sync-licence", map[string]any{}); granted.Code != http.StatusNoContent {
		t.Fatalf("admin grant = %d %s", granted.Code, granted.Body.String())
	}
	if ended := env.adminCall(billingAdmin, time.Now().UTC(), http.MethodDelete, "/v1/admin/users/"+licensed.id+"/sync-licence", nil); ended.Code != http.StatusNoContent {
		t.Fatalf("admin end = %d %s", ended.Code, ended.Body.String())
	}
	leaving, leavingSession := env.verifiedAccount("billing-http-canary-leaving")
	env.subscribe(leaving, leavingSession, "sub_canary_leaving")
	env.stripe.setDown(true)
	if deleted := env.deleteAccountAs(t, env.api.config.Sync, leaving.id); deleted.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", deleted.Code, deleted.Body.String())
	}
	env.billing.MaintainOnce(context.Background(), env.client)
	env.stripe.setDown(false)
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 second'`); err != nil {
		t.Fatal(err)
	}
	env.billing.MaintainOnce(context.Background(), env.client)

	hanging, hangingSession := env.verifiedAccount("billing-http-canary-hang")
	env.subscribe(hanging, hangingSession, "sub_canary_hang")
	env.setDeletionPassword(hanging.id)
	env.stripe.hang.Store(true)
	if deleted := env.deleteThroughTheRoute(hanging.id, hangingSession); deleted.Code != http.StatusNoContent {
		t.Fatalf("delete with Stripe hanging = %d %s", deleted.Code, deleted.Body.String())
	}
	env.stripe.hang.Store(false)
	env.stripe.endlessInvoices.Store(true)
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 second'`); err != nil {
		t.Fatal(err)
	}
	env.billing.MaintainOnce(context.Background(), env.client)
	env.stripe.endlessInvoices.Store(false)
	if !strings.Contains(captured.String(), "older invoices") {
		t.Fatalf("the page-limit warning did not run through the canary test")
	}

	orphan, orphanSession := env.verifiedAccount("billing-http-canary-orphan")
	if started := env.web(http.MethodPost, "/v1/account/billing/checkout", orphanSession, map[string]string{"interval": "yearly"}); started.Code != http.StatusOK {
		t.Fatalf("orphan checkout = %d", started.Code)
	}
	orphanCheckout := fmt.Sprintf("cs_test_fake%d", env.stripe.checkouts)
	env.setDeletionPassword(orphan.id)
	if deleted := env.deleteThroughTheRoute(orphan.id, orphanSession); deleted.Code != http.StatusNoContent {
		t.Fatalf("orphan delete = %d", deleted.Code)
	}
	env.stripe.setSubscription("sub_canary_orphan", fakeSubscription{Status: "active", Account: orphan.id, Customer: "cus_canary_orphan", PeriodEnd: time.Now().UTC().Add(time.Hour), LatestInvoice: "in_canary_orphan"})
	env.stripe.completeCheckout(orphanCheckout, "sub_canary_orphan")
	env.webhook("evt_canary_orphan", "checkout.session.completed", "checkout.session", orphanCheckout, "", time.Now())
	if !env.stripe.refundedFor("in_canary_orphan") {
		t.Fatalf("the orphan refund did not run through the canary test")
	}

	twice, twiceSession := env.verifiedAccount("billing-http-canary-twice")
	env.subscribe(twice, twiceSession, "sub_canary_first")
	env.stripe.setSubscription("sub_canary_second", fakeSubscription{Status: "active", Account: twice.id, Customer: "cus_canary_first", PeriodEnd: time.Now().UTC().Add(time.Hour), LatestInvoice: "in_canary_second"})
	env.webhook("evt_canary_second", "customer.subscription.created", "subscription", "sub_canary_second", "", time.Now())
	if !env.stripe.refundedFor("in_canary_second") {
		t.Fatalf("the second-subscription refund did not run through the canary test")
	}

	env.stripe.mu.Lock()
	env.stripe.disputes["dp_canary"] = "pi_canary_dispute"
	env.stripe.payments["pi_canary_dispute"] = "in_canary_first"
	env.stripe.mu.Unlock()
	env.webhook("evt_canary_dispute", "charge.dispute.created", "dispute", "dp_canary", "", time.Now())
	if env.stripe.status("sub_canary_first") != "canceled" {
		t.Fatalf("the reversal cancel did not run through the canary test")
	}

	if _, err := env.db.Exec(`
		CREATE OR REPLACE FUNCTION sesame_test_echo_price() RETURNS TRIGGER AS $$
		BEGIN
			RAISE EXCEPTION 'fictional driver failure for %', NEW.price_id;
		END;
		$$ LANGUAGE plpgsql;
		CREATE TRIGGER sesame_test_echo_price BEFORE INSERT ON sesame_billing_subscriptions FOR EACH ROW EXECUTE FUNCTION sesame_test_echo_price();
	`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = env.db.Exec(`DROP TRIGGER IF EXISTS sesame_test_echo_price ON sesame_billing_subscriptions; DROP FUNCTION IF EXISTS sesame_test_echo_price()`)
	})
	other, _ := env.verifiedAccount("billing-http-canary-db")
	env.stripe.setSubscription("sub_canary_db", fakeSubscription{Status: "active", Account: other.id, Customer: "cus_canarydb", PeriodEnd: time.Now().UTC().Add(time.Hour), Price: "price_" + canaryCardNumber})
	if recorder := env.webhook("evt_canary_db", "customer.subscription.created", "subscription", "sub_canary_db", "", time.Now()); recorder.Code != http.StatusInternalServerError {
		t.Fatalf("a database failure = %d", recorder.Code)
	}
	if _, err := env.db.Exec(`DROP TRIGGER sesame_test_echo_price ON sesame_billing_subscriptions; DROP FUNCTION sesame_test_echo_price()`); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(captured.String(), "SQLSTATE") {
		t.Fatalf("the database failure was not logged at all: %s", captured.String())
	}

	canaries := []string{canaryStripeKey, canaryWebhookSecret, canaryCardNumber, canaryBillingEmail, canaryName, canaryAddress, "canaryKeyFictional", "canarySecretFictional"}
	for _, canary := range canaries {
		if strings.Contains(captured.String(), canary) || strings.Contains(plain.String(), canary) {
			t.Fatalf("the log holds %q", canary)
		}
	}
	stripeIDs := []string{"sub_canary", "cus_canary", "in_canary", "ch_canary", "dp_canary", "pi_canary", "cs_test_fake"}
	for _, id := range stripeIDs {
		if strings.Contains(captured.String(), id) || strings.Contains(plain.String(), id) {
			t.Fatalf("the log holds the Stripe id %q", id)
		}
	}
	if len(bodies) < 20 {
		t.Fatalf("only %d response bodies were read", len(bodies))
	}
	for _, body := range bodies {
		for _, canary := range canaries {
			if strings.Contains(body, canary) {
				t.Fatalf("a response holds %q: %s", canary, body)
			}
		}
		for _, id := range stripeIDs {
			if !strings.Contains(body, id) {
				continue
			}
			var checkout struct {
				URL string `json:"url"`
			}
			if id == "cs_test_fake" && json.Unmarshal([]byte(body), &checkout) == nil && strings.HasPrefix(checkout.URL, "https://checkout.stripe.com/c/pay/cs_test_fake") && strings.Count(body, id) == 1 {
				continue
			}
			t.Fatalf("a response holds the Stripe id %q: %s", id, body)
		}
	}
	rows, err := env.db.Query(`SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		var dump string
		if err := env.db.QueryRow(`SELECT COALESCE(string_agg(row_to_json(t)::text, ' '), '') FROM ` + `"` + table + `"` + ` AS t`).Scan(&dump); err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
		for _, canary := range canaries {
			if strings.Contains(dump, canary) {
				t.Fatalf("table %s holds %q", table, canary)
			}
		}
	}
	var stored string
	if err := env.db.QueryRow(`SELECT row_to_json(s)::text FROM sesame_billing_subscriptions AS s WHERE provider_subscription_id = 'sub_canary'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var columns map[string]any
	if err := json.Unmarshal([]byte(stored), &columns); err != nil {
		t.Fatal(err)
	}
	for column := range columns {
		switch column {
		case "provider_subscription_id", "provider", "account_id", "status", "price_id", "current_period_end", "cancel_at_period_end", "first_failure_at", "reconcile_after", "reconcile_failures", "missing_checks", "livemode", "updated_at", "started_at", "withdrawn_at":
		default:
			t.Fatalf("the subscription row has an unexpected column %s", column)
		}
	}
}

func TestTwoTabsOnTheSameDayGetTheSameCheckout(t *testing.T) {
	env := newBillingEnv(t)
	_, session := env.verifiedAccount("billing-http-tabs")
	first := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	second := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	if first.Code != http.StatusOK || first.Body.String() != second.Body.String() || env.stripe.checkouts != 1 {
		t.Fatalf("two tabs = %s and %s, sessions %d", first.Body.String(), second.Body.String(), env.stripe.checkouts)
	}
}

func TestPayingInAnOpenCheckoutAfterDeletingTheAccountIsCancelledAndRefunded(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("billing-http-paid-after-delete")
	started := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	if started.Code != http.StatusOK {
		t.Fatalf("checkout = %d", started.Code)
	}
	if deleted := env.deleteAccountAs(t, env.api.config.Sync, account.id); deleted.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", deleted.Code, deleted.Body.String())
	}
	if len(env.stripe.expired) != 1 || env.stripe.expired[0] != "cs_test_fake1" {
		t.Fatalf("the open checkout was not expired at deletion: %v", env.stripe.expired)
	}
	env.stripe.setSubscription("sub_after_delete", fakeSubscription{Status: "active", Account: account.id, Customer: "cus_after_delete", PeriodEnd: time.Now().UTC().Add(30 * 24 * time.Hour), LatestInvoice: "in_after_delete"})
	env.stripe.completeCheckout("cs_test_fake1", "sub_after_delete")
	if recorder := env.webhook("evt_after_delete", "checkout.session.completed", "checkout.session", "cs_test_fake1", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatalf("webhook = %d %s", recorder.Code, recorder.Body.String())
	}
	if env.stripe.status("sub_after_delete") != "canceled" || !env.stripe.refundedFor("in_after_delete") {
		t.Fatalf("a payment after deletion was not cancelled and refunded")
	}
}

func TestAFailedVaultDeletionLeavesTheSubscriptionAlone(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("billing-http-vault-down")
	env.subscribe(account, session, "sub_vault_down")
	if created := env.createVault(account, "vaultBillingDown0001"); created.Code != http.StatusCreated {
		t.Fatalf("create vault = %d %s", created.Code, created.Body.String())
	}
	if deleted := env.deleteAccountAs(t, newClosedDatabaseSyncService(t), account.id); deleted.Code != http.StatusServiceUnavailable {
		t.Fatalf("delete with Sync down = %d", deleted.Code)
	}
	if env.stripe.status("sub_vault_down") != "active" || env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels`) != 0 {
		t.Fatalf("a deletion that changed nothing cancelled the subscription")
	}
}

func TestADeletionThatCannotFindTheVaultLeavesTheSubscriptionAlone(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("billing-http-vault-unfound")
	env.subscribe(account, session, "sub_vault_unfound")
	if created := env.createVault(account, "vaultBillingUnfound1"); created.Code != http.StatusCreated {
		t.Fatalf("create vault = %d %s", created.Code, created.Body.String())
	}
	if deleted := env.deleteAccountWithPepperAs(t, env.api.config.Sync, "", account.id); deleted.Code != http.StatusServiceUnavailable || deleted.Header().Get("Retry-After") != "" {
		t.Fatalf("delete without a pepper = %d with Retry-After %q", deleted.Code, deleted.Header().Get("Retry-After"))
	}
	if env.stripe.status("sub_vault_unfound") != "active" || env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels`) != 0 {
		t.Fatalf("a deletion that could not find the vault cancelled the subscription")
	}
}

func TestAnUnknownPriceGrantsNothing(t *testing.T) {
	env := newBillingEnv(t)
	account, _ := env.verifiedAccount("billing-http-price")
	env.stripe.setSubscription("sub_price", fakeSubscription{Status: "active", Account: account.id, Customer: "cus_price", PeriodEnd: time.Now().UTC().Add(30 * 24 * time.Hour), Price: "price_somethingElse"})
	if recorder := env.webhook("evt_price", "customer.subscription.created", "subscription", "sub_price", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatal(recorder.Code)
	}
	if env.paidForSync(account) {
		t.Fatalf("a subscription with an unknown price granted Sync")
	}
}

func TestAtMostFourWebhooksRunAtOnce(t *testing.T) {
	env := newBillingEnv(t)
	account, _ := env.verifiedAccount("billing-http-busy")
	for index := range 5 {
		env.stripe.setSubscription(fmt.Sprintf("sub_busy_%d", index), fakeSubscription{Status: "active", Account: account.id, Customer: "cus_busy", PeriodEnd: time.Now().UTC().Add(time.Hour)})
	}
	env.stripe.gate = make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 5)
	for index := range 4 {
		go func() {
			results <- env.webhook(fmt.Sprintf("evt_busy_%d", index), "customer.subscription.updated", "subscription", fmt.Sprintf("sub_busy_%d", index), "", time.Now())
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for env.stripe.subscriptionArrived.Load() < 4 {
		if time.Now().After(deadline) {
			close(env.stripe.gate)
			t.Fatalf("only %d webhooks reached Stripe", env.stripe.subscriptionArrived.Load())
		}
		runtime.Gosched()
	}
	logs := captureRequestLogs(t)
	busy := env.webhook("evt_busy_4", "customer.subscription.updated", "subscription", "sub_busy_4", "", time.Now())
	refusals := requestLines(logs())
	close(env.stripe.gate)
	if busy.Code != http.StatusServiceUnavailable || busy.Header().Get("Retry-After") == "" {
		t.Fatalf("a fifth webhook = %d %s", busy.Code, busy.Body.String())
	}
	if len(refusals) != 1 || refusals[0]["level"] != "WARN" || refusals[0]["refusal"] != "busy" {
		t.Fatalf("the busy webhook logged %v, want one WARN line with refusal busy", refusals)
	}
	for range 4 {
		if recorder := <-results; recorder.Code != http.StatusOK {
			t.Fatalf("a webhook inside the limit = %d %s", recorder.Code, recorder.Body.String())
		}
	}
}

func TestStripeCallsStayInsideTheWebhookBudget(t *testing.T) {
	env := newBillingEnv(t)
	account, _ := env.verifiedAccount("billing-http-slow")
	env.stripe.setSubscription("sub_slow", fakeSubscription{Status: "active", Account: account.id, Customer: "cus_slow", PeriodEnd: time.Now().UTC().Add(time.Hour)})
	env.stripe.delay = 2 * time.Second
	slow := newSyncHostEnvHandler(env, 200*time.Millisecond)
	started := time.Now()
	recorder := env.webhookTo(slow, "evt_slow", "customer.subscription.updated", "subscription", "sub_slow")
	if recorder.Code != http.StatusInternalServerError || time.Since(started) > 1500*time.Millisecond {
		t.Fatalf("a slow Stripe = %d after %v", recorder.Code, time.Since(started))
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_events WHERE provider_event_id = 'evt_slow'`) != 0 {
		t.Fatalf("an event that ran out of time was recorded")
	}
	if webhookStripeBudget+5*time.Second > RequestDeadline {
		t.Fatalf("the Stripe budget %v leaves too little of the %v request deadline", webhookStripeBudget, RequestDeadline)
	}
}

func TestCheckoutAnswersConflictWhileTheAccountIsLocked(t *testing.T) {
	env := newBillingEnv(t)
	_, session := env.verifiedAccount("billing-http-checkout-lock")
	account := "billing-http-checkout-lock"
	lock, err := env.billing.LockAccount(context.Background(), account, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		recorder := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
		if recorder.Code != http.StatusConflict || errorCode(t, recorder) != "billing_account_busy" {
			lock.Release()
			t.Fatalf("a checkout while the account is locked = %d %s", recorder.Code, recorder.Body.String())
		}
	}
	if env.stripe.count(http.MethodPost, "/v1/checkout/sessions") != 0 {
		t.Fatalf("Stripe was asked for a checkout while the account was locked")
	}
	lock.Release()
	if recorder := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"}); recorder.Code != http.StatusOK {
		t.Fatalf("a checkout after the lock was released = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestManyCheckoutsCannotStarveTheDatabasePool(t *testing.T) {
	env := newBillingEnv(t)
	env.db.SetMaxOpenConns(8)
	t.Cleanup(func() { env.db.SetMaxOpenConns(25) })
	_, busySession := env.verifiedAccount("billing-http-pool-busy")
	sessions := []string{}
	for range 15 {
		sessions = append(sessions, busySession)
	}
	for index := range 5 {
		_, session := env.verifiedAccount(fmt.Sprintf("billing-http-pool-other-%d", index))
		sessions = append(sessions, session, session, session)
	}
	spare := []string{}
	for index := range maxCheckoutsInFlight + 1 {
		_, session := env.verifiedAccount(fmt.Sprintf("billing-http-pool-spare-%d", index))
		spare = append(spare, session)
	}
	_, readerSession := env.verifiedAccount("billing-http-pool-reader")
	env.stripe.checkoutGate = make(chan struct{})
	gateOpen := false
	openGate := func() {
		if !gateOpen {
			gateOpen = true
			close(env.stripe.checkoutGate)
		}
	}
	t.Cleanup(openGate)
	results := make(chan *httptest.ResponseRecorder, len(sessions)+len(spare))
	var returned atomic.Int32
	launch := func(session string) {
		go func() {
			recorder := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
			returned.Add(1)
			results <- recorder
		}()
	}
	for _, session := range sessions {
		launch(session)
	}
	settled := func(total int) {
		deadline := time.Now().Add(10 * time.Second)
		for int(returned.Load())+int(env.stripe.checkoutArrived.Load()) < total {
			if time.Now().After(deadline) {
				t.Fatalf("checkouts did not settle: %d returned, %d at Stripe of %d", returned.Load(), env.stripe.checkoutArrived.Load(), total)
			}
			runtime.Gosched()
		}
	}
	launched := len(sessions)
	settled(launched)
	for _, session := range spare[:len(spare)-1] {
		if int(env.stripe.checkoutArrived.Load()) >= maxCheckoutsInFlight {
			break
		}
		launch(session)
		launched++
		settled(launched)
	}
	if arrived := int(env.stripe.checkoutArrived.Load()); arrived != maxCheckoutsInFlight {
		t.Fatalf("%d checkouts held a Stripe call at once, want the cap of %d", arrived, maxCheckoutsInFlight)
	}
	refused := env.web(http.MethodPost, "/v1/account/billing/checkout", spare[len(spare)-1], map[string]string{"interval": "yearly"})
	if refused.Code != http.StatusServiceUnavailable || refused.Header().Get("Retry-After") == "" {
		t.Fatalf("a checkout past the cap = %d %s", refused.Code, refused.Body.String())
	}
	started := time.Now()
	read := env.web(http.MethodGet, "/v1/account/access", readerSession, nil)
	if elapsed := time.Since(started); read.Code != http.StatusOK || elapsed > 2*time.Second {
		t.Fatalf("an unrelated account read = %d after %v while checkouts were in flight", read.Code, elapsed)
	}
	openGate()
	codes := map[int]int{}
	for range launched {
		recorder := <-results
		codes[recorder.Code]++
		if recorder.Code == http.StatusServiceUnavailable && recorder.Header().Get("Retry-After") == "" {
			t.Fatalf("a refused checkout carried no Retry-After")
		}
	}
	if codes[http.StatusOK]+codes[http.StatusConflict]+codes[http.StatusServiceUnavailable] != launched || codes[http.StatusOK] != maxCheckoutsInFlight {
		t.Fatalf("checkout answers = %v", codes)
	}
	settle := time.Now().Add(5 * time.Second)
	for time.Now().Before(settle) && env.db.Stats().InUse > 1 {
		runtime.Gosched()
	}
	if env.count(`SELECT COUNT(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT (classid = 0 AND objid = 762374923)`) != 0 {
		t.Fatalf("an account lock was left behind")
	}
}

func TestTheBillingStateReadIsRateLimitedLikeOtherAccountReads(t *testing.T) {
	env := newBillingEnv(t)
	_, session := env.verifiedAccount("billing-http-state-limit")
	address := env.nextIP()
	read := func() int {
		request := httptest.NewRequest(http.MethodGet, "/v1/account/billing", nil)
		request.RemoteAddr = address
		request.Header.Set("Origin", syncHostTestOrigin)
		request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: session})
		recorder := httptest.NewRecorder()
		env.handler.ServeHTTP(recorder, request)
		return recorder.Code
	}
	for attempt := 1; attempt <= 60; attempt++ {
		if status := read(); status != http.StatusOK {
			t.Fatalf("read %d = %d", attempt, status)
		}
	}
	if status := read(); status != http.StatusTooManyRequests {
		t.Fatalf("read 61 = %d, want 429", status)
	}
}

func TestDeletionsShareFourSlotsAndStopWaitingForTheLock(t *testing.T) {
	env := newBillingEnv(t)
	held, heldSession := env.verifiedAccount("billing-http-delete-held")
	other, otherSession := env.verifiedAccount("billing-http-delete-other")
	env.setDeletionPassword(held.id)
	env.setDeletionPassword(other.id)
	lock, err := env.billing.LockAccount(context.Background(), held.id, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	type answer struct {
		code    int
		elapsed time.Duration
	}
	answers := make(chan answer, maxBillingDeletionsInFlight)
	for range maxBillingDeletionsInFlight {
		go func() {
			started := time.Now()
			recorder := env.deleteThroughTheRoute(held.id, heldSession)
			answers <- answer{recorder.Code, time.Since(started)}
		}()
	}
	env.waitForAdvisoryWaiters(maxBillingDeletionsInFlight)
	started := time.Now()
	refused := env.deleteThroughTheRoute(other.id, otherSession)
	if refused.Code != http.StatusServiceUnavailable || refused.Header().Get("Retry-After") == "" || time.Since(started) > 2*time.Second {
		t.Fatalf("a deletion past the four shared slots = %d after %v", refused.Code, time.Since(started))
	}
	for range maxBillingDeletionsInFlight {
		got := <-answers
		if got.code != http.StatusServiceUnavailable || got.elapsed > billingDeletionLockWait+3*time.Second {
			t.Fatalf("a deletion waiting on a held lock = %d after %v, want 503 within the lock wait", got.code, got.elapsed)
		}
	}
	if billingDeletionLockWait > 5*time.Second {
		t.Fatalf("the deletion lock wait is %v", billingDeletionLockWait)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_accounts WHERE id = $1`, other.id) != 1 {
		t.Fatalf("a refused deletion removed the account")
	}
}

func TestCheckoutRunsItsLockedQueriesOnTheLockConnection(t *testing.T) {
	env := newBillingEnv(t)
	_, session := env.verifiedAccount("billing-http-lock-conn")
	env.db.SetMaxOpenConns(2)
	t.Cleanup(func() { env.db.SetMaxOpenConns(25) })
	started := time.Now()
	recorder := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	if recorder.Code != http.StatusOK || time.Since(started) > 5*time.Second {
		t.Fatalf("a checkout with one spare pool connection = %d after %v", recorder.Code, time.Since(started))
	}
}

func TestDeletingAnAccountWhileStripeHangsStillSucceedsAndCancelsLater(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("billing-http-delete-hang")
	env.subscribe(account, session, "sub_delete_hang")
	if started := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"}); started.Code != http.StatusConflict {
		t.Fatalf("setup: a checkout with a live subscription = %d", started.Code)
	}
	lock, err := env.billing.LockAccount(context.Background(), account.id, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.RecordCheckout(context.Background(), "stripe", "cs_test_hanging"); err != nil {
		lock.Release()
		t.Fatal(err)
	}
	lock.Release()
	env.setDeletionPassword(account.id)
	env.stripe.hang.Store(true)
	started := time.Now()
	deleted := env.deleteThroughTheRoute(account.id, session)
	elapsed := time.Since(started)
	if deleted.Code != http.StatusNoContent || elapsed > billingDeletionStripeBudget+3*time.Second {
		t.Fatalf("delete with Stripe hanging = %d after %v", deleted.Code, elapsed)
	}
	var completed bool
	if err := env.db.QueryRow(`SELECT completed FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_delete_hang'`).Scan(&completed); err != nil || completed {
		t.Fatalf("no pending cancel was left for the worker: %v %v", completed, err)
	}
	env.stripe.hang.Store(false)
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 second'`); err != nil {
		t.Fatal(err)
	}
	if done, err := env.billing.RunPendingCancels(context.Background(), env.client, 10); err != nil || done != 1 || env.stripe.status("sub_delete_hang") != "canceled" {
		t.Fatalf("the worker = %d %v", done, err)
	}
}

func TestASecondCheckoutAfterTheFirstEndedGetsANewSession(t *testing.T) {
	env := newBillingEnv(t)
	_, session := env.verifiedAccount("billing-http-second-checkout")
	first := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	if first.Code != http.StatusOK {
		t.Fatalf("first checkout = %d", first.Code)
	}
	expired := fmt.Sprintf("cs_test_fake%d", env.stripe.checkouts)
	if recorder := env.webhook("evt_second_checkout_expired", "checkout.session.expired", "checkout.session", expired, "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatal(recorder.Code)
	}
	again := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	if again.Code != http.StatusOK || again.Body.String() == first.Body.String() {
		t.Fatalf("a checkout after the first one ended replayed it: %d %s", again.Code, again.Body.String())
	}
}

func TestACustomerDeletedInStripeIsDroppedAndCheckoutStillWorks(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("billing-http-deleted-customer")
	env.subscribe(account, session, "sub_deleted_customer")
	env.stripe.setSubscription("sub_deleted_customer", fakeSubscription{Status: "canceled", Account: account.id, Customer: "cus_deleted_customer", PeriodEnd: time.Now().UTC().Add(time.Hour)})
	if recorder := env.webhook("evt_deleted_customer_cancel", "customer.subscription.deleted", "subscription", "sub_deleted_customer", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatal(recorder.Code)
	}
	env.stripe.mu.Lock()
	env.stripe.deletedCustomers = map[string]bool{"cus_deleted_customer": true}
	env.stripe.mu.Unlock()
	recorder := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("a checkout after Stripe deleted the customer = %d %s", recorder.Code, recorder.Body.String())
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_customers WHERE account_id = $1`, account.id) != 0 {
		t.Fatalf("the deleted customer stayed bound")
	}
	last := env.stripe.requests[len(env.stripe.requests)-1]
	if last.Path != "/v1/checkout/sessions" || last.Form.Get("customer") != "" {
		t.Fatalf("the retry still named the deleted customer: %+v", last)
	}
}

func TestASubscriptionWithoutTheAccountFieldIsLeftAloneThroughTheRealAdapter(t *testing.T) {
	env := newBillingEnv(t)
	env.stripe.setSubscription("sub_no_field", fakeSubscription{Status: "active", Customer: "cus_no_field", PeriodEnd: time.Now().UTC().Add(time.Hour), LatestInvoice: "in_no_field"})
	for _, eventType := range []string{"customer.subscription.created", "customer.subscription.updated"} {
		if recorder := env.webhook("evt_no_field_"+strings.ReplaceAll(eventType, ".", "_"), eventType, "subscription", "sub_no_field", "", time.Now()); recorder.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", eventType, recorder.Code, recorder.Body.String())
		}
	}
	if env.stripe.status("sub_no_field") != "active" || env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != 0 || env.stripe.count(http.MethodPost, "/v1/refunds") != 0 {
		t.Fatalf("a subscription without the account field was cancelled or refunded")
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_no_field'`) != 0 {
		t.Fatalf("a subscription without the account field was bound")
	}
}

func TestAMissingPriceKeepsTheCustomer(t *testing.T) {
	env := newBillingEnv(t)
	account, session := env.verifiedAccount("billing-http-missing-price")
	env.subscribe(account, session, "sub_missing_price")
	env.stripe.setSubscription("sub_missing_price", fakeSubscription{Status: "canceled", Account: account.id, Customer: "cus_missing_price", PeriodEnd: time.Now().UTC().Add(time.Hour)})
	if recorder := env.webhook("evt_missing_price_cancel", "customer.subscription.deleted", "subscription", "sub_missing_price", "", time.Now()); recorder.Code != http.StatusOK {
		t.Fatal(recorder.Code)
	}
	env.stripe.missingPrice.Store(true)
	recorder := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "yearly"})
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("a checkout with a missing price = %d %s", recorder.Code, recorder.Body.String())
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_customers WHERE account_id = $1 AND provider_customer_id = 'cus_missing_price'`, account.id) != 1 {
		t.Fatalf("a missing price dropped the customer")
	}
}
