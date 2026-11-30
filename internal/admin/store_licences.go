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
			WHERE account_id = $1 AND product = $2 AND source IN ('manual', 'refund') AND status IN ('pending', 'active', 'grace_period')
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

type KeptLicence struct {
	Until *time.Time
}

func (s *Store) RecordBillingRefundTx(ctx context.Context, tx *sql.Tx, actor Account, accountID string, refund BillingRefund, ipHash string) (KeptLicence, error) {
	detail := map[string]any{
		"action": refund.Action, "reason": refund.Reason, "amountMinor": refund.AmountMinor, "currency": refund.Currency,
		"invoiceId": refund.InvoiceID, "subscriptionId": refund.SubscriptionID, "refundsPaidSince": refund.Since.UTC().Format(time.RFC3339),
	}
	var kept KeptLicence
	if refund.KeepUntil.IsZero() {
		if err := endRefundLicences(ctx, tx, accountID, "admin_refund_end", "admin:"+actor.ID); err != nil {
			return KeptLicence{}, err
		}
	} else {
		end, err := keepRefundLicenceUntil(ctx, tx, actor, accountID, refund.KeepUntil.UTC())
		if err != nil {
			return KeptLicence{}, err
		}
		kept.Until = &end
		detail["keepUntil"] = end.UTC().Format(time.RFC3339)
	}
	return kept, insertAudit(ctx, tx, actor, "user.billing.refund", "account", accountID, detail, ipHash)
}

func (s *Store) EndRefundLicencesTx(ctx context.Context, tx *sql.Tx, accountID string) error {
	return endRefundLicences(ctx, tx, accountID, "withdrawal", "withdrawal")
}

func endRefundLicences(ctx context.Context, tx *sql.Tx, accountID, reason, reference string) error {
	if _, err := tx.ExecContext(ctx, `SELECT set_config('sesame.entitlement_reason', $1, true)`, reason); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE sesame_licences SET status = 'revoked', receipt_reference = $3
		WHERE account_id = $1 AND product = $2 AND source = 'refund' AND status IN ('pending', 'active', 'grace_period')
	`, accountID, syncProduct, reference)
	return err
}

func keepRefundLicenceUntil(ctx context.Context, tx *sql.Tx, actor Account, accountID string, until time.Time) (time.Time, error) {
	if err := lockAccountForLicence(ctx, tx, accountID); err != nil {
		return time.Time{}, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('sesame.entitlement_reason', 'admin_refund_keep', true)`); err != nil {
		return time.Time{}, err
	}
	var licenceID string
	var expiresAt sql.NullTime
	err := tx.QueryRowContext(ctx, `
		SELECT id, expires_at FROM sesame_licences
		WHERE account_id = $1 AND product = $2 AND source = 'refund' AND status IN ('pending', 'active', 'grace_period')
		FOR UPDATE
	`, accountID, syncProduct).Scan(&licenceID, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		id, idErr := newID()
		if idErr != nil {
			return time.Time{}, idErr
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO sesame_licences (id, account_id, product, status, source, expires_at, receipt_reference)
			VALUES ($1, $2, $3, 'active', 'refund', $4, $5)
		`, id, accountID, syncProduct, until, "admin:"+actor.ID)
		return until, err
	}
	if err != nil {
		return time.Time{}, err
	}
	if expiresAt.Valid && !expiresAt.Time.Before(until) {
		return expiresAt.Time.UTC(), nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE sesame_licences SET expires_at = $2, receipt_reference = $3 WHERE id = $1`, licenceID, until, "admin:"+actor.ID)
	return until, err
}
