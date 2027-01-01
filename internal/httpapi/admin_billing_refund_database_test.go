package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/billing"
)

type refundAnswer struct {
	Refund struct {
		Action          string     `json:"action"`
		AmountMinor     int64      `json:"amountMinor"`
		Currency        string     `json:"currency"`
		AlreadyRefunded bool       `json:"alreadyRefunded"`
		RefundPending   bool       `json:"refundPending"`
		KeepUntil       *time.Time `json:"keepUntil"`
	} `json:"refund"`
}

func refundEnv(t *testing.T, sender EmailSender) (*billingEnv, adminstore.Account) {
	t.Helper()
	env := newBillingEnv(t, func(config *Config) { config.EmailSender = sender })
	if _, err := env.db.ExecContext(context.Background(), `DELETE FROM sesame_email_outbox WHERE kind = 'billing-refund'`); err != nil {
		t.Fatal(err)
	}
	return env, env.seedAdmin("billing-refund-admin", adminstore.RoleBilling)
}

func (e *billingEnv) refund(actor adminstore.Account, accountID string, body map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	if _, named := body["invoiceId"]; !named {
		copied := map[string]string{"invoiceId": e.previewInvoice(actor, accountID)}
		for key, value := range body {
			copied[key] = value
		}
		body = copied
	}
	return e.adminCall(actor, time.Now().UTC(), http.MethodPost, "/v1/admin/users/"+accountID+"/billing/refund", body)
}

func (e *billingEnv) previewInvoice(actor adminstore.Account, accountID string) string {
	e.t.Helper()
	preview := e.adminCall(actor, time.Now().UTC(), http.MethodGet, "/v1/admin/users/"+accountID+"/billing/refund", nil)
	var answer struct {
		Payment struct {
			InvoiceID string `json:"invoiceId"`
		} `json:"payment"`
	}
	if preview.Code != http.StatusOK || json.Unmarshal(preview.Body.Bytes(), &answer) != nil {
		return "in_unknown"
	}
	return answer.Payment.InvoiceID
}

func (e *billingEnv) refundAudits(accountID string) int {
	e.t.Helper()
	return e.count(`SELECT COUNT(*) FROM sesame_admin_audit_log WHERE action = 'user.billing.refund' AND target_id = $1 AND created_at >= $2`, accountID, e.started)
}

func (e *billingEnv) lastRefundEmail(accountID string) string {
	e.t.Helper()
	var body string
	if err := e.db.QueryRowContext(context.Background(), `SELECT body FROM sesame_email_outbox WHERE kind = 'billing-refund' AND to_email = (SELECT email FROM sesame_accounts WHERE id = $1) ORDER BY created_at DESC LIMIT 1`, accountID).Scan(&body); err != nil {
		e.t.Fatal(err)
	}
	return body
}

func (e *billingEnv) refundEmails(accountID string) int {
	e.t.Helper()
	return e.count(`SELECT COUNT(*) FROM sesame_email_outbox WHERE kind = 'billing-refund' AND to_email = (SELECT email FROM sesame_accounts WHERE id = $1)`, accountID)
}

func (e *billingEnv) licenceEnd(accountID, source string) (bool, *time.Time) {
	e.t.Helper()
	var expires *time.Time
	err := e.db.QueryRowContext(context.Background(), `SELECT expires_at FROM sesame_licences WHERE account_id = $1 AND source = $2 AND status = 'active'`, accountID, source).Scan(&expires)
	if err != nil {
		return false, nil
	}
	return true, expires
}

func (e *billingEnv) manualLicenceEnd(accountID string) (bool, *time.Time) {
	e.t.Helper()
	return e.licenceEnd(accountID, "manual")
}

func (e *billingEnv) refundLicenceEnd(accountID string) (bool, *time.Time) {
	e.t.Helper()
	return e.licenceEnd(accountID, "refund")
}

func decodeRefund(t *testing.T, recorder *httptest.ResponseRecorder) refundAnswer {
	t.Helper()
	var answer refundAnswer
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatalf("refund answer %s: %v", recorder.Body.String(), err)
	}
	return answer
}

