package billing

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const adminHistoryRows = 10

type AdminRefundRecord struct {
	Action        string
	AmountMinor   int64
	Currency      string
	CreatedAt     time.Time
	RefundPending bool
}

type AdminSubscription struct {
	ID            string
	Status        string
	PriceID       string
	PeriodEnd     *time.Time
	StartedAt     *time.Time
	WithdrawnAt   *time.Time
	RefundPending bool
}

type AdminRefusal struct {
	SubscriptionID string
	RefusedAt      time.Time
	RefundPending  bool
}

type AdminBillingFacts struct {
	Plan           PlanState
	CurrentID      string
	Status         string
	StartedAt      *time.Time
	FirstFailureAt *time.Time
	Subscriptions  []AdminSubscription
	Refusals       []AdminRefusal
	Refunds        []AdminRefundRecord
}

type InvoiceSummary struct {
	ID         string
	Number     string
	Status     string
	AmountDue  int64
	AmountPaid int64
	Currency   string
	Created    time.Time
	PaidAt     time.Time
}

func optionalTime(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	moment := value.Time.UTC()
	return &moment
}

func (s *Store) AdminBilling(ctx context.Context, accountID string) (AdminBillingFacts, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return AdminBillingFacts{}, err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_accounts WHERE id = $1)`, accountID).Scan(&exists); err != nil {
		return AdminBillingFacts{}, err
	}
	if !exists {
		return AdminBillingFacts{}, ErrAccountNotFound
	}
	plan, err := s.planStateOn(ctx, tx, accountID)
	if err != nil {
		return AdminBillingFacts{}, err
	}
	facts := AdminBillingFacts{Plan: plan}
	current, err := currentSubscription(ctx, tx, accountID, s.live, false)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return AdminBillingFacts{}, err
	}
	if err == nil {
		facts.CurrentID = current.id
		facts.Status = current.status
		facts.StartedAt = optionalTime(current.startedAt)
		facts.FirstFailureAt = optionalTime(current.firstFailure)
	}
	if facts.Subscriptions, err = adminSubscriptions(ctx, tx, accountID, s.live); err != nil {
		return AdminBillingFacts{}, err
	}
	if facts.Refusals, err = adminRefusals(ctx, tx, accountID, s.live); err != nil {
		return AdminBillingFacts{}, err
	}
	if facts.Refunds, err = adminRefunds(ctx, tx, accountID, s.live); err != nil {
		return AdminBillingFacts{}, err
	}
	return facts, tx.Commit()
}

func adminSubscriptions(ctx context.Context, tx *sql.Tx, accountID string, live bool) ([]AdminSubscription, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT subscription.provider_subscription_id, subscription.status, subscription.price_id, subscription.current_period_end,
			subscription.started_at, subscription.withdrawn_at, COALESCE(NOT pending.completed, FALSE)
		FROM sesame_billing_subscriptions AS subscription
		LEFT JOIN sesame_billing_pending_cancels AS pending
			ON pending.provider_subscription_id = subscription.provider_subscription_id AND pending.refund_since IS NOT NULL
		WHERE subscription.account_id = $1 AND subscription.livemode = $2
		ORDER BY subscription.updated_at DESC
		LIMIT $3
	`, accountID, live, adminHistoryRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	subscriptions := []AdminSubscription{}
	for rows.Next() {
		var item AdminSubscription
		var periodEnd, startedAt, withdrawnAt sql.NullTime
		if err := rows.Scan(&item.ID, &item.Status, &item.PriceID, &periodEnd, &startedAt, &withdrawnAt, &item.RefundPending); err != nil {
			return nil, err
		}
		item.PeriodEnd, item.StartedAt, item.WithdrawnAt = optionalTime(periodEnd), optionalTime(startedAt), optionalTime(withdrawnAt)
		subscriptions = append(subscriptions, item)
	}
	return subscriptions, rows.Err()
}

func adminRefusals(ctx context.Context, tx *sql.Tx, accountID string, live bool) ([]AdminRefusal, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT refusal.provider_subscription_id, refusal.created_at, COALESCE(NOT pending.completed, FALSE)
		FROM sesame_billing_refusals AS refusal
		LEFT JOIN sesame_billing_pending_cancels AS pending ON pending.provider_subscription_id = refusal.provider_subscription_id
		WHERE refusal.account_id = $1 AND refusal.livemode = $2
		ORDER BY refusal.created_at DESC
		LIMIT $3
	`, accountID, live, adminHistoryRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refusals := []AdminRefusal{}
	for rows.Next() {
		var item AdminRefusal
		if err := rows.Scan(&item.SubscriptionID, &item.RefusedAt, &item.RefundPending); err != nil {
			return nil, err
		}
		item.RefusedAt = item.RefusedAt.UTC()
		refusals = append(refusals, item)
	}
	return refusals, rows.Err()
}

func adminRefunds(ctx context.Context, tx *sql.Tx, accountID string, live bool) ([]AdminRefundRecord, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT refund.action, refund.amount_minor, refund.currency, refund.created_at,
			COALESCE(pending.refund_since IS NOT NULL AND NOT pending.completed, FALSE)
		FROM sesame_billing_admin_refunds AS refund
		JOIN sesame_billing_subscriptions AS subscription ON subscription.provider_subscription_id = refund.provider_subscription_id
		LEFT JOIN sesame_billing_pending_cancels AS pending ON pending.provider_subscription_id = refund.provider_subscription_id
		WHERE refund.account_id = $1 AND subscription.livemode = $2
		ORDER BY refund.created_at DESC
		LIMIT $3
	`, accountID, live, adminHistoryRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refunds := []AdminRefundRecord{}
	for rows.Next() {
		var record AdminRefundRecord
		if err := rows.Scan(&record.Action, &record.AmountMinor, &record.Currency, &record.CreatedAt, &record.RefundPending); err != nil {
			return nil, err
		}
		record.CreatedAt = record.CreatedAt.UTC()
		refunds = append(refunds, record)
	}
	return refunds, rows.Err()
}
