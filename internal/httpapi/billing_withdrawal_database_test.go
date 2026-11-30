package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/billing"
)

func withdrawalEnv(t *testing.T, sender EmailSender) *billingEnv {
	t.Helper()
	env := newBillingEnv(t, func(config *Config) { config.EmailSender = sender })
	if _, err := env.db.ExecContext(context.Background(), `DELETE FROM sesame_email_outbox WHERE kind = 'billing-withdrawal'`); err != nil {
		t.Fatal(err)
	}
	return env
}

func (e *billingEnv) withdrawalEmails(accountID string) int {
	e.t.Helper()
	return e.count(`SELECT COUNT(*) FROM sesame_email_outbox WHERE kind = 'billing-withdrawal' AND to_email = (SELECT email FROM sesame_accounts WHERE id = $1)`, accountID)
}

func (e *billingEnv) withdrawalEvents(accountID string) int {
	e.t.Helper()
	return e.count(`SELECT COUNT(*) FROM sesame_account_events WHERE account_id = $1 AND event_type = 'billing_withdrawn'`, accountID)
}

func billingBody(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("billing body %s: %v", body, err)
	}
	return decoded
}

func noProviderIDs(t *testing.T, body string) {
	t.Helper()
	for _, prefix := range []string{"sub_", "cus_", "in_", "pi_", "price_", canaryBillingEmail, canaryCardNumber} {
		if strings.Contains(body, prefix) {
			t.Fatalf("a billing answer leaks %q: %s", prefix, body)
		}
	}
}

func TestAWithdrawalCancelsRefundsConfirmsAndEndsSyncOnce(t *testing.T) {
	sender := &transactionalRecordingSender{}
	env := withdrawalEnv(t, sender)
	account, session := env.verifiedAccount("billing-withdraw-flow")
	env.subscribeAt(account, session, "sub_withdraw_flow", time.Now().UTC().Add(-time.Hour))
	before := env.web(http.MethodGet, "/v1/account/billing", session, nil)
	if body := billingBody(t, before.Body.Bytes()); body["withdrawUntil"] == nil || body["withdrawnAt"] != nil {
		t.Fatalf("billing state inside the window = %s", before.Body.String())
	}
	env.stripe.onCancel = func() {
		if accountLockHeldElsewhere(t, env.db, account.id) {
			t.Errorf("Stripe was asked to cancel while the account lock kept webhooks and other tabs waiting")
		}
	}
	withdrawn := env.web(http.MethodPost, "/v1/account/billing/withdraw", session, nil)
	env.stripe.onCancel = nil
	if withdrawn.Code != http.StatusAccepted {
		t.Fatalf("withdraw = %d %s", withdrawn.Code, withdrawn.Body.String())
	}
	noProviderIDs(t, withdrawn.Body.String())
	body := billingBody(t, withdrawn.Body.Bytes())
	if body["withdrawnAt"] == nil || body["refundPending"] != false || body["withdrawUntil"] != nil {
		t.Fatalf("withdraw answer = %s", withdrawn.Body.String())
	}
	if env.stripe.count(http.MethodDelete, "/v1/subscriptions/sub_withdraw_flow") != 1 || env.stripe.refundCount("pi_for_in_withdraw_flow") != 1 {
		t.Fatalf("cancels %d refunds %d", env.stripe.count(http.MethodDelete, "/v1/subscriptions/"), env.stripe.refundCount("pi_for_in_withdraw_flow"))
	}
	if env.withdrawalEvents(account.id) != 1 || env.withdrawalEmails(account.id) != 1 {
		t.Fatalf("events %d emails %d", env.withdrawalEvents(account.id), env.withdrawalEmails(account.id))
	}
	if email := sender.sent[len(sender.sent)-1]; email.ActionURL != "" || strings.Contains(email.Body, "sub_") || strings.Contains(email.Body, "pi_") || !strings.Contains(email.Body, billing.WithdrawalDate(time.Now())) || !strings.Contains(email.Body, "Your Sesame Sync plan ends") {
		t.Fatalf("the confirmation email holds a link or a provider id: %+v", email)
	}
	again := env.web(http.MethodPost, "/v1/account/billing/withdraw", session, nil)
	if again.Code != http.StatusAccepted || billingBody(t, again.Body.Bytes())["withdrawnAt"] != body["withdrawnAt"] {
		t.Fatalf("a second withdrawal = %d %s", again.Code, again.Body.String())
	}
	if env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != 1 || env.stripe.refundCount("pi_for_in_withdraw_flow") != 1 || env.withdrawalEvents(account.id) != 1 || env.withdrawalEmails(account.id) != 1 {
		t.Fatalf("a second withdrawal reached Stripe or sent a second confirmation")
	}
	if checkout := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "monthly"}); checkout.Code != http.StatusConflict {
		t.Fatalf("a checkout before Stripe confirmed the cancel = %d", checkout.Code)
	}
	if hook := env.webhook("evt_withdraw_flow", "customer.subscription.deleted", "subscription", "sub_withdraw_flow", "", time.Now()); hook.Code != http.StatusOK {
		t.Fatalf("cancel webhook = %d", hook.Code)
	}
	if env.canUpload(account) {
		t.Fatalf("Sync still uploads after the withdrawal was confirmed")
	}
	if checkout := env.web(http.MethodPost, "/v1/account/billing/checkout", session, map[string]string{"interval": "monthly"}); checkout.Code != http.StatusOK {
		t.Fatalf("a new checkout after the withdrawal = %d %s", checkout.Code, checkout.Body.String())
	}
}

