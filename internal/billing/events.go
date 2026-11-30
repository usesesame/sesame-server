package billing

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"time"
)

type Event struct {
	ID                 string
	Type               string
	SubscriptionID     string
	ReferenceAccountID string
	CheckoutSessionID  string
	Reversal           bool
	RefundedInvoiceID  string
}

type Outcome int

const (
	OutcomeApplied Outcome = iota + 1
	OutcomeAlreadyProcessed
	OutcomeIgnored
	OutcomeRejected
)

type Rejection string

const (
	RejectedNoAccount       Rejection = "the subscription names no account"
	RejectedUnknownAccount  Rejection = "the subscription names an account that does not exist, so it is being cancelled and refunded"
	RejectedCheckoutAccount Rejection = "the checkout and the subscription name different accounts"
	RejectedBoundElsewhere  Rejection = "the subscription is bound to another account"
	RejectedOutsideEU       Rejection = "the purchase has a billing country outside the EU, so its cancel and refund were queued"
)

type EventResult struct {
	Outcome   Outcome
	Rejection Rejection
	Queued    string
}

const accountLockKey = `hashtextextended('sesame-billing-account:' || $1, 0)`

func (s *Store) EventProcessed(ctx context.Context, eventID string) (bool, error) {
	var processed bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_billing_events WHERE provider_event_id = $1)`, eventID).Scan(&processed)
	return processed, err
}

func lockSubscription(ctx context.Context, tx *sql.Tx, subscriptionID string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sesame-billing-subscription:' || $1, 0))`, subscriptionID)
	return err
}

func lockAccount(ctx context.Context, tx *sql.Tx, accountID string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(`+accountLockKey+`)`, accountID)
	return err
}

func accountExists(ctx context.Context, tx *sql.Tx, accountID string) (bool, error) {
	var exists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_accounts WHERE id = $1)`, accountID).Scan(&exists)
	return exists, err
}

