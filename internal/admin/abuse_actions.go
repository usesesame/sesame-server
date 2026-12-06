package admin

import (
	"context"
	"database/sql"
)

var MailOutboundPauseReasons = map[string]bool{"abuse": true, "account_takeover": true, "legal_order": true, "person_asked": true}

var WarningReasons = map[string]bool{"spam": true, "phishing": true, "malware": true, "harassment": true, "terms": true}

func (s *Store) SetMailOutboundPaused(ctx context.Context, actor Account, accountID string, paused bool, reason, ipHash string) error {
	action := "mail.outbound.resume"
	detail := map[string]any{"paused": paused}
	if paused {
		action = "mail.outbound.pause"
		detail["reason"] = reason
	}
	return s.mutate(ctx, actor, action, "account", accountID, ipHash, detail, func(tx *sql.Tx) error {
		var previous string
		err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(outbound_paused_reason, '')
			FROM sesame_mail_mailboxes
			WHERE account_id = $1
			FOR UPDATE
		`, accountID).Scan(&previous)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		detail["previous_reason"] = previous
		if paused {
			return affected(tx.ExecContext(ctx, `
				UPDATE sesame_mail_mailboxes
				SET outbound_enabled = FALSE, outbound_paused_reason = $2, outbound_paused_at = NOW(), updated_at = NOW()
				WHERE account_id = $1
			`, accountID, "staff_"+reason))
		}
		return affected(tx.ExecContext(ctx, `
			UPDATE sesame_mail_mailboxes
			SET outbound_enabled = TRUE, outbound_paused_reason = NULL, outbound_paused_at = NULL, outbound_resumed_at = NOW(), updated_at = NOW()
			WHERE account_id = $1
		`, accountID))
	})
}

func (s *Store) WarnUser(ctx context.Context, actor Account, accountID, reason, ipHash string, send func(tx *sql.Tx, email string) error) error {
	return s.mutate(ctx, actor, "user.warn", "account", accountID, ipHash, map[string]any{"reason": reason}, func(tx *sql.Tx) error {
		var email string
		err := tx.QueryRowContext(ctx, `SELECT email FROM sesame_accounts WHERE id = $1`, accountID).Scan(&email)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return send(tx, email)
	})
}
