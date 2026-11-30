package billing

import "context"

func (s *Store) Apply(ctx context.Context, provider, accountID string, view SubscriptionView, reason string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.applyTx(ctx, tx, provider, accountID, view, reason); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CancelForAccountDeletion(ctx context.Context, provider Provider, accountID string) error {
	return cancelForAccountDeletion(ctx, s.db, provider, accountID)
}

func (s *Store) RecordCheckout(ctx context.Context, provider, accountID, sessionID string) error {
	return recordCheckout(ctx, s.db, provider, accountID, sessionID)
}

func (s *Store) RecordPendingCancel(ctx context.Context, provider, subscriptionID string) error {
	return recordPendingCancelOn(ctx, s.db, provider, subscriptionID, false, false)
}