func TestAnAdminRefundAndEndCancelsRefundsAuditsAndEmailsOnce(t *testing.T) {
	sender := &transactionalRecordingSender{}
	env, admin := refundEnv(t, sender)
	account, session := env.verifiedAccount("billing-refund-end")
	env.subscribeAt(account, session, "sub_refund_end", time.Now().UTC().Add(-30*24*time.Hour))
	done := env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "charged_in_error"})
	if done.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", done.Code, done.Body.String())
	}
	answer := decodeRefund(t, done)
	if answer.Refund.AmountMinor != 1000 || answer.Refund.Currency != "eur" || answer.Refund.AlreadyRefunded || answer.Refund.RefundPending || answer.Refund.KeepUntil != nil {
		t.Fatalf("refund answer = %s", done.Body.String())
	}
	if env.stripe.status("sub_refund_end") != "canceled" || env.stripe.refundCount("pi_for_in_refund_end") != 1 {
		t.Fatalf("the subscription was not cancelled and refunded once")
	}
	if env.refundAudits(account.id) != 1 || env.refundEmails(account.id) != 1 || env.count(`SELECT COUNT(*) FROM sesame_account_events WHERE account_id = $1 AND event_type = 'billing_refunded'`, account.id) != 1 {
		t.Fatalf("audit %d emails %d", env.refundAudits(account.id), env.refundEmails(account.id))
	}
	email := sender.sent[len(sender.sent)-1]
	if !strings.Contains(email.Body, "10.00 EUR") || !strings.Contains(email.Body, "has ended") || email.ActionURL != "" {
		t.Fatalf("refund email = %+v", email)
	}
	var detail string
	if err := env.db.QueryRow(`SELECT detail::text FROM sesame_admin_audit_log WHERE action = 'user.billing.refund' AND target_id = $1 AND created_at >= $2`, account.id, env.started).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{canaryBillingEmail, canaryCardNumber, canaryName, canaryAddress, "9995", "pi_"} {
		if strings.Contains(detail, leak) || strings.Contains(email.Body, leak) {
			t.Fatalf("the audit entry or the email holds %q: %s", leak, detail)
		}
	}
	for _, linked := range []string{"in_refund_end", "sub_refund_end", "cus_"} {
		if strings.Contains(detail, linked) {
			t.Fatalf("the audit entry holds the Stripe id %q: %s", linked, detail)
		}
	}
	var audited struct {
		Action           string `json:"action"`
		Reason           string `json:"reason"`
		AmountMinor      int64  `json:"amountMinor"`
		Currency         string `json:"currency"`
		RefundsPaidSince string `json:"refundsPaidSince"`
	}
	if err := json.Unmarshal([]byte(detail), &audited); err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := json.Unmarshal([]byte(detail), &keys); err != nil {
		t.Fatal(err)
	}
	if audited.Action != "refund_end" || audited.Reason != "charged_in_error" || audited.AmountMinor != 1000 || audited.Currency != "eur" || audited.RefundsPaidSince == "" || len(keys) != 5 {
		t.Fatalf("the audit entry = %s", detail)
	}
	if hook := env.webhook("evt_refund_end_cancel", "customer.subscription.deleted", "subscription", "sub_refund_end", "", time.Now()); hook.Code != http.StatusOK || env.paidForSync(account) {
		t.Fatalf("Sync kept working after refund and end")
	}
	again := env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "goodwill"})
	if again.Code != http.StatusOK || !decodeRefund(t, again).Refund.AlreadyRefunded {
		t.Fatalf("a second click = %d %s", again.Code, again.Body.String())
	}
	if env.stripe.refundCount("pi_for_in_refund_end") != 1 || env.refundAudits(account.id) != 1 || env.refundEmails(account.id) != 1 {
		t.Fatalf("a second click refunded, audited or emailed again")
	}
}

func TestAnAdminRefundCanKeepSyncUntilThePaidPeriodEnds(t *testing.T) {
	sender := &transactionalRecordingSender{}
	env, admin := refundEnv(t, sender)
	account, session := env.verifiedAccount("billing-refund-keep")
	env.subscribeAt(account, session, "sub_refund_keep", time.Now().UTC().Add(-30*24*time.Hour))
	done := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "goodwill"})
	if done.Code != http.StatusOK || decodeRefund(t, done).Refund.KeepUntil == nil {
		t.Fatalf("refund and keep = %d %s", done.Code, done.Body.String())
	}
	if env.stripe.status("sub_refund_keep") != "canceled" || env.stripe.refundCount("pi_for_in_refund_keep") != 1 {
		t.Fatalf("refund and keep did not cancel and refund once")
	}
	if hook := env.webhook("evt_refund_keep_cancel", "customer.subscription.deleted", "subscription", "sub_refund_keep", "", time.Now()); hook.Code != http.StatusOK || !env.paidForSync(account) {
		t.Fatalf("Sync stopped although it was kept until the paid period ends")
	}
	live, end := env.refundLicenceEnd(account.id)
	if !live || end == nil || end.Before(time.Now().Add(29*24*time.Hour)) {
		t.Fatalf("the licence kept by the refund ends at %v", end)
	}
	if email := sender.sent[len(sender.sent)-1]; !strings.Contains(email.Body, "keeps working until") {
		t.Fatalf("the keep email = %s", email.Body)
	}
}

func TestKeepingSyncNeverTouchesAManualGrant(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-longer-licence")
	env.subscribeAt(account, session, "sub_refund_longer", time.Now().UTC().Add(-30*24*time.Hour))
	if granted := env.adminCall(admin, time.Now().UTC(), http.MethodPost, "/v1/admin/users/"+account.id+"/sync-licence", map[string]any{}); granted.Code != http.StatusNoContent {
		t.Fatalf("grant = %d %s", granted.Code, granted.Body.String())
	}
	done := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "goodwill"})
	if done.Code != http.StatusOK || decodeRefund(t, done).Refund.KeepUntil == nil {
		t.Fatalf("refund and keep = %d %s", done.Code, done.Body.String())
	}
	if live, end := env.manualLicenceEnd(account.id); !live || end != nil {
		t.Fatalf("the open-ended manual grant was changed to live=%t until %v", live, end)
	}
	if live, end := env.refundLicenceEnd(account.id); !live || end == nil {
		t.Fatalf("the refund kept no licence of its own")
	}
	if email := env.lastRefundEmail(account.id); !strings.Contains(email, "keeps working until") {
		t.Fatalf("the email = %s", email)
	}
}

