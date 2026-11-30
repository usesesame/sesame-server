package billing

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type AdminRefundRecord struct {
	Action      string
	AmountMinor int64
	Currency    string
	CreatedAt   time.Time
}

type AdminBillingFacts struct {
	Plan           PlanState
	Status         string
	StartedAt      *time.Time
	FirstFailureAt *time.Time
	CustomerID     string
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

func (s *Store) AdminBilling(ctx context.Context, provider, accountID string) (AdminBillingFacts, error) {
	plan, err := s.PlanState(ctx, accountID)
	if err != nil {
		return AdminBillingFacts{}, err
	}
	facts := AdminBillingFacts{Plan: plan}
	current, err := currentSubscription(ctx, s.db, accountID, s.live, false)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return AdminBillingFacts{}, err
	}
	if err == nil {
		facts.Status = current.status
		if current.startedAt.Valid {
			value := current.startedAt.Time.UTC()
			facts.StartedAt = &value
		}
		if current.firstFailure.Valid {
			value := current.firstFailure.Time.UTC()
			facts.FirstFailureAt = &value
		}
	}
	if facts.CustomerID, err = customerID(ctx, s.db, provider, accountID, s.live); err != nil {
		return AdminBillingFacts{}, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT refund.action, refund.amount_minor, refund.currency, refund.created_at
		FROM sesame_billing_admin_refunds AS refund
		JOIN sesame_billing_subscriptions AS subscription ON subscription.provider_subscription_id = refund.provider_subscription_id
		WHERE refund.account_id = $1 AND subscription.livemode = $2
		ORDER BY refund.created_at DESC
		LIMIT 10
	`, accountID, s.live)
	if err != nil {
		return AdminBillingFacts{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var record AdminRefundRecord
		if err := rows.Scan(&record.Action, &record.AmountMinor, &record.Currency, &record.CreatedAt); err != nil {
			return AdminBillingFacts{}, err
		}
		record.CreatedAt = record.CreatedAt.UTC()
		facts.Refunds = append(facts.Refunds, record)
	}
	return facts, rows.Err()
}
