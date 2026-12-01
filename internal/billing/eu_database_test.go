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
	result, err := env.handle(Event{ID: "evt_eu_buyer", Type: "customer.subscription.created", SubscriptionID: "sub_eu_buyer"})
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
			result, err := env.handle(event)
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
				if _, err := env.handle(Event{ID: "evt_outside_again_" + string(rune('a'+index)), Type: eventType, SubscriptionID: "sub_outside"}); err != nil {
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
	if _, err := env.handle(Event{ID: "evt_outside_outage", Type: "customer.subscription.created", SubscriptionID: "sub_outside_outage"}); err != nil {
		t.Fatal(err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_outside_outage' AND refund AND NOT completed`) != 1 {
		t.Fatalf("a refused purchase whose cancel failed was not queued")
	}
	if env.bound("sub_outside_outage") || env.syncAllowed(account).Allowed {
		t.Fatalf("a refused purchase was granted while its cancel waits")
	}
	env.provider.failCancel = false
	env.store.now = func() time.Time { return time.Now().UTC().Add(time.Hour) }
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
	if _, err := env.handle(Event{ID: "evt_country_fails", Type: "customer.subscription.created", SubscriptionID: "sub_country_fails"}); err == nil {
		t.Fatalf("a failed country lookup was treated as an answer")
	}
	if env.bound("sub_country_fails") || env.count(`SELECT COUNT(*) FROM sesame_billing_events WHERE provider_event_id = 'evt_country_fails'`) != 0 || len(env.provider.cancels) != 0 {
		t.Fatalf("a failed lookup bound, cancelled or remembered the event")
	}
	env.provider.countryFails = false
	if result, err := env.handle(Event{ID: "evt_country_fails", Type: "customer.subscription.created", SubscriptionID: "sub_country_fails"}); err != nil || result.Outcome != OutcomeApplied {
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
	if _, err := env.store.RunPendingCancels(context.Background(), env.provider, 10); err != nil {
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
	if _, err := env.handle(Event{ID: "evt_eu_moves_1", Type: "customer.subscription.created", SubscriptionID: "sub_eu_moves"}); err != nil {
		t.Fatal(err)
	}
	calls := env.provider.countryCalls
	env.provider.setCountry("cs_auto_sub_eu_moves", "GB")
	if result, err := env.handle(Event{ID: "evt_eu_moves_2", Type: "customer.subscription.updated", SubscriptionID: "sub_eu_moves"}); err != nil || result.Outcome != OutcomeApplied {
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
	if _, err := env.handle(Event{ID: "evt_outside_private", Type: "customer.subscription.created", SubscriptionID: "sub_outside_private"}); err != nil {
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

func TestARefusedPurchaseThatIsAlreadyCancelledIsStillRefunded(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-cancelled")
	view := env.paidView(account, "sub_outside_cancelled")
	view.Status = StatusCanceled
	env.provider.set(view)
	env.provider.setCountry("cs_auto_sub_outside_cancelled", "US")
	result, err := env.handle(Event{ID: "evt_outside_cancelled", Type: "invoice.paid", SubscriptionID: "sub_outside_cancelled"})
	if err != nil || result.Rejection != RejectedOutsideEU {
		t.Fatalf("a cancelled purchase from outside the EU = %+v %v", result, err)
	}
	if !env.provider.refunded("sub_outside_cancelled") || env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_outside_cancelled' AND completed`) != 1 {
		t.Fatalf("a refused purchase that was already cancelled kept its payment")
	}
}

func TestARefusedPurchaseIsCancelledEvenWhenItsRefundIsRefused(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-disputed")
	env.paidView(account, "sub_outside_disputed")
	env.provider.setCountry("cs_auto_sub_outside_disputed", "GB")
	env.provider.failLatest = true
	var captured bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&captured, nil)))
	defer slog.SetDefault(previous)
	if _, err := env.handle(Event{ID: "evt_outside_disputed", Type: "customer.subscription.created", SubscriptionID: "sub_outside_disputed"}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(captured.Bytes(), []byte("queued its cancel and refund")) || bytes.Contains(captured.Bytes(), []byte("billing cancelled and refunded")) {
		t.Fatalf("the log claims a refund that was not made: %s", captured.String())
	}
	if env.provider.cancelCount("sub_outside_disputed") != 1 {
		t.Fatalf("a refused purchase whose refund failed was not cancelled, so it would renew")
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_outside_disputed' AND refund AND NOT completed`) != 1 {
		t.Fatalf("the refund that failed was not left to the queue")
	}
}

func TestNoCountryDecisionIsMadeBeforeTheCheckoutIsComplete(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("eu-buyer-in-3ds")
	view := env.paidView(account, "sub_in_3ds")
	view.Status = StatusIncomplete
	env.provider.set(view)
	env.provider.mu.Lock()
	env.provider.openSessions = map[string]bool{"cs_auto_sub_in_3ds": true}
	env.provider.mu.Unlock()
	result, err := env.handle(Event{ID: "evt_in_3ds_1", Type: "customer.subscription.created", SubscriptionID: "sub_in_3ds"})
	if err != nil || result.Outcome != OutcomeIgnored {
		t.Fatalf("an event during 3D Secure = %+v %v", result, err)
	}
	if env.bound("sub_in_3ds") || len(env.provider.cancels) != 0 || len(env.provider.refunds) != 0 || env.count(`SELECT COUNT(*) FROM sesame_billing_refusals`) != 0 {
		t.Fatalf("a checkout still in progress was decided")
	}
	env.provider.mu.Lock()
	env.provider.openSessions = nil
	env.provider.mu.Unlock()
	view.Status = StatusActive
	env.provider.set(view)
	if result, err := env.handle(Event{ID: "evt_in_3ds_2", Type: "checkout.session.completed", SubscriptionID: "sub_in_3ds", CheckoutSessionID: "cs_auto_sub_in_3ds", ReferenceAccountID: account}); err != nil || result.Outcome != OutcomeApplied || !env.bound("sub_in_3ds") {
		t.Fatalf("the completed checkout = %+v %v", result, err)
	}
}

func TestEventsAfterARefusalAskStripeNothing(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-quiet")
	env.paidView(account, "sub_outside_quiet")
	env.provider.setCountry("cs_auto_sub_outside_quiet", "CH")
	if _, err := env.handle(Event{ID: "evt_outside_quiet_1", Type: "customer.subscription.created", SubscriptionID: "sub_outside_quiet"}); err != nil {
		t.Fatal(err)
	}
	calls, refunds := env.provider.countryCalls, len(env.provider.refunds)
	if result, err := env.handle(Event{ID: "evt_outside_quiet_2", Type: "customer.subscription.updated", SubscriptionID: "sub_outside_quiet"}); err != nil || result.Outcome != OutcomeIgnored {
		t.Fatalf("a later event for a refused purchase = %+v %v", result, err)
	}
	if env.provider.countryCalls != calls || len(env.provider.refunds) != refunds || env.provider.cancelCount("sub_outside_quiet") != 1 {
		t.Fatalf("a later event looked the country up again or moved money again")
	}
	if state, err := env.store.PlanState(context.Background(), account); err != nil || state.State != PlanNone || state.RefusedAt == nil {
		t.Fatalf("the state after a refusal = %+v %v", state, err)
	}
}

func (e *coreEnv) handle(event Event) (EventResult, error) {
	e.t.Helper()
	result, err := e.store.HandleEvent(context.Background(), e.provider, event)
	if err == nil && result.Queued != "" {
		err = e.store.FinishQueued(context.Background(), e.provider, result.Queued)
	}
	return result, err
}

func (e *coreEnv) refuse(account, subscription string) {
	e.t.Helper()
	e.paidView(account, subscription)
	e.provider.setCountry("cs_auto_"+subscription, "GB")
	if result, err := e.handle(Event{ID: "evt_refuse_" + subscription, Type: "customer.subscription.created", SubscriptionID: subscription}); err != nil || result.Rejection != RejectedOutsideEU {
		e.t.Fatalf("refusal = %+v %v", result, err)
	}
}

func TestARefusalAfterAnEarlierPlanIsShownUntilANewerCheckout(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-returning")
	old := SubscriptionView{SubscriptionID: "sub_old_plan", AccountID: account, CustomerID: "cus_old_plan", Status: StatusCanceled, PriceID: "price_fictional_yearly", CurrentPeriodEnd: time.Now().UTC().Add(-time.Hour).Truncate(time.Second)}
	env.provider.set(old)
	if err := env.store.Apply(context.Background(), "fake", account, old, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE sesame_billing_subscriptions SET updated_at = NOW() - INTERVAL '1 day' WHERE provider_subscription_id = 'sub_old_plan'`); err != nil {
		t.Fatal(err)
	}
	env.refuse(account, "sub_returning_refused")
	state, err := env.store.PlanState(context.Background(), account)
	if err != nil || state.State != PlanEnded || state.RefusedAt == nil || state.RefusalPending {
		t.Fatalf("an ended plan with a later refusal = %+v %v", state, err)
	}
	if err := env.store.RecordCheckout(context.Background(), "fake", account, "cs_newer_checkout"); err != nil {
		t.Fatal(err)
	}
	if state, _ := env.store.PlanState(context.Background(), account); state.RefusedAt != nil {
		t.Fatalf("a newer checkout still shows the old refusal")
	}
}

func TestARefusalIsShownForThirtyDaysWithItsRefundState(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-pending-notice")
	env.provider.failLatest = true
	env.refuse(account, "sub_pending_notice")
	if state, _ := env.store.PlanState(context.Background(), account); state.RefusedAt == nil || !state.RefusalPending {
		t.Fatalf("a refusal whose refund waits = %+v", state)
	}
	env.store.now = func() time.Time { return time.Now().UTC().Add(31 * 24 * time.Hour) }
	if state, _ := env.store.PlanState(context.Background(), account); state.RefusedAt != nil {
		t.Fatalf("a refusal from a month ago is still shown")
	}
}

func TestTheQueueNeverCancelsARefusedPurchaseTwice(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-one-cancel")
	env.provider.failLatest = true
	env.refuse(account, "sub_one_cancel")
	var captured bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&captured, nil)))
	defer slog.SetDefault(previous)
	for _, later := range []time.Duration{time.Hour, 5 * time.Hour, 4 * 24 * time.Hour} {
		env.store.now = func() time.Time { return time.Now().UTC().Add(later) }
		if _, err := env.store.RunPendingCancels(context.Background(), env.provider, 10); err != nil {
			t.Fatal(err)
		}
	}
	if env.provider.cancelCount("sub_one_cancel") != 1 {
		t.Fatalf("the queue cancelled a refused purchase %d times", env.provider.cancelCount("sub_one_cancel"))
	}
	if !bytes.Contains(captured.Bytes(), []byte("level=ERROR")) || !bytes.Contains(captured.Bytes(), []byte("Stripe dashboard")) {
		t.Fatalf("a refusal refund stuck for days was not reported: %s", captured.String())
	}
}

func TestAnOrphanEventLeavesAQueuedRefundToTheQueue(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-deleted")
	env.provider.failCancel = true
	env.refuse(account, "sub_refused_deleted")
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, account); err != nil {
		t.Fatal(err)
	}
	env.provider.failCancel = false
	refunds, cancels := len(env.provider.refunds), env.provider.cancelCount("sub_refused_deleted")
	if result, err := env.store.HandleEvent(context.Background(), env.provider, Event{ID: "evt_refused_deleted", Type: "customer.subscription.updated", SubscriptionID: "sub_refused_deleted"}); err != nil || result.Outcome != OutcomeIgnored {
		t.Fatalf("an event for a refused purchase of a deleted account = %+v %v", result, err)
	}
	if len(env.provider.refunds) != refunds || env.provider.cancelCount("sub_refused_deleted") != cancels {
		t.Fatalf("an orphan event moved money for a refund the queue owns")
	}
}

func TestTheRefusingEventMovesNoMoneyInsideItsTransaction(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-after-commit")
	env.paidView(account, "sub_after_commit")
	env.provider.setCountry("cs_auto_sub_after_commit", "US")
	result, err := env.store.HandleEvent(context.Background(), env.provider, Event{ID: "evt_after_commit", Type: "customer.subscription.created", SubscriptionID: "sub_after_commit"})
	if err != nil || result.Queued != "sub_after_commit" {
		t.Fatalf("the refusing event = %+v %v", result, err)
	}
	if len(env.provider.cancels) != 0 || len(env.provider.refunds) != 0 {
		t.Fatalf("the refusing event called Stripe while it held its locks")
	}
}

func TestAnAbandonedCheckoutIsNeitherBoundNorRefused(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("eu-buyer-abandoned")
	view := env.paidView(account, "sub_abandoned")
	view.Status = StatusIncompleteExpired
	env.provider.set(view)
	env.provider.mu.Lock()
	env.provider.sessionStatus = map[string]string{"cs_auto_sub_abandoned": SessionExpired}
	env.provider.mu.Unlock()
	result, err := env.handle(Event{ID: "evt_abandoned", Type: "customer.subscription.deleted", SubscriptionID: "sub_abandoned"})
	if err != nil || result.Outcome != OutcomeIgnored || env.bound("sub_abandoned") || env.count(`SELECT COUNT(*) FROM sesame_billing_refusals`) != 0 {
		t.Fatalf("an abandoned checkout = %+v %v", result, err)
	}
	live := env.account("outside-eu-expired-live")
	env.paidView(live, "sub_expired_live")
	env.provider.mu.Lock()
	env.provider.sessionStatus["cs_auto_sub_expired_live"] = SessionExpired
	env.provider.mu.Unlock()
	if result, err := env.handle(Event{ID: "evt_expired_live", Type: "customer.subscription.updated", SubscriptionID: "sub_expired_live"}); err != nil || result.Rejection != RejectedOutsideEU {
		t.Fatalf("a live subscription behind an expired session with no country = %+v %v", result, err)
	}
}

func TestAStuckCancelIsReportedAsACancelNotARefund(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-stuck-cancel")
	env.provider.failCancel = true
	env.refuse(account, "sub_stuck_cancel")
	var captured bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&captured, nil)))
	defer slog.SetDefault(previous)
	env.store.now = func() time.Time { return time.Now().UTC().Add(4 * 24 * time.Hour) }
	if _, err := env.store.RunPendingCancels(context.Background(), env.provider, 10); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(captured.Bytes(), []byte("Cancel the subscription in the Stripe dashboard first")) || bytes.Contains(captured.Bytes(), []byte("Refund the payment in the Stripe dashboard")) {
		t.Fatalf("a stuck cancel was reported as %s", captured.String())
	}
}

func TestAnExpiredNewerCheckoutStillHidesTheOldRefusal(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-retry-abandoned")
	env.refuse(account, "sub_retry_abandoned")
	if err := env.store.RecordCheckout(context.Background(), "fake", account, "cs_retry_abandoned"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_billing_checkouts WHERE provider_session_id = 'cs_retry_abandoned'`); err != nil {
		t.Fatal(err)
	}
	if state, _ := env.store.PlanState(context.Background(), account); state.RefusedAt != nil {
		t.Fatalf("the old refusal came back after the newer checkout expired")
	}
}

func TestLaterEventsNeverCutTheBackoffShort(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-backoff")
	env.provider.failLatest = true
	env.refuse(account, "sub_backoff")
	var due time.Time
	if err := env.db.QueryRow(`SELECT next_attempt_at FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_backoff'`).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if _, err := env.handle(Event{ID: "evt_backoff_later", Type: "invoice.updated", SubscriptionID: "sub_backoff"}); err != nil {
		t.Fatal(err)
	}
	var after time.Time
	if err := env.db.QueryRow(`SELECT next_attempt_at FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_backoff'`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if !after.Equal(due) {
		t.Fatalf("a later event moved the next try from %v to %v", due, after)
	}
}

func TestARefusedPurchaseWhoseRefundStripeCannotFindStaysQueuedAndAlerts(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("outside-eu-refund-gone")
	env.provider.latestErr = ErrSubscriptionGone
	var captured bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&captured, nil)))
	defer slog.SetDefault(previous)
	env.refuse(account, "sub_refund_gone")
	env.store.now = func() time.Time { return time.Now().UTC().Add(time.Hour) }
	if _, err := env.store.RunPendingCancels(context.Background(), env.provider, 10); err != nil {
		t.Fatal(err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_refund_gone' AND refund AND NOT completed`) != 1 {
		t.Fatalf("a refund Stripe could not find was marked done although nothing was refunded")
	}
	if state, _ := env.store.PlanState(context.Background(), account); state.RefusedAt == nil || !state.RefusalPending {
		t.Fatalf("a refusal whose refund never happened is shown as refunded: %+v", state)
	}
	if !bytes.Contains(captured.Bytes(), []byte("Refund the payment in the Stripe dashboard")) {
		t.Fatalf("a refund Stripe could not find raised no alert: %s", captured.String())
	}
}

func TestAnOrphanWhoseRefundStripeCannotFindIsLeftToTheQueue(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("orphan-refund-gone")
	env.paidView(account, "sub_orphan_refund_gone")
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, account); err != nil {
		t.Fatal(err)
	}
	env.provider.latestErr = ErrSubscriptionGone
	if _, err := env.store.HandleEvent(context.Background(), env.provider, Event{ID: "evt_orphan_refund_gone", Type: "customer.subscription.updated", SubscriptionID: "sub_orphan_refund_gone"}); err != nil {
		t.Fatal(err)
	}
	if env.provider.cancelCount("sub_orphan_refund_gone") != 1 {
		t.Fatalf("the orphan was not cancelled")
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_orphan_refund_gone' AND refund AND NOT completed`) != 1 {
		t.Fatalf("an orphan whose refund Stripe could not find was not left to the queue")
	}
}

func TestARefusalRetiresItsCheckoutWhenTheSubscriptionEventComesFirst(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("outside-eu-checkout-row")
	if err := env.store.RecordCheckout(ctx, "fake", account, "cs_auto_sub_checkout_row"); err != nil {
		t.Fatal(err)
	}
	generation := env.count(`SELECT COALESCE((SELECT generation FROM sesame_billing_checkout_generations WHERE account_id = $1), 0)`, account)
	env.refuse(account, "sub_checkout_row")
	if env.count(`SELECT COUNT(*) FROM sesame_billing_checkouts WHERE provider_session_id = 'cs_auto_sub_checkout_row'`) != 0 {
		t.Fatalf("the refused checkout stayed open, so a retry the same day could get it back")
	}
	if env.count(`SELECT COALESCE((SELECT generation FROM sesame_billing_checkout_generations WHERE account_id = $1), 0)`, account) != generation+1 {
		t.Fatalf("the checkout generation did not move on after the refusal")
	}
}
