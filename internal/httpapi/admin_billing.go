package httpapi

import (
	"context"
	"net/http"

	adminstore "usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/billing"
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
	ctx := request.Context()
	if err := a.config.Admin.RecordBillingRead(ctx, actor, accountID, a.adminIPHash(request)); err != nil {
		adminReadError(response, err)
		return
	}
	facts, err := a.config.Billing.AdminBilling(ctx, a.config.Stripe.Name(), accountID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "admin_read_unavailable", "The billing facts could not be read.")
		return
	}
	invoices := []map[string]any{}
	unavailable := false
	if facts.CustomerID != "" {
		budget, cancel := context.WithTimeout(ctx, adminRefundStripeBudget)
		listed, err := a.config.Stripe.RecentInvoices(budget, facts.CustomerID)
		cancel()
		if err != nil {
			requestLog(ctx).Warn("Sesame billing could not list invoices for the admin console", "error", billing.SafeError(err))
			unavailable = true
		}
		for _, invoice := range listed {
			item := map[string]any{"id": invoice.ID, "number": invoice.Number, "status": invoice.Status, "amountDueMinor": invoice.AmountDue, "amountPaidMinor": invoice.AmountPaid, "currency": invoice.Currency, "createdAt": invoice.Created}
			if !invoice.PaidAt.IsZero() {
				item["paidAt"] = invoice.PaidAt
			}
			invoices = append(invoices, item)
		}
	}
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
	refunds := make([]map[string]any, 0, len(facts.Refunds))
	for _, refund := range facts.Refunds {
		refunds = append(refunds, map[string]any{"action": refund.Action, "amountMinor": refund.AmountMinor, "currency": refund.Currency, "createdAt": refund.CreatedAt})
	}
	writeJSON(response, http.StatusOK, map[string]any{"billing": map[string]any{"plan": plan, "refunds": refunds, "invoices": invoices, "invoicesUnavailable": unavailable}})
}
