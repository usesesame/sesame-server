package billing

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/testdb"
)

type fakeProvider struct {
	mu            sync.Mutex
	subscriptions map[string]SubscriptionView
	down          bool
	fetches       int
	cancels       []string
	refunds       []string
	expired       []string
	paused        chan struct{}
	onFetch       func(string)
	lists         int
	endless       bool
	hangList      bool
	sessionOf     map[string]string
	db            *sql.DB
	listCalls     []string
	paidSince     []paidSinceCall
	resume        chan struct{}
	failCancel    bool
	failRefund    bool
	refundErr     error
	countries     map[string]string
	openSessions  map[string]bool
	sessionStatus map[string]string
	failLatest    bool
	latestErr     error
	countryFails  bool
	countryCalls  int
}

func newFakeProvider() *fakeProvider {
	return &fakeProvider{subscriptions: map[string]SubscriptionView{}}
}

func (p *fakeProvider) Name() string { return "fake" }

func (p *fakeProvider) set(view SubscriptionView) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.subscriptions[view.SubscriptionID] = view
	if view.AccountID == "" || p.db == nil || p.sessionOf[view.SubscriptionID] != "" {
		return
	}
	if p.sessionOf == nil {
		p.sessionOf = map[string]string{}
	}
	session := "cs_auto_" + view.SubscriptionID
	p.sessionOf[view.SubscriptionID] = session
	if _, err := p.db.Exec(`INSERT INTO sesame_billing_created_checkouts (provider_session_id, provider) VALUES ($1, 'fake') ON CONFLICT DO NOTHING`, session); err != nil {
		panic(err)
	}
}

func (p *fakeProvider) foreign(id string) {
	p.createdBy(id, "cs_not_created_here_"+id)
}

type paidSinceCall struct {
	id    string
	since time.Time
}

func (p *fakeProvider) ListSubscriptions(ctx context.Context, status, after string) ([]ListedSubscription, string, error) {
	if p.hangList {
		<-ctx.Done()
		return nil, "", ctx.Err()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lists++
	p.listCalls = append(p.listCalls, status+"@"+after)
	if p.down {
		return nil, "", errors.New("fictional provider outage")
	}
	if p.endless {
		return nil, fmt.Sprintf("page%d", p.lists), nil
	}
	listed := make([]ListedSubscription, 0, len(p.subscriptions))
	for id, view := range p.subscriptions {
		if view.Status == status {
			listed = append(listed, ListedSubscription{ID: id, AccountID: view.AccountID, Status: view.Status})
		}
	}
	return listed, "", nil
}

func (p *fakeProvider) RefundInvoicesPaidSince(_ context.Context, id string, since time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down || p.failRefund {
		return errors.New("fictional provider outage")
	}
	if p.refundErr != nil {
		return p.refundErr
	}
	p.paidSince = append(p.paidSince, paidSinceCall{id: id, since: since})
	return nil
}

func (p *fakeProvider) FetchSubscription(_ context.Context, id string) (SubscriptionView, error) {
	if p.onFetch != nil {
		p.onFetch(id)
	}
	p.mu.Lock()
	p.fetches++
	down := p.down
	view, ok := p.subscriptions[id]
	paused, resume := p.paused, p.resume
	p.paused = nil
	p.mu.Unlock()
	if paused != nil {
		close(paused)
		<-resume
	}
	if down {
		return SubscriptionView{}, errors.New("fictional provider outage")
	}
	if !ok {
		return SubscriptionView{}, ErrSubscriptionGone
	}
	return view, nil
}

func (p *fakeProvider) CancelSubscription(_ context.Context, id string) (SubscriptionView, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down || p.failCancel {
		return SubscriptionView{}, errors.New("fictional provider outage")
	}
	view, ok := p.subscriptions[id]
	if !ok {
		return SubscriptionView{}, ErrSubscriptionGone
	}
	p.cancels = append(p.cancels, id)
	view.Status = StatusCanceled
	p.subscriptions[id] = view
	return view, nil
}

func (p *fakeProvider) RefundLatestPayment(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down || p.failLatest {
		return errors.New("fictional provider outage")
	}
	if p.latestErr != nil {
		return p.latestErr
	}
	p.refunds = append(p.refunds, id)
	return nil
}

func (p *fakeProvider) CheckoutSessionOf(_ context.Context, id string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down {
		return "", errors.New("fictional provider outage")
	}
	return p.sessionOf[id], nil
}

func (p *fakeProvider) CheckoutCountry(_ context.Context, session string) (string, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.countryCalls++
	if p.down || p.countryFails {
		return "", "", errors.New("fictional provider outage")
	}
	if status, ok := p.sessionStatus[session]; ok {
		return p.countries[session], status, nil
	}
	if p.openSessions[session] {
		return "", "open", nil
	}
	if country, ok := p.countries[session]; ok {
		return country, SessionComplete, nil
	}
	return "LT", SessionComplete, nil
}

func (p *fakeProvider) createdBy(id, session string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sessionOf == nil {
		p.sessionOf = map[string]string{}
	}
	p.sessionOf[id] = session
}

func (p *fakeProvider) ExpireCheckoutSession(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down {
		return errors.New("fictional provider outage")
	}
	p.expired = append(p.expired, id)
	return nil
}

func (p *fakeProvider) cancelled(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, value := range p.cancels {
		if value == id {
			return true
		}
	}
	return false
}

func (p *fakeProvider) refunded(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, value := range p.refunds {
		if value == id {
			return true
		}
	}
	return false
}

type coreEnv struct {
	t        *testing.T
	db       *sql.DB
	store    *Store
	accounts *accounts.PostgresStore
	provider *fakeProvider
}

func newCoreEnv(t *testing.T) *coreEnv {
	t.Helper()
	accountStore := testdb.Open(t, accounts.Open)
	db := accountStore.DB()
	serialize, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := serialize.ExecContext(context.Background(), `SELECT pg_advisory_lock(762374923)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = serialize.ExecContext(context.Background(), `SELECT pg_advisory_unlock(762374923)`)
		_ = serialize.Close()
	})
	if _, err := db.ExecContext(context.Background(), `TRUNCATE sesame_billing_events, sesame_billing_pending_cancels, sesame_billing_checkouts, sesame_billing_prices, sesame_billing_created_checkouts`); err != nil {
		t.Fatal(err)
	}
	provider := newFakeProvider()
	provider.db = db
	return &coreEnv{t: t, db: db, store: NewStore(db, "price_fictional_monthly", "price_fictional_yearly"), accounts: accountStore, provider: provider}
}

func (e *coreEnv) waitForAdvisoryWaiter() {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var waiting int
		if err := e.db.QueryRow(`
			SELECT COUNT(*) FROM pg_locks
			WHERE locktype = 'advisory' AND NOT granted AND NOT (classid = 0 AND objid = 762374923)
		`).Scan(&waiting); err != nil {
			e.t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
		runtime.Gosched()
	}
	e.t.Fatalf("nothing started waiting for an account lock")
}

func accountLockHeldElsewhere(t *testing.T, db *sql.DB, accountID string) bool {
	t.Helper()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var acquired bool
	if err := conn.QueryRowContext(context.Background(), `SELECT pg_try_advisory_lock(hashtextextended('sesame-billing-account:' || $1, 0))`, accountID).Scan(&acquired); err != nil {
		t.Fatal(err)
	}
	if acquired {
		if _, err := conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock(hashtextextended('sesame-billing-account:' || $1, 0))`, accountID); err != nil {
			t.Fatal(err)
		}
	}
	return !acquired
}

func waitUntilLockFree(t *testing.T, db *sql.DB, accountID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for accountLockHeldElsewhere(t, db, accountID) {
		if time.Now().After(deadline) {
			t.Fatalf("an account lock stayed held after its holder released or abandoned it")
		}
		runtime.Gosched()
	}
}

func (e *coreEnv) account(id string) string {
	e.t.Helper()
	ctx := context.Background()
	if _, err := e.db.ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1`, id); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.db.ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash, beta_access, email_verified_at) VALUES ($1, $2, 'fictional-unused-hash', TRUE, NOW())`, id, id+"@example.invalid"); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _, _ = e.db.ExecContext(context.Background(), `DELETE FROM sesame_accounts WHERE id = $1`, id) })
	return id
}

func (e *coreEnv) syncAllowed(accountID string) accounts.SyncAccess {
	e.t.Helper()
	access, err := e.accounts.SyncAccess(context.Background(), accountID)
	if err != nil {
		e.t.Fatal(err)
	}
	return access
}

