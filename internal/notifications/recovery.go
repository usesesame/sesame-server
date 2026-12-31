package notifications

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/httpapi"
)

func contactBodyPurpose(id string) string {
	return "contact-code-body:" + id
}

func (o *PostgresOutbox) enqueueContact(ctx context.Context, tx *sql.Tx, message httpapi.AccountEmail) (string, error) {
	if message.Body == "" || message.ActionURL != "" || message.AccountID == "" || message.Discard {
		return "", errors.New("invalid contact confirmation")
	}
	var id string
	if err := tx.QueryRowContext(ctx, `
  SELECT delivery_id FROM sesame_contact_codes
  WHERE account_id=$1 AND email=$2 AND expires_at=$3
  FOR UPDATE`, message.AccountID, o.sealer.text.StoredAddress(message.To), message.ExpiresAt).Scan(&id); err != nil {
		return "", errors.New("missing contact challenge")
	}
	sealed, err := o.sealer.Seal(contactBodyPurpose(id), message.To, message.Body)
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `
   INSERT INTO sesame_email_outbox (id,kind,to_email,action_url,expires_at,subject)
   VALUES ($1,'contact-code',$2,$3,$4,$5)`, id, o.sealer.text.StoredAddress(message.To), sealed, message.ExpiresAt, message.Subject)
	if err != nil {
		return "", err
	}
	return id, nil
}

type RecoveryState struct {
	Pending   bool
	Suspended bool
	Statement *accounts.Notice
}

func (o *PostgresOutbox) RecoveryPending(ctx context.Context, item OutboxItem, action string) (RecoveryState, error) {
	var hash []byte
	switch item.Kind {
	case "contact-code":
	case "recover-password":
		_, encoded, ok := strings.Cut(action, "#token=")
		token, err := url.QueryUnescape(encoded)
		if !ok || err != nil || token == "" {
			return RecoveryState{}, errors.New("invalid reset link")
		}
		hash = accounts.HashSessionToken(token)
	default:
		return RecoveryState{}, errors.New("unexpected recovery message")
	}
	var pending bool
	var suspendedAccount sql.NullString
	err := o.db.QueryRowContext(ctx, `
  WITH claim AS (
   SELECT id, expires_at > now() AND CASE WHEN kind='contact-code' THEN EXISTS (
     SELECT 1 FROM sesame_contact_codes c JOIN sesame_accounts a ON a.id=c.account_id
     WHERE c.delivery_id=m.id AND c.email=m.to_email AND c.expires_at>now()
       AND c.security_generation=a.security_generation AND a.suspended_at IS NULL
   ) ELSE EXISTS (
     SELECT 1 FROM sesame_account_tokens t JOIN sesame_accounts a ON a.id=t.account_id
     WHERE t.token_hash=$3 AND t.purpose=$4 AND t.expires_at>now() AND t.used_at IS NULL
       AND a.email=m.to_email
       AND (a.username IS NULL OR a.email_verified_at IS NOT NULL)
   ) END AS valid, (
     SELECT a.id FROM sesame_account_tokens t JOIN sesame_accounts a ON a.id=t.account_id
     WHERE t.token_hash=$3 AND t.purpose=$4 AND a.suspended_at IS NOT NULL
   ) AS suspended_account
   FROM sesame_email_outbox m
   WHERE id=$1 AND status='processing' AND lease_until=$2 AND lease_until>now()
   FOR UPDATE
  ), retired AS (
   DELETE FROM sesame_email_outbox m USING claim WHERE m.id=claim.id AND NOT claim.valid
  )
  SELECT valid, suspended_account FROM claim`, item.ID, item.LeaseUntil, hash, accounts.TokenRecoverPassword).Scan(&pending, &suspendedAccount)
	if errors.Is(err, sql.ErrNoRows) {
		return RecoveryState{}, nil
	}
	if err != nil || !pending || !suspendedAccount.Valid {
		return RecoveryState{Pending: pending}, err
	}
	statement, err := accounts.SuspensionStatement(ctx, o.db, o.sealer.text, suspendedAccount.String)
	return RecoveryState{Pending: true, Suspended: true, Statement: statement}, err
}
