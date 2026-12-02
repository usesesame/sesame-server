package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"time"

	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/billing"
	"usesesame.app/backend/internal/billing/stripe"
)

const (
	adminInvoiceSubscriptions = 3
	adminInvoicesShown        = 5
)

func (a *api) adminUserBilling(response http.ResponseWriter, request *http.Request) {
	accountID := request.PathValue("accountID")
	if accountID == "" || len(accountID) > 128 {
		a.notFound(response, request)
		return
	}
	actor, ok := a.requireAdminPermission(response, request, adminstore.PermissionUsersRead)
	if !ok {
		return
	}
	if !a.allowIdentity(response, request, "admin-billing-read", actor.ID, 60, time.Minute) {
		return
	}
	ctx := request.Context()
	if err := a.config.Admin.RecordBillingRead(ctx, actor, accountID, a.adminIPHash(request)); err != nil {
		adminReadError(response, err)
		return
	}
	facts, err := a.config.Billing.AdminBilling(ctx, accountID)
	if errors.Is(err, billing.ErrAccountNotFound) {
		writeError(response, http.StatusNotFound, "admin_record_not_found", "That record does not exist.")
		return
	}
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "admin_read_unavailable", "The billing facts could not be read.")
		return
	}
	invoices, problem := a.adminInvoices(ctx, facts)
	plan := a.billingStateBody(facts.Plan)
	if facts.Status != "" {
		plan["status"] = facts.Status
	}
	if facts.StartedAt != nil {
		plan["startedAt"] = facts.StartedAt
	}
	if facts.FirstFailureAt != nil {
		plan["firstFailureAt"] = facts.FirstFailureAt
	}
	subscriptions := make([]map[string]any, 0, len(facts.Subscriptions))
	for _, item := range facts.Subscriptions {
		entry := map[string]any{"status": item.Status, "refundPending": item.RefundPending}
		if interval := a.config.Stripe.IntervalForPrice(item.PriceID); interval != "" {
			entry["interval"] = interval
		}
		for key, value := range map[string]*time.Time{"currentPeriodEnd": item.PeriodEnd, "startedAt": item.StartedAt, "withdrawnAt": item.WithdrawnAt} {
			if value != nil {
				entry[key] = value
			}
		}
		subscriptions = append(subscriptions, entry)
	}
	refusals := make([]map[string]any, 0, len(facts.Refusals))
	for _, item := range facts.Refusals {
		refusals = append(refusals, map[string]any{"refusedAt": item.RefusedAt, "refundPending": item.RefundPending})
	}
	refunds := make([]map[string]any, 0, len(facts.Refunds))
	for _, refund := range facts.Refunds {
		refunds = append(refunds, map[string]any{"action": refund.Action, "amountMinor": refund.AmountMinor, "currency": refund.Currency, "createdAt": refund.CreatedAt, "refundPending": refund.RefundPending})
	}
	body := map[string]any{"plan": plan, "subscriptions": subscriptions, "refusals": refusals, "refunds": refunds, "invoices": invoices, "invoicesUnavailable": problem != ""}
	if problem != "" {
		body["invoicesProblem"] = problem
	}
	writeJSON(response, http.StatusOK, map[string]any{"billing": body})
}

func (a *api) adminInvoices(ctx context.Context, facts billing.AdminBillingFacts) ([]map[string]any, string) {
	ids := []string{}
	seen := map[string]bool{}
	if facts.CurrentID != "" {
		seen[facts.CurrentID] = true
		ids = append(ids, facts.CurrentID)
	}
	for _, item := range facts.Subscriptions {
		if !seen[item.ID] && len(ids) < adminInvoiceSubscriptions {
			seen[item.ID] = true
			ids = append(ids, item.ID)
		}
	}
	for _, item := range facts.Refusals {
		if !seen[item.SubscriptionID] && len(ids) < adminInvoiceSubscriptions {
			seen[item.SubscriptionID] = true
			ids = append(ids, item.SubscriptionID)
		}
	}
	budget, cancel := context.WithTimeout(ctx, adminRefundStripeBudget)
	defer cancel()
	listed := []billing.InvoiceSummary{}
	for _, id := range ids {
		invoices, err := a.config.Stripe.RecentInvoices(budget, id)
		if err != nil {
			problem := "unreachable"
			switch {
			case stripe.PermissionRefused(err) || stripe.APIStatus(err) == http.StatusUnauthorized:
				problem = "key_refused"
			case stripe.APIStatus(err) >= 400 && stripe.APIStatus(err) < 500 && stripe.APIStatus(err) != http.StatusTooManyRequests:
				problem = "refused"
			case errors.Is(err, stripe.ErrModeMismatch):
				problem = "other_mode"
				requestLog(ctx).Error("Sesame billing found an invoice of the other Stripe mode for an account", "count", 1)
			case errors.Is(err, stripe.ErrInvalidInvoice):
				problem = "invalid"
			}
			if problem != "other_mode" {
				requestLog(ctx).Warn("Sesame billing could not list invoices for the admin console", "error", billing.SafeError(err))
			}
			return []map[string]any{}, problem
		}
		listed = append(listed, invoices...)
	}
	sort.SliceStable(listed, func(i, j int) bool { return listed[i].Created.After(listed[j].Created) })
	if len(listed) > adminInvoicesShown {
		listed = listed[:adminInvoicesShown]
	}
	out := make([]map[string]any, 0, len(listed))
	for _, invoice := range listed {
		item := map[string]any{"id": invoice.ID, "number": invoice.Number, "status": invoice.Status, "amountDueMinor": invoice.AmountDue, "amountPaidMinor": invoice.AmountPaid, "currency": invoice.Currency, "createdAt": invoice.Created}
		if !invoice.PaidAt.IsZero() {
			item["paidAt"] = invoice.PaidAt
		}
		out = append(out, item)
	}
	return out, ""
}