func (e *coreEnv) liveLicence(accountID string) (status string, expires, grace sql.NullTime) {
	e.t.Helper()
	err := e.db.QueryRowContext(context.Background(), `
		SELECT status, expires_at, grace_ends_at FROM sesame_licences
		WHERE account_id = $1 AND product = 'sync' AND source = 'billing' AND status IN ('active', 'grace_period')
	`, accountID).Scan(&status, &expires, &grace)
	if errors.Is(err, sql.ErrNoRows) {
		return "", expires, grace
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return status, expires, grace
}

func (e *coreEnv) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func view(subscription, account, status string, periodEnd time.Time) SubscriptionView {
	return SubscriptionView{SubscriptionID: subscription, CustomerID: "cus_" + strings.TrimPrefix(subscription, "sub_"), AccountID: account, Status: status, PriceID: "price_fictional_monthly", CurrentPeriodEnd: periodEnd}
}

func TestAnActiveSubscriptionGrantsSyncUntilThePeriodEndPlusTheMargin(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("billing-core-active")
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour).Truncate(time.Second)
	for _, status := range []string{StatusActive, StatusTrialing} {
		if err := env.store.Apply(context.Background(), "fake", account, view("sub_coreactive", account, status, periodEnd), "test"); err != nil {
			t.Fatalf("apply %s: %v", status, err)
		}
		state, expires, _ := env.liveLicence(account)
		if state != "active" || !expires.Valid || !expires.Time.Equal(periodEnd.Add(ActiveMargin)) {
			t.Fatalf("%s gave licence %q ending %v, want active ending %v", status, state, expires.Time, periodEnd.Add(ActiveMargin))
		}
		if !env.syncAllowed(account).Allowed {
			t.Fatalf("%s did not allow Sync", status)
		}
	}
	events := env.count(`SELECT COUNT(*) FROM sesame_entitlement_events WHERE account_id = $1`, account)
	var updated time.Time
	if err := env.db.QueryRow(`SELECT updated_at FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_coreactive'`).Scan(&updated); err != nil {
		t.Fatal(err)
	}
	if err := env.store.Apply(context.Background(), "fake", account, view("sub_coreactive", account, StatusTrialing, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	var again time.Time
	if err := env.db.QueryRow(`SELECT updated_at FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_coreactive'`).Scan(&again); err != nil {
		t.Fatal(err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_entitlement_events WHERE account_id = $1`, account) != events || !again.Equal(updated) {
		t.Fatalf("applying the same view twice changed something")
	}
	if env.count(`SELECT COUNT(*) FROM sesame_licences WHERE account_id = $1`, account) != 1 {
		t.Fatalf("one subscription made more than one licence")
	}
}

func TestEndingStatusesEndTheLicenceAndIncompleteGrantsNothing(t *testing.T) {
	env := newCoreEnv(t)
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	for _, status := range []string{StatusCanceled, StatusUnpaid, StatusIncompleteExpired, StatusPaused} {
		account := env.account("billing-core-end-" + status)
		subscription := "sub_end_" + status
		if err := env.store.Apply(context.Background(), "fake", account, view(subscription, account, StatusActive, periodEnd), "test"); err != nil {
			t.Fatal(err)
		}
		if err := env.store.Apply(context.Background(), "fake", account, view(subscription, account, status, periodEnd), "test"); err != nil {
			t.Fatal(err)
		}
		if state, _, _ := env.liveLicence(account); state != "" {
			t.Fatalf("%s left a %s licence", status, state)
		}
		if env.syncAllowed(account).Allowed {
			t.Fatalf("%s still allows Sync", status)
		}
	}
	account := env.account("billing-core-incomplete")
	if err := env.store.Apply(context.Background(), "fake", account, view("sub_incomplete", account, StatusIncomplete, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_licences WHERE account_id = $1`, account) != 0 {
		t.Fatalf("an incomplete subscription wrote a licence")
	}
	if err := env.store.Apply(context.Background(), "fake", account, view("sub_unknown", account, "mystery", periodEnd), "test"); !errors.Is(err, ErrUnknownStatus) {
		t.Fatalf("an unknown status = %v", err)
	}
}

func TestPastDueGivesThreeDaysFromTheFirstFailureAndPayingRestoresSync(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("billing-core-past-due")
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	ctx := context.Background()
	if err := env.store.Apply(ctx, "fake", account, view("sub_pastdue", account, StatusActive, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	firstFailure := time.Now().UTC().Add(-50 * time.Hour).Truncate(time.Second)
	env.store.now = func() time.Time { return firstFailure }
	if err := env.store.Apply(ctx, "fake", account, view("sub_pastdue", account, StatusPastDue, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	state, _, grace := env.liveLicence(account)
	if state != "grace_period" || !grace.Time.Equal(firstFailure.Add(GracePeriod)) {
		t.Fatalf("past_due gave %q until %v, want grace until %v", state, grace.Time, firstFailure.Add(GracePeriod))
	}
	env.store.now = func() time.Time { return firstFailure.Add(40 * time.Hour) }
	second := view("sub_pastdue", account, StatusPastDue, periodEnd)
	second.CancelAtPeriodEnd = true
	if err := env.store.Apply(ctx, "fake", account, second, "test"); err != nil {
		t.Fatal(err)
	}
	if _, _, again := env.liveLicence(account); !again.Time.Equal(grace.Time) {
		t.Fatalf("a second failure moved the grace end from %v to %v", grace.Time, again.Time)
	}
	env.store.now = func() time.Time { return time.Now().UTC() }
	if !env.syncAllowed(account).Allowed {
		t.Fatalf("Sync stopped inside the grace period")
	}
	if _, err := env.db.Exec(`UPDATE sesame_billing_subscriptions SET first_failure_at = NOW() - INTERVAL '73 hours' WHERE provider_subscription_id = 'sub_pastdue'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE sesame_licences SET grace_ends_at = NOW() - INTERVAL '1 hour' WHERE account_id = $1 AND status = 'grace_period'`, account); err != nil {
		t.Fatal(err)
	}
	if expired, err := env.store.Sweep(ctx); err != nil || expired < 1 {
		t.Fatalf("sweep ended %d licences: %v", expired, err)
	}
	if access := env.syncAllowed(account); access.Allowed || access.Denial != accounts.SyncDeniedPaymentDue {
		t.Fatalf("after the grace period Sync access = %+v, want payment due", access)
	}
	if err := env.store.Apply(ctx, "fake", account, view("sub_pastdue", account, StatusPastDue, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_licences WHERE account_id = $1 AND status IN ('active', 'grace_period')`, account) != 0 {
		t.Fatalf("a past_due view after the grace period opened Sync again")
	}
	if err := env.store.Apply(ctx, "fake", account, view("sub_pastdue", account, StatusActive, periodEnd.Add(30*24*time.Hour)), "test"); err != nil {
		t.Fatal(err)
	}
	if !env.syncAllowed(account).Allowed {
		t.Fatalf("paying again did not restore Sync")
	}
	var first sql.NullTime
	if err := env.db.QueryRow(`SELECT first_failure_at FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_pastdue'`).Scan(&first); err != nil || first.Valid {
		t.Fatalf("a paid subscription kept its failure time: %v %v", first, err)
	}
}

func TestASubscriptionOrCustomerBoundToOneAccountCannotMoveToAnother(t *testing.T) {
	env := newCoreEnv(t)
	alpha := env.account("billing-core-bind-a")
	bravo := env.account("billing-core-bind-b")
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	ctx := context.Background()
	if err := env.store.Apply(ctx, "fake", alpha, view("sub_bind", alpha, StatusActive, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	if err := env.store.Apply(ctx, "fake", bravo, view("sub_bind", bravo, StatusActive, periodEnd), "test"); !errors.Is(err, ErrBindingConflict) {
		t.Fatalf("moving a subscription to another account = %v", err)
	}
	other := view("sub_bind_other", bravo, StatusActive, periodEnd)
	other.CustomerID = "cus_bind"
	if err := env.store.Apply(ctx, "fake", bravo, other, "test"); !errors.Is(err, ErrBindingConflict) {
		t.Fatalf("binding alpha's customer to bravo = %v", err)
	}
	if env.syncAllowed(bravo).Allowed {
		t.Fatalf("bravo got Sync from alpha's subscription")
	}
	if err := env.store.Apply(ctx, "fake", "billing-core-nobody", view("sub_nobody", "billing-core-nobody", StatusActive, periodEnd), "test"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("applying to a missing account = %v", err)
	}
}

func TestAnEventIsRecordedAndAppliedOnceFromAFreshFetch(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("billing-core-event")
	ctx := context.Background()
	env.provider.set(view("sub_event", account, StatusActive, time.Now().UTC().Add(30*24*time.Hour)))
	event := Event{ID: "evt_once", Type: "customer.subscription.updated", SubscriptionID: "sub_event"}
	if result, err := env.store.HandleEvent(ctx, env.provider, event); err != nil || result.Outcome != OutcomeApplied {
		t.Fatalf("first delivery = %+v %v", result, err)
	}
	fetched := env.provider.fetches
	if result, err := env.store.HandleEvent(ctx, env.provider, event); err != nil || result.Outcome != OutcomeAlreadyProcessed {
		t.Fatalf("second delivery = %+v %v", result, err)
	}
	if env.provider.fetches != fetched {
		t.Fatalf("a replayed event asked the provider again")
	}
	if processed, err := env.store.EventProcessed(ctx, "evt_once"); err != nil || !processed {
		t.Fatalf("EventProcessed = %v %v", processed, err)
	}

	env.provider.down = true
	failing := Event{ID: "evt_down", Type: "invoice.paid", SubscriptionID: "sub_event"}
	if _, err := env.store.HandleEvent(ctx, env.provider, failing); err == nil {
		t.Fatalf("a failed fetch was reported as handled")
	}
	if processed, _ := env.store.EventProcessed(ctx, "evt_down"); processed {
		t.Fatalf("an event whose fetch failed was recorded as done")
	}
	env.provider.down = false
	if result, err := env.store.HandleEvent(ctx, env.provider, failing); err != nil || result.Outcome != OutcomeApplied {
		t.Fatalf("the redelivery = %+v %v", result, err)
	}
	if result, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_nothing", Type: "checkout.session.expired"}); err != nil || result.Outcome != OutcomeIgnored {
		t.Fatalf("an event with no subscription = %+v %v", result, err)
	}
}

func TestEventsInReverseOrderEndInTheProvidersCurrentState(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("billing-core-order")
	ctx := context.Background()
	current := view("sub_order", account, StatusCanceled, time.Now().UTC().Add(30*24*time.Hour))
	env.provider.set(current)
	for _, id := range []string{"evt_order_deleted", "evt_order_updated", "evt_order_created"} {
		if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: id, Type: "customer.subscription.updated", SubscriptionID: "sub_order"}); err != nil {
			t.Fatal(err)
		}
	}
	if env.syncAllowed(account).Allowed {
		t.Fatalf("a cancelled subscription allows Sync after out of order events")
	}
	if env.count(`SELECT COUNT(*) FROM sesame_licences WHERE account_id = $1`, account) != 0 {
		t.Fatalf("a subscription that was cancelled before any event wrote a licence")
	}
}

func TestTheAccountComesFromTheStoredBindingAndMismatchesAreRejected(t *testing.T) {
	env := newCoreEnv(t)
	alpha := env.account("billing-core-claim-a")
	bravo := env.account("billing-core-claim-b")
	ctx := context.Background()
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)

	env.provider.set(view("sub_claim_unrecorded", alpha, StatusActive, periodEnd))
	unrecorded := Event{ID: "evt_claim_unrecorded", Type: "checkout.session.completed", SubscriptionID: "sub_claim_unrecorded", ReferenceAccountID: bravo, CheckoutSessionID: "cs_not_ours"}
	if result, err := env.store.HandleEvent(ctx, env.provider, unrecorded); err != nil || result.Outcome == OutcomeApplied {
		t.Fatalf("a checkout this server did not create = %+v %v", result, err)
	}
	if env.provider.cancelled("sub_claim_unrecorded") || env.provider.refunded("sub_claim_unrecorded") {
		t.Fatalf("a checkout this server did not create was cancelled or refunded")
	}
	if err := env.store.RecordCheckout(ctx, "fake", alpha, "cs_ours_forged"); err != nil {
		t.Fatal(err)
	}
	env.provider.set(view("sub_claim_forged", alpha, StatusActive, periodEnd))
	forged := Event{ID: "evt_claim_forged", Type: "checkout.session.completed", SubscriptionID: "sub_claim_forged", ReferenceAccountID: bravo, CheckoutSessionID: "cs_ours_forged"}
	if result, err := env.store.HandleEvent(ctx, env.provider, forged); err != nil || result.Outcome != OutcomeRejected {
		t.Fatalf("a checkout naming another account = %+v %v", result, err)
	}
	if env.syncAllowed(alpha).Allowed || env.syncAllowed(bravo).Allowed {
		t.Fatalf("a mismatched checkout granted Sync")
	}
	if !env.provider.cancelled("sub_claim_forged") || !env.provider.refunded("sub_claim_forged") {
		t.Fatalf("a mismatched checkout that was never bound kept charging: cancels=%v refunds=%v", env.provider.cancels, env.provider.refunds)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_claim_forged'`) != 0 {
		t.Fatalf("a mismatched checkout was bound")
	}

	env.provider.set(view("sub_claim", alpha, StatusActive, periodEnd))
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_claim_ok", Type: "checkout.session.completed", SubscriptionID: "sub_claim", ReferenceAccountID: alpha}); err != nil {
		t.Fatal(err)
	}
	if !env.syncAllowed(alpha).Allowed {
		t.Fatalf("a matching checkout did not grant Sync")
	}
	moved := view("sub_claim", bravo, StatusPastDue, periodEnd)
	env.provider.set(moved)
	if result, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_claim_move", Type: "customer.subscription.updated", SubscriptionID: "sub_claim"}); err != nil || result.Outcome != OutcomeApplied {
		t.Fatalf("metadata naming another account on a bound subscription = %+v %v", result, err)
	}
	if env.syncAllowed(bravo).Allowed || env.provider.cancelled("sub_claim") {
		t.Fatalf("a metadata edit moved or cancelled a bound subscription")
	}
	if status, _, _ := env.liveLicence(alpha); status != "grace_period" {
		t.Fatalf("the stored owner did not get the provider's state: %q", status)
	}

	env.provider.foreign("sub_claim_missing")
	env.provider.set(view("sub_claim_missing", "billing-core-nobody", StatusActive, periodEnd))
	if result, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_sub_claim_missing", Type: "customer.subscription.created", SubscriptionID: "sub_claim_missing"}); err != nil || result.Outcome != OutcomeIgnored {
		t.Fatalf("a subscription naming an account this database does not have = %+v %v", result, err)
	}
	if env.provider.cancelled("sub_claim_missing") || env.provider.refunded("sub_claim_missing") {
		t.Fatalf("a subscription whose checkout this database never recorded was cancelled or refunded")
	}
}

func TestASubscriptionWhoseCustomerBelongsToAnotherAccountIsCancelledAndRefunded(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	alpha := env.account("billing-core-customer-a")
	bravo := env.account("billing-core-customer-b")
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	first := view("sub_customer_a", alpha, StatusActive, periodEnd)
	first.CustomerID = "cus_shared"
	if err := env.store.Apply(ctx, "fake", alpha, first, "test"); err != nil {
		t.Fatal(err)
	}
	stolen := view("sub_customer_b", bravo, StatusActive, periodEnd)
	stolen.CustomerID = "cus_shared"
	env.provider.set(stolen)
	if err := env.store.RecordCheckout(ctx, "fake", bravo, "cs_customer_b"); err != nil {
		t.Fatal(err)
	}
	env.provider.createdBy("sub_customer_b", "cs_customer_b")
	if result, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_customer_b", Type: "customer.subscription.created", SubscriptionID: "sub_customer_b"}); err != nil || result.Outcome != OutcomeRejected {
		t.Fatalf("a subscription on another account's customer = %+v %v", result, err)
	}
	if !env.provider.cancelled("sub_customer_b") || !env.provider.refunded("sub_customer_b") {
		t.Fatalf("it was left charging: cancels=%v refunds=%v", env.provider.cancels, env.provider.refunds)
	}
	if env.syncAllowed(bravo).Allowed || !env.syncAllowed(alpha).Allowed || env.count(`SELECT COUNT(*) FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_customer_b'`) != 0 {
		t.Fatalf("the conflicting subscription was bound or moved access")
	}
}

func TestASecondLiveSubscriptionForOneAccountIsCancelled(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("billing-core-twice")
	ctx := context.Background()
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	env.provider.set(view("sub_twice_a", account, StatusActive, periodEnd))
	second := view("sub_twice_b", account, StatusActive, periodEnd)
	second.CustomerID = "cus_twice_a"
	env.provider.set(second)
	for _, id := range []string{"sub_twice_a", "sub_twice_b"} {
		if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_" + id, Type: "checkout.session.completed", SubscriptionID: id, ReferenceAccountID: account}); err != nil {
			t.Fatal(err)
		}
	}
	if len(env.provider.cancels) != 1 || env.provider.cancels[0] != "sub_twice_b" || !env.provider.refunded("sub_twice_b") || env.provider.refunded("sub_twice_a") {
		t.Fatalf("cancels = %v refunds = %v, want the second subscription cancelled and refunded", env.provider.cancels, env.provider.refunds)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_subscriptions WHERE account_id = $1 AND status = 'active'`, account) != 1 {
		t.Fatalf("an account kept two live subscriptions")
	}
	if !env.syncAllowed(account).Allowed {
		t.Fatalf("the first subscription lost Sync")
	}
}

func TestAReversalCancelsAtTheProviderAndEndsSync(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("billing-core-refund")
	ctx := context.Background()
	live := view("sub_refund", account, StatusActive, time.Now().UTC().Add(30*24*time.Hour))
	live.LatestInvoiceID = "in_latest"
	env.provider.set(live)
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_refund_paid", Type: "invoice.paid", SubscriptionID: "sub_refund"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_refund_partial", Type: "charge.refunded", SubscriptionID: "sub_refund"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_refund_old", Type: "charge.refunded", SubscriptionID: "sub_refund", RefundedInvoiceID: "in_older"}); err != nil {
		t.Fatal(err)
	}
	if len(env.provider.cancels) != 0 || !env.syncAllowed(account).Allowed {
		t.Fatalf("a refund of an older invoice ended a period the person paid for")
	}
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_refund_latest", Type: "charge.refunded", SubscriptionID: "sub_refund", RefundedInvoiceID: "in_latest"}); err != nil {
		t.Fatal(err)
	}
	if len(env.provider.cancels) != 1 || env.syncAllowed(account).Allowed {
		t.Fatalf("a full refund of the latest invoice left Sync on: cancels=%v", env.provider.cancels)
	}
	disputed := env.account("billing-core-dispute")
	old := view("sub_dispute", disputed, StatusActive, time.Now().UTC().Add(30*24*time.Hour))
	old.LatestInvoiceID = "in_dispute_new"
	env.provider.set(old)
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_dispute_paid", Type: "invoice.paid", SubscriptionID: "sub_dispute"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_dispute_any", Type: "charge.dispute.created", SubscriptionID: "sub_dispute", Reversal: true}); err != nil {
		t.Fatal(err)
	}
	if !env.provider.cancelled("sub_dispute") || env.syncAllowed(disputed).Allowed {
		t.Fatalf("a dispute of an older invoice left Sync on")
	}
}

func TestTheSweepEndsLicencesWithNoWebhook(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("billing-core-sweep")
	ctx := context.Background()
	if err := env.store.Apply(ctx, "fake", account, view("sub_sweep", account, StatusActive, time.Now().UTC().Add(-ActiveMargin-time.Minute)), "test"); err != nil {
		t.Fatal(err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_licences WHERE account_id = $1`, account) != 0 {
		t.Fatalf("a period that already ended wrote a live licence")
	}
	if err := env.store.Apply(ctx, "fake", account, view("sub_sweep", account, StatusActive, time.Now().UTC().Add(time.Hour)), "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE sesame_licences SET expires_at = NOW() - INTERVAL '1 second' WHERE account_id = $1`, account); err != nil {
		t.Fatal(err)
	}
	if expired, err := env.store.Sweep(ctx); err != nil || expired < 1 {
		t.Fatalf("sweep = %d %v", expired, err)
	}
	if status, _, _ := env.liveLicence(account); status != "" {
		t.Fatalf("the sweep left a %s licence", status)
	}
	if access := env.syncAllowed(account); access.Denial != accounts.SyncDeniedNoPlan {
		t.Fatalf("a lapsed period reads as %+v", access)
	}
}

func TestAccountDeletionCancelsAtTheProviderOrLeavesAPendingCancel(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)

	reachable := env.account("billing-core-delete-up")
	env.provider.set(view("sub_delete_up", reachable, StatusActive, periodEnd))
	if err := env.store.Apply(ctx, "fake", reachable, view("sub_delete_up", reachable, StatusActive, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	if err := env.store.CancelForAccountDeletion(ctx, env.provider, reachable); err != nil {
		t.Fatal(err)
	}
	if len(env.provider.cancels) != 1 || env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE NOT completed`) != 0 {
		t.Fatalf("a reachable provider: cancels=%v", env.provider.cancels)
	}

	unreachable := env.account("billing-core-delete-down")
	env.provider.set(view("sub_delete_down", unreachable, StatusActive, periodEnd))
	if err := env.store.Apply(ctx, "fake", unreachable, view("sub_delete_down", unreachable, StatusActive, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	env.provider.down = true
	if err := env.store.CancelForAccountDeletion(ctx, env.provider, unreachable); err != nil {
		t.Fatal(err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_delete_down'`) != 1 {
		t.Fatalf("no pending cancel was stored")
	}
	if done, err := env.store.RunPendingCancels(ctx, env.provider, 10); err != nil || done != 0 {
		t.Fatalf("a pending cancel ran while the account still exists: %d %v", done, err)
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, unreachable); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 second'`); err != nil {
		t.Fatal(err)
	}
	if done, err := env.store.RunPendingCancels(ctx, env.provider, 10); err != nil || done != 0 {
		t.Fatalf("a cancel with the provider down = %d %v", done, err)
	}
	var attempts int
	var next time.Time
	if err := env.db.QueryRow(`SELECT attempts, next_attempt_at FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_delete_down'`).Scan(&attempts, &next); err != nil || attempts != 1 || !next.After(time.Now()) {
		t.Fatalf("a failed retry did not back off: attempts=%d next=%v %v", attempts, next, err)
	}
	var row string
	if err := env.db.QueryRow(`SELECT row_to_json(pending)::text FROM sesame_billing_pending_cancels AS pending WHERE provider_subscription_id = 'sub_delete_down'`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row, unreachable) || strings.Contains(row, "example.invalid") || strings.Contains(row, "cus_") {
		t.Fatalf("the pending cancel holds account data: %s", row)
	}
	env.provider.down = false
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 second'`); err != nil {
		t.Fatal(err)
	}
	if done, err := env.store.RunPendingCancels(ctx, env.provider, 10); err != nil || done != 1 {
		t.Fatalf("the retry = %d %v", done, err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE NOT completed`) != 0 || env.provider.subscriptions["sub_delete_down"].Status != StatusCanceled {
		t.Fatalf("the retry did not cancel and clear the row")
	}

	if err := env.store.RecordPendingCancel(ctx, "fake", "sub_already_gone"); err != nil {
		t.Fatal(err)
	}
	if done, err := env.store.RunPendingCancels(ctx, env.provider, 10); err != nil || done != 1 {
		t.Fatalf("a subscription the provider no longer has = %d %v", done, err)
	}

	offline := env.account("billing-core-delete-off")
	if err := env.store.Apply(ctx, "fake", offline, view("sub_delete_off", offline, StatusActive, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	if err := env.store.CancelForAccountDeletion(ctx, nil, offline); err != nil {
		t.Fatal(err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_delete_off'`) != 1 {
		t.Fatalf("deletion with billing off kept no pending cancel")
	}
}

