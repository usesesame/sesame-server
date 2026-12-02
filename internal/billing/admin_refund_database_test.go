package billing

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestARefundTheQueueAlreadyCoversIsNotRecordedTwice(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("refund-two-invoices")
	env.startedSubscription(account, "sub_two_invoices", StatusActive, time.Now().UTC().Add(-60*24*time.Hour))
	earlier := time.Now().UTC().Add(-30 * 24 * time.Hour).Truncate(time.Second)
	later := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	refund := func(invoice string, paid time.Time) AdminRefund {
		lock, err := env.store.LockAccount(context.Background(), account, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Release()
		recorded, err := lock.RefundLatest(context.Background(), "fake", RefundEndSync, "sub_two_invoices", invoice, Invoice{ID: invoice, Status: "paid", AmountPaid: 1000, Currency: "eur", PaidAt: paid, PeriodEnd: time.Now().UTC().Add(time.Hour), RefundablePayments: 1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return recorded
	}
	if first := refund("in_earlier", earlier); !first.Recorded {
		t.Fatalf("the first refund was not recorded")
	}
	if second := refund("in_later", later); second.Recorded {
		t.Fatalf("a renewal the unfinished refund covers was recorded again")
	}
	if row := env.pending("sub_two_invoices"); !row.refundSince.Valid || !row.refundSince.Time.Equal(earlier) {
		t.Fatalf("the unfinished refund now starts at %v, want %v", row.refundSince.Time, earlier)
	}
	if err := env.store.FinishQueued(context.Background(), env.provider, "sub_two_invoices"); err != nil {
		t.Fatal(err)
	}
	if third := refund("in_third", later.Add(time.Minute)); third.Recorded {
		t.Fatalf("a payment the finished refund covered was recorded again")
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_admin_refunds WHERE provider_subscription_id = 'sub_two_invoices'`) != 1 {
		t.Fatalf("more than one refund was recorded")
	}
}

func TestTheUpsertNeverMovesTheStartOfAnUnfinishedRefundLater(t *testing.T) {
	env := newCoreEnv(t)
	earlier := time.Now().UTC().Add(-30 * 24 * time.Hour).Truncate(time.Second)
	if _, err := env.db.Exec(ownedCancelInsert, "sub_upsert_order", "fake", earlier, false); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET attempts = 3, created_at = NOW() - INTERVAL '2 days' WHERE provider_subscription_id = 'sub_upsert_order'`); err != nil {
		t.Fatal(err)
	}
	before := env.pending("sub_upsert_order")
	if _, err := env.db.Exec(ownedCancelInsert, "sub_upsert_order", "fake", earlier.Add(24*time.Hour), false); err != nil {
		t.Fatal(err)
	}
	after := env.pending("sub_upsert_order")
	if !after.refundSince.Time.Equal(earlier) || after.attempts != 3 || !after.createdAt.Equal(before.createdAt) {
		t.Fatalf("an upsert into an unfinished row changed it from %+v to %+v", before, after)
	}
}

func TestTheAdminFactsOfADeletedAccountAreNotFound(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("facts-deleted")
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, account); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.AdminBilling(context.Background(), account); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("a deleted account = %v", err)
	}
}