func TestTwoAdminsRefundingAtOnceRefundOnce(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	admins := []adminstore.Account{admin, env.seedAdmin("billing-refund-admin-two", adminstore.RoleSuper), env.seedAdmin("billing-refund-admin-three", adminstore.RoleBilling), env.seedAdmin("billing-refund-admin-four", adminstore.RoleSuper)}
	account, session := env.verifiedAccount("billing-refund-twice")
	env.subscribeAt(account, session, "sub_refund_twice", time.Now().UTC().Add(-30*24*time.Hour))
	var wg sync.WaitGroup
	codes := make(chan int, 4)
	for _, actor := range admins {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- env.refund(actor, account.id, map[string]string{"action": "refund_end", "reason": "goodwill"}).Code
		}()
	}
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != http.StatusOK {
			t.Fatalf("a concurrent refund got %d", code)
		}
	}
	if env.stripe.refundCount("pi_for_in_refund_twice") != 1 || env.refundAudits(account.id) != 1 || env.refundEmails(account.id) != 1 {
		t.Fatalf("four refunds at once refunded %d times, audited %d and emailed %d", env.stripe.refundCount("pi_for_in_refund_twice"), env.refundAudits(account.id), env.refundEmails(account.id))
	}
}

func TestAnAdminRefundNeedsThePermissionAFreshStepUpAReasonAndAnAction(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	support := env.seedAdmin("billing-refund-support", adminstore.RoleSupport)
	account, session := env.verifiedAccount("billing-refund-guarded")
	env.subscribeAt(account, session, "sub_refund_guarded", time.Now().UTC().Add(-30*24*time.Hour))
	valid := map[string]string{"action": "refund_end", "reason": "charged_in_error"}
	if refused := env.refund(support, account.id, valid); refused.Code != http.StatusForbidden {
		t.Fatalf("a support admin = %d", refused.Code)
	}
	if stale := env.adminCall(admin, time.Now().UTC().Add(-time.Hour), http.MethodPost, "/v1/admin/users/"+account.id+"/billing/refund", valid); stale.Code != http.StatusForbidden || !strings.Contains(stale.Body.String(), "admin_step_up_required") {
		t.Fatalf("a stale step-up = %d %s", stale.Code, stale.Body.String())
	}
	readsBefore := env.stripe.count(http.MethodGet, "/v1/subscriptions/")
	for _, body := range []map[string]string{
		{"action": "refund_end", "invoiceId": "in_fictionalUnused"},
		{"action": "refund_end", "reason": "", "invoiceId": "in_fictionalUnused"},
		{"action": "refund_end", "reason": "   ", "invoiceId": "in_fictionalUnused"},
		{"action": "refund_end", "reason": "Charged after they asked to cancel", "invoiceId": "in_fictionalUnused"},
		{"action": "refund_end", "reason": "Goodwill", "invoiceId": "in_fictionalUnused"},
		{"action": "refund_end", "reason": " goodwill", "invoiceId": "in_fictionalUnused"},
		{"action": "refund_end", "reason": "other", "invoiceId": "in_fictionalUnused"},
		{"action": "refund_end", "reason": "asked from person@example.invalid", "invoiceId": "in_fictionalUnused"},
		{"action": "refund_end", "reason": "goodwill", "invoiceId": "not-an-invoice"},
		{"action": "refund_all", "reason": "goodwill", "invoiceId": "in_fictionalUnused"},
		{"reason": "goodwill", "invoiceId": "in_fictionalUnused"},
	} {
		refused := env.refund(admin, account.id, body)
		if refused.Code != http.StatusBadRequest {
			t.Fatalf("%v = %d %s", body, refused.Code, refused.Body.String())
		}
		if body["action"] == "refund_end" && body["invoiceId"] == "in_fictionalUnused" && !strings.Contains(refused.Body.String(), "invalid_refund_reason") {
			t.Fatalf("%v = %s, want invalid_refund_reason", body, refused.Body.String())
		}
	}
	if env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != 0 || env.stripe.count(http.MethodPost, "/v1/refunds") != 0 || env.refundAudits(account.id) != 0 {
		t.Fatalf("a refused refund reached Stripe or the audit log")
	}
	if env.stripe.count(http.MethodGet, "/v1/subscriptions/") != readsBefore {
		t.Fatal("a refused refund read the invoice from Stripe")
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_refund_guarded'`) != 0 || env.count(`SELECT COUNT(*) FROM sesame_billing_admin_refunds WHERE account_id = $1`, account.id) != 0 || env.refundEmails(account.id) != 0 {
		t.Fatal("a refused refund queued a cancel, recorded a refund or sent an email")
	}
}

