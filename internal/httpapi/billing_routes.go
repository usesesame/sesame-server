package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/billing"
	"usesesame.app/backend/internal/billing/stripe"
	"usesesame.app/backend/internal/busyrefusal"
	"usesesame.app/backend/internal/product"
)

const (
	maxWebhookBodyBytes  = 256 * 1024
	maxWebhooksInFlight  = 4
	maxCheckoutsInFlight = 4
	webhookStripeBudget  = 6 * time.Second

	billingWithdrawalLockWait     = 5 * time.Second
	billingWithdrawalStripeBudget = 4 * time.Second
	billingWithdrawalEmailKeep    = 30 * 24 * time.Hour
)

type budgetedProvider struct {
	inner  billing.Provider
	budget context.Context
}

func (p budgetedProvider) Name() string { return p.inner.Name() }

func (p budgetedProvider) FetchSubscription(_ context.Context, id string) (billing.SubscriptionView, error) {
	return p.inner.FetchSubscription(p.budget, id)
}

func (p budgetedProvider) CancelSubscription(_ context.Context, id string) (billing.SubscriptionView, error) {
	return p.inner.CancelSubscription(p.budget, id)
}

func (p budgetedProvider) RefundLatestPayment(_ context.Context, id string) error {
	return p.inner.RefundLatestPayment(p.budget, id)
}

func (p budgetedProvider) ExpireCheckoutSession(_ context.Context, id string) error {
	return p.inner.ExpireCheckoutSession(p.budget, id)
}

func (p budgetedProvider) RefundInvoicesPaidSince(_ context.Context, id string, since time.Time) error {
	return p.inner.RefundInvoicesPaidSince(p.budget, id, since)
}

func (p budgetedProvider) CheckoutCountry(_ context.Context, id string) (string, string, error) {
	return p.inner.CheckoutCountry(p.budget, id)
}

func (p budgetedProvider) CheckoutSessionOf(_ context.Context, id string) (string, error) {
	return p.inner.CheckoutSessionOf(p.budget, id)
}

func (p budgetedProvider) ListSubscriptions(_ context.Context, status, after string) ([]billing.ListedSubscription, string, error) {
	return p.inner.ListSubscriptions(p.budget, status, after)
}

func (a *api) billingAvailable() bool {
	return a.projectProfile() && a.config.Stripe != nil && a.config.Billing != nil
}

func (a *api) billingRoute(mux *http.ServeMux, policy routePolicy, pattern string, handler http.HandlerFunc) {
	if !a.projectProfile() || a.config.Stripe == nil || a.config.Billing == nil {
		return
	}
	a.route(mux, policy, pattern, handler)
}

func (a *api) registerBillingRoutes(mux *http.ServeMux) {
	web := routePolicy{audience: audienceWebsiteSession}
	privateWebRead := routePolicy{audience: audienceWebsiteSession, requireWebOrigin: true}
	provider := routePolicy{audience: audienceBillingProvider}
	admin := routePolicy{audience: audienceAdminConsole}
	a.billingRoute(mux, privateWebRead, "GET /v1/account/billing", a.accountBilling)
	a.billingRoute(mux, web, "POST /v1/account/billing/checkout", a.accountBillingCheckout)
	a.billingRoute(mux, web, "POST /v1/account/billing/portal", a.accountBillingPortal)
	a.billingRoute(mux, web, "POST /v1/account/billing/withdraw", a.accountBillingWithdraw)
	a.billingRoute(mux, provider, "POST /v1/billing/stripe/webhook", a.stripeWebhook)
	a.billingRoute(mux, admin, "GET /v1/admin/users/{accountID}/billing", a.adminUserBilling)
	a.billingRoute(mux, admin, "GET /v1/admin/users/{accountID}/billing/refund", a.adminBillingRefundPreview)
	a.billingRoute(mux, admin, "POST /v1/admin/users/{accountID}/billing/refund", a.adminBillingRefund)
}

type billingCheckoutRequest struct {
	Interval string `json:"interval"`
}

func (a *api) billingUser(response http.ResponseWriter, request *http.Request, operation string) (string, bool) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, operation, 20, time.Minute) {
		return "", false
	}
	user, ok := a.userForRequest(response, request)
	if !ok {
		return "", false
	}
	if !a.allowIdentity(response, request, operation, user.ID, 20, time.Hour) {
		return "", false
	}
	if !user.Ready {
		writeError(response, http.StatusForbidden, "email_verification_required", "Verify your email address before you manage Sesame Sync.")
		return "", false
	}
	return user.ID, true
}

