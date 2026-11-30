package httpapi

import (
	"context"
	"errors"
	"time"

	"usesesame.app/backend/internal/billing"
)

const (
	maxBillingDeletionsInFlight = 4
	billingDeletionLockWait     = 5 * time.Second
	billingDeletionStripeBudget = 4 * time.Second
)

var errBillingDeletionBusy = errors.New("too many account deletions are waiting for billing")

func (a *api) lockBillingForDeletion(ctx context.Context, accountID string) (*billing.AccountLock, func(), error) {
	if a.config.Billing == nil {
		return nil, func() {}, nil
	}
	select {
	case a.billingDeletions <- struct{}{}:
	default:
		return nil, func() {}, errBillingDeletionBusy
	}
	lock, err := a.config.Billing.LockAccount(ctx, accountID, billingDeletionLockWait)
	if err != nil {
		<-a.billingDeletions
		return nil, func() {}, err
	}
	return lock, func() {
		lock.Release()
		<-a.billingDeletions
	}, nil
}

func (a *api) cancelBillingForDeletion(ctx context.Context, lock *billing.AccountLock) error {
	if lock == nil {
		return nil
	}
	if a.config.BillingProvider == nil {
		return lock.CancelForAccountDeletion(ctx, nil)
	}
	budget, cancel := context.WithTimeout(ctx, billingDeletionStripeBudget)
	defer cancel()
	return lock.CancelForAccountDeletion(ctx, budgetedProvider{inner: a.config.BillingProvider, budget: budget})
}
