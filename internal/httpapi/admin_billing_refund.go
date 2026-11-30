package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/billing"
	"usesesame.app/backend/internal/billing/stripe"
)

const (
	adminRefundStripeBudget = 4 * time.Second
	adminRefundLockWait     = 5 * time.Second
	adminRefundEmailKeep    = 30 * 24 * time.Hour
)

type adminRefundRequest struct {
	Action    string `json:"action"`
	Reason    string `json:"reason"`
	InvoiceID string `json:"invoiceId"`
}

var (
	invoiceIDPattern = regexp.MustCompile(`^in_[A-Za-z0-9_]{1,250}$`)
	longDigitRun     = regexp.MustCompile(`[0-9](?:[ -]?[0-9]){11,}`)
	emailShape       = regexp.MustCompile(`[^\s@]+@[^\s@]+\.[^\s@]+`)
)

func safeRefundReason(reason string) bool {
	return reason != "" && safeReason(reason) && !longDigitRun.MatchString(reason) && !emailShape.MatchString(reason)
}

func (a *api) adminBillingRefundPreview(response http.ResponseWriter, request *http.Request) {
	accountID := request.PathValue("accountID")
	if accountID == "" || len(accountID) > 128 {
		a.notFound(response, request)
		return
	}
	if _, ok := a.requireAdminPermission(response, request, adminstore.PermissionLicencesWrite); !ok {
		return
	}
	ctx := request.Context()
	subscriptionID, invoice, ok := a.latestRefundableInvoice(response, request, accountID)
	if !ok {
		return
	}
	preview, err := a.config.Billing.PreviewRefund(ctx, subscriptionID, invoice)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "admin_action_unavailable", "The payment could not be checked.")
		return
	}
	payment := map[string]any{"invoiceId": invoice.ID, "status": invoice.Status, "amountMinor": invoice.AmountPaid, "refundableMinor": preview.RefundableMinor, "currency": invoice.Currency, "disputed": invoice.Disputed, "alreadyRefunded": preview.AlreadyRefunded, "refundablePayments": invoice.RefundablePayments}
	if !invoice.PaidAt.IsZero() {
		payment["paidAt"] = invoice.PaidAt
	}
	body := map[string]any{"payment": payment, "withdrawn": preview.Withdrawn, "canKeepSync": preview.CanKeepSync}
	if !invoice.PeriodEnd.IsZero() {
		body["periodEnd"] = invoice.PeriodEnd
	}
	writeJSON(response, http.StatusOK, body)
}

func (a *api) latestRefundableInvoice(response http.ResponseWriter, request *http.Request, accountID string) (string, billing.Invoice, bool) {
	ctx := request.Context()
	subscriptionID, err := a.config.Billing.CurrentSubscriptionID(ctx, a.config.Stripe.Name(), accountID)
	if errors.Is(err, billing.ErrRefundNoSubscription) {
		writeError(response, http.StatusNotFound, "billing_subscription_not_found", "This account has no subscription to refund.")
		return "", billing.Invoice{}, false
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "admin_action_unavailable", "The subscription could not be read, so nothing was refunded.")
		return "", billing.Invoice{}, false
	}
	readBudget, cancelRead := context.WithTimeout(ctx, adminRefundStripeBudget)
	invoice, err := a.config.Stripe.LatestInvoice(readBudget, subscriptionID)
	cancelRead()
	switch {
	case errors.Is(err, billing.ErrSubscriptionGone):
		writeError(response, http.StatusNotFound, "billing_subscription_not_found", "Stripe has no such subscription, so nothing was refunded.")
		return "", billing.Invoice{}, false
	case stripe.PermissionRefused(err):
		writeError(response, http.StatusServiceUnavailable, "billing_key_refused", "The Stripe key may not read invoices, invoice payments or payment intents, so nothing was refunded.")
		return "", billing.Invoice{}, false
	case errors.Is(err, stripe.ErrModeMismatch):
		writeError(response, http.StatusConflict, "refund_wrong_mode", "The payment belongs to the other Stripe mode, so nothing was refunded.")
		return "", billing.Invoice{}, false
	case err != nil:
		requestLog(ctx).Warn("Sesame billing could not read the invoice to refund", "error", billing.SafeError(err))
		writeError(response, http.StatusServiceUnavailable, "billing_unavailable", "Stripe could not be reached, so nothing was refunded. Try again shortly.")
		return "", billing.Invoice{}, false
	}
	return subscriptionID, invoice, true
}