func (s *Store) HandleEvent(ctx context.Context, provider Provider, event Event) (EventResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return EventResult{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		return EventResult{}, err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_billing_events (provider_event_id, provider, type) VALUES ($1, $2, $3)
		ON CONFLICT (provider_event_id) DO NOTHING
	`, event.ID, provider.Name(), event.Type)
	if err != nil {
		return EventResult{}, err
	}
	if inserted, err := result.RowsAffected(); err != nil || inserted == 0 {
		return EventResult{Outcome: OutcomeAlreadyProcessed}, err
	}
	return s.decide(ctx, tx, provider, event)
}

func (s *Store) decide(ctx context.Context, tx *sql.Tx, provider Provider, event Event) (EventResult, error) {
	commit := func(result EventResult) (EventResult, error) {
		if err := forgetCheckout(ctx, tx, event.CheckoutSessionID); err != nil {
			return EventResult{}, err
		}
		return result, tx.Commit()
	}
	if event.SubscriptionID == "" {
		return commit(EventResult{Outcome: OutcomeIgnored})
	}
	if err := lockSubscription(ctx, tx, event.SubscriptionID); err != nil {
		return EventResult{}, err
	}
	view, accountID, outcome, err := s.lockedView(ctx, tx, provider, event)
	if err != nil {
		return EventResult{}, err
	}
	if outcome.Outcome == OutcomeRejected && (outcome.Rejection == RejectedNoAccount || outcome.Rejection == RejectedCheckoutAccount) {
		released, err := releaseOrphan(ctx, tx, provider, event.SubscriptionID, view, event.CheckoutSessionID)
		if err != nil {
			return EventResult{}, err
		}
		if released == releaseNothing || released == releaseQueued {
			return commit(EventResult{Outcome: OutcomeIgnored})
		}
		if released == releaseIgnored {
			slog.Info("Sesame billing ignored a subscription this database did not create", "reason", string(outcome.Rejection), "count", 1)
			return commit(EventResult{Outcome: OutcomeIgnored})
		}
		slog.Warn("Sesame billing cancelled a subscription it created but could not bind to an account", "reason", string(outcome.Rejection), "count", 1)
	}
	if outcome.Outcome != 0 {
		return commit(outcome)
	}
	exists, err := accountExists(ctx, tx, accountID)
	if err != nil {
		return EventResult{}, err
	}
	if !exists {
		released, err := releaseOrphan(ctx, tx, provider, event.SubscriptionID, view, event.CheckoutSessionID)
		if err != nil {
			return EventResult{}, err
		}
		if released == releaseNothing || released == releaseQueued {
			return commit(EventResult{Outcome: OutcomeIgnored})
		}
		if released == releaseIgnored {
			slog.Info("Sesame billing ignored a subscription for an account this database does not have and whose checkout it did not create", "count", 1)
			return commit(EventResult{Outcome: OutcomeIgnored})
		}
		return commit(EventResult{Outcome: OutcomeRejected, Rejection: RejectedUnknownAccount})
	}
	if bound, err := storedOwner(ctx, tx, event.SubscriptionID); err != nil {
		return EventResult{}, err
	} else if bound == "" {
		session, err := createdSession(ctx, tx, provider, event.SubscriptionID, event.CheckoutSessionID)
		if err != nil {
			return EventResult{}, err
		}
		if session == "" {
			slog.Info("Sesame billing ignored a subscription this database did not create for an account it has", "count", 1)
			return commit(EventResult{Outcome: OutcomeIgnored})
		}
		refused, err := refusedBefore(ctx, tx, event.SubscriptionID)
		if err != nil {
			return EventResult{}, err
		}
		if refused {
			if err := nudgeQueued(ctx, tx, event.SubscriptionID); err != nil {
				return EventResult{}, err
			}
			return commit(EventResult{Outcome: OutcomeIgnored})
		}
		country, status, err := provider.CheckoutCountry(ctx, session)
		if err != nil {
			return EventResult{}, err
		}
		if !sessionDecided(status, view) {
			return commit(EventResult{Outcome: OutcomeIgnored})
		}
		if !SellsTo(country) {
			if err := s.refuseOutsideEU(ctx, tx, provider.Name(), accountID, event.SubscriptionID); err != nil {
				return EventResult{}, err
			}
			slog.Warn("Sesame billing refused a purchase whose billing address is outside the EU and queued its cancel and refund", "count", 1)
			return commit(EventResult{Outcome: OutcomeRejected, Rejection: RejectedOutsideEU, Queued: event.SubscriptionID})
		}
	}
	reason := "provider_event"
	reversal := event.Reversal || (event.RefundedInvoiceID != "" && event.RefundedInvoiceID == view.LatestInvoiceID)
	if reversal && !finished(view.Status) {
		if view, err = provider.CancelSubscription(ctx, event.SubscriptionID); err != nil {
			return EventResult{}, err
		}
		view.SubscriptionID = event.SubscriptionID
		reason = "refund_or_dispute"
	}
	if live(view.Status) {
		var other bool
		if err := tx.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM sesame_billing_subscriptions
				WHERE account_id = $1 AND provider_subscription_id <> $2 AND livemode = $3 AND status IN ('active', 'trialing', 'past_due')
			)
		`, accountID, event.SubscriptionID, s.live).Scan(&other); err != nil {
			return EventResult{}, err
		}
		if other {
			if err := provider.RefundLatestPayment(ctx, event.SubscriptionID); err != nil && !errors.Is(err, ErrSubscriptionGone) {
				return EventResult{}, err
			}
			if view, err = provider.CancelSubscription(ctx, event.SubscriptionID); err != nil {
				return EventResult{}, err
			}
			view.SubscriptionID = event.SubscriptionID
			reason = "second_subscription"
		}
	}
	if view.CustomerID != "" {
		owner, err := customerOwner(ctx, tx, provider.Name(), view.CustomerID)
		if err != nil {
			return EventResult{}, err
		}
		if owner != "" && owner != accountID {
			stored, err := storedOwner(ctx, tx, event.SubscriptionID)
			if err != nil {
				return EventResult{}, err
			}
			if stored == "" {
				released, err := releaseOrphan(ctx, tx, provider, event.SubscriptionID, view, event.CheckoutSessionID)
				if err != nil {
					return EventResult{}, err
				}
				if released == releaseNothing || released == releaseQueued {
					return commit(EventResult{Outcome: OutcomeIgnored})
				}
				if released == releaseIgnored {
					slog.Info("Sesame billing ignored a subscription this database did not create on a customer that belongs to another account", "count", 1)
					return commit(EventResult{Outcome: OutcomeIgnored})
				}
				slog.Warn("Sesame billing cancelled a subscription it created on a customer that belongs to another account", "count", 1)
				return commit(EventResult{Outcome: OutcomeRejected, Rejection: RejectedBoundElsewhere})
			}
		}
	}
	if err := s.applyTx(ctx, tx, provider.Name(), accountID, view, reason); err != nil {
		return EventResult{}, err
	}
	return commit(EventResult{Outcome: OutcomeApplied})
}