func TestThePlanStateNamesNoProviderIds(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("billing-core-state")
	ctx := context.Background()
	if state, err := env.store.PlanState(ctx, account); err != nil || state.State != PlanNone {
		t.Fatalf("no subscription = %+v %v", state, err)
	}
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour).Truncate(time.Second)
	live := view("sub_state", account, StatusActive, periodEnd)
	live.CancelAtPeriodEnd = true
	if err := env.store.Apply(ctx, "fake", account, live, "test"); err != nil {
		t.Fatal(err)
	}
	state, err := env.store.PlanState(ctx, account)
	if err != nil || state.State != PlanActive || !state.CurrentPeriodEnd.Equal(periodEnd) || !state.CancelAtPeriodEnd || state.PriceID != "price_fictional_monthly" {
		t.Fatalf("active = %+v %v", state, err)
	}
	if open, err := env.store.HasOpenSubscription(ctx, account); err != nil || !open {
		t.Fatalf("HasOpenSubscription = %v %v", open, err)
	}
	if customer, err := env.store.CustomerID(ctx, "fake", account); err != nil || customer != "cus_state" {
		t.Fatalf("CustomerID = %q %v", customer, err)
	}
	if err := env.store.Apply(ctx, "fake", account, view("sub_state", account, StatusPastDue, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	if state, _ := env.store.PlanState(ctx, account); state.State != PlanPaymentDue || state.GraceEndsAt == nil {
		t.Fatalf("past_due = %+v", state)
	}
	if err := env.store.Apply(ctx, "fake", account, view("sub_state", account, StatusCanceled, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	if state, _ := env.store.PlanState(ctx, account); state.State != PlanEnded {
		t.Fatalf("canceled = %+v", state)
	}
	if open, _ := env.store.HasOpenSubscription(ctx, account); open {
		t.Fatalf("a cancelled subscription still blocks a new checkout")
	}
}

func TestASubscriptionForAnAccountThatNoLongerExistsIsCancelledAndRefunded(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	recorder := env.account("billing-core-orphan-recorder")
	if err := env.store.RecordCheckout(ctx, "fake", recorder, "cs_orphan"); err != nil {
		t.Fatal(err)
	}
	if err := env.store.RecordCheckout(ctx, "fake", recorder, "cs_orphan_down"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, recorder); err != nil {
		t.Fatal(err)
	}
	env.provider.createdBy("sub_orphan_down", "cs_orphan_down")
	env.provider.set(view("sub_orphan", "billing-core-gone", StatusActive, periodEnd))
	result, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_orphan", Type: "checkout.session.completed", SubscriptionID: "sub_orphan", ReferenceAccountID: "billing-core-gone", CheckoutSessionID: "cs_orphan"})
	if err != nil || result.Outcome != OutcomeRejected {
		t.Fatalf("an orphan subscription = %+v %v", result, err)
	}
	if !env.provider.cancelled("sub_orphan") || !env.provider.refunded("sub_orphan") {
		t.Fatalf("an orphan subscription was not cancelled and refunded: cancels=%v refunds=%v", env.provider.cancels, env.provider.refunds)
	}

	env.provider.set(view("sub_orphan_down", "billing-core-gone", StatusActive, periodEnd))
	env.provider.down = true
	result, err = env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_orphan_down", Type: "customer.subscription.created", SubscriptionID: "sub_orphan_down"})
	if err == nil {
		t.Fatalf("an orphan event with the provider down was handled: %+v", result)
	}
	env.provider.down = false
	env.provider.set(view("sub_orphan_down", "billing-core-gone", StatusActive, periodEnd))
	failing := &cancelFailsProvider{fakeProvider: env.provider}
	result, err = env.store.HandleEvent(ctx, failing, Event{ID: "evt_orphan_down", Type: "customer.subscription.created", SubscriptionID: "sub_orphan_down"})
	if err != nil || result.Outcome != OutcomeRejected {
		t.Fatalf("an orphan whose cancel failed = %+v %v", result, err)
	}
	var refund bool
	if err := env.db.QueryRow(`SELECT refund FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_orphan_down'`).Scan(&refund); err != nil || !refund {
		t.Fatalf("no pending cancel with a refund was stored: %v %v", refund, err)
	}
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 second'`); err != nil {
		t.Fatal(err)
	}
	if done, err := env.store.RunPendingCancels(ctx, env.provider, 10); err != nil || done != 1 {
		t.Fatalf("the retry = %d %v", done, err)
	}
	if !env.provider.cancelled("sub_orphan_down") || !env.provider.refunded("sub_orphan_down") {
		t.Fatalf("the retry did not cancel and refund")
	}

	env.provider.createdBy("sub_other_server", "cs_created_by_another_server")
	env.provider.createdBy("sub_restored_database", "cs_created_after_the_backup")
	for _, foreign := range []string{"sub_other_server", "sub_restored_database"} {
		env.provider.set(view(foreign, "billing-core-not-in-this-database", StatusActive, periodEnd))
		result, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_" + foreign, Type: "customer.subscription.updated", SubscriptionID: foreign})
		if err != nil || result.Outcome != OutcomeIgnored {
			t.Fatalf("%s = %+v %v, want it ignored", foreign, result, err)
		}
		if env.provider.cancelled(foreign) || env.provider.refunded(foreign) {
			t.Fatalf("%s was cancelled or refunded although this database never created its checkout", foreign)
		}
	}
}

type cancelFailsProvider struct{ *fakeProvider }

func (p *cancelFailsProvider) CancelSubscription(context.Context, string) (SubscriptionView, error) {
	return SubscriptionView{}, errors.New("fictional cancel outage")
}

func TestDeletionAndEventHandlingForOneAccountCannotInterleave(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-race")
	env.provider.set(view("sub_race", account, StatusActive, time.Now().UTC().Add(30*24*time.Hour)))
	if err := env.store.RecordCheckout(ctx, "fake", account, "cs_race"); err != nil {
		t.Fatal(err)
	}
	lock, err := env.store.LockAccount(ctx, account, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_race", Type: "checkout.session.completed", SubscriptionID: "sub_race", ReferenceAccountID: account, CheckoutSessionID: "cs_race"})
		done <- err
	}()
	env.waitForAdvisoryWaiter()
	select {
	case err := <-done:
		t.Fatalf("the event finished while the deletion held the account: %v", err)
	default:
	}
	if err := lock.CancelForAccountDeletion(ctx, env.provider); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, account); err != nil {
		t.Fatal(err)
	}
	lock.Release()
	if err := <-done; err != nil {
		t.Fatalf("the event after the deletion = %v", err)
	}
	if !env.provider.cancelled("sub_race") || !env.provider.refunded("sub_race") {
		t.Fatalf("a checkout that completed during deletion was not cancelled and refunded: %v %v", env.provider.cancels, env.provider.refunds)
	}
}

func TestDeletionExpiresTheAccountsOpenCheckouts(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-open-checkout")
	if err := env.store.RecordCheckout(ctx, "fake", account, "cs_open_one"); err != nil {
		t.Fatal(err)
	}
	if err := env.store.CancelForAccountDeletion(ctx, env.provider, account); err != nil {
		t.Fatal(err)
	}
	if len(env.provider.expired) != 1 || env.provider.expired[0] != "cs_open_one" {
		t.Fatalf("expired = %v", env.provider.expired)
	}
}

func TestOnlyTheConfiguredPricesGrantSync(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-price")
	other := view("sub_price", account, StatusActive, time.Now().UTC().Add(30*24*time.Hour))
	other.PriceID = "price_somethingElse"
	if err := env.store.Apply(ctx, "fake", account, other, "test"); err != nil {
		t.Fatal(err)
	}
	if env.syncAllowed(account).Allowed {
		t.Fatalf("an unknown price granted Sync")
	}
	yearly := other
	yearly.PriceID = "price_fictional_yearly"
	if err := env.store.Apply(ctx, "fake", account, yearly, "test"); err != nil {
		t.Fatal(err)
	}
	if !env.syncAllowed(account).Allowed {
		t.Fatalf("a configured price did not grant Sync")
	}
	if err := env.store.Apply(ctx, "fake", account, other, "test"); err != nil {
		t.Fatal(err)
	}
	if env.syncAllowed(account).Allowed {
		t.Fatalf("switching to an unknown price kept Sync")
	}
}

func TestTheSweepReconcilesSubscriptionsWhoseFinalEventWasLost(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-reconcile")
	if err := env.store.Apply(ctx, "fake", account, view("sub_reconcile", account, StatusActive, time.Now().UTC().Add(-time.Hour)), "test"); err != nil {
		t.Fatal(err)
	}
	if open, _ := env.store.HasOpenSubscription(ctx, account); !open {
		t.Fatalf("setup: the stored subscription is not open")
	}
	env.provider.set(view("sub_reconcile", account, StatusCanceled, time.Now().UTC().Add(-time.Hour)))
	env.provider.down = true
	if checked, err := env.store.Reconcile(ctx, env.provider, 10); err != nil || checked != 0 {
		t.Fatalf("reconcile with the provider down = %d %v", checked, err)
	}
	var failures int
	var after time.Time
	if err := env.db.QueryRow(`SELECT reconcile_failures, reconcile_after FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_reconcile'`).Scan(&failures, &after); err != nil || failures != 1 || !after.After(time.Now()) {
		t.Fatalf("a failed reconcile did not back off: %d %v %v", failures, after, err)
	}
	env.provider.down = false
	if _, err := env.db.Exec(`UPDATE sesame_billing_subscriptions SET reconcile_after = NULL WHERE provider_subscription_id = 'sub_reconcile'`); err != nil {
		t.Fatal(err)
	}
	if checked, err := env.store.Reconcile(ctx, env.provider, 10); err != nil || checked < 1 {
		t.Fatalf("reconcile = %d %v", checked, err)
	}
	if open, _ := env.store.HasOpenSubscription(ctx, account); open {
		t.Fatalf("a subscription Stripe cancelled still blocks checkout")
	}
	if fetches := env.provider.fetches; fetches == 0 {
		t.Fatalf("reconcile never asked the provider")
	}
	before := env.provider.fetches
	if _, err := env.store.Reconcile(ctx, env.provider, 10); err != nil || env.provider.fetches != before {
		t.Fatalf("a cancelled subscription is fetched again on every run")
	}
	for index := range 3 {
		id := "sub_reconcile_bound_" + string(rune('a'+index))
		if err := env.store.Apply(ctx, "fake", account, view(id, account, StatusPastDue, time.Now().UTC().Add(time.Hour)), "test"); err != nil {
			t.Fatal(err)
		}
		env.provider.set(view(id, account, StatusPastDue, time.Now().UTC().Add(time.Hour)))
	}
	if checked, err := env.store.Reconcile(ctx, env.provider, 2); err != nil || checked != 2 {
		t.Fatalf("a bounded run checked %d: %v", checked, err)
	}
}

func TestAWebhookPausedAtItsFetchWhileTheAccountIsDeletedRefundsNothing(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-stale")
	live := view("sub_stale", account, StatusActive, time.Now().UTC().Add(300*24*time.Hour))
	live.LatestInvoiceID = "in_stale_year"
	env.provider.set(live)
	if err := env.store.Apply(ctx, "fake", account, live, "test"); err != nil {
		t.Fatal(err)
	}
	env.provider.paused, env.provider.resume = make(chan struct{}), make(chan struct{})
	paused := env.provider.paused
	handled := make(chan error, 1)
	go func() {
		_, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_stale", Type: "customer.subscription.updated", SubscriptionID: "sub_stale"})
		handled <- err
	}()
	<-paused
	deleted := make(chan error, 1)
	go func() {
		lock, err := env.store.LockAccount(ctx, account, time.Minute)
		if err != nil {
			deleted <- err
			return
		}
		defer lock.Release()
		if err := lock.CancelForAccountDeletion(ctx, env.provider); err != nil {
			deleted <- err
			return
		}
		_, err = env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, account)
		deleted <- err
	}()
	env.waitForAdvisoryWaiter()
	close(env.provider.resume)
	if err := <-handled; err != nil {
		t.Fatalf("the paused event = %v", err)
	}
	if err := <-deleted; err != nil {
		t.Fatalf("the deletion = %v", err)
	}
	if len(env.provider.refunds) != 0 {
		t.Fatalf("a deleted subscriber was refunded: %v", env.provider.refunds)
	}
	if !env.provider.cancelled("sub_stale") {
		t.Fatalf("the deletion did not cancel")
	}
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_stale_late", Type: "customer.subscription.deleted", SubscriptionID: "sub_stale"}); err != nil {
		t.Fatal(err)
	}
	if len(env.provider.refunds) != 0 {
		t.Fatalf("a late event refunded a deleted subscriber: %v", env.provider.refunds)
	}
}

