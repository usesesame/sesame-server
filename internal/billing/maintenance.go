package billing

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"
)

const (
	DefaultMaintenanceInterval = 10 * time.Minute
	reconcileBatch             = 100
	reconcileInterval          = 12 * time.Hour
	ignoredDiscoveryTTL        = 24 * time.Hour
	maxIgnoredDiscovery        = 10000
	checkoutRetention          = 48 * time.Hour
	completedCancelRetention   = 90 * 24 * time.Hour
	discoveryPages             = 5
	defaultDiscoveryBudget     = 15 * time.Second
	createdCheckoutRetention   = 400 * 24 * time.Hour
)

var discoveryStatuses = []string{StatusActive, StatusTrialing, StatusPastDue}

func (s *Store) Discover(ctx context.Context, provider Provider, pages int) (int, error) {
	s.discoveryMu.Lock()
	defer s.discoveryMu.Unlock()
	now := s.now()
	if now.Before(s.discoveryAfter) {
		return 0, nil
	}
	handled := 0
	for range pages {
		status := discoveryStatuses[s.discoveryStatus]
		listed, next, err := provider.ListSubscriptions(ctx, status, s.discoveryCursor)
		if err != nil {
			s.discoveryFailures++
			s.discoveryAfter = now.Add(pendingBackoff(s.discoveryFailures))
			return handled, err
		}
		for _, item := range listed {
			if item.AccountID == "" || !live(item.Status) {
				continue
			}
			if until, ignored := s.discoveryIgnored[item.ID]; ignored && now.Before(until) {
				continue
			}
			known, err := s.knownSubscription(ctx, item.ID)
			if err != nil {
				return handled, err
			}
			if known {
				continue
			}
			result, err := s.adopt(ctx, provider, item.ID)
			if err != nil {
				slog.Warn("Sesame billing could not handle a subscription the database did not know and will try again later", "error", SafeError(err))
				continue
			}
			if result.Outcome == OutcomeIgnored {
				if s.discoveryIgnored == nil || len(s.discoveryIgnored) >= maxIgnoredDiscovery {
					s.discoveryIgnored = map[string]time.Time{}
				}
				s.discoveryIgnored[item.ID] = now.Add(ignoredDiscoveryTTL)
			}
			if result.Outcome == OutcomeApplied || result.Outcome == OutcomeRejected {
				handled++
			}
		}
		s.discoveryFailures = 0
		if next != "" {
			s.discoveryCursor = next
			continue
		}
		s.discoveryCursor = ""
		s.discoveryStatus++
		if s.discoveryStatus == len(discoveryStatuses) {
			s.discoveryStatus = 0
			return handled, nil
		}
	}
	slog.Info("Sesame billing reached its page limit for listing subscriptions and continues from there on the next pass", "count", pages)
	return handled, nil
}

func (s *Store) knownSubscription(ctx context.Context, subscriptionID string) (bool, error) {
	var known bool
	err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM sesame_billing_subscriptions WHERE provider_subscription_id = $1)
			OR EXISTS (SELECT 1 FROM sesame_billing_pending_cancels WHERE provider_subscription_id = $1)
	`, subscriptionID).Scan(&known)
	return known, err
}

func (s *Store) adopt(ctx context.Context, provider Provider, subscriptionID string) (EventResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return EventResult{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		return EventResult{}, err
	}
	return s.decide(ctx, tx, provider, Event{Type: "discovery", SubscriptionID: subscriptionID})
}

func (s *Store) Reconcile(ctx context.Context, provider Provider, limit int) (int, error) {
	due, err := s.dueForReconcile(ctx, provider.Name(), limit)
	if err != nil {
		return 0, err
	}
	checked := 0
	for _, id := range due {
		ok, err := s.refreshSubscription(ctx, provider, id)
		if err != nil {
			slog.Warn("Sesame billing could not apply a stored subscription and will try it again later", "error", SafeError(err))
			if backoffErr := s.backOffReconcile(ctx, id); backoffErr != nil {
				return checked, backoffErr
			}
			continue
		}
		if ok {
			checked++
		}
	}
	return checked, nil
}

func (s *Store) backOffReconcile(ctx context.Context, subscriptionID string) error {
	var failures int
	if err := s.db.QueryRowContext(ctx, `SELECT reconcile_failures FROM sesame_billing_subscriptions WHERE provider_subscription_id = $1`, subscriptionID).Scan(&failures); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE sesame_billing_subscriptions SET reconcile_failures = reconcile_failures + 1, reconcile_after = $2 WHERE provider_subscription_id = $1
	`, subscriptionID, s.now().Add(pendingBackoff(failures+1)))
	return err
}