func TestTwoTabsWithdrawingAtOnceCancelAndRefundOnce(t *testing.T) {
	env := withdrawalEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-withdraw-tabs")
	env.subscribeAt(account, session, "sub_withdraw_tabs", time.Now().UTC().Add(-time.Hour))
	var wg sync.WaitGroup
	codes := make(chan int, 3)
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- env.web(http.MethodPost, "/v1/account/billing/withdraw", session, nil).Code
		}()
	}
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != http.StatusAccepted {
			t.Fatalf("a tab got %d", code)
		}
	}
	if env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != 1 || env.stripe.refundCount("pi_for_in_withdraw_tabs") != 1 || env.withdrawalEmails(account.id) != 1 || env.withdrawalEvents(account.id) != 1 {
		t.Fatalf("three tabs cancelled %d times and refunded %d times", env.stripe.count(http.MethodDelete, "/v1/subscriptions/"), env.stripe.refundCount("pi_for_in_withdraw_tabs"))
	}
}

func TestAWithdrawalAfterTheWindowOrWithoutAStartIsRefused(t *testing.T) {
	env := withdrawalEnv(t, &transactionalRecordingSender{})
	late, lateSession := env.verifiedAccount("billing-withdraw-late")
	env.subscribeAt(late, lateSession, "sub_withdraw_late", time.Now().UTC().Add(-16*24*time.Hour))
	if state := env.web(http.MethodGet, "/v1/account/billing", lateSession, nil); billingBody(t, state.Body.Bytes())["withdrawUntil"] != nil {
		t.Fatalf("a purchase from 16 days ago offers a withdrawal: %s", state.Body.String())
	}
	if refused := env.web(http.MethodPost, "/v1/account/billing/withdraw", lateSession, nil); refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "withdrawal_period_over") {
		t.Fatalf("a late withdrawal = %d %s", refused.Code, refused.Body.String())
	}
	unknown, unknownSession := env.verifiedAccount("billing-withdraw-unknown")
	env.subscribe(unknown, unknownSession, "sub_withdraw_unknown")
	if refused := env.web(http.MethodPost, "/v1/account/billing/withdraw", unknownSession, nil); refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "withdrawal_not_available") {
		t.Fatalf("a withdrawal with no known start = %d %s", refused.Code, refused.Body.String())
	}
	other, otherSession := env.verifiedAccount("billing-withdraw-stranger")
	if refused := env.web(http.MethodPost, "/v1/account/billing/withdraw", otherSession, nil); refused.Code != http.StatusConflict {
		t.Fatalf("an account with no purchase = %d", refused.Code)
	}
	if env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != 0 || env.withdrawalEmails(late.id)+env.withdrawalEmails(unknown.id)+env.withdrawalEmails(other.id) != 0 || env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels`) != 0 {
		t.Fatalf("a refused withdrawal reached Stripe, the queue or the outbox")
	}
}

func TestAWithdrawalDuringAStripeOutageIsConfirmedAndFinishedLater(t *testing.T) {
	env := withdrawalEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-withdraw-outage")
	env.subscribeAt(account, session, "sub_withdraw_outage", time.Now().UTC().Add(-time.Hour))
	env.stripe.setDown(true)
	withdrawn := env.web(http.MethodPost, "/v1/account/billing/withdraw", session, nil)
	if withdrawn.Code != http.StatusAccepted || billingBody(t, withdrawn.Body.Bytes())["refundPending"] != true {
		t.Fatalf("withdraw during an outage = %d %s", withdrawn.Code, withdrawn.Body.String())
	}
	if env.withdrawalEmails(account.id) != 1 {
		t.Fatalf("the confirmation waited for Stripe")
	}
	env.stripe.setDown(false)
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 minute'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.billing.RunPendingCancels(context.Background(), env.client, 10); err != nil {
		t.Fatal(err)
	}
	if env.stripe.status("sub_withdraw_outage") != "canceled" || env.stripe.refundCount("pi_for_in_withdraw_outage") != 1 {
		t.Fatalf("the queue did not finish the withdrawal")
	}
	if state := env.web(http.MethodGet, "/v1/account/billing", session, nil); billingBody(t, state.Body.Bytes())["refundPending"] != false {
		t.Fatalf("the state after the queue = %s", state.Body.String())
	}
}

func TestAWithdrawalThatCannotQueueItsEmailChangesNothing(t *testing.T) {
	env := withdrawalEnv(t, supportFailingEmail{})
	account, session := env.verifiedAccount("billing-withdraw-no-email")
	env.subscribeAt(account, session, "sub_withdraw_no_email", time.Now().UTC().Add(-time.Hour))
	if refused := env.web(http.MethodPost, "/v1/account/billing/withdraw", session, nil); refused.Code != http.StatusServiceUnavailable {
		t.Fatalf("a withdrawal whose confirmation could not be queued = %d %s", refused.Code, refused.Body.String())
	}
	if env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != 0 || env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels`) != 0 || env.withdrawalEvents(account.id) != 0 ||
		env.count(`SELECT COUNT(*) FROM sesame_billing_subscriptions WHERE withdrawn_at IS NOT NULL`) != 0 {
		t.Fatalf("a rolled back withdrawal left something behind")
	}
}

