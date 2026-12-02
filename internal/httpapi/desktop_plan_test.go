package httpapi

import (
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/billing"
)

func TestTheDesktopPlanSummaryFollowsSyncAccessBeforeThePlanRecord(t *testing.T) {
	periodEnd := time.Date(2027, 12, 3, 10, 0, 0, 0, time.UTC)
	graceEnd := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	allowed := accounts.SyncAccess{Allowed: true}
	cases := []struct {
		name     string
		access   accounts.SyncAccess
		granted  bool
		ends     *time.Time
		plan     billing.PlanState
		interval string
		want     desktopSyncPlan
	}{
		{"a granted licence that ends", allowed, true, &periodEnd, billing.PlanState{State: billing.PlanNone}, "", desktopSyncPlan{State: "included", EndsAt: &periodEnd}},
		{"a granted licence with no subscription", allowed, true, nil, billing.PlanState{State: billing.PlanNone}, "", desktopSyncPlan{State: "included"}},
		{"a granted licence beside an ended subscription", allowed, true, nil, billing.PlanState{State: billing.PlanEnded}, "", desktopSyncPlan{State: "included"}},
		{"a yearly plan that renews", allowed, false, nil, billing.PlanState{State: billing.PlanActive, CurrentPeriodEnd: &periodEnd}, "yearly", desktopSyncPlan{State: "active", Interval: "yearly", RenewsAt: &periodEnd}},
		{"a plan that ends at the period end", allowed, false, nil, billing.PlanState{State: billing.PlanActive, CurrentPeriodEnd: &periodEnd, CancelAtPeriodEnd: true}, "monthly", desktopSyncPlan{State: "active", Interval: "monthly", EndsAt: &periodEnd}},
		{"a failed payment inside the grace period", allowed, false, nil, billing.PlanState{State: billing.PlanPaymentDue, GraceEndsAt: &graceEnd}, "monthly", desktopSyncPlan{State: "payment_due", Interval: "monthly", GraceEndsAt: &graceEnd}},
		{"a billing licence whose plan record is missing", allowed, false, nil, billing.PlanState{State: billing.PlanNone}, "", desktopSyncPlan{State: "active"}},
		{"a billing licence whose plan record says ended", allowed, false, nil, billing.PlanState{State: billing.PlanEnded}, "monthly", desktopSyncPlan{State: "active", Interval: "monthly"}},
		{"a granted licence beside a failed payment", allowed, true, nil, billing.PlanState{State: billing.PlanPaymentDue, GraceEndsAt: &graceEnd}, "monthly", desktopSyncPlan{State: "included"}},
		{"a granted licence beside a plan that ends at the period end", allowed, true, nil, billing.PlanState{State: billing.PlanActive, CurrentPeriodEnd: &periodEnd, CancelAtPeriodEnd: true}, "monthly", desktopSyncPlan{State: "included"}},
		{"a granted licence that ends before a cancelled plan's paid period", allowed, true, &graceEnd, billing.PlanState{State: billing.PlanActive, CurrentPeriodEnd: &periodEnd, CancelAtPeriodEnd: true}, "monthly", desktopSyncPlan{State: "active", Interval: "monthly", EndsAt: &periodEnd}},
		{"a granted licence that ends after a cancelled plan's paid period", allowed, true, &periodEnd, billing.PlanState{State: billing.PlanActive, CurrentPeriodEnd: &graceEnd, CancelAtPeriodEnd: true}, "monthly", desktopSyncPlan{State: "included", EndsAt: &periodEnd}},
		{"a granted licence beside a paid plan", allowed, true, nil, billing.PlanState{State: billing.PlanActive, CurrentPeriodEnd: &periodEnd}, "yearly", desktopSyncPlan{State: "active", Interval: "yearly", RenewsAt: &periodEnd}},
		{"a failed payment after the grace period", accounts.SyncAccess{Denial: accounts.SyncDeniedPaymentDue}, false, nil, billing.PlanState{State: billing.PlanPaymentDue, GraceEndsAt: &graceEnd}, "monthly", desktopSyncPlan{State: "payment_due", Interval: "monthly", GraceEndsAt: &graceEnd}},
		{"a plan Stripe cancelled after the failed payment", accounts.SyncAccess{Denial: accounts.SyncDeniedPaymentDue}, false, nil, billing.PlanState{State: billing.PlanEnded}, "monthly", desktopSyncPlan{State: "ended"}},
		{"an unverified email with an active plan", accounts.SyncAccess{Denial: accounts.SyncDeniedEmailUnverified}, false, nil, billing.PlanState{State: billing.PlanActive, CurrentPeriodEnd: &periodEnd}, "monthly", desktopSyncPlan{State: "email_unverified"}},
		{"a cancelled plan", accounts.SyncAccess{Denial: accounts.SyncDeniedNoPlan}, false, nil, billing.PlanState{State: billing.PlanEnded}, "monthly", desktopSyncPlan{State: "ended"}},
		{"a paused plan", accounts.SyncAccess{Denial: accounts.SyncDeniedNoPlan}, false, nil, billing.PlanState{State: billing.PlanPaused}, "", desktopSyncPlan{State: "ended"}},
		{"a checkout that was never paid", accounts.SyncAccess{Denial: accounts.SyncDeniedNoPlan}, false, nil, billing.PlanState{State: billing.PlanIncomplete}, "", desktopSyncPlan{State: "none"}},
		{"no plan at all", accounts.SyncAccess{Denial: accounts.SyncDeniedNoPlan}, false, nil, billing.PlanState{State: billing.PlanNone}, "", desktopSyncPlan{State: "none"}},
		{"a refused account whose plan record still says active", accounts.SyncAccess{Denial: accounts.SyncDeniedNoPlan}, false, nil, billing.PlanState{State: billing.PlanActive, CurrentPeriodEnd: &periodEnd}, "monthly", desktopSyncPlan{State: "none"}},
	}
	for _, item := range cases {
		got := summarizeSyncPlan(item.access, item.granted, item.ends, item.plan, item.interval)
		if !samePlan(got, item.want) {
			t.Errorf("%s = %+v, want %+v", item.name, got, item.want)
		}
	}
}

func samePlan(a, b desktopSyncPlan) bool {
	sameTime := func(x, y *time.Time) bool { return (x == nil) == (y == nil) && (x == nil || x.Equal(*y)) }
	return a.State == b.State && a.Interval == b.Interval && sameTime(a.RenewsAt, b.RenewsAt) && sameTime(a.EndsAt, b.EndsAt) && sameTime(a.GraceEndsAt, b.GraceEndsAt)
}