func TestAnAdminRefundOfNothingOrOfAWithdrawalIsRefused(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	none, _ := env.verifiedAccount("billing-refund-none")
	if refused := env.refund(admin, none.id, map[string]string{"action": "refund_end", "reason": "goodwill"}); refused.Code != http.StatusNotFound {
		t.Fatalf("an account with no subscription = %d", refused.Code)
	}
	if refused := env.refund(admin, "no-such-account", map[string]string{"action": "refund_end", "reason": "goodwill"}); refused.Code != http.StatusNotFound {
		t.Fatalf("a missing account = %d", refused.Code)
	}
	unpaid, unpaidSession := env.verifiedAccount("billing-refund-unpaid")
	env.subscribe(unpaid, unpaidSession, "sub_refund_unpaid")
	if refused := env.refund(admin, unpaid.id, map[string]string{"action": "refund_end", "reason": "goodwill"}); refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "refund_nothing_paid") {
		t.Fatalf("an unpaid latest invoice = %d %s", refused.Code, refused.Body.String())
	}
	withdrawn, withdrawnSession := env.verifiedAccount("billing-refund-withdrawn")
	env.subscribeAt(withdrawn, withdrawnSession, "sub_refund_withdrawn", time.Now().UTC().Add(-time.Hour))
	if done := env.web(http.MethodPost, "/v1/account/billing/withdraw", withdrawnSession, nil); done.Code != http.StatusAccepted {
		t.Fatalf("withdraw = %d", done.Code)
	}
	if refused := env.refund(admin, withdrawn.id, map[string]string{"action": "refund_end", "reason": "goodwill"}); refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "refund_already_withdrawn") {
		t.Fatalf("a refund after a withdrawal = %d %s", refused.Code, refused.Body.String())
	}
	if env.stripe.refundCount("pi_for_in_refund_withdrawn") != 1 || env.refundAudits(withdrawn.id) != 0 {
		t.Fatalf("an admin refund after a withdrawal paid back twice or was audited")
	}
	ended, endedSession := env.verifiedAccount("billing-refund-period-over")
	env.subscribeAt(ended, endedSession, "sub_refund_period_over", time.Now().UTC().Add(-400*24*time.Hour))
	env.stripe.mu.Lock()
	env.stripe.subs["sub_refund_period_over"].PeriodEnd = time.Now().UTC().Add(-24 * time.Hour)
	env.stripe.mu.Unlock()
	if refused := env.refund(admin, ended.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "refund_no_paid_period") {
		t.Fatalf("keeping Sync after the period ended = %d %s", refused.Code, refused.Body.String())
	}
}

func TestAnAdminRefundDuringAStripeOutageIsEitherRefusedOrFinishedByTheQueue(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-outage")
	env.subscribeAt(account, session, "sub_refund_outage", time.Now().UTC().Add(-30*24*time.Hour))
	env.stripe.setDown(true)
	if refused := env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "goodwill"}); refused.Code != http.StatusServiceUnavailable {
		t.Fatalf("a refund while Stripe cannot be read = %d %s", refused.Code, refused.Body.String())
	}
	if env.refundAudits(account.id) != 0 || env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels`) != 0 {
		t.Fatalf("a refused refund was recorded")
	}
	env.stripe.setDown(false)
	env.stripe.refundsDown.Store(true)
	done := env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "goodwill"})
	if done.Code != http.StatusOK || !decodeRefund(t, done).Refund.RefundPending {
		t.Fatalf("a refund whose payment step failed = %d %s", done.Code, done.Body.String())
	}
	if env.stripe.status("sub_refund_outage") != "canceled" || env.refundAudits(account.id) != 1 || env.refundEmails(account.id) != 1 {
		t.Fatalf("the cancel, the audit entry or the email waited for the refund")
	}
	if _, facts := env.billingFacts(admin, account.id); len(facts.Billing.Refunds) != 1 || !facts.Billing.Refunds[0].RefundPending {
		t.Fatalf("the console shows a queued refund as sent: %+v", facts.Billing.Refunds)
	}
	env.stripe.refundsDown.Store(false)
	cancels := env.stripe.count(http.MethodDelete, "/v1/subscriptions/")
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 minute'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.billing.RunPendingCancels(context.Background(), env.client, 10); err != nil {
		t.Fatal(err)
	}
	if env.stripe.refundCount("pi_for_in_refund_outage") != 1 || env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != cancels {
		t.Fatalf("the queue did not refund once without a second cancel")
	}
	if _, facts := env.billingFacts(admin, account.id); len(facts.Billing.Refunds) != 1 || facts.Billing.Refunds[0].RefundPending {
		t.Fatalf("the console still shows a sent refund as queued: %+v", facts.Billing.Refunds)
	}
}

func TestAnAdminRefundThatCannotQueueItsEmailChangesNothing(t *testing.T) {
	env, admin := refundEnv(t, supportFailingEmail{})
	account, session := env.verifiedAccount("billing-refund-no-email")
	env.subscribeAt(account, session, "sub_refund_no_email", time.Now().UTC().Add(-30*24*time.Hour))
	if refused := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); refused.Code != http.StatusServiceUnavailable {
		t.Fatalf("a refund whose email could not be queued = %d %s", refused.Code, refused.Body.String())
	}
	if env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != 0 || env.refundAudits(account.id) != 0 || env.count(`SELECT COUNT(*) FROM sesame_billing_admin_refunds`) != 0 || env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels`) != 0 {
		t.Fatalf("a rolled back refund left something behind")
	}
	if live, _ := env.refundLicenceEnd(account.id); live {
		t.Fatalf("a rolled back refund left a licence")
	}
}

