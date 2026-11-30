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
	ErrRefundAlreadyRefunded  = errors.New("the provider shows this payment as refunded already")
	ErrRefundDisputed         = errors.New("the payment is disputed, so it is returned through the dispute")
	ErrRefundSplitPayment     = errors.New("the invoice was paid in more than one part")
)

type Invoice struct {
	ID                 string
	Status             string
	AmountPaid         int64
	Currency           string
	PaidAt             time.Time
	PeriodEnd          time.Time
	RefundedMinor      int64
	Disputed           bool
	RefundablePayments int
}

type AdminRefund struct {
	Action         string
	SubscriptionID string
	InvoiceID      string
	AmountMinor    int64
	Currency       string
	KeepUntil      time.Time
	Since          time.Time
	Recorded       bool
}

func (s *Store) CurrentSubscriptionID(ctx context.Context, provider, accountID string) (string, error) {
	current, err := currentSubscription(ctx, s.db, accountID, s.live, false)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && current.provider != provider) {
		return "", ErrRefundNoSubscription
	}
	return current.id, err
}

type RefundPreview struct {
	Invoice         Invoice
	RefundableMinor int64
	AlreadyRefunded bool
	Withdrawn       bool
	CanKeepSync     bool
}

func refundable(invoice Invoice) int64 {
	return invoice.AmountPaid - invoice.RefundedMinor
}

func coveredByQueue(ctx context.Context, q querier, subscriptionID string, invoice Invoice) (bool, error) {
	var covered bool
	err := q.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM sesame_billing_admin_refunds WHERE provider_invoice_id = $1)
			OR EXISTS (SELECT 1 FROM sesame_billing_pending_cancels WHERE provider_subscription_id = $2 AND refund_since IS NOT NULL AND refund_since <= $3)
	`, invoice.ID, subscriptionID, invoice.PaidAt).Scan(&covered)
	return covered, err
}

func (s *Store) PreviewRefund(ctx context.Context, subscriptionID string, invoice Invoice) (RefundPreview, error) {
	preview := RefundPreview{Invoice: invoice, RefundableMinor: refundable(invoice), CanKeepSync: invoice.PeriodEnd.After(s.now())}
	var withdrawn bool
	if err := s.db.QueryRowContext(ctx, `SELECT withdrawn_at IS NOT NULL FROM sesame_billing_subscriptions WHERE provider_subscription_id = $1`, subscriptionID).Scan(&withdrawn); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RefundPreview{}, err
	}
	preview.Withdrawn = withdrawn
	if invoice.RefundablePayments == 0 {
		preview.RefundableMinor = 0
	}
	if invoice.ID == "" || invoice.PaidAt.IsZero() {
		return preview, nil
	}
	covered, err := coveredByQueue(ctx, s.db, subscriptionID, invoice)
	preview.AlreadyRefunded = covered
	return preview, err
}

func (l *AccountLock) RefundLatest(ctx context.Context, provider, action, subscriptionID, expectedInvoice string, invoice Invoice, record func(context.Context, *sql.Tx, AdminRefund) error) (AdminRefund, error) {
	if action != RefundKeepSync && action != RefundEndSync {
		return AdminRefund{}, ErrRefundUnknownAction
	}
	if invoice.ID != expectedInvoice {
		return AdminRefund{}, ErrRefundChanged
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
	refund := AdminRefund{Action: action, SubscriptionID: current.id, InvoiceID: invoice.ID, AmountMinor: refundable(invoice), Currency: invoice.Currency, Since: invoice.PaidAt}
	if invoice.ID == "" || invoice.Status != "paid" || invoice.AmountPaid <= 0 || invoice.PaidAt.IsZero() {
		return AdminRefund{}, ErrRefundNothingPaid
	}
	covered, err := coveredByQueue(ctx, tx, current.id, invoice)
	if err != nil {
		return AdminRefund{}, err
	}
	if covered {
		var storedAction string
		var storedAmount int64
		err := tx.QueryRowContext(ctx, `SELECT action, amount_minor FROM sesame_billing_admin_refunds WHERE provider_invoice_id = $1`, invoice.ID).Scan(&storedAction, &storedAmount)
		if err == nil {
			refund.Action, refund.AmountMinor = storedAction, storedAmount
		} else if !errors.Is(err, sql.ErrNoRows) {
			return AdminRefund{}, err
		}
		return refund, nil
	}
	if invoice.RefundablePayments == 0 {
		return AdminRefund{}, ErrRefundNothingPaid
	}
	if invoice.RefundablePayments > 1 {
		return AdminRefund{}, ErrRefundSplitPayment
	}
	if invoice.Disputed {
		return AdminRefund{}, ErrRefundDisputed
	}
	if refund.AmountMinor <= 0 {
		return AdminRefund{}, ErrRefundAlreadyRefunded
	}
	if action == RefundKeepSync {
		if !invoice.PeriodEnd.After(l.store.now()) {
			return AdminRefund{}, ErrRefundNoPaidPeriod
		}
		refund.KeepUntil = invoice.PeriodEnd
	}
	if _, err := tx.ExecContext(ctx, ownedCancelInsert, current.id, current.provider, invoice.PaidAt, finished(current.status)); err != nil {
		return AdminRefund{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_billing_admin_refunds (provider_invoice_id, provider_subscription_id, account_id, action, amount_minor, currency)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, invoice.ID, current.id, l.accountID, action, refund.AmountMinor, invoice.Currency); err != nil {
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