func TestAWithdrawalNeedsASessionAndTheCSRFTokenButNotAVerifiedEmail(t *testing.T) {
	env := withdrawalEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-withdraw-auth")
	env.subscribeAt(account, session, "sub_withdraw_auth", time.Now().UTC().Add(-time.Hour))
	if anonymous := env.web(http.MethodPost, "/v1/account/billing/withdraw", "", nil); anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("a withdrawal with no session = %d", anonymous.Code)
	}
	forged := env.webWithoutCSRF(http.MethodPost, "/v1/account/billing/withdraw", session)
	if forged.Code != http.StatusForbidden {
		t.Fatalf("a withdrawal with no CSRF token = %d %s", forged.Code, forged.Body.String())
	}
	if env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != 0 {
		t.Fatalf("a refused request cancelled the subscription")
	}
	if _, err := env.db.ExecContext(context.Background(), `UPDATE sesame_accounts SET email_verified_at = NULL WHERE id = $1`, account.id); err != nil {
		t.Fatal(err)
	}
	if withdrawn := env.web(http.MethodPost, "/v1/account/billing/withdraw", session, nil); withdrawn.Code != http.StatusAccepted {
		t.Fatalf("a withdrawal from an account whose new email is unverified = %d %s", withdrawn.Code, withdrawn.Body.String())
	}
}

func TestWithdrawalRequestsHaveABudgetPerAccount(t *testing.T) {
	env := withdrawalEnv(t, &transactionalRecordingSender{})
	_, session := env.verifiedAccount("billing-withdraw-budget")
	last := 0
	for range 21 {
		last = env.web(http.MethodPost, "/v1/account/billing/withdraw", session, nil).Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("the 21st withdrawal request in an hour = %d", last)
	}
}

func (e *syncHostEnv) webWithoutCSRF(method, path, session string) *httptest.ResponseRecorder {
	e.t.Helper()
	request := httptest.NewRequest(method, path, nil)
	request.RemoteAddr = e.nextIP()
	request.Header.Set("Origin", syncHostTestOrigin)
	request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: session})
	recorder := httptest.NewRecorder()
	e.handler.ServeHTTP(recorder, request)
	return recorder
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

func TestAWithdrawalOnlyEverReachesTheSessionsOwnPurchase(t *testing.T) {
	env := withdrawalEnv(t, &transactionalRecordingSender{})
	owner, ownerSession := env.verifiedAccount("billing-withdraw-owner")
	env.subscribeAt(owner, ownerSession, "sub_withdraw_owner", time.Now().UTC().Add(-time.Hour))
	stranger, strangerSession := env.verifiedAccount("billing-withdraw-other")
	if refused := env.web(http.MethodPost, "/v1/account/billing/withdraw", strangerSession, nil); refused.Code != http.StatusConflict {
		t.Fatalf("an account with no purchase withdrew = %d %s", refused.Code, refused.Body.String())
	}
	if state := env.web(http.MethodGet, "/v1/account/billing", strangerSession, nil); billingBody(t, state.Body.Bytes())["withdrawUntil"] != nil {
		t.Fatalf("another account's purchase is offered: %s", state.Body.String())
	}
	if env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != 0 || env.withdrawalEvents(stranger.id)+env.withdrawalEvents(owner.id) != 0 ||
		env.count(`SELECT COUNT(*) FROM sesame_billing_subscriptions WHERE withdrawn_at IS NOT NULL`) != 0 {
		t.Fatalf("a stranger's withdrawal touched the owner's purchase")
	}
}