func TestARenewalBetweenTheReadAndTheCancelIsRefundedToo(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-renewal")
	env.subscribeAt(account, session, "sub_refund_renewal", time.Now().UTC().Add(-30*24*time.Hour))
	env.stripe.onCancel = func() {
		env.stripe.paid["sub_refund_renewal"] = append(env.stripe.paid["sub_refund_renewal"], fakePaidInvoice{ID: "in_refund_renewal_late", PaidAt: time.Now().UTC(), Amount: 1000})
	}
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", done.Code, done.Body.String())
	}
	env.stripe.onCancel = nil
	if env.stripe.refundCount("pi_for_in_refund_renewal") != 1 || env.stripe.refundCount("pi_for_in_refund_renewal_late") != 1 {
		t.Fatalf("the renewal paid during the refund was not refunded")
	}
}

func TestFormattingAMinorAmountNeverRounds(t *testing.T) {
	for amount, want := range map[int64]string{1000: "10.00 EUR", 5: "0.05 EUR", 99: "0.99 EUR", 123456: "1234.56 EUR"} {
		if got := formatMinorAmount(amount, "eur"); got != want {
			t.Fatalf("%d = %s, want %s", amount, got, want)
		}
	}
	if got := formatMinorAmount(1000, "jpy"); got != "1000 JPY" {
		t.Fatalf("yen = %s", got)
	}
	if got := formatMinorAmount(1500, "kwd"); got != "1.500 KWD" {
		t.Fatalf("dinar = %s", got)
	}
}

func TestAWithdrawalAfterAnAdminRefundNeverPaysTheSamePaymentTwice(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-then-withdraw")
	env.subscribeAt(account, session, "sub_refund_then_withdraw", time.Now().UTC().Add(-2*24*time.Hour))
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", done.Code, done.Body.String())
	}
	if live, _ := env.refundLicenceEnd(account.id); !live {
		t.Fatalf("refund and keep left no licence")
	}
	if withdrawn := env.web(http.MethodPost, "/v1/account/billing/withdraw", session, nil); withdrawn.Code != http.StatusAccepted {
		t.Fatalf("withdraw after an admin refund = %d %s", withdrawn.Code, withdrawn.Body.String())
	}
	if live, _ := env.refundLicenceEnd(account.id); live {
		t.Fatalf("the licence kept by the refund outlived the withdrawal that says Sync stops")
	}
	if env.stripe.refundCount("pi_for_in_refund_then_withdraw") != 1 {
		t.Fatalf("one payment was refunded %d times", env.stripe.refundCount("pi_for_in_refund_then_withdraw"))
	}
}

func TestDeletingAnAccountAfterAnAdminRefundLeavesTheRefundToTheQueue(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-then-delete")
	env.subscribeAt(account, session, "sub_refund_then_delete", time.Now().UTC().Add(-30*24*time.Hour))
	env.stripe.refundsDown.Store(true)
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", done.Code, done.Body.String())
	}
	cancels := env.stripe.count(http.MethodDelete, "/v1/subscriptions/")
	env.setDeletionPassword(account.id)
	if deleted := env.deleteThroughTheRoute(account.id, session); deleted.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", deleted.Code, deleted.Body.String())
	}
	if env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != cancels {
		t.Fatalf("deletion cancelled a subscription the admin refund already handles")
	}
	env.stripe.refundsDown.Store(false)
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() - INTERVAL '1 minute'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.billing.RunPendingCancels(context.Background(), env.client, 10); err != nil {
		t.Fatal(err)
	}
	if env.stripe.refundCount("pi_for_in_refund_then_delete") != 1 {
		t.Fatalf("the refund of a deleted account was lost")
	}
}

func TestTheConsoleIsToldWhetherBillingIsOn(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	me := env.adminCall(admin, time.Now().UTC(), http.MethodGet, "/v1/admin/auth/me", nil)
	if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), `"billing":true`) {
		t.Fatalf("admin identity with billing on = %d %s", me.Code, me.Body.String())
	}
}

func (e *billingEnv) renew(subscription, invoice string) {
	e.t.Helper()
	e.stripe.mu.Lock()
	e.stripe.subs[subscription].LatestInvoice = invoice
	e.stripe.mu.Unlock()
	e.stripe.addPaidInvoice(subscription, invoice, time.Now().UTC())
}

func TestAClickAfterARenewalTheQueueAlreadyRefundedChangesNothing(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-swept")
	env.subscribeAt(account, session, "sub_refund_swept", time.Now().UTC().Add(-30*24*time.Hour))
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", done.Code, done.Body.String())
	}
	env.renew("sub_refund_swept", "in_refund_swept_renewal")
	again := env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "goodwill"})
	if again.Code != http.StatusOK || !decodeRefund(t, again).Refund.AlreadyRefunded {
		t.Fatalf("a click on a renewal the queue covers = %d %s", again.Code, again.Body.String())
	}
	if env.refundAudits(account.id) != 1 || env.refundEmails(account.id) != 1 {
		t.Fatalf("a covered renewal was audited or emailed again")
	}
}

