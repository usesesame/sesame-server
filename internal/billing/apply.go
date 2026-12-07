package billing

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sort"
	"time"
)

func (s *Store) applyTx(ctx context.Context, tx *sql.Tx, provider, accountID string, view SubscriptionView, reason string) error {
	if !knownStatus(view.Status) {
		return ErrUnknownStatus
	}
	now := s.now()
	var locked string
	err := tx.QueryRowContext(ctx, `SELECT id FROM sesame_accounts WHERE id = $1 FOR KEY SHARE`, accountID).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAccountNotFound
	}
	if err != nil {
		return err
	}
	if product, ok := s.productFor(view.PriceID); view.Status == StatusActive && ok {
		if err := recordPrice(ctx, tx, provider, view.PriceID, product); err != nil {
			return err
		}
	}
	entitledProduct, products, err := s.priceRules(ctx, tx, provider)
	if err != nil {
		return err
	}
	if _, ok := entitledProduct(view.PriceID); live(view.Status) && !ok {
		slog.Warn("Sesame billing stored a subscription whose price is not a configured Sesame product price, so it grants nothing", "provider", provider)
	}
	if view.CustomerID != "" {
		owner, err := customerOwner(ctx, tx, provider, view.CustomerID)
		if err != nil {
			return err
		}
		if owner != "" && owner != accountID {
			stored, err := storedOwner(ctx, tx, view.SubscriptionID)
			if err != nil {
				return err
			}
			if stored != accountID {
				return ErrBindingConflict
			}
			slog.Warn("Sesame billing kept a bound subscription whose customer belongs to another account and did not move the customer", "count", 1)
			view.CustomerID = ""
		}
	}
	if err := bindCustomer(ctx, tx, provider, accountID, view.CustomerID, s.live); err != nil {
		return err
	}
	if err := upsertSubscription(ctx, tx, provider, accountID, view, now, s.live); err != nil {
		return err
	}
	return reconcileAllLicences(ctx, tx, accountID, now, reason, provider+":"+view.SubscriptionID, products, entitledProduct, s.live)
}