func forgetCheckout(ctx context.Context, tx *sql.Tx, sessionID string) error {
	if sessionID == "" {
		return nil
	}
	var accountID string
	err := tx.QueryRowContext(ctx, `SELECT account_id FROM sesame_billing_checkouts WHERE provider_session_id = $1`, sessionID).Scan(&accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := lockAccount(ctx, tx, accountID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_billing_checkouts WHERE provider_session_id = $1`, sessionID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO sesame_billing_checkout_generations (account_id, generation) VALUES ($1, 1)
		ON CONFLICT (account_id) DO UPDATE SET generation = sesame_billing_checkout_generations.generation + 1
	`, accountID)
	return err
}

func customerOwner(ctx context.Context, tx *sql.Tx, provider, customerID string) (string, error) {
	var owner string
	err := tx.QueryRowContext(ctx, `SELECT account_id FROM sesame_billing_customers WHERE provider = $1 AND provider_customer_id = $2`, provider, customerID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return owner, err
}

func storedOwner(ctx context.Context, tx *sql.Tx, subscriptionID string) (string, error) {
	var owner string
	err := tx.QueryRowContext(ctx, `SELECT account_id FROM sesame_billing_subscriptions WHERE provider_subscription_id = $1`, subscriptionID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return owner, err
}

func (s *Store) lockedView(ctx context.Context, tx *sql.Tx, provider Provider, event Event) (SubscriptionView, string, EventResult, error) {
	owner, err := storedOwner(ctx, tx, event.SubscriptionID)
	if err != nil {
		return SubscriptionView{}, "", EventResult{}, err
	}
	locked := owner
	if locked == "" {
		first, err := provider.FetchSubscription(ctx, event.SubscriptionID)
		if errors.Is(err, ErrSubscriptionGone) {
			return SubscriptionView{}, "", EventResult{Outcome: OutcomeIgnored}, nil
		}
		if err != nil {
			return SubscriptionView{}, "", EventResult{}, err
		}
		first.SubscriptionID = event.SubscriptionID
		candidate, rejection := claimedAccount(event, "", first)
		if rejection != "" {
			return first, "", EventResult{Outcome: OutcomeRejected, Rejection: rejection}, nil
		}
		locked = candidate
	}
	if err := lockAccount(ctx, tx, locked); err != nil {
		return SubscriptionView{}, "", EventResult{}, err
	}
	view, err := provider.FetchSubscription(ctx, event.SubscriptionID)
	if errors.Is(err, ErrSubscriptionGone) {
		return SubscriptionView{}, "", EventResult{Outcome: OutcomeIgnored}, nil
	}
	if err != nil {
		return SubscriptionView{}, "", EventResult{}, err
	}
	view.SubscriptionID = event.SubscriptionID
	if owner, err = storedOwner(ctx, tx, event.SubscriptionID); err != nil {
		return SubscriptionView{}, "", EventResult{}, err
	}
	accountID, rejection := claimedAccount(event, owner, view)
	if rejection == "" && accountID != locked {
		rejection = RejectedBoundElsewhere
	}
	if rejection != "" {
		return view, "", EventResult{Outcome: OutcomeRejected, Rejection: rejection}, nil
	}
	return view, accountID, EventResult{}, nil
}

func createdHere(ctx context.Context, q querier, provider Provider, subscriptionID, sessionID string) (bool, error) {
	session, err := createdSession(ctx, q, provider, subscriptionID, sessionID)
	return session != "", err
}

func createdSession(ctx context.Context, q querier, provider Provider, subscriptionID, sessionID string) (string, error) {
	if sessionID == "" {
		found, err := provider.CheckoutSessionOf(ctx, subscriptionID)
		if err != nil {
			return "", err
		}
		sessionID = found
	}
	if sessionID == "" {
		return "", nil
	}
	var created bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_billing_created_checkouts WHERE provider = $1 AND provider_session_id = $2)`, provider.Name(), sessionID).Scan(&created)
	if err != nil || !created {
		return "", err
	}
	return sessionID, nil
}

type releaseResult int

const (
	releaseIgnored releaseResult = iota
	releaseNothing
	releaseActed
	releaseQueued
)

func releaseOrphan(ctx context.Context, tx querier, provider Provider, subscriptionID string, view SubscriptionView, sessionID string) (releaseResult, error) {
	if finished(view.Status) {
		return releaseNothing, nil
	}
	var refund, completed, withdrawal bool
	var since time.Time
	err := tx.QueryRowContext(ctx, `SELECT refund, completed, created_at, refund_since IS NOT NULL FROM sesame_billing_pending_cancels WHERE provider_subscription_id = $1`, subscriptionID).Scan(&refund, &completed, &since, &withdrawal)
	wasBound := err == nil && !refund
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return releaseIgnored, err
	}
	if err == nil && refund && !completed {
		return releaseQueued, nudgeQueued(ctx, tx, subscriptionID)
	}
	if withdrawal && !completed {
		_, err := tx.ExecContext(ctx, `
			UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW()
			WHERE provider_subscription_id = (SELECT provider_subscription_id FROM sesame_billing_pending_cancels WHERE provider_subscription_id = $1 FOR UPDATE SKIP LOCKED)
		`, subscriptionID)
		return releaseActed, err
	}
	if wasBound {
		if completed {
			if _, err := provider.CancelSubscription(ctx, subscriptionID); err != nil && !errors.Is(err, ErrSubscriptionGone) {
				return releaseActed, err
			}
			return releaseActed, nil
		}
		if cancelAndRefundRenewals(ctx, provider, subscriptionID, since) != nil {
			_, err := tx.ExecContext(ctx, `UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW() WHERE provider_subscription_id = $1`, subscriptionID)
			return releaseActed, err
		}
		_, err := tx.ExecContext(ctx, `UPDATE sesame_billing_pending_cancels SET completed = TRUE WHERE provider_subscription_id = $1`, subscriptionID)
		return releaseActed, err
	}
	if errors.Is(err, sql.ErrNoRows) {
		created, err := createdHere(ctx, tx, provider, subscriptionID, sessionID)
		if err != nil {
			return releaseIgnored, err
		}
		if !created {
			return releaseIgnored, nil
		}
	}
	if err := cancelAndRefund(ctx, provider, subscriptionID); err != nil {
		return releaseActed, recordPendingCancelOn(ctx, tx, provider.Name(), subscriptionID, true, false)
	}
	return releaseActed, nil
}

func cancelAndRefundRenewals(ctx context.Context, provider Provider, subscriptionID string, since time.Time) error {
	if _, err := provider.CancelSubscription(ctx, subscriptionID); err != nil && !errors.Is(err, ErrSubscriptionGone) {
		return err
	}
	if err := provider.RefundInvoicesPaidSince(ctx, subscriptionID, since); err != nil && !errors.Is(err, ErrSubscriptionGone) {
		return err
	}
	return nil
}

var errCancelNotConfirmed = errors.New("the provider did not confirm the cancel")

func cancelAndRefund(ctx context.Context, provider Provider, subscriptionID string) error {
	if !cancelled(ctx, provider, subscriptionID) {
		return errCancelNotConfirmed
	}
	if err := provider.RefundLatestPayment(ctx, subscriptionID); err != nil && !errors.Is(err, ErrSubscriptionGone) {
		return err
	}
	return nil
}

func refusedBefore(ctx context.Context, q querier, subscriptionID string) (bool, error) {
	var refused bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_billing_refusals WHERE provider_subscription_id = $1)`, subscriptionID).Scan(&refused)
	return refused, err
}

func (s *Store) refuseOutsideEU(ctx context.Context, tx *sql.Tx, provider, accountID, subscriptionID string) error {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_billing_refusals (provider_subscription_id, account_id, livemode, created_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (provider_subscription_id) DO NOTHING
	`, subscriptionID, accountID, s.live, s.now()); err != nil {
		return err
	}
	return recordPendingCancelOn(ctx, tx, provider, subscriptionID, true, false)
}

func nudgeQueued(ctx context.Context, q querier, subscriptionID string) error {
	_, err := q.ExecContext(ctx, `
		UPDATE sesame_billing_pending_cancels SET next_attempt_at = NOW()
		WHERE provider_subscription_id = (SELECT provider_subscription_id FROM sesame_billing_pending_cancels WHERE provider_subscription_id = $1 AND NOT completed AND attempts = 0 FOR UPDATE SKIP LOCKED)
	`, subscriptionID)
	return err
}

func cancelThenRefundLatest(ctx context.Context, tx *sql.Tx, provider Provider, subscriptionID string, cancelDone bool) error {
	if !cancelDone {
		if !cancelled(ctx, provider, subscriptionID) {
			return errCancelNotConfirmed
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sesame_billing_pending_cancels SET cancel_done = TRUE WHERE provider_subscription_id = $1`, subscriptionID); err != nil {
			return err
		}
	}
	if err := provider.RefundLatestPayment(ctx, subscriptionID); err != nil && !errors.Is(err, ErrSubscriptionGone) {
		return err
	}
	return nil
}

func claimedAccount(event Event, stored string, view SubscriptionView) (string, Rejection) {
	checkout := strings.HasPrefix(event.Type, "checkout.session.")
	if stored != "" {
		if (view.AccountID != "" && view.AccountID != stored) || (checkout && event.ReferenceAccountID != stored) {
			slog.Warn("Sesame billing kept the stored account of a subscription whose provider record names another one", "count", 1)
		}
		return stored, ""
	}
	if view.AccountID == "" {
		return "", RejectedNoAccount
	}
	if checkout && event.ReferenceAccountID != view.AccountID {
		return "", RejectedCheckoutAccount
	}
	return view.AccountID, ""
}