func TestARefundNamesThePaymentAndRefusesWhenTheLatestOneChanged(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-stale")
	env.subscribeAt(account, session, "sub_refund_stale", time.Now().UTC().Add(-30*24*time.Hour))
	seen := env.previewInvoice(admin, account.id)
	env.renew("sub_refund_stale", "in_refund_stale_newer")
	stale := env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "goodwill", "invoiceId": seen})
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "refund_payment_changed") {
		t.Fatalf("a refund of a payment that is no longer the latest = %d %s", stale.Code, stale.Body.String())
	}
	if env.stripe.count(http.MethodDelete, "/v1/subscriptions/") != 0 || env.refundAudits(account.id) != 0 {
		t.Fatalf("a refused stale refund changed something")
	}
}

func TestAPaymentRefundedOrDisputedInStripeIsNotRefundedAgain(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	full, fullSession := env.verifiedAccount("billing-refund-outside-full")
	env.subscribeAt(full, fullSession, "sub_refund_outside_full", time.Now().UTC().Add(-30*24*time.Hour))
	partial, partialSession := env.verifiedAccount("billing-refund-outside-part")
	env.subscribeAt(partial, partialSession, "sub_refund_outside_part", time.Now().UTC().Add(-30*24*time.Hour))
	disputed, disputedSession := env.verifiedAccount("billing-refund-disputed")
	env.subscribeAt(disputed, disputedSession, "sub_refund_disputed", time.Now().UTC().Add(-30*24*time.Hour))
	env.stripe.mu.Lock()
	env.stripe.refundedOutside = map[string]int64{"pi_for_in_refund_outside_full": 1000, "pi_for_in_refund_outside_part": 400}
	env.stripe.disputedIntents = map[string]bool{"pi_for_in_refund_disputed": true}
	env.stripe.mu.Unlock()
	if refused := env.refund(admin, full.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "refund_already_refunded") {
		t.Fatalf("a payment refunded in the dashboard = %d %s", refused.Code, refused.Body.String())
	}
	if refused := env.refund(admin, disputed.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "refund_disputed") {
		t.Fatalf("a disputed payment = %d %s", refused.Code, refused.Body.String())
	}
	if live, _ := env.refundLicenceEnd(full.id); live {
		t.Fatalf("a refused refund kept a licence")
	}
	done := env.refund(admin, partial.id, map[string]string{"action": "refund_end", "reason": "goodwill"})
	if done.Code != http.StatusOK || decodeRefund(t, done).Refund.AmountMinor != 600 || !strings.Contains(env.lastRefundEmail(partial.id), "6.00 EUR") {
		t.Fatalf("a partly refunded payment = %d %s", done.Code, done.Body.String())
	}
}

func TestKeepingSyncUsesThePeriodStripeReportsNow(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-live-period")
	env.subscribeAt(account, session, "sub_refund_live_period", time.Now().UTC().Add(-30*24*time.Hour))
	later := time.Now().UTC().Add(400 * 24 * time.Hour).Truncate(time.Second)
	env.stripe.mu.Lock()
	env.stripe.subs["sub_refund_live_period"].PeriodEnd = later
	env.stripe.mu.Unlock()
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", done.Code, done.Body.String())
	}
	if _, end := env.refundLicenceEnd(account.id); end == nil || !end.Equal(later) {
		t.Fatalf("the kept licence ends at %v, want the period Stripe reports, %v", end, later)
	}
}

func TestThePreviewNeedsThePermissionAndReportsMissingSubscriptions(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	support := env.seedAdmin("billing-refund-preview-support", adminstore.RoleSupport)
	account, session := env.verifiedAccount("billing-refund-preview")
	env.subscribeAt(account, session, "sub_refund_preview", time.Now().UTC().Add(-30*24*time.Hour))
	if refused := env.adminCall(support, time.Now().UTC(), http.MethodGet, "/v1/admin/users/"+account.id+"/billing/refund", nil); refused.Code != http.StatusForbidden {
		t.Fatalf("a support preview = %d", refused.Code)
	}
	preview := env.adminCall(admin, time.Now().UTC(), http.MethodGet, "/v1/admin/users/"+account.id+"/billing/refund", nil)
	if preview.Code != http.StatusOK || !strings.Contains(preview.Body.String(), `"refundableMinor":1000`) || !strings.Contains(preview.Body.String(), `"paidAt"`) {
		t.Fatalf("preview = %d %s", preview.Code, preview.Body.String())
	}
	noProviderIDs := []string{canaryBillingEmail, canaryCardNumber, "pi_", "cus_"}
	for _, leak := range noProviderIDs {
		if strings.Contains(preview.Body.String(), leak) {
			t.Fatalf("the preview holds %q", leak)
		}
	}
	env.stripe.mu.Lock()
	delete(env.stripe.subs, "sub_refund_preview")
	env.stripe.mu.Unlock()
	if gone := env.adminCall(admin, time.Now().UTC(), http.MethodGet, "/v1/admin/users/"+account.id+"/billing/refund", nil); gone.Code != http.StatusNotFound {
		t.Fatalf("a subscription Stripe no longer has = %d %s", gone.Code, gone.Body.String())
	}
}

