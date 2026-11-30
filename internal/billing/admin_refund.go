package billing

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	RefundKeepSync = "refund_keep"
	RefundEndSync  = "refund_end"
)

var (
	ErrRefundNoSubscription   = errors.New("this account has no subscription to refund")
	ErrRefundChanged          = errors.New("the subscription changed while the refund was prepared")
	ErrRefundNothingPaid      = errors.New("the latest invoice has no payment to refund")
	ErrRefundAlreadyWithdrawn = errors.New("the purchase was withdrawn, which refunds every payment")
	ErrRefundNoPaidPeriod     = errors.New("the paid period has no end in the future, so Sync cannot be kept until it ends")
	ErrRefundUnknownAction    = errors.New("the refund action is not known")
)

type Invoice struct {
	ID         string
	Status     string
	AmountPaid int64
	Currency   string
	PaidAt     time.Time
}

type AdminRefund struct {
	Action         string
	SubscriptionID string
	InvoiceID      string
	AmountMinor    int64
	Currency       string
	KeepUntil      time.Time
	Recorded       bool
}

func (s *Store) CurrentSubscriptionID(ctx context.Context, provider, accountID string) (string, error) {
	current, err := currentSubscription(ctx, s.db, accountID, s.live, false)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && current.provider != provider) {
		return "", ErrRefundNoSubscription
	}
	return current.id, err
}

func (l *AccountLock) RefundLatest(ctx context.Context, provider, action, subscriptionID string, invoice Invoice, record func(context.Context, *sql.Tx, AdminRefund) error) (AdminRefund, error) {
	if action != RefundKeepSync && action != RefundEndSync {
		return AdminRefund{}, ErrRefundUnknownAction
	}
	tx, err := l.conn.BeginTx(ctx, nil)
	if err != nil {
		return AdminRefund{}, err
	}
	defer tx.Rollback()
	current, err := currentSubscription(ctx, tx, l.accountID, l.store.live, true)
	if errors.Is(err, sql.ErrNoRows) {
		return AdminRefund{}, ErrRefundNoSubscription
	}
	if err != nil {
		return AdminRefund{}, err
	}
	if current.provider != provider || current.id != subscriptionID {
		return AdminRefund{}, ErrRefundChanged
	}
	if current.withdrawnAt.Valid {
		return AdminRefund{}, ErrRefundAlreadyWithdrawn
	}
	refund := AdminRefund{Action: action, SubscriptionID: current.id, InvoiceID: invoice.ID, AmountMinor: invoice.AmountPaid, Currency: invoice.Currency}
	if invoice.ID != "" {
		var done bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_billing_admin_refunds WHERE provider_invoice_id = $1)`, invoice.ID).Scan(&done); err != nil {
			return AdminRefund{}, err
		}
		if done {
			return refund, nil
		}
	}
	if invoice.ID == "" || invoice.Status != "paid" || invoice.AmountPaid <= 0 || invoice.PaidAt.IsZero() {
		return AdminRefund{}, ErrRefundNothingPaid
	}
	if action == RefundKeepSync {
		if !current.periodEnd.Valid || !current.periodEnd.Time.After(l.store.now()) {
			return AdminRefund{}, ErrRefundNoPaidPeriod
		}
		refund.KeepUntil = current.periodEnd.Time.UTC()
	}
	if _, err := tx.ExecContext(ctx, ownedCancelInsert, current.id, current.provider, invoice.PaidAt, finished(current.status)); err != nil {
		return AdminRefund{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_billing_admin_refunds (provider_invoice_id, provider_subscription_id, account_id, action, amount_minor, currency)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, invoice.ID, current.id, l.accountID, action, invoice.AmountPaid, invoice.Currency); err != nil {
		return AdminRefund{}, err
	}
	refund.Recorded = true
	if record != nil {
		if err := record(ctx, tx, refund); err != nil {
			return AdminRefund{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return AdminRefund{}, err
	}
	return refund, nil
}

func (s *Store) RefundPending(ctx context.Context, subscriptionID string) (bool, error) {
	var pending bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_billing_pending_cancels WHERE provider_subscription_id = $1 AND refund_since IS NOT NULL AND NOT completed)`, subscriptionID).Scan(&pending)
	return pending, err
}