func TestALateEventForABoundSubscriptionOfADeletedAccountCancelsWithoutARefund(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-bound-gone")
	live := view("sub_bound_gone", account, StatusActive, time.Now().UTC().Add(300*24*time.Hour))
	env.provider.set(live)
	if err := env.store.Apply(ctx, "fake", account, live, "test"); err != nil {
		t.Fatal(err)
	}
	env.provider.failCancel = true
	if err := env.store.CancelForAccountDeletion(ctx, env.provider, account); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, account); err != nil {
		t.Fatal(err)
	}
	env.provider.failCancel = false
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_bound_gone", Type: "invoice.paid", SubscriptionID: "sub_bound_gone"}); err != nil {
		t.Fatal(err)
	}
	if !env.provider.cancelled("sub_bound_gone") || env.provider.refunded("sub_bound_gone") {
		t.Fatalf("cancels=%v refunds=%v, want a cancel and no refund", env.provider.cancels, env.provider.refunds)
	}

	paid := env.account("billing-core-bound-done")
	done := view("sub_bound_done", paid, StatusActive, time.Now().UTC().Add(300*24*time.Hour))
	env.provider.set(done)
	if err := env.store.Apply(ctx, "fake", paid, done, "test"); err != nil {
		t.Fatal(err)
	}
	if err := env.store.CancelForAccountDeletion(ctx, env.provider, paid); err != nil {
		t.Fatal(err)
	}
	var refund, completed bool
	if err := env.db.QueryRow(`SELECT refund, completed FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_bound_done'`).Scan(&refund, &completed); err != nil || refund || !completed {
		t.Fatalf("deletion did not record the cancelled subscription as done without a refund: refund=%v completed=%v %v", refund, completed, err)
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, paid); err != nil {
		t.Fatal(err)
	}
	cancels := len(env.provider.cancels)
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 second'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.RunPendingCancels(ctx, env.provider, 10); err != nil || len(env.provider.cancels) != cancels {
		t.Fatalf("a done row was cancelled again: %v", err)
	}
	env.provider.set(done)
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_bound_done", Type: "customer.subscription.updated", SubscriptionID: "sub_bound_done"}); err != nil {
		t.Fatal(err)
	}
	if env.provider.refunded("sub_bound_done") {
		t.Fatalf("a subscription cancelled at deletion was refunded later")
	}
}

