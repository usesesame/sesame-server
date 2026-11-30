package billing

import (
	"context"
	"testing"
	"time"
)

func TestASecondRefundNeverDropsAnUnfinishedEarlierOne(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("refund-two-invoices")
	env.startedSubscription(account, "sub_two_invoices", StatusActive, time.Now().UTC().Add(-60*24*time.Hour))
	earlier := time.Now().UTC().Add(-30 * 24 * time.Hour).Truncate(time.Second)
	later := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	refund := func(invoice string, paid time.Time) {
		lock, err := env.store.LockAccount(context.Background(), account, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Release()
		if _, err := lock.RefundLatest(context.Background(), "fake", RefundEndSync, "sub_two_invoices", Invoice{ID: invoice, Status: "paid", AmountPaid: 1000, Currency: "eur", PaidAt: paid}, nil); err != nil {
			t.Fatal(err)
		}
	}
	refund("in_earlier", earlier)
	refund("in_later", later)
	if row := env.pending("sub_two_invoices"); !row.refundSince.Valid || !row.refundSince.Time.Equal(earlier) {
		t.Fatalf("the unfinished earlier refund now starts at %v, want %v", row.refundSince.Time, earlier)
	}
	if err := env.store.FinishQueued(context.Background(), env.provider, "sub_two_invoices"); err != nil {
		t.Fatal(err)
	}
	refund("in_third", later.Add(time.Minute))
	if row := env.pending("sub_two_invoices"); !row.refundSince.Time.Equal(later.Add(time.Minute)) || row.completed {
		t.Fatalf("a refund after a finished one = %+v", row)
	}
}
