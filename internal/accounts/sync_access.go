package accounts

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	SyncProduct = "sync"
	MailProduct = "mail"
)

type SyncDenial string

const (
	SyncDeniedNoPlan          SyncDenial = "no_plan"
	SyncDeniedPaymentDue      SyncDenial = "payment_due"
	SyncDeniedEmailUnverified SyncDenial = "email_unverified"
)

type SyncAccess struct {
	Allowed bool
	Denial  SyncDenial
}

func (s *PostgresStore) SyncAccess(ctx context.Context, accountID string) (SyncAccess, error) {
	return s.ProductAccess(ctx, accountID, SyncProduct)
}

func (s *PostgresStore) ProductAccess(ctx context.Context, accountID, product string) (SyncAccess, error) {
	var verified, suspended bool
	err := s.db.QueryRowContext(ctx, `SELECT email_verified_at IS NOT NULL, suspended_at IS NOT NULL FROM sesame_accounts WHERE id = $1`, accountID).Scan(&verified, &suspended)
	if errors.Is(err, sql.ErrNoRows) {
		return SyncAccess{}, ErrNotFound
	}
	if err != nil {
		return SyncAccess{}, err
	}
	if !verified {
		return SyncAccess{Denial: SyncDeniedEmailUnverified}, nil
	}
	if suspended {
		return SyncAccess{Denial: SyncDeniedNoPlan}, nil
	}
	now := time.Now().UTC()
	var live bool
	if err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM sesame_licences
			WHERE account_id = $1 AND product = $2 AND `+liveLicenceCondition("$3")+`
		)
	`, accountID, product, now).Scan(&live); err != nil {
		return SyncAccess{}, err
	}
	if live {
		return SyncAccess{Allowed: true}, nil
	}
	var paymentDue bool
	if err := s.db.QueryRowContext(ctx, `
		WITH newest AS (
			SELECT id, status FROM sesame_licences
			WHERE account_id = $1 AND product = $2 AND source = 'billing'
			ORDER BY issued_at DESC, updated_at DESC, id DESC
			LIMIT 1
		)
		SELECT EXISTS (
			SELECT 1 FROM newest WHERE status = 'grace_period'
		) OR EXISTS (
			SELECT 1 FROM newest
			WHERE newest.status = 'expired' AND (
				SELECT event.from_status FROM sesame_entitlement_events AS event
				WHERE event.licence_id = newest.id AND event.to_status = 'expired'
				ORDER BY event.id DESC LIMIT 1
			) = 'grace_period'
		)
	`, accountID, product).Scan(&paymentDue); err != nil {
		return SyncAccess{}, err
	}
	if paymentDue {
		return SyncAccess{Denial: SyncDeniedPaymentDue}, nil
	}
	return SyncAccess{Denial: SyncDeniedNoPlan}, nil
}

func (s *PostgresStore) ActiveProducts(ctx context.Context, accountID string) ([]string, error) {
	var verified, suspended bool
	err := s.db.QueryRowContext(ctx, `SELECT email_verified_at IS NOT NULL, suspended_at IS NOT NULL FROM sesame_accounts WHERE id = $1`, accountID).Scan(&verified, &suspended)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !verified || suspended {
		return []string{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT product FROM sesame_licences
		WHERE account_id = $1 AND `+liveLicenceCondition("$2")+`
		ORDER BY product ASC
	`, accountID, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	products := []string{}
	for rows.Next() {
		var product string
		if err := rows.Scan(&product); err != nil {
			return nil, err
		}
		products = append(products, product)
	}
	return products, rows.Err()
}

func (s *PostgresStore) GrantedSyncLicence(ctx context.Context, accountID string) (bool, *time.Time, error) {
	var expires sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT expires_at FROM sesame_licences
		WHERE account_id = $1 AND product = $2 AND source <> 'billing'
			AND status = 'active' AND (expires_at IS NULL OR expires_at > $3)
		ORDER BY expires_at DESC NULLS FIRST
		LIMIT 1
	`, accountID, SyncProduct, time.Now().UTC()).Scan(&expires)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	if !expires.Valid {
		return true, nil, nil
	}
	value := expires.Time.UTC()
	return true, &value, nil
}