func TestReconcileBacksOffAStuckRowAndCarriesOn(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-stuck")
	for _, id := range []string{"sub_stuck_a", "sub_stuck_b"} {
		if err := env.store.Apply(ctx, "fake", account, view(id, account, StatusPastDue, time.Now().UTC().Add(time.Hour)), "test"); err != nil {
			t.Fatal(err)
		}
	}
	env.provider.set(view("sub_stuck_a", account, "mystery", time.Now().UTC().Add(time.Hour)))
	env.provider.set(view("sub_stuck_b", account, StatusCanceled, time.Now().UTC().Add(time.Hour)))
	checked, err := env.store.Reconcile(ctx, env.provider, 10)
	if err != nil || checked != 1 {
		t.Fatalf("reconcile = %d %v, want the healthy row checked", checked, err)
	}
	var failures int
	var after time.Time
	if err := env.db.QueryRow(`SELECT reconcile_failures, reconcile_after FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_stuck_a'`).Scan(&failures, &after); err != nil || failures != 1 || !after.After(time.Now()) {
		t.Fatalf("the stuck row was not backed off: %d %v %v", failures, after, err)
	}
	var status string
	if err := env.db.QueryRow(`SELECT status FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_stuck_b'`).Scan(&status); err != nil || status != StatusCanceled {
		t.Fatalf("the healthy row = %q %v", status, err)
	}
}

func TestReconcileDoesNotEndAccessOnAFirstNotFound(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-notfound")
	if err := env.store.Apply(ctx, "fake", account, view("sub_notfound", account, StatusActive, time.Now().UTC().Add(-time.Minute)), "test"); err != nil {
		t.Fatal(err)
	}
	if checked, err := env.store.Reconcile(ctx, env.provider, 10); err != nil || checked != 0 {
		t.Fatalf("reconcile = %d %v", checked, err)
	}
	var status string
	var failures int
	var after time.Time
	if err := env.db.QueryRow(`SELECT status, missing_checks, reconcile_after FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_notfound'`).Scan(&status, &failures, &after); err != nil || status != StatusActive || failures != 1 || !after.After(time.Now()) {
		t.Fatalf("a not found answer ended the subscription or did not back off: %q %d %v", status, failures, err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_licences WHERE account_id = $1 AND status = 'active'`, account) != 1 {
		t.Fatalf("a not found answer ended the licence")
	}
}

func TestTheDecidingFetchRunsWhileTheAccountIsLocked(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	bound := env.account("billing-core-locked-bound")
	fresh := env.account("billing-core-locked-fresh")
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	env.provider.set(view("sub_locked_bound", bound, StatusActive, periodEnd))
	env.provider.set(view("sub_locked_fresh", fresh, StatusActive, periodEnd))
	if err := env.store.Apply(ctx, "fake", bound, view("sub_locked_bound", bound, StatusActive, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	owners := map[string]string{"sub_locked_bound": bound, "sub_locked_fresh": fresh}
	var held []bool
	env.provider.onFetch = func(id string) { held = append(held, accountLockHeldElsewhere(t, env.db, owners[id])) }
	for _, event := range []Event{
		{ID: "evt_locked_bound", Type: "invoice.paid", SubscriptionID: "sub_locked_bound"},
		{ID: "evt_locked_fresh", Type: "checkout.session.completed", SubscriptionID: "sub_locked_fresh", ReferenceAccountID: fresh},
	} {
		held = nil
		if _, err := env.store.HandleEvent(ctx, env.provider, event); err != nil {
			t.Fatal(err)
		}
		if len(held) == 0 || !held[len(held)-1] {
			t.Fatalf("%s: the fetch the decision rests on ran without the account lock: %v", event.ID, held)
		}
	}
}

func TestTheAccountLockIsNeverLeftOnAPooledConnection(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-lock-pool")
	lock, err := env.store.LockAccount(ctx, account, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if other, acquired, err := env.store.TryLockAccount(ctx, account); err != nil || acquired || other != nil {
		t.Fatalf("a second holder got the lock: %v %v", acquired, err)
	}
	started := time.Now()
	if _, err := env.store.LockAccount(ctx, account, 200*time.Millisecond); err == nil || time.Since(started) > 3*time.Second {
		t.Fatalf("a waiter did not give up at its lock timeout: %v after %v", err, time.Since(started))
	}
	cancelled, cancel := context.WithCancel(ctx)
	go func() {
		env.waitForAdvisoryWaiter()
		cancel()
	}()
	if _, err := env.store.LockAccount(cancelled, account, time.Minute); err == nil {
		t.Fatalf("a cancelled waiter got the lock")
	}
	lock.Release()
	waitUntilLockFree(t, env.db, account)

	failing, err := env.store.LockAccount(ctx, account, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	previous := unlockAccountStatement
	unlockAccountStatement = `SELECT this_is_not_a_function($1)`
	failing.Release()
	unlockAccountStatement = previous
	waitUntilLockFree(t, env.db, account)
	for range 20 {
		conn, err := env.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var held int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_locks WHERE locktype = 'advisory' AND pid = pg_backend_pid()`).Scan(&held); err != nil {
			t.Fatal(err)
		}
		conn.Close()
		if held != 0 {
			t.Fatalf("a pooled connection still holds %d advisory locks", held)
		}
	}
}

func TestTheWebhookRemovesAnOpenCheckoutOnlyUnderTheAccountLock(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-checkout-row")
	if err := env.store.RecordCheckout(ctx, "fake", account, "cs_locked_row"); err != nil {
		t.Fatal(err)
	}
	lock, err := env.store.LockAccount(ctx, account, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_checkout_row", Type: "checkout.session.expired", CheckoutSessionID: "cs_locked_row"})
		done <- err
	}()
	env.waitForAdvisoryWaiter()
	if env.count(`SELECT COUNT(*) FROM sesame_billing_checkouts WHERE provider_session_id = 'cs_locked_row'`) != 1 {
		t.Fatalf("the webhook removed the checkout row while deletion held the account")
	}
	lock.Release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_checkouts WHERE provider_session_id = 'cs_locked_row'`) != 0 {
		t.Fatalf("the checkout row was not removed")
	}
}

func TestARetriedDeletionKeepsTheBindingWhileTheWorkerRuns(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	for _, workerFirst := range []bool{false, true} {
		suffix := fmt.Sprintf("%v", workerFirst)
		subscription := "sub_retried_" + suffix
		account := env.account("billing-core-retried-delete-" + suffix)
		live := view(subscription, account, StatusActive, time.Now().UTC().Add(300*24*time.Hour))
		env.provider.set(live)
		if err := env.store.Apply(ctx, "fake", account, live, "test"); err != nil {
			t.Fatal(err)
		}
		env.provider.failCancel = true
		if err := env.store.CancelForAccountDeletion(ctx, env.provider, account); err != nil {
			t.Fatal(err)
		}
		if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET created_at = NOW() - INTERVAL '8 days', next_attempt_at = NOW() - INTERVAL '1 second' WHERE provider_subscription_id = $1`, subscription); err != nil {
			t.Fatal(err)
		}
		if workerFirst {
			if _, err := env.store.RunPendingCancels(ctx, env.provider, 10); err != nil {
				t.Fatal(err)
			}
		}
		if err := env.store.CancelForAccountDeletion(ctx, env.provider, account); err != nil {
			t.Fatal(err)
		}
		if !workerFirst {
			if _, err := env.store.RunPendingCancels(ctx, env.provider, 10); err != nil {
				t.Fatal(err)
			}
		}
		var recent bool
		if err := env.db.QueryRow(`SELECT created_at > NOW() - INTERVAL '1 hour' FROM sesame_billing_pending_cancels WHERE provider_subscription_id = $1`, subscription).Scan(&recent); err != nil || !recent {
			t.Fatalf("worker first %v: the retried deletion did not keep a fresh binding row: %v %v", workerFirst, recent, err)
		}
		if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, account); err != nil {
			t.Fatal(err)
		}
		env.provider.failCancel = false
		if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_retried_late_" + suffix, Type: "invoice.paid", SubscriptionID: subscription}); err != nil {
			t.Fatal(err)
		}
		if env.provider.refunded(subscription) {
			t.Fatalf("worker first %v: a bound subscription was refunded as if it was never bound", workerFirst)
		}
		if !env.provider.cancelled(subscription) {
			t.Fatalf("worker first %v: the subscription was not cancelled", workerFirst)
		}
	}
}

