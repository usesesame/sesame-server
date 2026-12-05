package billing

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"testing"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/testdb"
)

func TestMultiProductBillingViaHandleEventAndTrialPriceRetirement(t *testing.T) {
	accountStore := testdb.Open(t, accounts.Open)
	ctx := context.Background()
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("rand: %v", err)
	}
	email := "multiproduct-" + hex.EncodeToString(raw) + "@example.test"
	pwHash, err := accounts.HashPassword("fictional-multiproduct-pw-123")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	_, sessHash, err := accounts.NewSessionToken()
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	user, err := accountStore.Register(ctx, email, pwHash, sessHash, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := accountStore.DB().ExecContext(ctx, `UPDATE sesame_accounts SET email_verified_at = NOW() WHERE id = $1`, user.ID); err != nil {
		t.Fatalf("verify: %v", err)
	}

	now := time.Now().UTC()
	billingStore := NewStore(accountStore.DB(), "price_sync_yearly").WithProductPrices("mail", "price_mail_trial")
	billingStore.now = func() time.Time { return now }

	provider := newFakeProvider()
	provider.countries = map[string]string{}
	provider.sessionStatus = map[string]string{}
	customerID := "cus_multi_" + hex.EncodeToString(raw)
	syncSubID := "sub_sync_" + hex.EncodeToString(raw)
	mailSubID := "sub_mail_" + hex.EncodeToString(raw)
	dupMailSubID := "sub_mail_dup_" + hex.EncodeToString(raw)
	syncSession := "cs_sync_" + hex.EncodeToString(raw)
	mailSession := "cs_mail_" + hex.EncodeToString(raw)
	dupMailSession := "cs_mail_dup_" + hex.EncodeToString(raw)

	for _, pair := range [][2]string{{syncSubID, syncSession}, {mailSubID, mailSession}, {dupMailSubID, dupMailSession}} {
		if err := billingStore.RecordCheckout(ctx, provider.Name(), user.ID, pair[1]); err != nil {
			t.Fatalf("record checkout %s: %v", pair[1], err)
		}
		provider.createdBy(pair[0], pair[1])
		provider.countries[pair[1]] = "LT"
		provider.sessionStatus[pair[1]] = SessionComplete
	}

	provider.set(SubscriptionView{
		SubscriptionID:   syncSubID,
		CustomerID:       customerID,
		AccountID:        user.ID,
		Status:           StatusActive,
		PriceID:          "price_sync_yearly",
		CurrentPeriodEnd: now.Add(30 * 24 * time.Hour),
	})
	res1, err := billingStore.HandleEvent(ctx, provider, Event{
		ID:                 "evt_sync_" + hex.EncodeToString(raw),
		Type:               "checkout.session.completed",
		SubscriptionID:     syncSubID,
		CheckoutSessionID:  syncSession,
		ReferenceAccountID: user.ID,
	})
	if err != nil || res1.Outcome != OutcomeApplied {
		t.Fatalf("sync HandleEvent = (%+v, %v), want applied", res1, err)
	}

	provider.set(SubscriptionView{
		SubscriptionID:   mailSubID,
		CustomerID:       customerID,
		AccountID:        user.ID,
		Status:           StatusTrialing,
		PriceID:          "price_mail_trial",
		CurrentPeriodEnd: now.Add(14 * 24 * time.Hour),
	})
	res2, err := billingStore.HandleEvent(ctx, provider, Event{
		ID:                 "evt_mail_" + hex.EncodeToString(raw),
		Type:               "checkout.session.completed",
		SubscriptionID:     mailSubID,
		CheckoutSessionID:  mailSession,
		ReferenceAccountID: user.ID,
	})
	if err != nil || res2.Outcome != OutcomeApplied {
		t.Fatalf("mail HandleEvent = (%+v, %v), want applied", res2, err)
	}
	if len(provider.cancels) != 0 || len(provider.refunds) != 0 {
		t.Fatalf("buying second distinct product triggered cancel/refund: cancels=%v refunds=%v", provider.cancels, provider.refunds)
	}

	active, err := accountStore.ActiveProducts(ctx, user.ID)
	if err != nil {
		t.Fatalf("active products: %v", err)
	}
	if !slices.Equal(active, []string{"mail", "sync"}) {
		t.Fatalf("active products = %v, want [mail sync]", active)
	}
	hasMail, err := billingStore.HasOpenSubscriptionForProduct(ctx, user.ID, "mail")
	if err != nil || !hasMail {
		t.Fatalf("HasOpenSubscriptionForProduct(mail) = (%v, %v), want true", hasMail, err)
	}

	provider.set(SubscriptionView{
		SubscriptionID:   dupMailSubID,
		CustomerID:       customerID,
		AccountID:        user.ID,
		Status:           StatusActive,
		PriceID:          "price_mail_trial",
		CurrentPeriodEnd: now.Add(30 * 24 * time.Hour),
	})
	resDup, err := billingStore.HandleEvent(ctx, provider, Event{
		ID:                 "evt_mail_dup_" + hex.EncodeToString(raw),
		Type:               "checkout.session.completed",
		SubscriptionID:     dupMailSubID,
		CheckoutSessionID:  dupMailSession,
		ReferenceAccountID: user.ID,
	})
	if err != nil || resDup.Outcome != OutcomeApplied {
		t.Fatalf("duplicate mail HandleEvent = (%+v, %v)", resDup, err)
	}
	if !slices.Contains(provider.cancels, dupMailSubID) {
		t.Fatalf("second subscription for same product mail was not canceled: cancels=%v", provider.cancels)
	}

	retiredStore := NewStore(accountStore.DB(), "price_sync_yearly").WithRetiredPrices("price_mail_trial")
	retiredStore.now = func() time.Time { return now }
	if err := retiredStore.Apply(ctx, provider.Name(), user.ID, SubscriptionView{
		SubscriptionID:   mailSubID,
		CustomerID:       customerID,
		AccountID:        user.ID,
		Status:           StatusCanceled,
		PriceID:          "price_mail_trial",
		CurrentPeriodEnd: now.Add(-time.Hour),
	}, "mail_canceled_after_retire"); err != nil {
		t.Fatalf("cancel mail after price retirement: %v", err)
	}

	syncAccess, err := accountStore.SyncAccess(ctx, user.ID)
	if err != nil || !syncAccess.Allowed {
		t.Fatalf("sync access = %+v, err=%v, want allowed", syncAccess, err)
	}
	mailAccess, err := accountStore.ProductAccess(ctx, user.ID, accounts.MailProduct)
	if err != nil || mailAccess.Allowed || mailAccess.Denial != accounts.SyncDeniedNoPlan {
		t.Fatalf("mail access = %+v, err=%v, want denied no_plan", mailAccess, err)
	}
	activeAfter, err := accountStore.ActiveProducts(ctx, user.ID)
	if err != nil {
		t.Fatalf("active products after cancel: %v", err)
	}
	if !slices.Equal(activeAfter, []string{"sync"}) {
		t.Fatalf("active products after mail cancel = %v, want [sync]", activeAfter)
	}
}
