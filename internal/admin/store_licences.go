package admin

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const syncProduct = "sync"

func (s *Store) GrantSyncLicence(ctx context.Context, actor Account, accountID string, expiresAt *time.Time, ipHash string) error {
	detail := map[string]any{"product": syncProduct}
	if expiresAt != nil {
		detail["expiresAt"] = expiresAt.UTC().Format(time.RFC3339)
	}
	return s.mutate(ctx, actor, "user.sync_licence.grant", "account", accountID, ipHash, detail, func(tx *sql.Tx) error {
		if err := lockAccountForLicence(ctx, tx, accountID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `SELECT set_config('sesame.entitlement_reason', 'admin_grant', true)`); err != nil {
			return err
		}
		var licenceID string
		err := tx.QueryRowContext(ctx, `
			SELECT id FROM sesame_licences
			WHERE account_id = $1 AND product = $2 AND source = 'manual' AND status IN ('pending', 'active', 'grace_period')
			FOR UPDATE
		`, accountID, syncProduct).Scan(&licenceID)
		if errors.Is(err, sql.ErrNoRows) {
			id, idErr := newID()
			if idErr != nil {
				return idErr
			}
			_, err = tx.ExecContext(ctx, `
				INSERT INTO sesame_licences (id, account_id, product, status, source, expires_at, receipt_reference)
				VALUES ($1, $2, $3, 'active', 'manual', $4, $5)
			`, id, accountID, syncProduct, expiresAt, "admin:"+actor.ID)
			return err
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE sesame_licences SET status = 'active', expires_at = $2, receipt_reference = $3 WHERE id = $1
		`, licenceID, expiresAt, "admin:"+actor.ID)
		return err
	})
}

func (s *Store) EndSyncLicence(ctx context.Context, actor Account, accountID, ipHash string) error {
	return s.mutate(ctx, actor, "user.sync_licence.end", "account", accountID, ipHash, map[string]any{"product": syncProduct}, func(tx *sql.Tx) error {
		if err := lockAccountForLicence(ctx, tx, accountID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `SELECT set_config('sesame.entitlement_reason', 'admin_end', true)`); err != nil {
			return err
		}
		return affected(tx.ExecContext(ctx, `
			UPDATE sesame_licences SET status = 'revoked', receipt_reference = $3
			WHERE account_id = $1 AND product = $2 AND source = 'manual' AND status IN ('pending', 'active', 'grace_period')
		`, accountID, syncProduct, "admin:"+actor.ID))
	})
}

func lockAccountForLicence(ctx context.Context, tx *sql.Tx, accountID string) error {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT id FROM sesame_accounts WHERE id = $1 FOR KEY SHARE`, accountID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func (s *Store) syncLicences(ctx context.Context, accountID string) ([]UserLicence, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, product, source, status, issued_at, expires_at, grace_ends_at
		FROM sesame_licences
		WHERE account_id = $1 AND product = $2
		ORDER BY CASE WHEN status IN ('pending', 'active', 'grace_period') THEN 0 ELSE 1 END, issued_at DESC
		LIMIT 20
	`, accountID, syncProduct)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	licences := []UserLicence{}
	for rows.Next() {
		var licence UserLicence
		var expiresAt, graceEndsAt sql.NullTime
		if err := rows.Scan(&licence.ID, &licence.Product, &licence.Source, &licence.Status, &licence.IssuedAt, &expiresAt, &graceEndsAt); err != nil {
			return nil, err
		}
		if expiresAt.Valid {
			value := expiresAt.Time.UTC()
			licence.ExpiresAt = &value
		}
		if graceEndsAt.Valid {
			value := graceEndsAt.Time.UTC()
			licence.GraceEndsAt = &value
		}
		licences = append(licences, licence)
	}
	return licences, rows.Err()
}

type BillingRefund struct {
	Action         string
	AmountMinor    int64
	Currency       string
	KeepUntil      time.Time
	Reason         string
	InvoiceID      string
	SubscriptionID string
	Since          time.Time
}

const refundKeepReference = "refund_keep:"

type KeptLicence struct {
	Until *time.Time
	NoEnd bool
}

func (s *Store) RecordBillingRefundTx(ctx context.Context, tx *sql.Tx, actor Account, accountID string, refund BillingRefund, ipHash string) (KeptLicence, error) {
	detail := map[string]any{
		"action": refund.Action, "reason": refund.Reason, "amountMinor": refund.AmountMinor, "currency": refund.Currency,
		"invoiceId": refund.InvoiceID, "subscriptionId": refund.SubscriptionID, "refundsPaidSince": refund.Since.UTC().Format(time.RFC3339),
	}
	var kept KeptLicence
	if !refund.KeepUntil.IsZero() {
		licenceID, end, previous, changed, err := keepSyncLicenceUntil(ctx, tx, actor, accountID, refund.KeepUntil.UTC())
		if err != nil {
			return KeptLicence{}, err
		}
		if end == nil {
			kept.NoEnd = true
			detail["keepUntil"] = "no end"
		} else {
			kept.Until = end
			detail["keepUntil"] = end.UTC().Format(time.RFC3339)
		}
		if changed {
			if _, err := tx.ExecContext(ctx, `UPDATE sesame_billing_admin_refunds SET kept_licence_id = $2, kept_previous_end = $3 WHERE provider_invoice_id = $1`, refund.InvoiceID, licenceID, previous); err != nil {
				return KeptLicence{}, err
			}
		}
	}
	return kept, insertAudit(ctx, tx, actor, "user.billing.refund", "account", accountID, detail, ipHash)
}

func (s *Store) EndRefundKeepLicencesTx(ctx context.Context, tx *sql.Tx, accountID string) error {
	if _, err := tx.ExecContext(ctx, `SELECT set_config('sesame.entitlement_reason', 'withdrawal', true)`); err != nil {
		return err
	}
	var licenceID string
	var previous sql.NullTime
	err := tx.QueryRowContext(ctx, `
		SELECT refund.kept_licence_id, refund.kept_previous_end
		FROM sesame_billing_admin_refunds AS refund
		JOIN sesame_licences AS licence ON licence.id = refund.kept_licence_id
		WHERE refund.account_id = $1 AND licence.status IN ('pending', 'active', 'grace_period') AND licence.receipt_reference LIKE $2
		ORDER BY refund.created_at ASC
		LIMIT 1
		FOR UPDATE OF licence
	`, accountID, refundKeepReference+"%").Scan(&licenceID, &previous)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if previous.Valid && previous.Time.After(time.Now().UTC()) {
		_, err = tx.ExecContext(ctx, `UPDATE sesame_licences SET expires_at = $2, receipt_reference = 'admin:restored-after-withdrawal' WHERE id = $1`, licenceID, previous.Time)
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sesame_licences SET status = 'revoked' WHERE id = $1`, licenceID)
	return err
}

func keepSyncLicenceUntil(ctx context.Context, tx *sql.Tx, actor Account, accountID string, until time.Time) (string, *time.Time, *time.Time, bool, error) {
	if err := lockAccountForLicence(ctx, tx, accountID); err != nil {
		return "", nil, nil, false, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('sesame.entitlement_reason', 'admin_refund_keep', true)`); err != nil {
		return "", nil, nil, false, err
	}
	var licenceID string
	var expiresAt sql.NullTime
	err := tx.QueryRowContext(ctx, `
		SELECT id, expires_at FROM sesame_licences
		WHERE account_id = $1 AND product = $2 AND source = 'manual' AND status IN ('pending', 'active', 'grace_period')
		FOR UPDATE
	`, accountID, syncProduct).Scan(&licenceID, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		id, idErr := newID()
		if idErr != nil {
			return "", nil, nil, false, idErr
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO sesame_licences (id, account_id, product, status, source, expires_at, receipt_reference)
			VALUES ($1, $2, $3, 'active', 'manual', $4, $5)
		`, id, accountID, syncProduct, until, refundKeepReference+actor.ID)
		return id, &until, nil, true, err
	}
	if err != nil {
		return "", nil, nil, false, err
	}
	if !expiresAt.Valid {
		return licenceID, nil, nil, false, nil
	}
	if !expiresAt.Time.Before(until) {
		end := expiresAt.Time.UTC()
		return licenceID, &end, nil, false, nil
	}
	previous := expiresAt.Time.UTC()
	_, err = tx.ExecContext(ctx, `UPDATE sesame_licences SET expires_at = $2, receipt_reference = $3 WHERE id = $1`, licenceID, until, refundKeepReference+actor.ID)
	return licenceID, &until, &previous, true, err
}
