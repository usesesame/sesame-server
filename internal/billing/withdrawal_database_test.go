package billing

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func vilnius(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.ParseInLocation("2006-01-02 15:04", value, withdrawalZone)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestTheWithdrawalDeadlineIsTheEndOfTheFourteenthDayInLithuania(t *testing.T) {
	for _, tc := range []struct{ started, deadline string }{
		{"2026-12-01 15:00", "2026-12-16 00:00"},
		{"2026-12-01 00:00", "2026-12-16 00:00"},
		{"2026-12-01 23:59", "2026-12-16 00:00"},
		{"2026-12-25 10:00", "2027-01-09 00:00"},
		{"2027-03-20 12:00", "2027-04-04 00:00"},
		{"2027-10-20 12:00", "2027-11-04 00:00"},
		{"2026-03-15 23:29", "2026-03-30 00:29"},
	} {
		got := WithdrawalDeadline(vilnius(t, tc.started).UTC())
		if !got.Equal(vilnius(t, tc.deadline)) {
			t.Fatalf("a purchase at %s may be withdrawn until %s, want %s", tc.started, got.In(withdrawalZone), tc.deadline)
		}
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for minutes := 0; minutes < 366*24*60; minutes += 97 {
		started := start.Add(time.Duration(minutes) * time.Minute)
		if window := WithdrawalDeadline(started).Sub(started); window < WithdrawalDays*24*time.Hour || window > (WithdrawalDays+1)*24*time.Hour+time.Hour {
			t.Fatalf("a purchase at %s gets a window of %s", started, window)
		}
	}
}

func TestTheLithuanianZoneDataIsBuiltIntoTheBinary(t *testing.T) {
	source, err := os.ReadFile("withdrawal.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source), `_ "time/tzdata"`) {
		t.Fatalf("the withdrawal deadline depends on zone files the server image may not have")
	}
}

func (e *coreEnv) startedSubscription(account, subscription, status string, started time.Time) {
	e.t.Helper()
	view := SubscriptionView{SubscriptionID: subscription, AccountID: account, CustomerID: "cus_" + subscription, Status: status, PriceID: "price_fictional_yearly", CurrentPeriodEnd: time.Now().UTC().Add(300 * 24 * time.Hour).Truncate(time.Second), StartedAt: started}
	e.provider.set(view)
	if err := e.store.Apply(context.Background(), "fake", account, view, "test"); err != nil {
		e.t.Fatal(err)
	}
}

func (e *coreEnv) withdraw(account string) (Withdrawal, error) {
	e.t.Helper()
	lock, err := e.store.LockAccount(context.Background(), account, 5*time.Second)
	if err != nil {
		e.t.Fatal(err)
	}
	defer lock.Release()
	return lock.Withdraw(context.Background(), "fake", nil)
}

type pendingRow struct {
	completed, cancelDone bool
	refundSince           sql.NullTime
	createdAt             time.Time
	attempts              int
}

func (e *coreEnv) pending(subscription string) pendingRow {
	e.t.Helper()
	var row pendingRow
	if err := e.db.QueryRowContext(context.Background(), `
		SELECT completed, cancel_done, refund_since, created_at, attempts FROM sesame_billing_pending_cancels WHERE provider_subscription_id = $1
	`, subscription).Scan(&row.completed, &row.cancelDone, &row.refundSince, &row.createdAt, &row.attempts); err != nil {
		e.t.Fatal(err)
	}
	return row
}

func (p *fakeProvider) cancelCount(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, value := range p.cancels {
		if value == id {
			n++
		}
	}
	return n
}

func (p *fakeProvider) refundedSince(id string) []time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	var since []time.Time
	for _, call := range p.paidSince {
		if call.id == id {
			since = append(since, call.since)
		}
	}
	return since
}

func TestTheRouteAndTheStateAgreeOnTheLastSecondOfTheWindow(t *testing.T) {
	env := newCoreEnv(t)
	started := vilnius(t, "2026-12-01 15:00").UTC()
	deadline := WithdrawalDeadline(started)
	inside := env.account("withdraw-last-second")
	outside := env.account("withdraw-first-second-after")
	env.startedSubscription(inside, "sub_last_second", StatusActive, started)
	env.startedSubscription(outside, "sub_first_after", StatusActive, started)

	env.store.now = func() time.Time { return deadline.Add(-time.Second) }
	state, err := env.store.PlanState(context.Background(), inside)
	if err != nil || state.WithdrawUntil == nil || !state.WithdrawUntil.Equal(deadline) {
		t.Fatalf("one second before the deadline the state offers %v %v", state.WithdrawUntil, err)
	}
	if withdrawal, err := env.withdraw(inside); err != nil || !withdrawal.Recorded {
		t.Fatalf("a withdrawal one second before the deadline = %+v %v", withdrawal, err)
	}

	env.store.now = func() time.Time { return deadline }
	if state, err := env.store.PlanState(context.Background(), outside); err != nil || state.WithdrawUntil != nil {
		t.Fatalf("at the deadline the state still offers %v %v", state.WithdrawUntil, err)
	}
	if _, err := env.withdraw(outside); !errors.Is(err, ErrWithdrawalPeriodOver) {
		t.Fatalf("a withdrawal at the deadline = %v", err)
	}
	if env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_first_after'`) != 0 {
		t.Fatalf("a refused withdrawal left a pending cancel")
	}
}