func TestARenewalChargedWhileTheCancelWasPendingIsRefundedOnce(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-renewal")
	live := view("sub_renewal", account, StatusActive, time.Now().UTC().Add(time.Hour))
	env.provider.set(live)
	if err := env.store.Apply(ctx, "fake", account, live, "test"); err != nil {
		t.Fatal(err)
	}
	env.provider.failCancel = true
	if err := env.store.CancelForAccountDeletion(ctx, env.provider, account); err != nil {
		t.Fatal(err)
	}
	var created time.Time
	if err := env.db.QueryRow(`SELECT created_at FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_renewal'`).Scan(&created); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, account); err != nil {
		t.Fatal(err)
	}
	env.provider.failCancel = false
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 second'`); err != nil {
		t.Fatal(err)
	}
	if done, err := env.store.RunPendingCancels(ctx, env.provider, 10); err != nil || done != 1 {
		t.Fatalf("the retry = %d %v", done, err)
	}
	if len(env.provider.paidSince) != 1 || env.provider.paidSince[0].id != "sub_renewal" || !env.provider.paidSince[0].since.Equal(created) {
		t.Fatalf("renewal refunds = %+v, want one from %v", env.provider.paidSince, created)
	}
	if env.provider.refunded("sub_renewal") {
		t.Fatalf("the latest payment of a bound subscription was refunded as a whole")
	}
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 second'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.RunPendingCancels(ctx, env.provider, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_renewal_late", Type: "invoice.paid", SubscriptionID: "sub_renewal"}); err != nil {
		t.Fatal(err)
	}
	if len(env.provider.paidSince) != 1 {
		t.Fatalf("renewals were refunded more than once: %+v", env.provider.paidSince)
	}

	late := env.account("billing-core-renewal-event")
	pending := view("sub_renewal_event", late, StatusActive, time.Now().UTC().Add(time.Hour))
	env.provider.set(pending)
	if err := env.store.Apply(ctx, "fake", late, pending, "test"); err != nil {
		t.Fatal(err)
	}
	env.provider.failCancel = true
	if err := env.store.CancelForAccountDeletion(ctx, env.provider, late); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, late); err != nil {
		t.Fatal(err)
	}
	env.provider.failCancel = false
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_renewal_paid", Type: "invoice.paid", SubscriptionID: "sub_renewal_event"}); err != nil {
		t.Fatal(err)
	}
	if len(env.provider.paidSince) != 2 || env.provider.paidSince[1].id != "sub_renewal_event" {
		t.Fatalf("a renewal reported by an event was not refunded: %+v", env.provider.paidSince)
	}
}

func TestPendingCancelsWithBillingOffAreReportedWithoutIds(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-off")
	live := view("sub_off_warning", account, StatusActive, time.Now().UTC().Add(time.Hour))
	if err := env.store.Apply(ctx, "fake", account, live, "test"); err != nil {
		t.Fatal(err)
	}
	if err := env.store.CancelForAccountDeletion(ctx, nil, account); err != nil {
		t.Fatal(err)
	}
	var captured bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&captured, nil)))
	defer slog.SetDefault(previous)
	env.store.MaintainOnce(ctx, nil)
	if !strings.Contains(captured.String(), "billing is not configured") || !strings.Contains(captured.String(), "count=1") {
		t.Fatalf("no warning about pending cancels with billing off: %s", captured.String())
	}
	if strings.Contains(captured.String(), "sub_off_warning") || strings.Contains(captured.String(), account) {
		t.Fatalf("the warning names a subscription or an account: %s", captured.String())
	}
}

func TestAWebhookGivesUpOnAHeldAccountLockInsteadOfWaiting(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-webhook-timeout")
	live := view("sub_webhook_timeout", account, StatusActive, time.Now().UTC().Add(time.Hour))
	env.provider.set(live)
	if err := env.store.Apply(ctx, "fake", account, live, "test"); err != nil {
		t.Fatal(err)
	}
	lock, err := env.store.LockAccount(ctx, account, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	done := make(chan error, 1)
	go func() {
		_, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_webhook_timeout", Type: "invoice.paid", SubscriptionID: "sub_webhook_timeout"})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("the webhook applied while the account was locked")
		}
	case <-time.After(6 * time.Second):
		t.Fatalf("the webhook waited on the account lock past its lock timeout")
	}
}