func (a *api) adminBillingRefund(response http.ResponseWriter, request *http.Request) {
	accountID := request.PathValue("accountID")
	if accountID == "" || len(accountID) > 128 {
		a.notFound(response, request)
		return
	}
	actor, ok := a.requireAdminStepUp(response, request, adminstore.PermissionLicencesWrite)
	if !ok {
		return
	}
	var input adminRefundRequest
	if !decodeAdminJSON(response, request, &input) {
		return
	}
	if input.Action != billing.RefundKeepSync && input.Action != billing.RefundEndSync {
		writeError(response, http.StatusBadRequest, "invalid_refund_action", "Choose whether Sync ends now or at the end of the paid period.")
		return
	}
	reason := strings.TrimSpace(input.Reason)
	if !safeRefundReason(reason) {
		writeError(response, http.StatusBadRequest, "invalid_refund_reason", "Give a reason in plain ASCII of at most 200 characters, with no card number or email address.")
		return
	}
	if !invoiceIDPattern.MatchString(input.InvoiceID) {
		writeError(response, http.StatusBadRequest, "invalid_refund_invoice", "Name the payment to refund.")
		return
	}
	ctx := request.Context()
	subscriptionID, invoice, ok := a.latestRefundableInvoice(response, request, accountID)
	if !ok {
		return
	}
	refund, kept, err := a.recordAdminRefund(ctx, actor, accountID, input.Action, reason, subscriptionID, input.InvoiceID, invoice, a.adminIPHash(request))
	switch {
	case errors.Is(err, billing.ErrRefundNoSubscription), errors.Is(err, billing.ErrAccountNotFound):
		writeError(response, http.StatusNotFound, "billing_subscription_not_found", "This account has no subscription to refund.")
		return
	case errors.Is(err, billing.ErrRefundChanged):
		writeError(response, http.StatusConflict, "refund_payment_changed", "The latest payment is no longer the one shown, so nothing was refunded. Reload and check the payment again.")
		return
	case errors.Is(err, billing.ErrRefundAlreadyRefunded):
		writeError(response, http.StatusConflict, "refund_already_refunded", "Stripe shows this payment as refunded already, so nothing was refunded.")
		return
	case errors.Is(err, billing.ErrRefundSplitPayment):
		writeError(response, http.StatusConflict, "refund_split_payment", "This invoice was paid in more than one part, so refund it in the Stripe dashboard.")
		return
	case errors.Is(err, billing.ErrRefundDisputed):
		writeError(response, http.StatusConflict, "refund_disputed", "The payment is disputed, so it is returned through the dispute and nothing was refunded.")
		return
	case errors.Is(err, billing.ErrRefundNothingPaid):
		writeError(response, http.StatusConflict, "refund_nothing_paid", "The latest invoice has no payment to refund, so nothing was refunded.")
		return
	case errors.Is(err, billing.ErrRefundAlreadyWithdrawn):
		writeError(response, http.StatusConflict, "refund_already_withdrawn", "The person withdrew from this purchase, and the withdrawal refunds every payment.")
		return
	case errors.Is(err, billing.ErrRefundNoPaidPeriod):
		writeError(response, http.StatusConflict, "refund_no_paid_period", "The paid period has already ended, so Sync cannot be kept until it ends. Refund and end Sync instead.")
		return
	case err != nil:
		requestLog(ctx).Warn("Sesame billing could not record an admin refund", "error", billing.SafeError(err))
		writeError(response, http.StatusServiceUnavailable, "admin_action_unavailable", "The refund could not be recorded, so nothing was refunded.")
		return
	}
	if refund.Recorded {
		budget, cancel := context.WithTimeout(ctx, adminRefundStripeBudget)
		if err := a.config.Billing.FinishQueued(ctx, budgetedProvider{inner: a.config.Stripe, budget: budget}, refund.SubscriptionID); err != nil {
			requestLog(ctx).Warn("Sesame billing left an admin refund for the pending cancel queue", "error", billing.SafeError(err))
		}
		cancel()
	}
	pending, err := a.config.Billing.RefundPending(ctx, refund.SubscriptionID)
	if err != nil {
		pending = true
	}
	body := map[string]any{"action": refund.Action, "amountMinor": refund.AmountMinor, "currency": refund.Currency, "alreadyRefunded": !refund.Recorded, "refundPending": pending}
	if kept.Until != nil {
		body["keepUntil"] = kept.Until
	}

	writeJSON(response, http.StatusOK, map[string]any{"refund": body})
}