func (a *api) syncIsSold(ctx context.Context) (bool, error) {
	if a.config.Admin == nil {
		return false, nil
	}
	plans, err := a.config.Admin.Plans(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(plans, func(plan adminstore.Plan) bool {
		return plan.ID == product.ProductSync && planIsSold(plan)
	}), nil
}

func planIsSold(plan adminstore.Plan) bool {
	yearlyPrice, err := strconv.ParseFloat(plan.AnnualPrice, 64)
	return err == nil && yearlyPrice > 0 && plan.Available && plan.Billing != "none"
}

func writeBillingUnavailable(response http.ResponseWriter) {
	writeTemporarilyUnavailable(response, "billing_unavailable", "Billing is temporarily unavailable. Try again shortly.")
}

func (a *api) accountBillingCheckout(response http.ResponseWriter, request *http.Request) {
	accountID, ok := a.billingUser(response, request, "billing-checkout")
	if !ok {
		return
	}
	sold, err := a.syncIsSold(request.Context())
	if err != nil {
		writeBillingUnavailable(response)
		return
	}
	if !sold {
		writeError(response, http.StatusConflict, "sync_is_free", "Sesame Sync is free, so there is nothing to pay.")
		return
	}
	var input billingCheckoutRequest
	if !decodeJSONBodyWith(response, request, &input, "invalid_billing_request", "Sesame Sync is sold yearly.") {
		return
	}
	if !stripe.Offered(input.Interval) {
		writeError(response, http.StatusBadRequest, "billing_interval_not_offered", "Sesame Sync is sold yearly.")
		return
	}
	select {
	case a.checkouts <- struct{}{}:
		defer func() { <-a.checkouts }()
	default:
		writeBillingUnavailable(response)
		return
	}
	lock, acquired, err := a.config.Billing.TryLockAccount(request.Context(), accountID)
	if err != nil {
		writeBillingUnavailable(response)
		return
	}
	if !acquired {
		writeError(response, http.StatusConflict, "billing_account_busy", "This account's billing is being updated. Try again in a moment.")
		return
	}
	defer lock.Release()
	if exists, err := lock.AccountExists(request.Context()); err != nil {
		writeBillingUnavailable(response)
		return
	} else if !exists {
		a.clearSessionCookie(response)
		writeError(response, http.StatusUnauthorized, "session_expired", "Your session has expired. Sign in to continue.")
		return
	}
	open, err := lock.HasOpenSubscription(request.Context())
	if err != nil {
		writeBillingUnavailable(response)
		return
	}
	if open {
		writeError(response, http.StatusConflict, "billing_subscription_exists", "This account already has a Sesame Sync subscription. Manage it from the billing portal.")
		return
	}
	customerID, err := lock.CustomerID(request.Context(), a.config.Stripe.Name())
	if err != nil {
		writeBillingUnavailable(response)
		return
	}
	generation, err := lock.CheckoutGeneration(request.Context())
	if err != nil {
		writeBillingUnavailable(response)
		return
	}
	sessionID, link, err := a.config.Stripe.CreateCheckoutSession(request.Context(), accountID, input.Interval, customerID, generation)
	if errors.Is(err, billing.ErrCustomerGone) {
		requestLog(request.Context()).Warn("Sesame billing dropped a customer that Stripe no longer has and started the checkout without it", "count", 1)
		if forgetErr := lock.ForgetCustomer(request.Context(), a.config.Stripe.Name()); forgetErr != nil {
			writeBillingUnavailable(response)
			return
		}
		sessionID, link, err = a.config.Stripe.CreateCheckoutSession(request.Context(), accountID, input.Interval, "", generation)
	}
	if err != nil {
		requestLog(request.Context()).Warn("Sesame billing could not start a checkout", "error", billing.SafeError(err))
		writeBillingUnavailable(response)
		return
	}
	if err := lock.RecordCheckout(request.Context(), a.config.Stripe.Name(), sessionID); err != nil {
		requestLog(request.Context()).Warn("Sesame billing could not remember an open checkout", "error", billing.SafeError(err))
		writeBillingUnavailable(response)
		return
	}
	writeJSON(response, http.StatusOK, map[string]string{"url": link})
}

func (a *api) accountBillingPortal(response http.ResponseWriter, request *http.Request) {
	accountID, ok := a.billingUser(response, request, "billing-portal")
	if !ok {
		return
	}
	customerID, err := a.config.Billing.CustomerID(request.Context(), a.config.Stripe.Name(), accountID)
	if err != nil {
		writeBillingUnavailable(response)
		return
	}
	if customerID == "" {
		writeError(response, http.StatusNotFound, "billing_customer_not_found", "This account has no billing record yet.")
		return
	}
	link, err := a.config.Stripe.CreatePortalSession(request.Context(), customerID)
	if err != nil {
		requestLog(request.Context()).Warn("Sesame billing could not open the billing portal", "error", billing.SafeError(err))
		writeBillingUnavailable(response)
		return
	}
	writeJSON(response, http.StatusOK, map[string]string{"url": link})
}

func (a *api) accountBilling(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "billing-state", 60, time.Minute) {
		return
	}
	user, ok := a.userForRequest(response, request)
	if !ok {
		return
	}
	state, err := a.config.Billing.PlanState(request.Context(), user.ID)
	if err != nil {
		writeBillingUnavailable(response)
		return
	}
	writeJSON(response, http.StatusOK, a.billingStateBody(state))
}