func TestAWithdrawalEndsOnlyTheLicenceARefundKept(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-grant-kept")
	env.subscribeAt(account, session, "sub_refund_grant_kept", time.Now().UTC().Add(-time.Hour))
	first := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	if granted := env.adminCall(admin, time.Now().UTC(), http.MethodPost, "/v1/admin/users/"+account.id+"/sync-licence", map[string]any{"expiresAt": first}); granted.Code != http.StatusNoContent {
		t.Fatalf("grant = %d %s", granted.Code, granted.Body.String())
	}
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", done.Code, done.Body.String())
	}
	if _, end := env.manualLicenceEnd(account.id); end == nil || !end.Equal(first) {
		t.Fatalf("the refund changed the admin grant to %v", end)
	}
	second := time.Now().UTC().Add(40 * 24 * time.Hour).Truncate(time.Second)
	if granted := env.adminCall(admin, time.Now().UTC(), http.MethodPost, "/v1/admin/users/"+account.id+"/sync-licence", map[string]any{"expiresAt": second}); granted.Code != http.StatusNoContent {
		t.Fatalf("second grant = %d %s", granted.Code, granted.Body.String())
	}
	if withdrawn := env.web(http.MethodPost, "/v1/account/billing/withdraw", session, nil); withdrawn.Code != http.StatusAccepted {
		t.Fatalf("withdraw = %d %s", withdrawn.Code, withdrawn.Body.String())
	}
	if live, end := env.manualLicenceEnd(account.id); !live || end == nil || !end.Equal(second) {
		t.Fatalf("after the withdrawal the admin grant is live=%t until %v, want %v", live, end, second)
	}
	if live, _ := env.refundLicenceEnd(account.id); live {
		t.Fatalf("the licence the refund kept outlived the withdrawal")
	}
}

func TestRefundAndEndLeavesAnAdminGrantAndSaysThePlanEnded(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-end-grant")
	env.subscribeAt(account, session, "sub_refund_end_grant", time.Now().UTC().Add(-30*24*time.Hour))
	if granted := env.adminCall(admin, time.Now().UTC(), http.MethodPost, "/v1/admin/users/"+account.id+"/sync-licence", map[string]any{}); granted.Code != http.StatusNoContent {
		t.Fatalf("grant = %d %s", granted.Code, granted.Body.String())
	}
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", done.Code, done.Body.String())
	}
	if live, _ := env.manualLicenceEnd(account.id); !live {
		t.Fatalf("refund and end revoked an admin grant")
	}
	if email := env.lastRefundEmail(account.id); strings.Contains(email, "Sync has ended") || !strings.Contains(email, "plan has ended") {
		t.Fatalf("the email claims more than the refund did: %s", email)
	}
}

func TestAnInvoicePaidInSeveralPartsIsLeftToStripe(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-split")
	env.subscribeAt(account, session, "sub_refund_split", time.Now().UTC().Add(-30*24*time.Hour))
	env.stripe.mu.Lock()
	env.stripe.splitPayments = map[string]bool{"in_refund_split": true}
	env.stripe.mu.Unlock()
	if refused := env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "goodwill"}); refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "refund_split_payment") {
		t.Fatalf("a split invoice = %d %s", refused.Code, refused.Body.String())
	}
}

func TestASecondClickReportsTheRefundThatWasMade(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-echo")
	env.subscribeAt(account, session, "sub_refund_echo", time.Now().UTC().Add(-30*24*time.Hour))
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", done.Code, done.Body.String())
	}
	again := decodeRefund(t, env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "goodwill"}))
	if !again.Refund.AlreadyRefunded || again.Refund.Action != "refund_keep" || again.Refund.AmountMinor != 1000 {
		t.Fatalf("a second click reported %+v", again.Refund)
	}
}

func TestAnInvoiceWithNoRefundablePaymentIsRefused(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-no-payment")
	env.subscribeAt(account, session, "sub_refund_no_payment", time.Now().UTC().Add(-30*24*time.Hour))
	env.stripe.mu.Lock()
	env.stripe.noPayments = map[string]bool{"in_refund_no_payment": true}
	env.stripe.mu.Unlock()
	if refused := env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "goodwill"}); refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "refund_nothing_paid") {
		t.Fatalf("an invoice paid outside Stripe = %d %s", refused.Code, refused.Body.String())
	}
	if env.refundAudits(account.id) != 0 || env.refundEmails(account.id) != 0 {
		t.Fatalf("a refund of nothing was audited or emailed")
	}
}