func (s *Store) dueForReconcile(ctx context.Context, provider string, limit int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT provider_subscription_id FROM sesame_billing_subscriptions
		WHERE provider = $1
			AND livemode = $4
			AND status IN ('active', 'trialing', 'past_due', 'unpaid', 'incomplete', 'paused')
			AND (reconcile_after IS NULL OR reconcile_after <= $2)
		ORDER BY reconcile_after NULLS FIRST, provider_subscription_id
		LIMIT $3
	`, provider, s.now(), limit, s.live)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var due []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		due = append(due, id)
	}
	return due, rows.Err()
}

func (s *Store) refreshSubscription(ctx context.Context, provider Provider, subscriptionID string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		return false, err
	}
	if err := lockSubscription(ctx, tx, subscriptionID); err != nil {
		return false, err
	}
	var accountID, priceID string
	var failures, missing int
	var periodEnd sql.NullTime
	var cancelAtEnd bool
	err = tx.QueryRowContext(ctx, `
		SELECT account_id, reconcile_failures, missing_checks, price_id, current_period_end, cancel_at_period_end
		FROM sesame_billing_subscriptions WHERE provider_subscription_id = $1
	`, subscriptionID).Scan(&accountID, &failures, &missing, &priceID, &periodEnd, &cancelAtEnd)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	now := s.now()
	if err := lockAccount(ctx, tx, accountID); err != nil {
		return false, err
	}
	view, fetchErr := provider.FetchSubscription(ctx, subscriptionID)
	if errors.Is(fetchErr, ErrSubscriptionGone) {
		if missing == 0 {
			slog.Warn("Sesame billing found no stored subscription at the provider and checks it again before ending access", "provider", provider.Name())
			if _, err := tx.ExecContext(ctx, `
				UPDATE sesame_billing_subscriptions SET missing_checks = 1, reconcile_after = $2 WHERE provider_subscription_id = $1
			`, subscriptionID, now.Add(pendingBackoff(1))); err != nil {
				return false, err
			}
			return false, tx.Commit()
		}
		slog.Warn("Sesame billing ended access for a stored subscription the provider confirmed twice that it does not have", "provider", provider.Name())
		view = SubscriptionView{Status: StatusCanceled, PriceID: priceID, CancelAtPeriodEnd: cancelAtEnd}
		if periodEnd.Valid {
			view.CurrentPeriodEnd = periodEnd.Time
		}
		fetchErr = nil
	}
	if fetchErr != nil {
		if _, err := tx.ExecContext(ctx, `
			UPDATE sesame_billing_subscriptions SET reconcile_failures = reconcile_failures + 1, reconcile_after = $2 WHERE provider_subscription_id = $1
		`, subscriptionID, now.Add(pendingBackoff(failures+1))); err != nil {
			return false, err
		}
		return false, tx.Commit()
	}
	view.SubscriptionID = subscriptionID
	view.AccountID = accountID
	if err := s.applyTx(ctx, tx, provider.Name(), accountID, view, "reconcile"); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE sesame_billing_subscriptions SET reconcile_failures = 0, missing_checks = 0, reconcile_after = $2 WHERE provider_subscription_id = $1
	`, subscriptionID, now.Add(reconcileInterval)); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s *Store) Sweep(ctx context.Context) (int64, error) {
	if err := s.endOtherModeLicences(ctx); err != nil {
		return 0, err
	}
	return s.sweepExpired(ctx)
}

