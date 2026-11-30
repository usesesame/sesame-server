package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/billing"
)

const (
	adminRefundStripeBudget = 4 * time.Second
	adminRefundLockWait     = 5 * time.Second
	adminRefundEmailKeep    = 30 * 24 * time.Hour
)

type adminRefundRequest struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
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
	if reason == "" || !safeReason(reason) {
		writeError(response, http.StatusBadRequest, "invalid_refund_reason", "Give a reason in plain ASCII of at most 200 characters.")
		return
	}
	ctx := request.Context()
	subscriptionID, err := a.config.Billing.CurrentSubscriptionID(ctx, a.config.Stripe.Name(), accountID)
	if errors.Is(err, billing.ErrRefundNoSubscription) {
		writeError(response, http.StatusNotFound, "billing_subscription_not_found", "This account has no subscription to refund.")
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "admin_action_unavailable", "The subscription could not be read, so nothing was refunded.")
		return
	}
	readBudget, cancelRead := context.WithTimeout(ctx, adminRefundStripeBudget)
	invoice, err := a.config.Stripe.LatestInvoice(readBudget, subscriptionID)
	cancelRead()
	if err != nil {
		requestLog(ctx).Warn("Sesame billing could not read the invoice to refund", "error", billing.SafeError(err))
		writeError(response, http.StatusServiceUnavailable, "billing_unavailable", "Stripe could not be reached, so nothing was refunded. Try again shortly.")
		return
	}
	refund, err := a.recordAdminRefund(ctx, actor, accountID, input.Action, reason, subscriptionID, invoice, a.adminIPHash(request))
	switch {
	case errors.Is(err, billing.ErrRefundNoSubscription), errors.Is(err, billing.ErrAccountNotFound):
		writeError(response, http.StatusNotFound, "billing_subscription_not_found", "This account has no subscription to refund.")
		return
	case errors.Is(err, billing.ErrRefundChanged):
		writeError(response, http.StatusConflict, "refund_subscription_changed", "The subscription changed while the refund was prepared, so nothing was refunded. Reload and try again.")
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
	if !refund.KeepUntil.IsZero() {
		body["keepUntil"] = refund.KeepUntil
	}
	writeJSON(response, http.StatusOK, map[string]any{"refund": body})
}

func (a *api) recordAdminRefund(ctx context.Context, actor adminstore.Account, accountID, action, reason, subscriptionID string, invoice billing.Invoice, ipHash string) (billing.AdminRefund, error) {
	lock, err := a.config.Billing.LockAccount(ctx, accountID, adminRefundLockWait)
	if err != nil {
		return billing.AdminRefund{}, err
	}
	defer lock.Release()
	email, err := lock.AccountEmail(ctx)
	if err != nil {
		return billing.AdminRefund{}, err
	}
	sender, transactional := a.config.EmailSender.(TransactionalEmailSender)
	return lock.RefundLatest(ctx, a.config.Stripe.Name(), action, subscriptionID, invoice, func(ctx context.Context, tx *sql.Tx, refund billing.AdminRefund) error {
		if err := a.config.Admin.RecordBillingRefundTx(ctx, tx, actor, accountID, adminstore.BillingRefund{Action: refund.Action, AmountMinor: refund.AmountMinor, Currency: refund.Currency, KeepUntil: refund.KeepUntil, Reason: reason}, ipHash); err != nil {
			return err
		}
		if !transactional || email == "" {
			return nil
		}
		return sender.SendAccountEmailTx(ctx, tx, refundEmail(email, refund))
	})
}

func refundEmail(to string, refund billing.AdminRefund) AccountEmail {
	amount := formatMinorAmount(refund.AmountMinor, refund.Currency)
	body := "Sesame refunded " + amount + " for your Sesame Sync plan to the card you paid with. Your bank can take up to 10 days to show it."
	if refund.Action == billing.RefundKeepSync {
		body += " Sesame Sync keeps working until " + billing.WithdrawalDate(refund.KeepUntil) + ", and the plan does not renew."
	} else {
		body += " Sesame Sync has ended for this account, and the plan does not renew. The vault on your devices is not affected."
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
