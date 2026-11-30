package billing

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"
)

func TestOnlyTheTwentySevenMemberStatesCountAsTheEU(t *testing.T) {
	members := []string{"AT", "BE", "BG", "CY", "CZ", "DE", "DK", "EE", "ES", "FI", "FR", "GR", "HR", "HU", "IE", "IT", "LT", "LU", "LV", "MT", "NL", "PL", "PT", "RO", "SE", "SI", "SK"}
	for _, country := range members {
		if !SellsTo(country) {
			t.Fatalf("%s is a member state", country)
		}
	}
	for _, country := range []string{"", "GB", "US", "NO", "CH", "IS", "LI", "UA", "XK", "EL", "EU", "lt", " LT", "LT ", "LTU"} {
		if SellsTo(country) {
			t.Fatalf("%q was accepted as an EU country", country)
		}
	}
	if len(euCountries) != 27 {
		t.Fatalf("the EU list has %d countries", len(euCountries))
	}
}

func (e *coreEnv) paidView(account, subscription string) SubscriptionView {
	view := SubscriptionView{SubscriptionID: subscription, AccountID: account, CustomerID: "cus_" + subscription, Status: StatusActive, PriceID: "price_fictional_yearly", CurrentPeriodEnd: time.Now().UTC().Add(300 * 24 * time.Hour).Truncate(time.Second)}
	e.provider.set(view)
	return view
}

func (e *coreEnv) bound(subscription string) bool {
	return e.count(`SELECT COUNT(*) FROM sesame_billing_subscriptions WHERE provider_subscription_id = $1`, subscription) == 1
}

func (p *fakeProvider) setCountry(session, country string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.countries == nil {
		p.countries = map[string]string{}
	}
	p.countries[session] = country
}

func TestAPurchaseFromAnEUAddressBinds(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("eu-buyer")
	env.paidView(account, "sub_eu_buyer")
	result, err := env.store.HandleEvent(context.Background(), env.provider, Event{ID: "evt_eu_buyer", Type: "customer.subscription.created", SubscriptionID: "sub_eu_buyer"})
	if err != nil || result.Outcome != OutcomeApplied || !env.bound("sub_eu_buyer") || !env.syncAllowed(account).Allowed {
		t.Fatalf("an EU purchase = %+v %v", result, err)
	}
}

func TestAPurchaseFromOutsideTheEUIsCancelledAndRefundedWhicheverEventComesFirst(t *testing.T) {
	for _, tc := range []struct{ name, country, eventType string }{
		{"britain by subscription event", "GB", "customer.subscription.created"},
		{"the United States by invoice event", "US", "invoice.paid"},
		{"Norway by checkout event", "NO", "checkout.session.completed"},
		{"Switzerland", "CH", "customer.subscription.updated"},
		{"no country", "", "customer.subscription.created"},
		{"lower case", "lt", "customer.subscription.created"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newCoreEnv(t)
			account := env.account("outside-eu-buyer")
			env.paidView(account, "sub_outside")
			env.provider.setCountry("cs_auto_sub_outside", tc.country)
			event := Event{ID: "evt_outside_1", Type: tc.eventType, SubscriptionID: "sub_outside"}
			if tc.eventType == "checkout.session.completed" {
				event.CheckoutSessionID = "cs_auto_sub_outside"
				event.ReferenceAccountID = account
			}
			result, err := env.store.HandleEvent(context.Background(), env.provider, event)
			if err != nil || result.Outcome != OutcomeRejected || result.Rejection != RejectedOutsideEU {
				t.Fatalf("a purchase from %q = %+v %v", tc.country, result, err)
			}
			if env.bound("sub_outside") || env.syncAllowed(account).Allowed {
				t.Fatalf("a purchase from %q was bound or granted Sync", tc.country)
			}
			if env.provider.cancelCount("sub_outside") != 1 || !env.provider.refunded("sub_outside") {
				t.Fatalf("a purchase from %q was not cancelled and refunded", tc.country)
			}
			refunds := len(env.provider.refunds)
			for index, eventType := range []string{"customer.subscription.updated", "invoice.paid", "customer.subscription.deleted"} {
				if _, err := env.store.HandleEvent(context.Background(), env.provider, Event{ID: "evt_outside_again_" + string(rune('a'+index)), Type: eventType, SubscriptionID: "sub_outside"}); err != nil {
					t.Fatal(err)
				}
			}
			if env.provider.cancelCount("sub_outside") != 1 || len(env.provider.refunds) != refunds || env.bound("sub_outside") {
				t.Fatalf("later events for a refused purchase refunded or cancelled again, or bound it")
			}
		})
	}
}