func bindCustomer(ctx context.Context, tx *sql.Tx, provider, accountID, customerID string, live bool) error {
	if customerID == "" {
		return nil
	}
	var owner string
	err := tx.QueryRowContext(ctx, `SELECT account_id FROM sesame_billing_customers WHERE provider = $1 AND provider_customer_id = $2`, provider, customerID).Scan(&owner)
	if err == nil {
		if owner != accountID {
			return ErrBindingConflict
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_billing_customers (account_id, livemode, provider, provider_customer_id) VALUES ($1, $4, $2, $3)
		ON CONFLICT (account_id, livemode) DO NOTHING
	`, accountID, provider, customerID, live)
	if err != nil {
		return err
	}
	if inserted, err := result.RowsAffected(); err == nil && inserted == 0 {
		slog.Warn("Sesame billing kept the first provider customer of an account and did not store a second one", "provider", provider)
	}
	return nil
}

func upsertSubscription(ctx context.Context, tx *sql.Tx, provider, accountID string, view SubscriptionView, now time.Time, live bool) error {
	var owner, status, priceID string
	var periodEnd, firstFailure, startedAt sql.NullTime
	var cancelAtEnd bool
	err := tx.QueryRowContext(ctx, `
		SELECT account_id, status, price_id, current_period_end, cancel_at_period_end, first_failure_at, started_at
		FROM sesame_billing_subscriptions WHERE provider_subscription_id = $1 FOR UPDATE
	`, view.SubscriptionID).Scan(&owner, &status, &priceID, &periodEnd, &cancelAtEnd, &firstFailure, &startedAt)
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if found && owner != accountID {
		return ErrBindingConflict
	}
	var failure any
	failureUnchanged := !firstFailure.Valid
	if view.Status == StatusPastDue {
		if found && status == StatusPastDue && firstFailure.Valid {
			failure = firstFailure.Time
			failureUnchanged = true
		} else {
			failure = now
			if !view.FailedAt.IsZero() && view.FailedAt.Before(now) {
				failure = view.FailedAt.UTC()
			}
			failureUnchanged = false
		}
	}
	if !found {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO sesame_billing_subscriptions (provider_subscription_id, provider, account_id, livemode, status, price_id, current_period_end, cancel_at_period_end, first_failure_at, updated_at, started_at)
			VALUES ($1, $2, $3, $10, $4, $5, $6, $7, $8, $9, $11)
		`, view.SubscriptionID, provider, accountID, view.Status, view.PriceID, nullTime(view.CurrentPeriodEnd), view.CancelAtPeriodEnd, failure, now, live, nullTime(view.StartedAt))
		return err
	}
	startUnchanged := view.StartedAt.IsZero() || sameTime(startedAt, view.StartedAt)
	if status == view.Status && priceID == view.PriceID && sameTime(periodEnd, view.CurrentPeriodEnd) && cancelAtEnd == view.CancelAtPeriodEnd && failureUnchanged && startUnchanged {
		return nil
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE sesame_billing_subscriptions
		SET status = $2, price_id = $3, current_period_end = $4, cancel_at_period_end = $5, first_failure_at = $6, updated_at = $7, started_at = COALESCE($8, started_at)
		WHERE provider_subscription_id = $1
	`, view.SubscriptionID, view.Status, view.PriceID, nullTime(view.CurrentPeriodEnd), view.CancelAtPeriodEnd, failure, now, nullTime(view.StartedAt))
	return err
}

type desiredLicence struct {
	state     string
	expiresAt time.Time
	graceEnds time.Time
}

func recordPrice(ctx context.Context, q querier, provider, priceID, product string) error {
	if priceID == "" || product == "" {
		return nil
	}
	_, err := q.ExecContext(ctx, `
		INSERT INTO sesame_billing_prices (provider, price_id, product) VALUES ($1, $2, $3)
		ON CONFLICT (provider, price_id) DO NOTHING
	`, provider, priceID, product)
	return err
}

func (s *Store) priceRules(ctx context.Context, q querier, provider string) (func(string) (string, bool), []string, error) {
	rows, err := q.QueryContext(ctx, `SELECT price_id, product FROM sesame_billing_prices WHERE provider = $1 OR $1 = ''`, provider)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	recorded := map[string]string{}
	productSet := map[string]bool{syncProduct: true}
	for _, product := range s.prices {
		if product != "" {
			productSet[product] = true
		}
	}
	for rows.Next() {
		var price, product string
		if err := rows.Scan(&price, &product); err != nil {
			return nil, nil, err
		}
		if product == "" {
			product = syncProduct
		}
		recorded[price] = product
		productSet[product] = true
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	products := make([]string, 0, len(productSet))
	for product := range productSet {
		products = append(products, product)
	}
	sort.Strings(products)
	lookup := func(price string) (string, bool) {
		if s.retired[price] {
			return "", false
		}
		if product, ok := s.productFor(price); ok {
			return product, true
		}
		product, ok := recorded[price]
		return product, ok && product != ""
	}
	return lookup, products, nil
}

func desiredForProduct(ctx context.Context, tx *sql.Tx, accountID, product string, productOf func(string) (string, bool), live bool) (desiredLicence, error) {
	rows, err := tx.QueryContext(ctx, `SELECT status, price_id, current_period_end, first_failure_at FROM sesame_billing_subscriptions WHERE account_id = $1 AND livemode = $2`, accountID, live)
	if err != nil {
		return desiredLicence{}, err
	}
	defer rows.Close()
	var desired desiredLicence
	var graceSet bool
	for rows.Next() {
		var status, priceID string
		var periodEnd, firstFailure sql.NullTime
		if err := rows.Scan(&status, &priceID, &periodEnd, &firstFailure); err != nil {
			return desiredLicence{}, err
		}
		matched, ok := productOf(priceID)
		if !ok || matched != product {
			continue
		}
		switch {
		case paying(status) && periodEnd.Valid:
			if ends := periodEnd.Time.UTC().Add(ActiveMargin); desired.state != "active" || ends.After(desired.expiresAt) {
				desired.expiresAt = ends
			}
			desired.state = "active"
		case status == StatusPastDue && firstFailure.Valid:
			if ends := firstFailure.Time.UTC().Add(GracePeriod); !graceSet || ends.Before(desired.graceEnds) {
				desired.graceEnds = ends
				graceSet = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return desiredLicence{}, err
	}
	if desired.state == "" && graceSet {
		desired.state = "grace_period"
	}
	return desired, nil
}

func liveBillingProducts(ctx context.Context, tx *sql.Tx, accountID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT product FROM sesame_licences
		WHERE account_id = $1 AND source = 'billing' AND status IN ('pending', 'active', 'grace_period')
	`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var products []string
	for rows.Next() {
		var existing string
		if err := rows.Scan(&existing); err != nil {
			return nil, err
		}
		if existing != "" {
			products = append(products, existing)
		}
	}
	return products, rows.Err()
}

func reconcileAllLicences(ctx context.Context, tx *sql.Tx, accountID string, now time.Time, reason, reference string, products []string, productOf func(string) (string, bool), live bool) error {
	productSet := make(map[string]bool, len(products)+1)
	for _, product := range products {
		if product != "" {
			productSet[product] = true
		}
	}
	existingProducts, err := liveBillingProducts(ctx, tx, accountID)
	if err != nil {
		return err
	}
	for _, existing := range existingProducts {
		productSet[existing] = true
	}

	ordered := make([]string, 0, len(productSet))
	for product := range productSet {
		ordered = append(ordered, product)
	}
	sort.Strings(ordered)
	for _, product := range ordered {
		if err := reconcileLicenceForProduct(ctx, tx, accountID, product, now, reason, reference, productOf, live); err != nil {
			return err
		}
	}
	return nil
}

func reconcileLicenceForProduct(ctx context.Context, tx *sql.Tx, accountID, product string, now time.Time, reason, reference string, productOf func(string) (string, bool), live bool) error {
	desired, err := desiredForProduct(ctx, tx, accountID, product, productOf, live)
	if err != nil {
		return err
	}
	var licenceID, status string
	var expiresAt, graceEnds sql.NullTime
	err = tx.QueryRowContext(ctx, `
		SELECT id, status, expires_at, grace_ends_at FROM sesame_licences
		WHERE account_id = $1 AND product = $2 AND source = 'billing' AND status IN ('pending', 'active', 'grace_period')
		FOR UPDATE
	`, accountID, product).Scan(&licenceID, &status, &expiresAt, &graceEnds)
	current := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('sesame.entitlement_reason', $1, true)`, reason); err != nil {
		return err
	}
	if desired.state == "active" && !desired.expiresAt.After(now) {
		desired.state = ""
	}
	switch desired.state {
	case "active":
		if !current {
			return insertLicence(ctx, tx, accountID, product, "active", desired.expiresAt, nil, reference)
		}
		if status == "active" && sameTime(expiresAt, desired.expiresAt) {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE sesame_licences SET status = 'active', expires_at = $2, receipt_reference = $3 WHERE id = $1`, licenceID, desired.expiresAt, reference)
		return err
	case "grace_period":
		if !current {
			if !desired.graceEnds.After(now) {
				return nil
			}
			return insertLicence(ctx, tx, accountID, product, "grace_period", desired.graceEnds, &desired.graceEnds, reference)
		}
		if status == "grace_period" && sameTime(graceEnds, desired.graceEnds) {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE sesame_licences SET status = 'grace_period', grace_ends_at = $2, receipt_reference = $3 WHERE id = $1`, licenceID, desired.graceEnds, reference)
		return err
	default:
		if !current {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE sesame_licences SET status = 'expired', receipt_reference = $2 WHERE id = $1`, licenceID, reference)
		return err
	}
}

func insertLicence(ctx context.Context, tx *sql.Tx, accountID, product, status string, expiresAt time.Time, graceEnds *time.Time, reference string) error {
	id, err := newID()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO sesame_licences (id, account_id, product, status, source, expires_at, grace_ends_at, receipt_reference)
		VALUES ($1, $2, $3, $4, 'billing', $5, $6, $7)
	`, id, accountID, product, status, expiresAt, graceEnds, reference)
	return err
}
