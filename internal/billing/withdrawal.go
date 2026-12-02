package billing

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"
	_ "time/tzdata"
)

const (
	WithdrawalDays       = 14
	withdrawalTimeZone   = "Europe/Vilnius"
	paidBeforeStart      = 24 * time.Hour
	withdrawalAlertAfter = 72 * time.Hour
)

var (
	ErrWithdrawalNotAvailable = errors.New("this account has no purchase that can be withdrawn")
	ErrWithdrawalPeriodOver   = errors.New("the withdrawal period for this purchase is over")
	withdrawalZone            = mustLoadZone(withdrawalTimeZone)
)

func mustLoadZone(name string) *time.Location {
	zone, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return zone
}

func WithdrawalDeadline(startedAt time.Time) time.Time {
	year, month, day := startedAt.In(withdrawalZone).Date()
	calendar := time.Date(year, month, day+WithdrawalDays+1, 0, 0, 0, 0, withdrawalZone).UTC()
	return later(calendar, startedAt.UTC().Add(WithdrawalDays*24*time.Hour))
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func WithdrawalDate(value time.Time) string {
	return value.In(withdrawalZone).Format("2 January 2006")
}

type Withdrawal struct {
	SubscriptionID string
	StartedAt      time.Time
	WithdrawnAt    time.Time
	Recorded       bool
}

type subscriptionRow struct {
	id, provider, status, priceID string
	periodEnd, firstFailure       sql.NullTime
	startedAt, withdrawnAt        sql.NullTime
	cancelAtEnd, refundPending    bool
}

func (row subscriptionRow) withdrawalDeadline(now time.Time) (time.Time, bool) {
	if !row.startedAt.Valid || row.withdrawnAt.Valid || row.status == StatusIncomplete || row.status == StatusIncompleteExpired {
		return time.Time{}, false
	}
	deadline := WithdrawalDeadline(row.startedAt.Time)
	return deadline, now.Before(deadline)
}

func currentSubscription(ctx context.Context, q querier, accountID string, live, forUpdate bool) (subscriptionRow, error) {
	lock := ""
	if forUpdate {
		lock = " FOR UPDATE OF subscription"
	}
	var row subscriptionRow
	err := q.QueryRowContext(ctx, `
		SELECT subscription.provider_subscription_id, subscription.provider, subscription.status, subscription.price_id,
			subscription.current_period_end, subscription.cancel_at_period_end, subscription.first_failure_at,
			subscription.started_at, subscription.withdrawn_at, COALESCE(NOT pending.completed, FALSE)
		FROM sesame_billing_subscriptions AS subscription
		LEFT JOIN sesame_billing_pending_cancels AS pending
			ON pending.provider_subscription_id = subscription.provider_subscription_id AND pending.refund_since IS NOT NULL
		WHERE subscription.account_id = $1 AND subscription.livemode = $2
		ORDER BY CASE WHEN subscription.status IN ('active', 'trialing', 'past_due', 'unpaid') THEN 0 WHEN subscription.status IN ('incomplete', 'paused') THEN 1 ELSE 2 END, subscription.updated_at DESC
		LIMIT 1`+lock, accountID, live).Scan(&row.id, &row.provider, &row.status, &row.priceID, &row.periodEnd, &row.cancelAtEnd, &row.firstFailure, &row.startedAt, &row.withdrawnAt, &row.refundPending)
	return row, err
}

func (l *AccountLock) Withdraw(ctx context.Context, provider string, record func(context.Context, *sql.Tx, Withdrawal) error) (Withdrawal, error) {
	tx, err := l.conn.BeginTx(ctx, nil)
	if err != nil {
		return Withdrawal{}, err
	}
	defer tx.Rollback()
	current, err := currentSubscription(ctx, tx, l.accountID, l.store.live, true)
	if errors.Is(err, sql.ErrNoRows) {
		return Withdrawal{}, ErrWithdrawalNotAvailable
	}
	if err != nil {
		return Withdrawal{}, err
	}
	if current.provider != provider {
		return Withdrawal{}, ErrWithdrawalNotAvailable
	}
	if current.withdrawnAt.Valid {
		return Withdrawal{SubscriptionID: current.id, StartedAt: current.startedAt.Time.UTC(), WithdrawnAt: current.withdrawnAt.Time.UTC()}, nil
	}
	now := l.store.now()
	if _, ok := current.withdrawalDeadline(now); !ok {
		if current.startedAt.Valid && current.status != StatusIncomplete && current.status != StatusIncompleteExpired {
			return Withdrawal{}, ErrWithdrawalPeriodOver
		}
		return Withdrawal{}, ErrWithdrawalNotAvailable
	}
	withdrawal := Withdrawal{SubscriptionID: current.id, StartedAt: current.startedAt.Time.UTC(), WithdrawnAt: now, Recorded: true}
	if _, err := tx.ExecContext(ctx, ownedCancelInsert, current.id, current.provider, withdrawal.StartedAt.Add(-paidBeforeStart), finished(current.status)); err != nil {
		return Withdrawal{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_billing_subscriptions SET withdrawn_at = $2 WHERE provider_subscription_id = $1`, current.id, now); err != nil {
		return Withdrawal{}, err
	}
	if record != nil {
		if err := record(ctx, tx, withdrawal); err != nil {
			return Withdrawal{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Withdrawal{}, err
	}
	return withdrawal, nil
}

const ownedCancelInsert = `
	INSERT INTO sesame_billing_pending_cancels (provider_subscription_id, provider, refund, completed, refund_since, cancel_done)
	VALUES ($1, $2, FALSE, FALSE, $3, $4)
	ON CONFLICT (provider_subscription_id) DO UPDATE SET
		refund = FALSE,
		completed = FALSE,
		refund_since = CASE
			WHEN sesame_billing_pending_cancels.completed OR sesame_billing_pending_cancels.refund_since IS NULL THEN EXCLUDED.refund_since
			ELSE LEAST(sesame_billing_pending_cancels.refund_since, EXCLUDED.refund_since)
		END,
		cancel_done = sesame_billing_pending_cancels.cancel_done OR EXCLUDED.cancel_done,
		attempts = CASE WHEN sesame_billing_pending_cancels.completed THEN 0 ELSE sesame_billing_pending_cancels.attempts END,
		created_at = CASE WHEN sesame_billing_pending_cancels.completed THEN NOW() ELSE sesame_billing_pending_cancels.created_at END,
		next_attempt_at = NOW()
`

func (s *Store) FinishQueued(ctx context.Context, provider Provider, subscriptionID string) error {
	_, _, err := s.runPendingCancel(ctx, provider, subscriptionID)
	return err
}

func (s *Store) runWithdrawal(ctx context.Context, tx *sql.Tx, provider Provider, subscriptionID string, attempts int, cancelDone bool, since, createdAt time.Time) (bool, bool, error) {
	now := s.now()
	late := now.Sub(createdAt) > withdrawalAlertAfter
	if !cancelDone {
		if !cancelled(ctx, provider, subscriptionID) {
			if late {
				slog.Error("Sesame billing has not managed to cancel a subscription for a withdrawal or an admin refund for over three days, and a withdrawal must be refunded within 14 days", "count", 1)
			}
			if err := backOffPendingCancel(ctx, tx, subscriptionID, attempts, now); err != nil {
				return false, false, err
			}
			return true, false, tx.Commit()
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sesame_billing_pending_cancels SET cancel_done = TRUE WHERE provider_subscription_id = $1`, subscriptionID); err != nil {
			return false, false, err
		}
	}
	if err := provider.RefundInvoicesPaidSince(ctx, subscriptionID, since); err != nil {
		if refusedForGood(err) || late {
			slog.Error("Sesame billing keeps retrying a refund for a withdrawal or an admin refund that the provider refused or that is over three days old. Refund the payment in the Stripe dashboard, which closes the withdrawal on the next try, and never send the money another way", "error", SafeError(err))
		}
		if err := backOffPendingCancel(ctx, tx, subscriptionID, attempts, now); err != nil {
			return false, false, err
		}
		return true, false, tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_billing_pending_cancels SET completed = TRUE WHERE provider_subscription_id = $1`, subscriptionID); err != nil {
		return false, false, err
	}
	return true, true, tx.Commit()
}

func refusedForGood(err error) bool {
	var refusal interface{ Permanent() bool }
	return errors.Is(err, ErrSubscriptionGone) || (errors.As(err, &refusal) && refusal.Permanent())
}

func cancelled(ctx context.Context, provider Provider, subscriptionID string) bool {
	_, err := provider.CancelSubscription(ctx, subscriptionID)
	if err == nil || errors.Is(err, ErrSubscriptionGone) {
		return true
	}
	view, err := provider.FetchSubscription(ctx, subscriptionID)
	return errors.Is(err, ErrSubscriptionGone) || (err == nil && finished(view.Status))
}

func hasWithdrawalRow(ctx context.Context, q querier, subscriptionID string) (bool, error) {
	var exists bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_billing_pending_cancels WHERE provider_subscription_id = $1 AND refund_since IS NOT NULL)`, subscriptionID).Scan(&exists)
	return exists, err
}