func TestReconcileGivesUpOnAHeldAccountLockAndBacksOff(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-reconcile-timeout")
	stale := view("sub_reconcile_timeout", account, StatusPastDue, time.Now().UTC().Add(time.Hour))
	env.provider.set(stale)
	if err := env.store.Apply(ctx, "fake", account, stale, "test"); err != nil {
		t.Fatal(err)
	}
	lock, err := env.store.LockAccount(ctx, account, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	done := make(chan error, 1)
	go func() {
		_, err := env.store.Reconcile(ctx, env.provider, 10)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("reconcile = %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatalf("reconcile waited on the account lock past its lock timeout")
	}
	var failures int
	if err := env.db.QueryRow(`SELECT reconcile_failures FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_reconcile_timeout'`).Scan(&failures); err != nil || failures != 1 {
		t.Fatalf("the locked row was not backed off: %d %v", failures, err)
	}
}

func TestTheWorkerKeepsAnOldBoundRowAsCompleted(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-old-bound")
	live := view("sub_old_bound", account, StatusActive, time.Now().UTC().Add(300*24*time.Hour))
	env.provider.set(live)
	if err := env.store.Apply(ctx, "fake", account, live, "test"); err != nil {
		t.Fatal(err)
	}
	env.provider.failCancel = true
	if err := env.store.CancelForAccountDeletion(ctx, env.provider, account); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET created_at = NOW() - INTERVAL '8 days', next_attempt_at = NOW() - INTERVAL '1 second'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.RunPendingCancels(ctx, env.provider, 10); err != nil {
		t.Fatal(err)
	}
	var refund, completed bool
	if err := env.db.QueryRow(`SELECT refund, completed FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_old_bound'`).Scan(&refund, &completed); err != nil || refund || !completed {
		t.Fatalf("an old bound row was dropped or changed: refund=%v completed=%v %v", refund, completed, err)
	}
}

func TestTheAccountLockLeavesTheRoleDefaultLockTimeoutInPlace(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-role-timeout")
	var role string
	if err := env.db.QueryRow(`SELECT current_user`).Scan(&role); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`ALTER ROLE "` + role + `" SET lock_timeout = '9s'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = env.db.Exec(`ALTER ROLE "` + role + `" RESET lock_timeout`) })
	fresh, err := sql.Open("pgx", testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	store := NewStore(fresh)
	lock, err := store.LockAccount(ctx, account, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var timeout string
	if err := lock.conn.QueryRowContext(ctx, `SHOW lock_timeout`).Scan(&timeout); err != nil {
		t.Fatal(err)
	}
	lock.Release()
	if timeout != "9s" {
		t.Fatalf("the lock left lock_timeout at %q instead of the role default of 9s", timeout)
	}
}

func TestAPriceChangeKeepsSyncForSubscribersOnARecordedPrice(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-price-change")
	live := view("sub_price_change", account, StatusActive, time.Now().UTC().Add(30*24*time.Hour))
	if err := env.store.Apply(ctx, "fake", account, live, "test"); err != nil {
		t.Fatal(err)
	}
	renamed := NewStore(env.db, "price_fictional_new_monthly", "price_fictional_new_yearly")
	renewed := live
	renewed.CurrentPeriodEnd = live.CurrentPeriodEnd.Add(30 * 24 * time.Hour)
	if err := renamed.Apply(ctx, "fake", account, renewed, "test"); err != nil {
		t.Fatal(err)
	}
	if !env.syncAllowed(account).Allowed {
		t.Fatalf("changing the configured prices ended Sync for a subscriber on the old price")
	}
	stranger := env.account("billing-core-price-stranger")
	other := view("sub_price_stranger", stranger, StatusActive, time.Now().UTC().Add(30*24*time.Hour))
	other.PriceID = "price_never_recorded"
	if err := renamed.Apply(ctx, "fake", stranger, other, "test"); err != nil {
		t.Fatal(err)
	}
	if env.syncAllowed(stranger).Allowed {
		t.Fatalf("a price this server never used granted Sync")
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_prices WHERE price_id = 'price_fictional_monthly'`) != 1 {
		t.Fatalf("the price of a paid subscription was not recorded")
	}
}

func TestDiscoveryAdoptsSubscriptionsTheDatabaseDoesNotKnow(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-discover")
	known := env.account("billing-core-discover-known")
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	if err := env.store.Apply(ctx, "fake", known, view("sub_discover_known", known, StatusActive, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	env.provider.set(view("sub_discover_known", known, StatusActive, periodEnd))
	env.provider.set(view("sub_discover_lost", account, StatusActive, periodEnd))
	env.provider.set(view("sub_discover_orphan", "billing-core-discover-gone", StatusActive, periodEnd))
	env.provider.foreign("sub_discover_other_server")
	env.provider.set(view("sub_discover_other_server", "billing-core-discover-elsewhere", StatusActive, periodEnd))
	recorder := env.account("billing-core-discover-recorder")
	if err := env.store.RecordCheckout(ctx, "fake", recorder, "cs_discover_orphan"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, recorder); err != nil {
		t.Fatal(err)
	}
	env.provider.createdBy("sub_discover_orphan", "cs_discover_orphan")
	env.provider.set(view("sub_discover_foreign", "", StatusActive, periodEnd))
	fetches := env.provider.fetches
	adopted, err := env.store.Discover(ctx, env.provider, 5)
	if err != nil || adopted != 2 {
		t.Fatalf("discovery = %d %v, want the lost and the orphaned subscription handled", adopted, err)
	}
	if !env.syncAllowed(account).Allowed {
		t.Fatalf("a subscription whose first webhook was lost did not grant Sync")
	}
	if !env.provider.cancelled("sub_discover_orphan") || !env.provider.refunded("sub_discover_orphan") {
		t.Fatalf("an orphan found by discovery kept charging")
	}
	if env.provider.cancelled("sub_discover_other_server") || env.provider.refunded("sub_discover_other_server") {
		t.Fatalf("discovery cancelled another server's subscription")
	}
	if env.provider.cancelled("sub_discover_foreign") || env.provider.cancelled("sub_discover_known") {
		t.Fatalf("discovery touched a subscription without this server's account field or one it already knows")
	}
	if env.provider.fetches-fetches > 6 {
		t.Fatalf("discovery fetched %d times for two unknown subscriptions", env.provider.fetches-fetches)
	}
	env.provider.down = true
	if _, err := env.store.Discover(ctx, env.provider, 5); err == nil {
		t.Fatalf("a failed listing was reported as done")
	}
	env.provider.down = false
	listed := env.provider.lists
	if _, err := env.store.Discover(ctx, env.provider, 5); err != nil || env.provider.lists != listed {
		t.Fatalf("discovery did not back off after a failure: %v", err)
	}
	env.store.discoveryAfter = time.Time{}
	env.provider.endless = true
	if _, err := env.store.Discover(ctx, env.provider, 3); err != nil || env.provider.lists-listed != 3 {
		t.Fatalf("discovery read %d pages, want its limit of 3: %v", env.provider.lists-listed, err)
	}
}

func TestThePlanStateNamesUnfinishedAndPausedPlansThatBlockCheckout(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	for _, tc := range []struct {
		status string
		state  PlanStateName
	}{{StatusIncomplete, PlanIncomplete}, {StatusPaused, PlanPaused}} {
		account := env.account("billing-core-state-" + tc.status)
		if err := env.store.Apply(ctx, "fake", account, view("sub_state_"+tc.status, account, tc.status, time.Now().UTC().Add(time.Hour)), "test"); err != nil {
			t.Fatal(err)
		}
		state, err := env.store.PlanState(ctx, account)
		if err != nil || state.State != tc.state {
			t.Fatalf("%s = %+v %v", tc.status, state, err)
		}
		if open, _ := env.store.HasOpenSubscription(ctx, account); !open {
			t.Fatalf("%s does not block a new checkout, but the page says it exists", tc.status)
		}
	}
}

func TestSubscriptionsThisServerDidNotCreateAreLeftAlone(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	owner := env.account("billing-core-foreign-owner")
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	ours := view("sub_foreign_ours", owner, StatusActive, periodEnd)
	ours.CustomerID = "cus_sesame_customer"
	if err := env.store.Apply(ctx, "fake", owner, ours, "test"); err != nil {
		t.Fatal(err)
	}
	foreignPrice := view("sub_foreign_price", "", StatusActive, periodEnd)
	foreignPrice.PriceID = "price_other_product"
	foreignOnCustomer := view("sub_foreign_customer", "", StatusActive, periodEnd)
	foreignOnCustomer.CustomerID = "cus_sesame_customer"
	foreignOnCustomer.PriceID = "price_other_product"
	sesamePriceNoField := view("sub_foreign_sesame_price", "", StatusActive, periodEnd)
	for _, foreign := range []SubscriptionView{foreignPrice, foreignOnCustomer, sesamePriceNoField} {
		env.provider.set(foreign)
		for _, eventType := range []string{"customer.subscription.created", "invoice.paid", "checkout.session.completed"} {
			result, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_" + foreign.SubscriptionID + "_" + strings.ReplaceAll(eventType, ".", "_"), Type: eventType, SubscriptionID: foreign.SubscriptionID, CheckoutSessionID: "cs_not_recorded"})
			if err != nil || result.Outcome != OutcomeIgnored {
				t.Fatalf("%s %s = %+v %v, want it ignored", foreign.SubscriptionID, eventType, result, err)
			}
		}
		if env.provider.cancelled(foreign.SubscriptionID) || env.provider.refunded(foreign.SubscriptionID) {
			t.Fatalf("%s was cancelled or refunded although this server did not create it", foreign.SubscriptionID)
		}
		if env.count(`SELECT COUNT(*) FROM sesame_billing_subscriptions WHERE provider_subscription_id = $1`, foreign.SubscriptionID) != 0 {
			t.Fatalf("%s was bound", foreign.SubscriptionID)
		}
	}
	if !env.syncAllowed(owner).Allowed {
		t.Fatalf("a foreign subscription on a Sesame customer changed the owner's Sync")
	}
}

func TestAStoredSubscriptionWhoseCustomerMovesKeepsWorkingUnderTheLocks(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	alpha := env.account("billing-core-moved-a")
	bravo := env.account("billing-core-moved-b")
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	first := view("sub_moved_alpha", alpha, StatusActive, periodEnd)
	first.CustomerID = "cus_moved_alpha"
	if err := env.store.Apply(ctx, "fake", alpha, first, "test"); err != nil {
		t.Fatal(err)
	}
	second := view("sub_moved_bravo", bravo, StatusActive, periodEnd)
	second.CustomerID = "cus_moved_bravo"
	if err := env.store.Apply(ctx, "fake", bravo, second, "test"); err != nil {
		t.Fatal(err)
	}
	moved := view("sub_moved_bravo", bravo, StatusPastDue, periodEnd)
	moved.CustomerID = "cus_moved_alpha"
	env.provider.set(moved)
	if result, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_moved", Type: "customer.subscription.updated", SubscriptionID: "sub_moved_bravo"}); err != nil || result.Outcome != OutcomeApplied {
		t.Fatalf("a bound subscription whose customer moved = %+v %v", result, err)
	}
	if env.provider.cancelled("sub_moved_bravo") || env.provider.refunded("sub_moved_bravo") {
		t.Fatalf("a subscription the person is using was cancelled or refunded")
	}
	if status, _, _ := env.liveLicence(bravo); status != "grace_period" {
		t.Fatalf("the stored owner did not get the provider's state: %q", status)
	}
}

func TestAPriceIsRecordedOnlyAfterAPaidSubscriptionAndCanBeRetired(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	brief := NewStore(env.db, "price_briefly_configured")
	abandoned := env.account("billing-core-abandoned")
	unpaid := view("sub_abandoned", abandoned, StatusIncomplete, time.Now().UTC().Add(30*24*time.Hour))
	unpaid.PriceID = "price_briefly_configured"
	if err := brief.Apply(ctx, "fake", abandoned, unpaid, "test"); err != nil {
		t.Fatal(err)
	}
	trial := unpaid
	trial.SubscriptionID = "sub_abandoned_trial"
	trial.Status = StatusTrialing
	if err := brief.Apply(ctx, "fake", abandoned, trial, "test"); err != nil {
		t.Fatal(err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_prices WHERE price_id = 'price_briefly_configured'`) != 0 {
		t.Fatalf("a price was recorded without a paid subscription on it")
	}
	corrected := NewStore(env.db, "price_fictional_monthly")
	paidLater := unpaid
	paidLater.Status = StatusActive
	if err := corrected.Apply(ctx, "fake", abandoned, paidLater, "test"); err != nil {
		t.Fatal(err)
	}
	if env.syncAllowed(abandoned).Allowed {
		t.Fatalf("a briefly configured price granted Sync after the configuration was corrected")
	}

	paying := env.account("billing-core-retire")
	paid := view("sub_retire", paying, StatusActive, time.Now().UTC().Add(30*24*time.Hour))
	paid.PriceID = "price_retired_later"
	if err := NewStore(env.db, "price_retired_later").Apply(ctx, "fake", paying, paid, "test"); err != nil {
		t.Fatal(err)
	}
	if err := NewStore(env.db, "price_fictional_monthly").Apply(ctx, "fake", paying, paid, "test"); err != nil {
		t.Fatal(err)
	}
	if !env.syncAllowed(paying).Allowed {
		t.Fatalf("a recorded price stopped granting Sync")
	}
	renewed := paid
	renewed.CurrentPeriodEnd = paid.CurrentPeriodEnd.Add(time.Hour)
	if err := NewStore(env.db, "price_fictional_monthly").WithRetiredPrices("price_retired_later").Apply(ctx, "fake", paying, renewed, "test"); err != nil {
		t.Fatal(err)
	}
	if env.syncAllowed(paying).Allowed {
		t.Fatalf("a retired price still granted Sync")
	}
}

func TestDiscoveryListsLiveStatusesAndContinuesWhereItStopped(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	env.provider.endless = true
	if _, err := env.store.Discover(ctx, env.provider, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.Discover(ctx, env.provider, 2); err != nil {
		t.Fatal(err)
	}
	want := []string{"active@", "active@page1", "active@page2", "active@page3"}
	if strings.Join(env.provider.listCalls, ",") != strings.Join(want, ",") {
		t.Fatalf("list calls = %v, want %v", env.provider.listCalls, want)
	}
	env.provider.endless = false
	env.provider.listCalls = nil
	if _, err := env.store.Discover(ctx, env.provider, 10); err != nil {
		t.Fatal(err)
	}
	want = []string{"active@page4", "trialing@", "past_due@"}
	if strings.Join(env.provider.listCalls, ",") != strings.Join(want, ",") {
		t.Fatalf("list calls after the end = %v, want %v", env.provider.listCalls, want)
	}
	env.provider.listCalls = nil
	if _, err := env.store.Discover(ctx, env.provider, 10); err != nil {
		t.Fatal(err)
	}
	if len(env.provider.listCalls) == 0 || env.provider.listCalls[0] != "active@" {
		t.Fatalf("a finished cycle did not start again from the first page: %v", env.provider.listCalls)
	}
}

func TestDiscoveryHasABoundedShareOfTheMaintenancePass(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-discovery-budget")
	if _, err := env.db.Exec(`INSERT INTO sesame_licences (id, account_id, product, status, source, expires_at) VALUES ('billing-core-budget-l', $1, 'sync', 'active', 'manual', NOW() - INTERVAL '1 minute')`, account); err != nil {
		t.Fatal(err)
	}
	env.provider.hangList = true
	env.store.discoveryBudget = 200 * time.Millisecond
	started := time.Now()
	env.store.MaintainOnce(ctx, env.provider)
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("a hanging listing held the maintenance pass for %v", elapsed)
	}
	var status string
	if err := env.db.QueryRow(`SELECT status FROM sesame_licences WHERE id = 'billing-core-budget-l'`).Scan(&status); err != nil || status != "expired" {
		t.Fatalf("the sweep did not run after a hanging listing: %q %v", status, err)
	}
}

func TestReconcileChecksPausedSubscriptions(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-paused")
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	if err := env.store.Apply(ctx, "fake", account, view("sub_paused", account, StatusPaused, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	env.provider.set(view("sub_paused", account, StatusActive, periodEnd))
	if checked, err := env.store.Reconcile(ctx, env.provider, 10); err != nil || checked != 1 {
		t.Fatalf("reconcile of a paused subscription = %d %v", checked, err)
	}
	if !env.syncAllowed(account).Allowed {
		t.Fatalf("a resumed subscription stayed stuck as paused")
	}
}

func TestReconcileRestoresSyncWhenABoundSubscriptionsCustomerBelongsToAnotherAccount(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	alpha := env.account("billing-core-reconcile-customer-a")
	bravo := env.account("billing-core-reconcile-customer-b")
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	first := view("sub_reconcile_customer_a", alpha, StatusActive, periodEnd)
	first.CustomerID = "cus_reconcile_a"
	if err := env.store.Apply(ctx, "fake", alpha, first, "test"); err != nil {
		t.Fatal(err)
	}
	lapsed := view("sub_reconcile_customer_b", bravo, StatusPastDue, time.Now().UTC().Add(time.Hour))
	lapsed.CustomerID = "cus_reconcile_b"
	if err := env.store.Apply(ctx, "fake", bravo, lapsed, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE sesame_billing_subscriptions SET first_failure_at = NOW() - INTERVAL '73 hours' WHERE provider_subscription_id = 'sub_reconcile_customer_b'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE sesame_licences SET grace_ends_at = NOW() - INTERVAL '1 hour' WHERE account_id = $1 AND status = 'grace_period'`, bravo); err != nil {
		t.Fatal(err)
	}
	if env.syncAllowed(bravo).Allowed {
		t.Fatalf("setup: bravo still syncs")
	}
	paid := view("sub_reconcile_customer_b", bravo, StatusActive, periodEnd)
	paid.CustomerID = "cus_reconcile_a"
	env.provider.set(paid)
	if checked, err := env.store.Reconcile(ctx, env.provider, 10); err != nil || checked != 1 {
		t.Fatalf("reconcile = %d %v", checked, err)
	}
	if !env.syncAllowed(bravo).Allowed {
		t.Fatalf("a paid plan whose webhook was lost did not get Sync back")
	}
	var failures int
	if err := env.db.QueryRow(`SELECT reconcile_failures FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_reconcile_customer_b'`).Scan(&failures); err != nil || failures != 0 {
		t.Fatalf("reconcile kept failing on the customer: %d %v", failures, err)
	}
	if !env.syncAllowed(alpha).Allowed || env.count(`SELECT COUNT(*) FROM sesame_billing_customers WHERE provider_customer_id = 'cus_reconcile_a' AND account_id = $1`, alpha) != 1 {
		t.Fatalf("the customer moved away from alpha")
	}
}

func TestACloneOfTheDatabaseLeavesTheFirstServersSubscriptionsAlone(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-clone")
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	env.provider.foreign("sub_clone_first")
	env.provider.set(view("sub_clone_first", account, StatusActive, periodEnd))
	for _, eventType := range []string{"customer.subscription.created", "invoice.paid"} {
		result, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_clone_" + strings.ReplaceAll(eventType, ".", "_"), Type: eventType, SubscriptionID: "sub_clone_first"})
		if err != nil || result.Outcome != OutcomeIgnored {
			t.Fatalf("%s for a subscription another copy of the database created = %+v %v", eventType, result, err)
		}
	}
	if env.syncAllowed(account).Allowed || env.provider.cancelled("sub_clone_first") || env.provider.refunded("sub_clone_first") {
		t.Fatalf("a clone bound, cancelled or refunded the first server's subscription")
	}
	env.provider.set(view("sub_clone_ours", account, StatusActive, periodEnd))
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_clone_ours", Type: "customer.subscription.created", SubscriptionID: "sub_clone_ours"}); err != nil {
		t.Fatal(err)
	}
	if !env.syncAllowed(account).Allowed {
		t.Fatalf("this server's own subscription was not bound")
	}
	env.provider.foreign("sub_clone_second")
	env.provider.set(view("sub_clone_second", account, StatusActive, periodEnd))
	if result, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_clone_second", Type: "customer.subscription.created", SubscriptionID: "sub_clone_second"}); err != nil || result.Outcome != OutcomeIgnored {
		t.Fatalf("a second subscription from another copy = %+v %v", result, err)
	}
	if env.provider.cancelled("sub_clone_second") || env.provider.refunded("sub_clone_second") {
		t.Fatalf("a second subscription this database did not create was refunded and cancelled")
	}
	env.provider.foreign("sub_clone_discovered")
	env.provider.set(view("sub_clone_discovered", account, StatusActive, periodEnd))
	if _, err := env.store.Discover(ctx, env.provider, 5); err != nil {
		t.Fatal(err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_subscriptions WHERE provider_subscription_id IN ('sub_clone_first', 'sub_clone_second', 'sub_clone_discovered')`) != 0 {
		t.Fatalf("a subscription this database did not create was bound")
	}
}

func TestSwitchingModeFreesTheAccountFromRowsOfTheOtherMode(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-mode")
	if err := env.store.Apply(ctx, "fake", account, view("sub_mode_test", account, StatusActive, time.Now().UTC().Add(300*24*time.Hour)), "test"); err != nil {
		t.Fatal(err)
	}
	if !env.syncAllowed(account).Allowed {
		t.Fatalf("setup: the test mode subscription does not grant Sync")
	}
	live := NewStore(env.db, "price_fictional_monthly").WithLiveMode(true)
	if open, err := live.HasOpenSubscription(ctx, account); err != nil || open {
		t.Fatalf("a test mode subscription blocks a live checkout: %v %v", open, err)
	}
	if _, err := live.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if env.syncAllowed(account).Allowed {
		t.Fatalf("after switching to live mode a test mode subscription still grants Sync")
	}
	liveProvider := newFakeProvider()
	liveProvider.db = env.db
	liveProvider.set(view("sub_mode_live", account, StatusActive, time.Now().UTC().Add(30*24*time.Hour)))
	if _, err := live.HandleEvent(ctx, liveProvider, Event{ID: "evt_mode_live", Type: "customer.subscription.created", SubscriptionID: "sub_mode_live"}); err != nil {
		t.Fatal(err)
	}
	if liveProvider.refunded("sub_mode_live") || liveProvider.cancelled("sub_mode_live") {
		t.Fatalf("the first live subscription was refunded as a second one")
	}
	if !env.syncAllowed(account).Allowed {
		t.Fatalf("the live subscription did not grant Sync")
	}
	if state, err := live.PlanState(ctx, account); err != nil || state.State != PlanActive {
		t.Fatalf("the live plan state = %+v %v", state, err)
	}
}

func TestOnlyASecondConfirmedNotFoundEndsAccess(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-twice-missing")
	if err := env.store.Apply(ctx, "fake", account, view("sub_twice_missing", account, StatusActive, time.Now().UTC().Add(30*24*time.Hour)), "test"); err != nil {
		t.Fatal(err)
	}
	reset := func() {
		if _, err := env.db.Exec(`UPDATE sesame_billing_subscriptions SET reconcile_after = NULL WHERE provider_subscription_id = 'sub_twice_missing'`); err != nil {
			t.Fatal(err)
		}
	}
	env.provider.down = true
	if _, err := env.store.Reconcile(ctx, env.provider, 10); err != nil {
		t.Fatal(err)
	}
	env.provider.down = false
	reset()
	if _, err := env.store.Reconcile(ctx, env.provider, 10); err != nil {
		t.Fatal(err)
	}
	if !env.syncAllowed(account).Allowed {
		t.Fatalf("a timeout and one not found answer ended access")
	}
	reset()
	if _, err := env.store.Reconcile(ctx, env.provider, 10); err != nil {
		t.Fatal(err)
	}
	if env.syncAllowed(account).Allowed {
		t.Fatalf("a second confirmed not found answer left access in place")
	}
}

func TestReconcileChecksEveryLiveSubscriptionEvenBeforeItsPeriodEnds(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-daily")
	periodEnd := time.Now().UTC().Add(300 * 24 * time.Hour)
	if err := env.store.Apply(ctx, "fake", account, view("sub_daily", account, StatusActive, periodEnd), "test"); err != nil {
		t.Fatal(err)
	}
	env.provider.set(view("sub_daily", account, StatusCanceled, periodEnd))
	if checked, err := env.store.Reconcile(ctx, env.provider, 10); err != nil || checked != 1 {
		t.Fatalf("reconcile = %d %v", checked, err)
	}
	if env.syncAllowed(account).Allowed {
		t.Fatalf("a lost cancellation of a yearly plan kept Sync until the period end")
	}
	if reconcileInterval > 24*time.Hour {
		t.Fatalf("a live subscription is checked only every %v", reconcileInterval)
	}
}

func TestTheGracePeriodStartsAtStripesFailureTime(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-grace-start")
	failed := time.Now().UTC().Add(-50 * time.Hour).Truncate(time.Second)
	due := view("sub_grace_start", account, StatusPastDue, time.Now().UTC().Add(30*24*time.Hour))
	due.FailedAt = failed
	if err := env.store.Apply(ctx, "fake", account, due, "test"); err != nil {
		t.Fatal(err)
	}
	_, _, grace := env.liveLicence(account)
	if !grace.Valid || !grace.Time.Equal(failed.Add(GracePeriod)) {
		t.Fatalf("grace ends %v, want 72 hours after Stripe's failure time %v", grace.Time, failed.Add(GracePeriod))
	}
}

func TestAFinishedOrphanIsReportedAsNothingToDo(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	env.provider.set(view("sub_finished_orphan", "billing-core-finished-gone", StatusCanceled, time.Now().UTC().Add(time.Hour)))
	result, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_finished_orphan", Type: "customer.subscription.deleted", SubscriptionID: "sub_finished_orphan"})
	if err != nil || result.Outcome != OutcomeIgnored {
		t.Fatalf("a finished orphan = %+v %v, want nothing to do", result, err)
	}
	if len(env.provider.cancels) != 0 || len(env.provider.refunds) != 0 {
		t.Fatalf("a finished orphan was acted on")
	}
}

func TestDiscoveryRemembersWhatItIgnored(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-core-remember")
	env.provider.foreign("sub_remember_foreign")
	env.provider.set(view("sub_remember_foreign", account, StatusActive, time.Now().UTC().Add(time.Hour)))
	if _, err := env.store.Discover(ctx, env.provider, 5); err != nil {
		t.Fatal(err)
	}
	fetches := env.provider.fetches
	if _, err := env.store.Discover(ctx, env.provider, 5); err != nil {
		t.Fatal(err)
	}
	if env.provider.fetches != fetches {
		t.Fatalf("discovery fetched an ignored subscription again on the next pass")
	}
}

func TestCreatedCheckoutsAreKeptForFourHundredDays(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	if _, err := env.db.Exec(`
		INSERT INTO sesame_billing_created_checkouts (provider_session_id, provider, created_at) VALUES
			('cs_kept_399', 'fake', NOW() - INTERVAL '399 days'),
			('cs_purged_401', 'fake', NOW() - INTERVAL '401 days')
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_created_checkouts WHERE provider_session_id = 'cs_kept_399'`) != 1 {
		t.Fatalf("a created checkout younger than 400 days was purged")
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_created_checkouts WHERE provider_session_id = 'cs_purged_401'`) != 0 {
		t.Fatalf("a created checkout older than 400 days was kept")
	}
}