func (s *Store) SweepWithoutProvider(ctx context.Context) (int64, error) {
	accounts, err := s.otherModeAccounts(ctx)
	if err != nil {
		return 0, err
	}
	if len(accounts) > 0 {
		slog.Error("Sesame billing has no payment provider, so it keeps the licences of subscriptions made in another payment mode instead of ending them. Configure the provider those subscriptions came from.", "accounts", len(accounts))
	}
	return s.sweepExpired(ctx)
}

func (s *Store) endOtherModeLicences(ctx context.Context) error {
	accounts, err := s.otherModeAccounts(ctx)
	if err != nil {
		return err
	}
	for _, account := range accounts {
		if err := s.recomputeLicence(ctx, account, "mode_switch"); err != nil {
			return err
		}
	}
	return s.endOtherModeRefundLicences(ctx)
}

func (s *Store) endOtherModeRefundLicences(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT set_config('sesame.entitlement_reason', 'mode_switch', true)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE sesame_licences AS licence SET status = 'revoked', receipt_reference = 'mode_switch'
		WHERE licence.source = 'refund' AND licence.status IN ('pending', 'active', 'grace_period')
			AND EXISTS (
				SELECT 1 FROM sesame_billing_admin_refunds AS refund
				JOIN sesame_billing_subscriptions AS subscription ON subscription.provider_subscription_id = refund.provider_subscription_id
				WHERE refund.account_id = licence.account_id AND refund.action = 'refund_keep' AND subscription.livemode <> $1
			)
			AND NOT EXISTS (
				SELECT 1 FROM sesame_billing_admin_refunds AS refund
				JOIN sesame_billing_subscriptions AS subscription ON subscription.provider_subscription_id = refund.provider_subscription_id
				WHERE refund.account_id = licence.account_id AND refund.action = 'refund_keep' AND subscription.livemode = $1
			)
	`, s.live); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) otherModeAccounts(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT subscription.account_id FROM sesame_billing_subscriptions AS subscription
		JOIN sesame_licences AS licence ON licence.account_id = subscription.account_id
			AND licence.source = 'billing' AND licence.status IN ('active', 'grace_period')
		WHERE subscription.livemode <> $1 AND subscription.status IN ('active', 'trialing', 'past_due')
		LIMIT 100
	`, s.live)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var accounts []string
	for rows.Next() {
		var account string
		if err := rows.Scan(&account); err != nil {
			return nil, err
		}
		accounts = append(accounts, account)
	}
	return accounts, rows.Err()
}

func (s *Store) recomputeLicence(ctx context.Context, accountID, reason string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		return err
	}
	if err := lockAccount(ctx, tx, accountID); err != nil {
		return err
	}
	productOf, products, err := s.priceRules(ctx, tx, "")
	if err != nil {
		return err
	}
	if err := reconcileAllLicences(ctx, tx, accountID, s.now(), reason, reason, products, productOf, s.live); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) sweepExpired(ctx context.Context) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := s.now()
	var total int64
	for _, step := range []struct{ reason, query string }{
		{"period_ended", `UPDATE sesame_licences SET status = 'expired' WHERE status = 'active' AND expires_at IS NOT NULL AND expires_at <= $1`},
		{"grace_ended", `UPDATE sesame_licences SET status = 'expired' WHERE status = 'grace_period' AND grace_ends_at <= $1`},
	} {
		if _, err := tx.ExecContext(ctx, `SELECT set_config('sesame.entitlement_reason', $1, true)`, step.reason); err != nil {
			return 0, err
		}
		result, err := tx.ExecContext(ctx, step.query, now)
		if err != nil {
			return 0, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		total += count
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_billing_events WHERE received_at < $1`, now.Add(-eventRetention)); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_billing_checkouts WHERE created_at < $1`, now.Add(-checkoutRetention)); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_billing_pending_cancels WHERE completed AND created_at < $1`, now.Add(-completedCancelRetention)); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_billing_created_checkouts WHERE created_at < $1`, now.Add(-createdCheckoutRetention)); err != nil {
		return 0, err
	}
	return total, tx.Commit()
}

func recordPendingCancelOn(ctx context.Context, q querier, provider, subscriptionID string, refund, completed bool) error {
	_, err := q.ExecContext(ctx, pendingCancelInsert, subscriptionID, provider, refund, completed)
	return err
}