func (a *api) billingStateBody(state billing.PlanState) map[string]any {
	body := map[string]any{"state": state.State, "cancelAtPeriodEnd": state.CancelAtPeriodEnd}
	if interval := a.config.Stripe.IntervalForPrice(state.PriceID); interval != "" {
		body["interval"] = interval
	}
	if state.CurrentPeriodEnd != nil {
		body["currentPeriodEnd"] = state.CurrentPeriodEnd
	}
	if state.GraceEndsAt != nil {
		body["graceEndsAt"] = state.GraceEndsAt
	}
	if state.WithdrawUntil != nil && state.Provider == a.config.Stripe.Name() {
		body["withdrawUntil"] = state.WithdrawUntil
	}
	if state.RefusedAt != nil {
		body["refusedAt"] = state.RefusedAt
		body["refusalPending"] = state.RefusalPending
	}
	if state.WithdrawnAt != nil {
		body["withdrawnAt"] = state.WithdrawnAt
		body["refundPending"] = state.RefundPending
	}
	return body
}

func (a *api) accountBillingWithdraw(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "billing-withdraw", 20, time.Minute) {
		return
	}
	user, ok := a.userForRequest(response, request)
	if !ok {
		return
	}
	if !a.allowIdentity(response, request, "billing-withdraw", user.ID, 20, time.Hour) {
		return
	}
	ctx := request.Context()
	withdrawal, err := a.recordWithdrawal(ctx, user)
	switch {
	case errors.Is(err, errBillingAccountGone):
		a.clearSessionCookie(response)
		writeError(response, http.StatusUnauthorized, "session_expired", "Your session has expired. Sign in to continue.")
		return
	case errors.Is(err, billing.ErrWithdrawalPeriodOver):
		writeError(response, http.StatusConflict, "withdrawal_period_over", "The 14 days to withdraw from this purchase are over.")
		return
	case errors.Is(err, billing.ErrWithdrawalNotAvailable):
		writeError(response, http.StatusConflict, "withdrawal_not_available", "This account has no purchase that can be withdrawn.")
		return
	case err != nil:
		requestLog(ctx).Warn("Sesame billing could not record a withdrawal", "error", billing.SafeError(err))
		writeBillingUnavailable(response)
		return
	}
	if withdrawal.Recorded {
		budget, cancel := context.WithTimeout(ctx, billingWithdrawalStripeBudget)
		if err := a.config.Billing.FinishQueued(ctx, budgetedProvider{inner: a.config.Stripe, budget: budget}, withdrawal.SubscriptionID); err != nil {
			requestLog(ctx).Warn("Sesame billing left a withdrawal for the pending cancel queue", "error", billing.SafeError(err))
		}
		cancel()
	}
	state, err := a.config.Billing.PlanState(ctx, user.ID)
	if err != nil {
		writeBillingUnavailable(response)
		return
	}
	writeJSON(response, http.StatusAccepted, a.billingStateBody(state))
}

var errBillingAccountGone = errors.New("the account no longer exists")

func (a *api) recordWithdrawal(ctx context.Context, user accounts.User) (billing.Withdrawal, error) {
	lock, err := a.config.Billing.LockAccount(ctx, user.ID, billingWithdrawalLockWait)
	if err != nil {
		return billing.Withdrawal{}, err
	}
	defer lock.Release()
	if exists, err := lock.AccountExists(ctx); err != nil {
		return billing.Withdrawal{}, err
	} else if !exists {
		return billing.Withdrawal{}, errBillingAccountGone
	}
	sender, transactional := a.config.EmailSender.(TransactionalEmailSender)
	withdrawal, err := lock.Withdraw(ctx, a.config.Stripe.Name(), func(ctx context.Context, tx *sql.Tx, withdrawal billing.Withdrawal) error {
		if err := accounts.RecordAccountEventOn(ctx, tx, accounts.AccountEvent{AccountID: user.ID, Type: "billing_withdrawn", Label: "Sesame Sync"}); err != nil {
			return err
		}
		if a.config.Admin != nil {
			if err := a.config.Admin.EndRefundLicencesTx(ctx, tx, user.ID); err != nil {
				return err
			}
		}
		if transactional {
			return sender.SendAccountEmailTx(ctx, tx, noticeFor(user.ID, withdrawalEmail(user.Email, withdrawal)))
		}
		return nil
	})
	if err == nil && withdrawal.Recorded && !transactional && a.config.EmailSender != nil {
		if err := a.config.EmailSender.SendAccountEmail(ctx, noticeFor(user.ID, withdrawalEmail(user.Email, withdrawal))); err != nil {
			requestLog(ctx).Warn("Sesame billing could not send the withdrawal confirmation", "count", 1)
		}
	}
	return withdrawal, err
}