func (a *api) recordAdminRefund(ctx context.Context, actor adminstore.Account, accountID, action, reason, subscriptionID, expectedInvoice string, invoice billing.Invoice, ipHash string) (billing.AdminRefund, adminstore.KeptLicence, error) {
	var kept adminstore.KeptLicence
	lock, err := a.config.Billing.LockAccount(ctx, accountID, adminRefundLockWait)
	if err != nil {
		return billing.AdminRefund{}, kept, err
	}
	defer lock.Release()
	email, err := lock.AccountEmail(ctx)
	if err != nil {
		return billing.AdminRefund{}, kept, err
	}
	sender, transactional := a.config.EmailSender.(TransactionalEmailSender)
	var message AccountEmail
	refund, err := lock.RefundLatest(ctx, a.config.Stripe.Name(), action, subscriptionID, expectedInvoice, invoice, func(ctx context.Context, tx *sql.Tx, refund billing.AdminRefund) error {
		recorded, err := a.config.Admin.RecordBillingRefundTx(ctx, tx, actor, accountID, adminstore.BillingRefund{Action: refund.Action, AmountMinor: refund.AmountMinor, Currency: refund.Currency, KeepUntil: refund.KeepUntil, Reason: reason, InvoiceID: refund.InvoiceID, SubscriptionID: refund.SubscriptionID, Since: refund.Since}, ipHash)
		if err != nil {
			return err
		}
		kept = recorded
		if err := accounts.RecordAccountEventOn(ctx, tx, accounts.AccountEvent{AccountID: accountID, Type: "billing_refunded", Label: "Sesame Sync"}); err != nil {
			return err
		}
		message = refundEmail(email, refund, kept)
		if !transactional || email == "" {
			return nil
		}
		return sender.SendAccountEmailTx(ctx, tx, message)
	})
	if err == nil && refund.Recorded && !transactional && a.config.EmailSender != nil && email != "" {
		if err := a.config.EmailSender.SendAccountEmail(ctx, message); err != nil {
			requestLog(ctx).Warn("Sesame billing could not send the refund email", "count", 1)
		}
	}
	return refund, kept, err
}

func refundEmail(to string, refund billing.AdminRefund, kept adminstore.KeptLicence) AccountEmail {
	amount := formatMinorAmount(refund.AmountMinor, refund.Currency)
	body := "Sesame refunded " + amount + " for your Sesame Sync plan to the card you paid with. Your bank can take up to 10 days to show it."
	if refund.Action == billing.RefundKeepSync && kept.Until != nil {
		body += " Sesame Sync keeps working until " + billing.WithdrawalDate(*kept.Until) + ", and the plan does not renew."
	} else {
		body += " Your Sesame Sync plan has ended, and it does not renew. The vault on your devices is not affected."
	}
	return AccountEmail{Kind: "billing-refund", To: to, Subject: "Sesame refunded your Sync payment", Body: body, ExpiresAt: time.Now().UTC().Add(adminRefundEmailKeep)}
}

var zeroDecimalCurrencies = map[string]bool{"bif": true, "clp": true, "djf": true, "gnf": true, "jpy": true, "kmf": true, "krw": true, "mga": true, "pyg": true, "rwf": true, "ugx": true, "vnd": true, "vuv": true, "xaf": true, "xof": true, "xpf": true}

var threeDecimalCurrencies = map[string]bool{"bhd": true, "jod": true, "kwd": true, "omr": true, "tnd": true}

func formatMinorAmount(amount int64, currency string) string {
	code := strings.ToUpper(currency)
	digits := 2
	if zeroDecimalCurrencies[currency] {
		digits = 0
	} else if threeDecimalCurrencies[currency] {
		digits = 3
	}
	whole := strconv.FormatInt(amount, 10)
	if digits == 0 {
		return whole + " " + code
	}
	for len(whole) <= digits {
		whole = "0" + whole
	}
	return whole[:len(whole)-digits] + "." + whole[len(whole)-digits:] + " " + code
}
