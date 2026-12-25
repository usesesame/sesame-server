package httpapi

import (
	"context"
	"net/http"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/billing"
)

type desktopAccountStore interface {
	FindByID(context.Context, string) (accounts.User, string, error)
	SyncAccess(context.Context, string) (accounts.SyncAccess, error)
	GrantedSyncLicence(context.Context, string) (bool, *time.Time, error)
}

type desktopSyncPlan struct {
	State       string     `json:"state"`
	Interval    string     `json:"interval,omitempty"`
	RenewsAt    *time.Time `json:"renewsAt,omitempty"`
	EndsAt      *time.Time `json:"endsAt,omitempty"`
	GraceEndsAt *time.Time `json:"graceEndsAt,omitempty"`
}

func (a *api) desktopAccount(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowRequest(response, request, "desktop-account", 60, time.Minute) {
		return
	}
	connection, ok := a.desktopConnectionForRequest(response, request)
	if !ok {
		return
	}
	store, ok := a.config.Accounts.(desktopAccountStore)
	if !ok {
		writeDesktopAccountUnavailable(response)
		return
	}
	ctx := request.Context()
	user, _, err := store.FindByID(ctx, connection.AccountID)
	if err != nil {
		writeDesktopAccountUnavailable(response)
		return
	}
	access, err := store.SyncAccess(ctx, connection.AccountID)
	if err != nil {
		writeDesktopAccountUnavailable(response)
		return
	}
	granted := false
	var grantEnds *time.Time
	if access.Allowed {
		granted, grantEnds, err = store.GrantedSyncLicence(ctx, connection.AccountID)
		if err != nil {
			writeDesktopAccountUnavailable(response)
			return
		}
	}
	plan := billing.PlanState{State: billing.PlanNone}
	if a.config.Billing != nil {
		plan, err = a.config.Billing.PlanState(ctx, connection.AccountID)
		if err != nil {
			writeDesktopAccountUnavailable(response)
			return
		}
	}
	interval := ""
	if a.config.Stripe != nil {
		interval = a.config.Stripe.IntervalForPrice(plan.PriceID)
	}
	answer := map[string]any{
		"billing": a.billingAvailable(),
		"email":   user.Email,
		"sync":    summarizeSyncPlan(access, granted, grantEnds, plan, interval),
	}
	if user.Username != "" {
		answer["username"] = user.Username
		if !user.EmailVerified {
			answer["email"] = ""
		}
	}
	writeJSON(response, http.StatusOK, answer)
}

func summarizeSyncPlan(access accounts.SyncAccess, granted bool, grantEnds *time.Time, plan billing.PlanState, interval string) desktopSyncPlan {
	if !access.Allowed {
		switch access.Denial {
		case accounts.SyncDeniedEmailUnverified:
			return desktopSyncPlan{State: "email_unverified"}
		}
		if plan.State == billing.PlanEnded || plan.State == billing.PlanPaused {
			return desktopSyncPlan{State: "ended"}
		}
		if access.Denial == accounts.SyncDeniedPaymentDue {
			return desktopSyncPlan{State: "payment_due", Interval: interval, GraceEndsAt: plan.GraceEndsAt}
		}
		return desktopSyncPlan{State: "none"}
	}
	switch plan.State {
	case billing.PlanActive:
		if granted && plan.CancelAtPeriodEnd && grantOutlastsPaidPeriod(grantEnds, plan.CurrentPeriodEnd) {
			return desktopSyncPlan{State: "included", EndsAt: grantEnds}
		}
		summary := desktopSyncPlan{State: "active", Interval: interval}
		if plan.CancelAtPeriodEnd {
			summary.EndsAt = plan.CurrentPeriodEnd
		} else {
			summary.RenewsAt = plan.CurrentPeriodEnd
		}
		return summary
	case billing.PlanPaymentDue:
		if !granted {
			return desktopSyncPlan{State: "payment_due", Interval: interval, GraceEndsAt: plan.GraceEndsAt}
		}
	}
	if granted {
		return desktopSyncPlan{State: "included", EndsAt: grantEnds}
	}
	return desktopSyncPlan{State: "active", Interval: interval}
}

func grantOutlastsPaidPeriod(grantEnds, periodEnd *time.Time) bool {
	return grantEnds == nil || periodEnd == nil || !grantEnds.Before(*periodEnd)
}

func writeDesktopAccountUnavailable(response http.ResponseWriter) {
	writeTemporarilyUnavailable(response, "desktop_account_unavailable", "The account details could not be read. Try again shortly.")
}