func TestARefusedPurchaseDuringAnOutageIsRefundedByTheQueue(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-outage")
	env.paidView(account, "sub_outside_outage")
	env.provider.setCountry("cs_auto_sub_outside_outage", "US")
	env.provider.failCancel = true
	if _, err := env.store.HandleEvent(context.Background(), env.provider, Event{ID: "evt_outside_outage", Type: "customer.subscription.created", SubscriptionID: "sub_outside_outage"}); err != nil {
		t.Fatal(err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_outside_outage' AND refund AND NOT completed`) != 1 {
		t.Fatalf("a refused purchase whose cancel failed was not queued")
	}
	if env.bound("sub_outside_outage") || env.syncAllowed(account).Allowed {
		t.Fatalf("a refused purchase was granted while its cancel waits")
	}
	env.provider.failCancel = false
	if _, err := env.store.RunPendingCancels(context.Background(), env.provider, 10); err != nil {
		t.Fatal(err)
	}
	if env.provider.cancelCount("sub_outside_outage") != 1 || env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_outside_outage' AND completed`) != 1 {
		t.Fatalf("the queue did not finish the refused purchase")
	}
	for _, refunded := range env.provider.refunds {
		if refunded != "sub_outside_outage" {
			t.Fatalf("another subscription was refunded: %s", refunded)
		}
	}
}

func TestACountryLookupFailureLeavesTheEventForStripeToSendAgain(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("country-lookup-fails")
	env.paidView(account, "sub_country_fails")
	env.provider.countryFails = true
	if _, err := env.store.HandleEvent(context.Background(), env.provider, Event{ID: "evt_country_fails", Type: "customer.subscription.created", SubscriptionID: "sub_country_fails"}); err == nil {
		t.Fatalf("a failed country lookup was treated as an answer")
	}
	if env.bound("sub_country_fails") || env.count(`SELECT COUNT(*) FROM sesame_billing_events WHERE provider_event_id = 'evt_country_fails'`) != 0 || len(env.provider.cancels) != 0 {
		t.Fatalf("a failed lookup bound, cancelled or remembered the event")
	}
	env.provider.countryFails = false
	if result, err := env.store.HandleEvent(context.Background(), env.provider, Event{ID: "evt_country_fails", Type: "customer.subscription.created", SubscriptionID: "sub_country_fails"}); err != nil || result.Outcome != OutcomeApplied {
		t.Fatalf("the event sent again = %+v %v", result, err)
	}
}

func TestDiscoveryChecksTheCountryOfASubscriptionItAdopts(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-discovered")
	env.paidView(account, "sub_outside_found")
	env.provider.setCountry("cs_auto_sub_outside_found", "GB")
	if _, err := env.store.Discover(context.Background(), env.provider, 5); err != nil {
		t.Fatal(err)
	}
	if env.bound("sub_outside_found") || env.provider.cancelCount("sub_outside_found") != 1 {
		t.Fatalf("discovery adopted a purchase from outside the EU")
	}
}

func TestABoundSubscriptionIsNotCheckedAgain(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("eu-buyer-moves")
	env.paidView(account, "sub_eu_moves")
	if _, err := env.store.HandleEvent(context.Background(), env.provider, Event{ID: "evt_eu_moves_1", Type: "customer.subscription.created", SubscriptionID: "sub_eu_moves"}); err != nil {
		t.Fatal(err)
	}
	calls := env.provider.countryCalls
	env.provider.setCountry("cs_auto_sub_eu_moves", "GB")
	if result, err := env.store.HandleEvent(context.Background(), env.provider, Event{ID: "evt_eu_moves_2", Type: "customer.subscription.updated", SubscriptionID: "sub_eu_moves"}); err != nil || result.Outcome != OutcomeApplied {
		t.Fatalf("a renewal of a bound subscription = %+v %v", result, err)
	}
	if env.provider.countryCalls != calls || !env.syncAllowed(account).Allowed || len(env.provider.cancels) != 0 {
		t.Fatalf("a bound subscription was checked again or lost Sync")
	}
}

func TestTheRefusedCountryIsNeitherLoggedNorStored(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-private")
	env.paidView(account, "sub_outside_private")
	env.provider.setCountry("cs_auto_sub_outside_private", "QQ")
	var captured bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&captured, nil)))
	defer slog.SetDefault(previous)
	if _, err := env.store.HandleEvent(context.Background(), env.provider, Event{ID: "evt_outside_private", Type: "customer.subscription.created", SubscriptionID: "sub_outside_private"}); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(captured.Bytes(), []byte("QQ")) {
		t.Fatalf("the billing country reached the log: %s", captured.String())
	}
	for _, table := range []string{"sesame_billing_subscriptions", "sesame_billing_pending_cancels", "sesame_billing_events", "sesame_billing_customers"} {
		if env.count(`SELECT COUNT(*) FROM `+table+` AS t WHERE row_to_json(t)::text LIKE '%QQ%'`) != 0 {
			t.Fatalf("the billing country was stored in %s", table)
		}
	}
}
