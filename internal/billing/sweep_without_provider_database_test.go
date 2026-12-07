package billing

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func captureBillingLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buffer bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buffer
}

const keptLicencesMessage = "Sesame billing has no payment provider, so it keeps the licences"

func (e *coreEnv) liveSubscription(store *Store, account, subscription string, periodEnd time.Time) {
	e.t.Helper()
	if err := store.Apply(context.Background(), "fake", account, view(subscription, account, StatusActive, periodEnd), "test"); err != nil {
		e.t.Fatalf("apply %s: %v", subscription, err)
	}
}

func TestASweepWithoutAProviderKeepsLiveLicencesAndStillEndsLapsedOnes(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	live := NewStore(env.db, "price_fictional_monthly").WithLiveMode(true)
	kept := env.account("billing-sweep-live-kept")
	lapsed := env.account("billing-sweep-live-lapsed")
	env.liveSubscription(live, kept, "sub_sweep_live_kept", time.Now().UTC().Add(30*24*time.Hour))
	env.liveSubscription(live, lapsed, "sub_sweep_live_lapsed", time.Now().UTC().Add(30*24*time.Hour))
	if _, err := env.db.Exec(`UPDATE sesame_licences SET expires_at = NOW() - INTERVAL '1 hour' WHERE account_id = $1 AND status = 'active'`, lapsed); err != nil {
		t.Fatal(err)
	}
	logs := captureBillingLog(t)

	unconfigured := NewStore(env.db)
	unconfigured.MaintainOnce(ctx, nil)

	if !env.syncAllowed(kept).Allowed {
		t.Fatal("a sweep with no provider ended a paid live licence")
	}
	if status, _, _ := env.liveLicence(kept); status != "active" {
		t.Fatalf("the kept licence is %q", status)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_licences WHERE account_id = $1 AND status = 'expired'`, lapsed) != 1 || env.syncAllowed(lapsed).Allowed {
		t.Fatal("a sweep with no provider left a licence past its period end running")
	}
	if !strings.Contains(logs.String(), "level=ERROR") || !strings.Contains(logs.String(), keptLicencesMessage) {
		t.Fatalf("the refused mode switch was not logged as an error:\n%s", logs.String())
	}
}

func TestASweepWithATestProviderStillEndsLiveLicences(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	live := NewStore(env.db, "price_fictional_monthly").WithLiveMode(true)
	account := env.account("billing-sweep-switch-to-test")
	periodEnd := time.Now().UTC().Add(30 * 24 * time.Hour)
	env.liveSubscription(live, account, "sub_sweep_switch_to_test", periodEnd)
	env.provider.set(view("sub_sweep_switch_to_test", account, StatusActive, periodEnd))
	logs := captureBillingLog(t)

	env.store.MaintainOnce(ctx, env.provider)

	if env.syncAllowed(account).Allowed {
		t.Fatal("switching to a test key kept a live licence")
	}
	if strings.Contains(logs.String(), keptLicencesMessage) {
		t.Fatal("a sweep with a provider reported that it kept licences")
	}
}

func TestASweepWithoutAProviderAndNoLiveSubscriptionsChangesNothingElse(t *testing.T) {
	env := newCoreEnv(t)
	ctx := context.Background()
	account := env.account("billing-sweep-test-only")
	env.liveSubscription(env.store, account, "sub_sweep_test_only", time.Now().UTC().Add(30*24*time.Hour))
	logs := captureBillingLog(t)

	NewStore(env.db).MaintainOnce(ctx, nil)

	if !env.syncAllowed(account).Allowed {
		t.Fatal("a sweep with no provider ended a test mode licence")
	}
	if strings.Contains(logs.String(), keptLicencesMessage) {
		t.Fatalf("a database with no subscription of another mode reported kept licences:\n%s", logs.String())
	}
}