const pendingCancelInsert = `
	INSERT INTO sesame_billing_pending_cancels (provider_subscription_id, provider, refund, completed) VALUES ($1, $2, $3, $4)
	ON CONFLICT (provider_subscription_id) DO UPDATE SET
		refund = CASE WHEN sesame_billing_pending_cancels.refund_since IS NULL THEN sesame_billing_pending_cancels.refund AND EXCLUDED.refund ELSE sesame_billing_pending_cancels.refund END,
		completed = CASE WHEN sesame_billing_pending_cancels.refund_since IS NULL THEN EXCLUDED.completed ELSE sesame_billing_pending_cancels.completed END,
		created_at = CASE WHEN sesame_billing_pending_cancels.refund_since IS NULL THEN NOW() ELSE sesame_billing_pending_cancels.created_at END,
		next_attempt_at = NOW()
`

func (s *Store) PendingCancelCount(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sesame_billing_pending_cancels WHERE NOT completed`).Scan(&count)
	return count, err
}

func recordCheckout(ctx context.Context, q querier, provider, accountID, sessionID string) error {
	_, err := q.ExecContext(ctx, `
		WITH created AS (
			INSERT INTO sesame_billing_created_checkouts (provider_session_id, provider) VALUES ($1, $2)
			ON CONFLICT (provider_session_id) DO NOTHING
		), seen AS (
			INSERT INTO sesame_billing_checkout_generations (account_id, generation, last_checkout_at) VALUES ($3, 0, NOW())
			ON CONFLICT (account_id) DO UPDATE SET last_checkout_at = NOW()
		)
		INSERT INTO sesame_billing_checkouts (provider_session_id, provider, account_id) VALUES ($1, $2, $3)
		ON CONFLICT (provider_session_id) DO NOTHING
	`, sessionID, provider, accountID)
	return err
}

func (s *Store) QueuedOpen(ctx context.Context, subscriptionID string) (bool, error) {
	var open bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_billing_pending_cancels WHERE provider_subscription_id = $1 AND NOT completed)`, subscriptionID).Scan(&open)
	return open, err
}

