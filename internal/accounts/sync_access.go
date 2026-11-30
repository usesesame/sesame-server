package accounts

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const SyncProduct = "sync"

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
	var verified bool
	err := s.db.QueryRowContext(ctx, `SELECT email_verified_at IS NOT NULL FROM sesame_accounts WHERE id = $1`, accountID).Scan(&verified)
	if errors.Is(err, sql.ErrNoRows) {
		return SyncAccess{}, ErrNotFound
	}
	if err != nil {
		return SyncAccess{}, err
	}
	if !verified {
		return SyncAccess{Denial: SyncDeniedEmailUnverified}, nil
	}
	now := time.Now().UTC()
	var live bool
	if err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM sesame_licences
			WHERE account_id = $1 AND product = $2 AND (
				(status = 'active' AND (expires_at IS NULL OR expires_at > $3)) OR
				(status = 'grace_period' AND grace_ends_at > $3)
			)
		)
	`, accountID, SyncProduct, now).Scan(&live); err != nil {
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
	`, accountID, SyncProduct).Scan(&paymentDue); err != nil {
		return SyncAccess{}, err
	}
	if paymentDue {
		return SyncAccess{Denial: SyncDeniedPaymentDue}, nil
	}
	return SyncAccess{Denial: SyncDeniedNoPlan}, nil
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