func TestOnlyAKnownPaidPurchaseOfThisModeCanBeWithdrawn(t *testing.T) {
	env := newCoreEnv(t)
	now := time.Now().UTC()
	unknown := env.account("withdraw-unknown-start")
	env.startedSubscription(unknown, "sub_unknown_start", StatusActive, time.Time{})
	if state, _ := env.store.PlanState(context.Background(), unknown); state.WithdrawUntil != nil {
		t.Fatalf("a subscription with no start offers a withdrawal")
	}
	if _, err := env.withdraw(unknown); !errors.Is(err, ErrWithdrawalNotAvailable) {
		t.Fatalf("a subscription with no start = %v", err)
	}
	for _, status := range []string{StatusIncomplete, StatusIncompleteExpired} {
		account := env.account("withdraw-" + strings.ReplaceAll(status, "_", "-"))
		env.startedSubscription(account, "sub_"+status, status, now.Add(-time.Hour))
		if _, err := env.withdraw(account); !errors.Is(err, ErrWithdrawalNotAvailable) {
			t.Fatalf("an unpaid %s subscription = %v", status, err)
		}
	}
	other := env.account("withdraw-other-mode")
	env.startedSubscription(other, "sub_other_mode", StatusActive, now.Add(-time.Hour))
	live := NewStore(env.db, "price_fictional_yearly").WithLiveMode(true)
	if state, _ := live.PlanState(context.Background(), other); state.WithdrawUntil != nil {
		t.Fatalf("a live server offers a withdrawal of a test-mode subscription")
	}
	lock, err := live.LockAccount(context.Background(), other, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = lock.Withdraw(context.Background(), "fake", nil)
	lock.Release()
	if !errors.Is(err, ErrWithdrawalNotAvailable) {
		t.Fatalf("a live server withdrew a test-mode subscription: %v", err)
	}
	if lock, err = env.store.LockAccount(context.Background(), other, time.Second); err != nil {
		t.Fatal(err)
	}
	_, err = lock.Withdraw(context.Background(), "otherprovider", nil)
	lock.Release()
	if !errors.Is(err, ErrWithdrawalNotAvailable) {
		t.Fatalf("a subscription of another provider was withdrawn: %v", err)
	}
	if len(env.provider.cancels) != 0 || env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels`) != 0 {
		t.Fatalf("a refused withdrawal reached the provider or the queue")
	}
}

func TestASecondWithdrawalIsANoOpEvenAtTheSameMoment(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("withdraw-twice")
	env.startedSubscription(account, "sub_twice_withdraw", StatusActive, time.Now().UTC().Add(-time.Hour))
	var recorded atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lock, err := env.store.LockAccount(context.Background(), account, 10*time.Second)
			if err != nil {
				errs <- err
				return
			}
			defer lock.Release()
			withdrawal, err := lock.Withdraw(context.Background(), "fake", func(context.Context, *sql.Tx, Withdrawal) error {
				recorded.Add(1)
				return nil
			})
			if err == nil && withdrawal.SubscriptionID != "sub_twice_withdraw" {
				err = errors.New("a repeated withdrawal named another subscription")
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if recorded.Load() != 1 || env.count(`SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE refund_since IS NOT NULL`) != 1 {
		t.Fatalf("four withdrawals recorded %d times", recorded.Load())
	}
}

func TestAWithdrawalIsCancelledAndRefundedAfterAnOutageWhileStillBound(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("withdraw-outage")
	started := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	env.startedSubscription(account, "sub_outage", StatusActive, started)
	if _, err := env.withdraw(account); err != nil {
		t.Fatal(err)
	}
	env.provider.down = true
	if err := env.store.FinishWithdrawal(context.Background(), env.provider, "sub_outage"); err != nil {
		t.Fatal(err)
	}
	if row := env.pending("sub_outage"); row.completed || row.cancelDone || row.attempts != 1 {
		t.Fatalf("after an outage the row is %+v", row)
	}
	state, _ := env.store.PlanState(context.Background(), account)
	if state.WithdrawnAt == nil || !state.RefundPending || state.WithdrawUntil != nil {
		t.Fatalf("the state after a withdrawal waiting on the provider = %+v", state)
	}
	env.provider.down = false
	env.store.now = func() time.Time { return time.Now().UTC().Add(8 * 24 * time.Hour) }
	if _, err := env.store.RunPendingCancels(context.Background(), env.provider, 10); err != nil {
		t.Fatal(err)
	}
	if env.provider.cancelCount("sub_outage") != 1 {
		t.Fatalf("the cancel ran %d times", env.provider.cancelCount("sub_outage"))
	}
	since := env.provider.refundedSince("sub_outage")
	if len(since) != 1 || since[0].After(started) {
		t.Fatalf("refunds since %v, want one call from before %v", since, started)
	}
	if row := env.pending("sub_outage"); !row.completed {
		t.Fatalf("the withdrawal is still open: %+v", row)
	}
	if state, _ := env.store.PlanState(context.Background(), account); state.RefundPending {
		t.Fatalf("the state still says the refund is pending")
	}
}

func TestARefundFailureAfterTheCancelRetriesOnlyTheRefund(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("withdraw-refund-fails")
	env.startedSubscription(account, "sub_refund_fails", StatusActive, time.Now().UTC().Add(-time.Hour))
	if _, err := env.withdraw(account); err != nil {
		t.Fatal(err)
	}
	env.provider.failRefund = true
	if err := env.store.FinishWithdrawal(context.Background(), env.provider, "sub_refund_fails"); err != nil {
		t.Fatal(err)
	}
	if row := env.pending("sub_refund_fails"); row.completed || !row.cancelDone {
		t.Fatalf("after a failed refund the row is %+v", row)
	}
	env.provider.failRefund = false
	if err := env.store.FinishWithdrawal(context.Background(), env.provider, "sub_refund_fails"); err != nil {
		t.Fatal(err)
	}
	if env.provider.cancelCount("sub_refund_fails") != 1 || len(env.provider.refundedSince("sub_refund_fails")) != 1 || !env.pending("sub_refund_fails").completed {
		t.Fatalf("cancels %d, refunds %d", env.provider.cancelCount("sub_refund_fails"), len(env.provider.refundedSince("sub_refund_fails")))
	}
}

func TestAPurchaseCancelledAtOnceIsStillRefunded(t *testing.T) {
	env := newCoreEnv(t)
	stored := env.account("withdraw-already-cancelled")
	env.startedSubscription(stored, "sub_already_cancelled", StatusCanceled, time.Now().UTC().Add(-time.Hour))
	if _, err := env.withdraw(stored); err != nil {
		t.Fatalf("a purchase cancelled at once inside the window = %v", err)
	}
	if err := env.store.FinishWithdrawal(context.Background(), env.provider, "sub_already_cancelled"); err != nil {
		t.Fatal(err)
	}
	if env.provider.cancelCount("sub_already_cancelled") != 0 || len(env.provider.refundedSince("sub_already_cancelled")) != 1 {
		t.Fatalf("a stored cancelled subscription was cancelled again or not refunded")
	}

	stale := env.account("withdraw-stale-status")
	env.startedSubscription(stale, "sub_stale_status", StatusActive, time.Now().UTC().Add(-time.Hour))
	env.provider.mu.Lock()
	view := env.provider.subscriptions["sub_stale_status"]
	view.Status = StatusCanceled
	env.provider.subscriptions["sub_stale_status"] = view
	env.provider.mu.Unlock()
	env.provider.failCancel = true
	if _, err := env.withdraw(stale); err != nil {
		t.Fatal(err)
	}
	if err := env.store.FinishWithdrawal(context.Background(), env.provider, "sub_stale_status"); err != nil {
		t.Fatal(err)
	}
	if !env.pending("sub_stale_status").completed || len(env.provider.refundedSince("sub_stale_status")) != 1 {
		t.Fatalf("a cancel refused because the provider already cancelled blocked the refund")
	}
}

func TestTheQueueFinishesAWithdrawalTheRequestNeverReached(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("withdraw-cut-off")
	env.startedSubscription(account, "sub_cut_off", StatusActive, time.Now().UTC().Add(-time.Hour))
	if _, err := env.withdraw(account); err != nil {
		t.Fatal(err)
	}
	if done, err := env.store.RunPendingCancels(context.Background(), env.provider, 10); err != nil || done != 1 {
		t.Fatalf("the queue finished %d withdrawals: %v", done, err)
	}
	if env.provider.cancelCount("sub_cut_off") != 1 || len(env.provider.refundedSince("sub_cut_off")) != 1 {
		t.Fatalf("the queue did not cancel and refund the withdrawal")
	}
}

func TestTheQueueAndTheRequestNeverWorkTheSameWithdrawalTogether(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("withdraw-row-lock")
	env.startedSubscription(account, "sub_row_lock", StatusActive, time.Now().UTC().Add(-time.Hour))
	if _, err := env.withdraw(account); err != nil {
		t.Fatal(err)
	}
	tx, err := env.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SELECT 1 FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_row_lock' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := env.store.FinishWithdrawal(ctx, env.provider, "sub_row_lock"); err != nil {
		t.Fatalf("the request waited for a row the queue holds: %v", err)
	}
	if _, err := env.store.RunPendingCancels(ctx, env.provider, 10); err != nil {
		t.Fatal(err)
	}
	if env.provider.cancelCount("sub_row_lock") != 0 {
		t.Fatalf("a locked withdrawal reached the provider")
	}
}

func TestDeletionAfterAWithdrawalLeavesTheRefundToTheWithdrawal(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("withdraw-then-delete")
	env.startedSubscription(account, "sub_then_delete", StatusActive, time.Now().UTC().Add(-time.Hour))
	if _, err := env.withdraw(account); err != nil {
		t.Fatal(err)
	}
	env.provider.down = true
	if err := env.store.FinishWithdrawal(context.Background(), env.provider, "sub_then_delete"); err != nil {
		t.Fatal(err)
	}
	env.provider.down = false
	before := env.pending("sub_then_delete")
	if err := env.store.CancelForAccountDeletion(context.Background(), env.provider, account); err != nil {
		t.Fatal(err)
	}
	if env.provider.cancelCount("sub_then_delete") != 0 {
		t.Fatalf("deletion cancelled a subscription its withdrawal already handles")
	}
	if err := recordPendingCancelOn(context.Background(), env.db, "fake", "sub_then_delete", false, true); err != nil {
		t.Fatal(err)
	}
	after := env.pending("sub_then_delete")
	if after.completed || !after.refundSince.Valid || !after.createdAt.Equal(before.createdAt) {
		t.Fatalf("a deletion write changed the withdrawal row from %+v to %+v", before, after)
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, account); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.RunPendingCancels(context.Background(), env.provider, 10); err != nil {
		t.Fatal(err)
	}
	if env.provider.cancelCount("sub_then_delete") != 1 || len(env.provider.refundedSince("sub_then_delete")) != 1 || !env.pending("sub_then_delete").completed {
		t.Fatalf("the withdrawal of a deleted account was not finished")
	}
}

func TestAWebhookAfterDeletionRefundsAWithdrawalSinceThePurchase(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("withdraw-orphan")
	started := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	env.startedSubscription(account, "sub_withdraw_orphan", StatusActive, started)
	if _, err := env.withdraw(account); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, account); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() + INTERVAL '1 day'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.HandleEvent(context.Background(), env.provider, Event{ID: "evt_withdraw_orphan", Type: "customer.subscription.updated", SubscriptionID: "sub_withdraw_orphan"}); err != nil {
		t.Fatal(err)
	}
	if env.provider.cancelCount("sub_withdraw_orphan") != 0 || len(env.provider.refundedSince("sub_withdraw_orphan")) != 0 {
		t.Fatalf("the webhook moved money for a withdrawal the queue owns")
	}
	if _, err := env.store.RunPendingCancels(context.Background(), env.provider, 10); err != nil {
		t.Fatal(err)
	}
	since := env.provider.refundedSince("sub_withdraw_orphan")
	if len(since) != 1 || since[0].After(started) {
		t.Fatalf("the orphan release refunded since %v, want from before the purchase at %v", since, started)
	}
}

func TestTheStartFromTheProviderReplacesAndIsNeverErased(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("withdraw-start-updates")
	first := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	env.startedSubscription(account, "sub_start_updates", StatusActive, time.Time{})
	started := func() sql.NullTime {
		var value sql.NullTime
		if err := env.db.QueryRow(`SELECT started_at FROM sesame_billing_subscriptions WHERE provider_subscription_id = 'sub_start_updates'`).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	if started().Valid {
		t.Fatalf("a start appeared from nowhere")
	}
	view := env.provider.subscriptions["sub_start_updates"]
	view.StartedAt = first
	if err := env.store.Apply(context.Background(), "fake", account, view, "test"); err != nil {
		t.Fatal(err)
	}
	if value := started(); !value.Valid || !value.Time.Equal(first) {
		t.Fatalf("a start that was the only change was not stored: %v", value)
	}
	view.StartedAt = time.Time{}
	if err := env.store.Apply(context.Background(), "fake", account, view, "test"); err != nil {
		t.Fatal(err)
	}
	if value := started(); !value.Valid || !value.Time.Equal(first) {
		t.Fatalf("a view with no start erased the stored one: %v", value)
	}
	second := first.Add(-24 * time.Hour)
	view.StartedAt = second
	view.CancelAtPeriodEnd = true
	if err := env.store.Apply(context.Background(), "fake", account, view, "test"); err != nil {
		t.Fatal(err)
	}
	if value := started(); !value.Time.Equal(second) {
		t.Fatalf("a new start from the provider was not stored: %v", value)
	}
}

type permanentRefusal struct{}

func (permanentRefusal) Error() string   { return "fictional refusal" }
func (permanentRefusal) Permanent() bool { return true }

func TestARefusedOrMissingRefundNeverClosesTheWithdrawal(t *testing.T) {
	for name, refusal := range map[string]error{"a dispute": permanentRefusal{}, "an unknown subscription": ErrSubscriptionGone} {
		t.Run(name, func(t *testing.T) {
			env := newCoreEnv(t)
			account := env.account("withdraw-refused")
			env.startedSubscription(account, "sub_refused", StatusActive, time.Now().UTC().Add(-time.Hour))
			if _, err := env.withdraw(account); err != nil {
				t.Fatal(err)
			}
			var captured bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&captured, nil)))
			defer slog.SetDefault(previous)
			env.provider.refundErr = refusal
			if err := env.store.FinishWithdrawal(context.Background(), env.provider, "sub_refused"); err != nil {
				t.Fatal(err)
			}
			if row := env.pending("sub_refused"); row.completed || !row.cancelDone {
				t.Fatalf("after %s the row is %+v", name, row)
			}
			if !bytes.Contains(captured.Bytes(), []byte("level=ERROR")) || !bytes.Contains(captured.Bytes(), []byte("Stripe dashboard")) {
				t.Fatalf("a refused refund was not reported: %s", captured.String())
			}
			if state, _ := env.store.PlanState(context.Background(), account); !state.RefundPending {
				t.Fatalf("the state says the refund was sent")
			}
		})
	}
}

func TestTheWithdrawalDatesAreLithuanianDates(t *testing.T) {
	if got := WithdrawalDate(time.Date(2026, 11, 29, 22, 30, 0, 0, time.UTC)); got != "30 November 2026" {
		t.Fatalf("a purchase at 00:30 in Vilnius is dated %s", got)
	}
}

func TestAWebhookNeverWaitsForAWithdrawalRowTheQueueHolds(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("withdraw-held-row")
	env.startedSubscription(account, "sub_held_row", StatusActive, time.Now().UTC().Add(-time.Hour))
	if _, err := env.withdraw(account); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`DELETE FROM sesame_accounts WHERE id = $1`, account); err != nil {
		t.Fatal(err)
	}
	holder, err := env.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback()
	if _, err := holder.Exec(`SELECT 1 FROM sesame_billing_pending_cancels WHERE provider_subscription_id = 'sub_held_row' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := env.store.HandleEvent(ctx, env.provider, Event{ID: "evt_held_row", Type: "customer.subscription.updated", SubscriptionID: "sub_held_row"}); err != nil {
		t.Fatalf("a webhook waited for the row the queue holds: %v", err)
	}
	if env.provider.cancelCount("sub_held_row") != 0 || len(env.provider.refundedSince("sub_held_row")) != 0 {
		t.Fatalf("the webhook moved money for a held withdrawal")
	}
}

func TestAWithdrawalStuckForThreeDaysIsReported(t *testing.T) {
	env := newCoreEnv(t)
	account := env.account("withdraw-stuck")
	env.startedSubscription(account, "sub_stuck", StatusActive, time.Now().UTC().Add(-time.Hour))
	if _, err := env.withdraw(account); err != nil {
		t.Fatal(err)
	}
	var captured bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&captured, nil)))
	defer slog.SetDefault(previous)
	env.provider.down = true
	if err := env.store.FinishWithdrawal(context.Background(), env.provider, "sub_stuck"); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(captured.Bytes(), []byte("level=ERROR")) {
		t.Fatalf("a fresh outage was reported as stuck: %s", captured.String())
	}
	env.store.now = func() time.Time { return time.Now().UTC().Add(4 * 24 * time.Hour) }
	if _, err := env.store.RunPendingCancels(context.Background(), env.provider, 10); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(captured.Bytes(), []byte("level=ERROR")) || !bytes.Contains(captured.Bytes(), []byte("over three days")) {
		t.Fatalf("a withdrawal stuck for four days was not reported: %s", captured.String())
	}
}
