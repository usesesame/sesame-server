package admin

import (
	"context"
	"database/sql"
	"errors"
)

var (
	ErrNotAbuseTicket          = errors.New("ticket is not an abuse report")
	ErrTicketClosed            = errors.New("ticket is closed")
	ErrDecisionAlreadyRecorded = errors.New("abuse decision already recorded")
	ErrReportNotHeld           = errors.New("abuse report is not held")
)

var MailOutboundPauseReasons = map[string]bool{"abuse": true, "account_takeover": true, "legal_order": true, "person_asked": true}

var WarningReasons = map[string]bool{"spam": true, "phishing": true, "malware": true, "harassment": true, "terms": true}

var AbuseDecisionOutcomes = map[string]bool{"action_taken": true, "no_action": true, "referred": true}

type RestrictionNotice struct {
	Source     string
	HasDetails bool
	Send       func(tx *sql.Tx, email string) error
}

func (s *Store) SetMailOutboundPaused(ctx context.Context, actor Account, accountID string, paused bool, reason, ipHash string) error {
	return s.SetMailOutboundPausedWithNotice(ctx, actor, accountID, paused, reason, ipHash, RestrictionNotice{})
}

func (s *Store) SetMailOutboundPausedWithNotice(ctx context.Context, actor Account, accountID string, paused bool, reason, ipHash string, notice RestrictionNotice) error {
	action := "mail.outbound.resume"
	detail := map[string]any{"paused": paused}
	if paused {
		action = "mail.outbound.pause"
		detail["reason"] = reason
		if notice.Source != "" {
			detail["source"] = notice.Source
		}
		detail["hasDetails"] = notice.HasDetails
		detail["statementEmailed"] = false
	}
	return s.mutate(ctx, actor, action, "account", accountID, ipHash, detail, func(tx *sql.Tx) error {
		var currentlyEnabled bool
		var previous, email string
		err := tx.QueryRowContext(ctx, `
			SELECT m.outbound_enabled, COALESCE(m.outbound_paused_reason, ''), COALESCE(a.email, '')
			FROM sesame_mail_mailboxes m
			JOIN sesame_accounts a ON a.id = m.account_id
			WHERE m.account_id = $1
			FOR UPDATE OF m
		`, accountID).Scan(&currentlyEnabled, &previous, &email)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		detail["previous_reason"] = previous
		if paused {
			staffReason := "staff_" + reason
			alreadyPausedSameReason := !currentlyEnabled && previous == staffReason
			if err := affected(tx.ExecContext(ctx, `
				UPDATE sesame_mail_mailboxes
				SET outbound_enabled = FALSE, outbound_paused_reason = $2, outbound_paused_at = NOW(), updated_at = NOW()
				WHERE account_id = $1
			`, accountID, staffReason)); err != nil {
				return err
			}
			if notice.Send != nil && !alreadyPausedSameReason {
				detail["statementEmailed"] = true
				return notice.Send(tx, email)
			}
			return nil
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
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(email, '') FROM sesame_accounts WHERE id = $1`, accountID).Scan(&email)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return send(tx, email)
	})
}

func (s *Store) RecordAbuseDecision(ctx context.Context, actor Account, ticketID, outcome, body string, summaryRunes int, send func(tx *sql.Tx, email, messageID string) error, ipHash string) (TicketDetail, bool, error) {
	msgID, err := newID()
	if err != nil {
		return TicketDetail{}, false, err
	}
	detail := map[string]any{
		"outcome":       outcome,
		"summaryLength": summaryRunes,
	}
	var emailSent bool
	err = s.mutate(ctx, actor, "ticket.abuse_decision", "ticket", ticketID, ipHash, detail, func(tx *sql.Tx) error {
		var category, status, requesterEmail string
		var existingOutcome sql.NullString
		if err := tx.QueryRowContext(ctx, `
			SELECT category, status, email, abuse_decision_outcome
			FROM sesame_support_requests
			WHERE id = $1
			FOR UPDATE
		`, ticketID).Scan(&category, &status, &requesterEmail, &existingOutcome); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if category != string(CategoryAbuse) {
			return ErrNotAbuseTicket
		}
		if status == string(TicketClosed) {
			return ErrTicketClosed
		}
		if existingOutcome.Valid {
			return ErrDecisionAlreadyRecorded
		}
		hasEmail := requesterEmail != ""
		willSend := hasEmail && send != nil
		detail["hasEmail"] = hasEmail
		detail["emailSent"] = willSend
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sesame_support_messages (id, ticket_id, author_role, admin_id, admin_email, body, sent_via_email)
			VALUES ($1, $2, 'staff', $3, $4, $5, $6)
		`, msgID, ticketID, actor.ID, actor.Email, body, willSend); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE sesame_support_requests
			SET updated_at = NOW(),
			    first_response_at = COALESCE(first_response_at, NOW()),
			    abuse_decision_outcome = $2,
			    abuse_decided_at = NOW()
			WHERE id = $1
		`, ticketID, outcome); err != nil {
			return err
		}
		if willSend {
			if err := send(tx, requesterEmail, msgID); err != nil {
				return err
			}
			emailSent = true
		}
		return nil
	})
	if err != nil {
		return TicketDetail{}, false, err
	}
	ticket, err := s.Ticket(ctx, ticketID)
	if err != nil {
		return TicketDetail{}, false, err
	}
	return ticket, emailSent, nil
}

func (s *Store) ReleaseReferredReport(ctx context.Context, actor Account, ticketID, ipHash string) error {
	return s.mutate(ctx, actor, "ticket.abuse_release", "ticket", ticketID, ipHash, map[string]any{}, func(tx *sql.Tx) error {
		var held bool
		err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(abuse_decision_outcome, '') = 'referred' AND abuse_released_at IS NULL
			FROM sesame_support_requests
			WHERE id = $1
			FOR UPDATE
		`, ticketID).Scan(&held)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !held {
			return ErrReportNotHeld
		}
		return affected(tx.ExecContext(ctx, `
			UPDATE sesame_support_requests SET abuse_released_at = NOW(), updated_at = NOW() WHERE id = $1
		`, ticketID))
	})
}