func withdrawalEmail(to string, withdrawal billing.Withdrawal) AccountEmail {
	return AccountEmail{
		Kind:    "billing-withdrawal",
		To:      to,
		Subject: "You withdrew from your Sesame Sync purchase",
		Body: "We received your withdrawal on " + billing.WithdrawalDate(withdrawal.WithdrawnAt) +
			" from the Sesame Sync plan you bought on " + billing.WithdrawalDate(withdrawal.StartedAt) +
			". Your Sesame Sync plan ends, and everything you paid for it goes back to the card you paid with. Your bank can take up to 10 days to show the refund. The vault on your devices is not affected.",
		ExpiresAt: withdrawal.WithdrawnAt.Add(billingWithdrawalEmailKeep),
	}
}

func writeWebhookRejected(response http.ResponseWriter) {
	writeError(response, http.StatusBadRequest, "webhook_rejected", "The webhook was not accepted.")
}

func (a *api) stripeWebhook(response http.ResponseWriter, request *http.Request) {
	if !a.allowRequest(response, request, "billing-webhook", 600, time.Minute) {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(response, request.Body, maxWebhookBodyBytes))
	if err != nil {
		writeWebhookRejected(response)
		return
	}
	if err := stripe.VerifySignature(request.Header.Get("Stripe-Signature"), body, a.config.Stripe.WebhookSecret(), time.Now()); err != nil {
		writeWebhookRejected(response)
		return
	}
	event, err := stripe.ParseEvent(body)
	if err != nil {
		writeWebhookRejected(response)
		return
	}
	logger := requestLog(request.Context())
	if event.Livemode != a.config.Stripe.Live() {
		logger.Warn("Sesame billing refused a Stripe event from the other mode", "type", event.Type)
		writeWebhookRejected(response)
		return
	}
	select {
	case a.webhooks <- struct{}{}:
		defer func() { <-a.webhooks }()
	default:
		busyrefusal.Mark(response)
		response.Header().Set("Retry-After", "5")
		writeError(response, http.StatusServiceUnavailable, "webhook_busy", "Too many webhooks are being handled. Send this one again shortly.")
		return
	}
	budget, cancel := context.WithTimeout(request.Context(), a.config.BillingWebhookBudget)
	defer cancel()
	if processed, err := a.config.Billing.EventProcessed(request.Context(), event.ID); err != nil {
		writeError(response, http.StatusInternalServerError, "webhook_unavailable", "The webhook could not be handled now.")
		return
	} else if processed {
		writeJSON(response, http.StatusOK, map[string]bool{"received": true})
		return
	}
	resolved, err := a.config.Stripe.ResolveEvent(budget, event)
	if err != nil {
		logger.Warn("Sesame billing could not read a Stripe event from Stripe", "type", event.Type, "error", billing.SafeError(err))
		writeError(response, http.StatusInternalServerError, "webhook_unavailable", "The webhook could not be handled now.")
		return
	}
	result, err := a.config.Billing.HandleEvent(request.Context(), budgetedProvider{inner: a.config.Stripe, budget: budget}, resolved)
	if err != nil {
		if errors.Is(err, billing.ErrUnknownStatus) {
			logger.Error("Sesame billing got a subscription status it does not know", "type", event.Type)
		} else {
			logger.Warn("Sesame billing could not apply a Stripe event", "type", event.Type, "error", billing.SafeError(err))
		}
		writeError(response, http.StatusInternalServerError, "webhook_unavailable", "The webhook could not be handled now.")
		return
	}
	if result.Outcome == billing.OutcomeRejected {
		logger.Warn("Sesame billing rejected a Stripe event", "type", event.Type, "reason", string(result.Rejection))
	}
	if result.Queued != "" {
		finishBudget, cancelFinish := context.WithTimeout(request.Context(), webhookStripeBudget)
		err := a.config.Billing.FinishQueued(request.Context(), budgetedProvider{inner: a.config.Stripe, budget: finishBudget}, result.Queued)
		cancelFinish()
		if open, openErr := a.config.Billing.QueuedOpen(request.Context(), result.Queued); err != nil || openErr != nil || open {
			logger.Warn("Sesame billing left a refused purchase for the pending cancel queue", "error", billing.SafeError(err))
		}
	}
	writeJSON(response, http.StatusOK, map[string]bool{"received": true})
}