func openCheckouts(ctx context.Context, q querier, accountID string) ([]openSubscription, error) {
	rows, err := q.QueryContext(ctx, `SELECT provider_session_id, provider FROM sesame_billing_checkouts WHERE account_id = $1`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sessions []openSubscription
	for rows.Next() {
		var item openSubscription
		if err := rows.Scan(&item.id, &item.provider); err != nil {
			return nil, err
		}
		sessions = append(sessions, item)
	}
	return sessions, rows.Err()
}

func cancelForAccountDeletion(ctx context.Context, q querier, provider Provider, accountID string) error {
	sessions, err := openCheckouts(ctx, q, accountID)
	if err != nil {
		return err
	}
	for _, session := range sessions {
		if provider != nil && provider.Name() == session.provider {
			_ = provider.ExpireCheckoutSession(ctx, session.id)
		}
	}
	subscriptions, err := boundSubscriptions(ctx, q, accountID)
	if err != nil {
		return err
	}
	for _, item := range subscriptions {
		withdrawing, err := hasWithdrawalRow(ctx, q, item.id)
		if err != nil {
			return err
		}
		if withdrawing {
			continue
		}
		completed := finished(item.status)
		if !completed && provider != nil && provider.Name() == item.provider {
			if _, err := provider.CancelSubscription(ctx, item.id); err == nil || errors.Is(err, ErrSubscriptionGone) {
				completed = true
			}
		}
		if err := recordPendingCancelOn(ctx, q, item.provider, item.id, false, completed); err != nil {
			return err
		}
	}
	return nil
}

type boundSubscription struct{ id, provider, status string }

func boundSubscriptions(ctx context.Context, q querier, accountID string) ([]boundSubscription, error) {
	rows, err := q.QueryContext(ctx, `SELECT provider_subscription_id, provider, status FROM sesame_billing_subscriptions WHERE account_id = $1`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var subscriptions []boundSubscription
	for rows.Next() {
		var item boundSubscription
		if err := rows.Scan(&item.id, &item.provider, &item.status); err != nil {
			return nil, err
		}
		subscriptions = append(subscriptions, item)
	}
	return subscriptions, rows.Err()
}

type openSubscription struct{ id, provider string }

func pendingBackoff(attempts int) time.Duration {
	delay := time.Minute
	for i := 0; i < attempts && delay < 6*time.Hour; i++ {
		delay *= 2
	}
	return min(delay, 6*time.Hour)
}

func (s *Store) RunPendingCancels(ctx context.Context, provider Provider, limit int) (int, error) {
	done := 0
	for range limit {
		handled, cancelled, err := s.runPendingCancel(ctx, provider, "")
		if err != nil || !handled {
			return done, err
		}
		if cancelled {
			done++
		}
	}
	return done, nil
}

func (s *Store) runPendingCancel(ctx context.Context, provider Provider, only string) (bool, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	now := s.now()
	var subscriptionID string
	var attempts int
	var refund, cancelDone bool
	var createdAt time.Time
	var refundSince sql.NullTime
	err = tx.QueryRowContext(ctx, `
		SELECT provider_subscription_id, attempts, refund, created_at, refund_since, cancel_done FROM sesame_billing_pending_cancels
		WHERE provider = $1 AND NOT completed AND (($3 = '' AND next_attempt_at <= $2) OR provider_subscription_id = $3)
		ORDER BY next_attempt_at LIMIT 1
		FOR UPDATE SKIP LOCKED
	`, provider.Name(), now, only).Scan(&subscriptionID, &attempts, &refund, &createdAt, &refundSince, &cancelDone)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if refundSince.Valid {
		return s.runWithdrawal(ctx, tx, provider, subscriptionID, attempts, cancelDone, refundSince.Time, createdAt)
	}
	var bound bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_billing_subscriptions WHERE provider_subscription_id = $1)`, subscriptionID).Scan(&bound); err != nil {
		return false, false, err
	}
	if bound {
		if now.Sub(createdAt) > boundCancelLimit {
			_, err = tx.ExecContext(ctx, `UPDATE sesame_billing_pending_cancels SET completed = TRUE WHERE provider_subscription_id = $1`, subscriptionID)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE sesame_billing_pending_cancels SET next_attempt_at = $2 WHERE provider_subscription_id = $1`, subscriptionID, now.Add(time.Hour))
		}
		if err != nil {
			return false, false, err
		}
		return true, false, tx.Commit()
	}
	var cancelErr error
	if refund {
		cancelErr = cancelThenRefundLatest(ctx, tx, provider, subscriptionID, cancelDone)
	} else {
		cancelErr = cancelAndRefundRenewals(ctx, provider, subscriptionID, createdAt)
	}
	if cancelErr != nil {
		if refund && errors.Is(cancelErr, errCancelNotConfirmed) && now.Sub(createdAt) > withdrawalAlertAfter {
			slog.Error("Sesame billing has not managed to cancel a purchase it refused or could not bind for over three days. Cancel the subscription in the Stripe dashboard first, then the queue refunds it", "count", 1)
		} else if refund && (refusedForGood(cancelErr) || now.Sub(createdAt) > withdrawalAlertAfter) {
			slog.Error("Sesame billing keeps retrying a refund of a purchase it refused or could not bind, which the provider refused or which is over three days old. Refund the payment in the Stripe dashboard, which closes it on the next try, and never send the money another way", "error", SafeError(cancelErr))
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

func backOffPendingCancel(ctx context.Context, tx *sql.Tx, subscriptionID string, attempts int, now time.Time) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE sesame_billing_pending_cancels SET attempts = attempts + 1, next_attempt_at = $2 WHERE provider_subscription_id = $1
	`, subscriptionID, now.Add(pendingBackoff(attempts+1)))
	return err
}

func (s *Store) RunMaintenance(ctx context.Context, provider Provider, interval time.Duration) {
	s.MaintainOnce(ctx, provider)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.MaintainOnce(ctx, provider)
		}
	}
}

func (s *Store) MaintainOnce(ctx context.Context, provider Provider) {
	runContext, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if provider != nil {
		discoveryContext, cancelDiscovery := context.WithTimeout(runContext, s.discoveryBudget)
		adopted, err := s.Discover(discoveryContext, provider, discoveryPages)
		cancelDiscovery()
		if err != nil {
			slog.Warn("Sesame billing could not list subscriptions at the provider and will try again later", "error", SafeError(err))
		} else if adopted > 0 {
			slog.Info("Sesame billing handled subscriptions the database did not know", "count", adopted)
		}
		if checked, err := s.Reconcile(runContext, provider, reconcileBatch); err != nil {
			slog.Warn("Sesame billing could not check stored subscriptions", "error", SafeError(err))
		} else if checked > 0 {
			slog.Info("Sesame billing checked stored subscriptions with the provider", "count", checked)
		}
	}
	sweep := s.Sweep
	if provider == nil {
		sweep = s.SweepWithoutProvider
	}
	if expired, err := sweep(runContext); err != nil {
		slog.Warn("Sesame billing could not end lapsed licences", "error", SafeError(err))
	} else if expired > 0 {
		slog.Info("Sesame billing ended lapsed licences", "count", expired)
	}
	if provider == nil {
		if waiting, err := s.PendingCancelCount(runContext); err == nil && waiting > 0 {
			slog.Warn("Sesame billing is not configured, so subscriptions of deleted accounts cannot be cancelled and may keep charging. Configure billing again until they have all ended.", "count", waiting)
		}
		return
	}
	if done, err := s.RunPendingCancels(runContext, provider, 50); err != nil {
		slog.Warn("Sesame billing could not retry pending cancels", "error", SafeError(err))
	} else if done > 0 {
		slog.Info("Sesame billing confirmed pending cancels", "count", done)
	}
}

type PlanStateName string

const (
	PlanNone       PlanStateName = "none"
	PlanActive     PlanStateName = "active"
	PlanPaymentDue PlanStateName = "payment_due"
	PlanEnded      PlanStateName = "ended"
	PlanIncomplete PlanStateName = "incomplete"
	PlanPaused     PlanStateName = "paused"
)

type PlanState struct {
	State             PlanStateName
	PriceID           string
	CurrentPeriodEnd  *time.Time
	CancelAtPeriodEnd bool
	GraceEndsAt       *time.Time
	Provider          string
	WithdrawUntil     *time.Time
	WithdrawnAt       *time.Time
	RefundPending     bool
	RefusedAt         *time.Time
	RefusalPending    bool
}

func (s *Store) PlanState(ctx context.Context, accountID string) (PlanState, error) {
	return s.planStateOn(ctx, s.db, accountID)
}

func (s *Store) planStateOn(ctx context.Context, q querier, accountID string) (PlanState, error) {
	current, err := currentSubscription(ctx, q, accountID, s.live, false)
	if errors.Is(err, sql.ErrNoRows) {
		state := PlanState{State: PlanNone}
		if err := s.addRefusal(ctx, q, accountID, &state); err != nil {
			return PlanState{}, err
		}
		return state, nil
	}
	if err != nil {
		return PlanState{}, err
	}
	state := PlanState{PriceID: current.priceID, CancelAtPeriodEnd: current.cancelAtEnd, Provider: current.provider}
	if current.periodEnd.Valid {
		value := current.periodEnd.Time.UTC()
		state.CurrentPeriodEnd = &value
	}
	switch current.status {
	case StatusActive, StatusTrialing:
		state.State = PlanActive
	case StatusPastDue, StatusUnpaid:
		state.State = PlanPaymentDue
		if current.firstFailure.Valid {
			value := current.firstFailure.Time.UTC().Add(GracePeriod)
			state.GraceEndsAt = &value
		}
	case StatusIncomplete:
		state.State = PlanIncomplete
	case StatusPaused:
		state.State = PlanPaused
	default:
		state.State = PlanEnded
	}
	if state.State == PlanEnded {
		if err := s.addRefusal(ctx, q, accountID, &state); err != nil {
			return PlanState{}, err
		}
	}
	if current.withdrawnAt.Valid {
		value := current.withdrawnAt.Time.UTC()
		state.WithdrawnAt = &value
		state.RefundPending = current.refundPending
	} else if deadline, ok := current.withdrawalDeadline(s.now()); ok {
		state.WithdrawUntil = &deadline
	}
	return state, nil
}

const refusalShownFor = 30 * 24 * time.Hour

func (s *Store) addRefusal(ctx context.Context, q querier, accountID string, state *PlanState) error {
	var refused time.Time
	var pending bool
	err := q.QueryRowContext(ctx, `
		SELECT refusal.created_at, COALESCE(NOT pending.completed, FALSE)
		FROM sesame_billing_refusals AS refusal
		LEFT JOIN sesame_billing_pending_cancels AS pending ON pending.provider_subscription_id = refusal.provider_subscription_id
		WHERE refusal.account_id = $1 AND refusal.livemode = $2 AND refusal.created_at > $3
			AND NOT EXISTS (SELECT 1 FROM sesame_billing_checkout_generations AS checkout WHERE checkout.account_id = $1 AND checkout.last_checkout_at > refusal.created_at)
			AND NOT EXISTS (SELECT 1 FROM sesame_billing_subscriptions AS subscription WHERE subscription.account_id = $1 AND subscription.livemode = $2 AND subscription.updated_at > refusal.created_at)
		ORDER BY refusal.created_at DESC
		LIMIT 1
	`, accountID, s.live, s.now().Add(-refusalShownFor)).Scan(&refused, &pending)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	value := refused.UTC()
	state.RefusedAt = &value
	state.RefusalPending = pending
	return nil
}

func (s *Store) HasOpenSubscription(ctx context.Context, accountID string) (bool, error) {
	return hasOpenSubscription(ctx, s.db, accountID, s.live)
}

func (s *Store) HasOpenSubscriptionForProduct(ctx context.Context, accountID, product string) (bool, error) {
	productOf, _, err := s.priceRules(ctx, s.db, "")
	if err != nil {
		return false, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT price_id FROM sesame_billing_subscriptions
		WHERE account_id = $1 AND livemode = $2 AND status NOT IN ('canceled', 'incomplete_expired')
	`, accountID, s.live)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var priceID string
		if err := rows.Scan(&priceID); err != nil {
			return false, err
		}
		if matched, ok := productOf(priceID); ok && matched == product {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) hasOtherLiveSubscriptionForProduct(ctx context.Context, tx *sql.Tx, provider, accountID, subscriptionID, incomingPriceID string) (bool, error) {
	productOf, _, err := s.priceRules(ctx, tx, provider)
	if err != nil {
		return false, err
	}
	incomingProduct, incomingKnown := productOf(incomingPriceID)
	rows, err := tx.QueryContext(ctx, `
		SELECT price_id FROM sesame_billing_subscriptions
		WHERE account_id = $1 AND provider_subscription_id <> $2 AND livemode = $3 AND status IN ('active', 'trialing', 'past_due')
	`, accountID, subscriptionID, s.live)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var priceID string
		if err := rows.Scan(&priceID); err != nil {
			return false, err
		}
		if !incomingKnown {
			return true, nil
		}
		existingProduct, existingKnown := productOf(priceID)
		if !existingKnown || existingProduct == incomingProduct {
			return true, nil
		}
	}
	return false, rows.Err()
}

func hasOpenSubscription(ctx context.Context, q querier, accountID string, live bool) (bool, error) {
	var open bool
	err := q.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM sesame_billing_subscriptions WHERE account_id = $1 AND livemode = $2 AND status NOT IN ('canceled', 'incomplete_expired'))
	`, accountID, live).Scan(&open)
	return open, err
}

func (s *Store) CustomerID(ctx context.Context, provider, accountID string) (string, error) {
	return customerID(ctx, s.db, provider, accountID, s.live)
}

func customerID(ctx context.Context, q querier, provider, accountID string, live bool) (string, error) {
	var customerID string
	err := q.QueryRowContext(ctx, `SELECT provider_customer_id FROM sesame_billing_customers WHERE account_id = $1 AND provider = $2 AND livemode = $3`, accountID, provider, live).Scan(&customerID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return customerID, err
}