func TestThePreviewSaysWhatTheServerWouldRefuse(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	withdrawn, withdrawnSession := env.verifiedAccount("billing-refund-preview-withdrawn")
	env.subscribeAt(withdrawn, withdrawnSession, "sub_preview_withdrawn", time.Now().UTC().Add(-time.Hour))
	if done := env.web(http.MethodPost, "/v1/account/billing/withdraw", withdrawnSession, nil); done.Code != http.StatusAccepted {
		t.Fatalf("withdraw = %d", done.Code)
	}
	if preview := env.adminCall(admin, time.Now().UTC(), http.MethodGet, "/v1/admin/users/"+withdrawn.id+"/billing/refund", nil); !strings.Contains(preview.Body.String(), `"withdrawn":true`) {
		t.Fatalf("the preview of a withdrawn purchase = %s", preview.Body.String())
	}
	ended, endedSession := env.verifiedAccount("billing-refund-preview-ended")
	env.subscribeAt(ended, endedSession, "sub_preview_ended", time.Now().UTC().Add(-400*24*time.Hour))
	env.stripe.mu.Lock()
	env.stripe.subs["sub_preview_ended"].PeriodEnd = time.Now().UTC().Add(-time.Hour)
	env.stripe.mu.Unlock()
	if preview := env.adminCall(admin, time.Now().UTC(), http.MethodGet, "/v1/admin/users/"+ended.id+"/billing/refund", nil); !strings.Contains(preview.Body.String(), `"canKeepSync":false`) {
		t.Fatalf("the preview after the paid period = %s", preview.Body.String())
	}
}

func TestAStripeKeyThatMayNotReadPaymentsIsNamed(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-key")
	env.subscribeAt(account, session, "sub_refund_key", time.Now().UTC().Add(-30*24*time.Hour))
	env.stripe.keyRefused.Store(true)
	if refused := env.adminCall(admin, time.Now().UTC(), http.MethodGet, "/v1/admin/users/"+account.id+"/billing/refund", nil); refused.Code != http.StatusServiceUnavailable || !strings.Contains(refused.Body.String(), "billing_key_refused") {
		t.Fatalf("a restricted key = %d %s", refused.Code, refused.Body.String())
	}
}

func TestRefundAndEndRevokesTheLicenceAnEarlierRefundKept(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-keep-then-end")
	env.subscribeAt(account, session, "sub_keep_then_end_a", time.Now().UTC().Add(-30*24*time.Hour))
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("first refund = %d %s", done.Code, done.Body.String())
	}
	if hook := env.webhook("evt_keep_then_end_a", "customer.subscription.deleted", "subscription", "sub_keep_then_end_a", "", time.Now()); hook.Code != http.StatusOK {
		t.Fatalf("webhook = %d", hook.Code)
	}
	env.subscribeAt(account, session, "sub_keep_then_end_b", time.Now().UTC().Add(-time.Hour))
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_end", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("second refund = %d %s", done.Code, done.Body.String())
	}
	if live, _ := env.refundLicenceEnd(account.id); live {
		t.Fatalf("refund and end left the licence an earlier refund kept")
	}
}

func TestASecondKeepNeverShortensTheKeptLicence(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-keep-twice")
	env.subscribeAt(account, session, "sub_keep_twice_a", time.Now().UTC().Add(-30*24*time.Hour))
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("first refund = %d %s", done.Code, done.Body.String())
	}
	_, first := env.refundLicenceEnd(account.id)
	if hook := env.webhook("evt_keep_twice_a", "customer.subscription.deleted", "subscription", "sub_keep_twice_a", "", time.Now()); hook.Code != http.StatusOK {
		t.Fatalf("webhook = %d", hook.Code)
	}
	env.subscribeAt(account, session, "sub_keep_twice_b", time.Now().UTC().Add(-time.Hour))
	env.stripe.mu.Lock()
	env.stripe.subs["sub_keep_twice_b"].PeriodEnd = time.Now().UTC().Add(5 * 24 * time.Hour)
	env.stripe.mu.Unlock()
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("second refund = %d %s", done.Code, done.Body.String())
	}
	if _, second := env.refundLicenceEnd(account.id); first == nil || second == nil || !second.Equal(*first) {
		t.Fatalf("the kept licence moved from %v to %v", first, second)
	}
}

func TestAnAdminCanEndALicenceARefundKept(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-end-kept")
	env.subscribeAt(account, session, "sub_refund_end_kept", time.Now().UTC().Add(-30*24*time.Hour))
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", done.Code, done.Body.String())
	}
	if ended := env.adminCall(admin, time.Now().UTC(), http.MethodDelete, "/v1/admin/users/"+account.id+"/sync-licence", nil); ended.Code != http.StatusNoContent {
		t.Fatalf("end = %d %s", ended.Code, ended.Body.String())
	}
	if live, _ := env.refundLicenceEnd(account.id); live {
		t.Fatalf("the admin could not end the licence a refund kept")
	}
}

func TestASwitchToTheOtherModeEndsALicenceATestRefundKept(t *testing.T) {
	env, admin := refundEnv(t, &transactionalRecordingSender{})
	account, session := env.verifiedAccount("billing-refund-mode-switch")
	env.subscribeAt(account, session, "sub_refund_mode_switch", time.Now().UTC().Add(-30*24*time.Hour))
	if done := env.refund(admin, account.id, map[string]string{"action": "refund_keep", "reason": "goodwill"}); done.Code != http.StatusOK {
		t.Fatalf("refund = %d %s", done.Code, done.Body.String())
	}
	live := billing.NewStore(env.db, "price_fictionalMonthly", "price_fictionalYearly").WithLiveMode(true)
	if _, err := live.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if kept, _ := env.refundLicenceEnd(account.id); kept {
		t.Fatalf("a licence kept by a test-mode refund survived the switch to live keys")
	}
}
