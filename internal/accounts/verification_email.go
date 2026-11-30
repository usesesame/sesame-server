package accounts

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type VerificationEmailState string

const (
	VerificationEmailNone    VerificationEmailState = "none"
	VerificationEmailWaiting VerificationEmailState = "waiting"
	VerificationEmailSent    VerificationEmailState = "sent"
	VerificationEmailDelayed VerificationEmailState = "delayed"
	VerificationEmailFailed  VerificationEmailState = "failed"
)

type VerificationEmailDelivery struct {
	State         VerificationEmailState `json:"state"`
	LastAttemptAt *time.Time             `json:"lastAttemptAt,omitempty"`
}

type VerificationEmailStore interface {
	VerificationEmailDelivery(ctx context.Context, accountID string) (VerificationEmailDelivery, error)
}

var _ VerificationEmailStore = (*PostgresStore)(nil)

const verificationEmailDeliveryQuery = `
	SELECT outbox.status, outbox.attempts, outbox.updated_at
	FROM sesame_accounts AS account
	JOIN sesame_email_outbox AS outbox
	  ON outbox.kind = 'verify-email'
	 AND outbox.to_email = account.email
	 AND outbox.created_at >= account.created_at
	WHERE account.id = $1
	ORDER BY outbox.created_at DESC, outbox.id DESC
	LIMIT 1`

func (s *PostgresStore) VerificationEmailDelivery(ctx context.Context, accountID string) (VerificationEmailDelivery, error) {
	var status string
	var attempts int
	var updatedAt time.Time
	err := s.db.QueryRowContext(ctx, verificationEmailDeliveryQuery, accountID).Scan(&status, &attempts, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return VerificationEmailDelivery{State: VerificationEmailNone}, nil
	}
	if err != nil {
		return VerificationEmailDelivery{}, err
	}
	delivery := VerificationEmailDelivery{}
	if attempts > 0 {
		attemptedAt := updatedAt.UTC()
		delivery.LastAttemptAt = &attemptedAt
	}
	switch {
	case status == "delivered":
		delivery.State = VerificationEmailSent
	case status == "failed":
		delivery.State = VerificationEmailFailed
	case attempts > 0:
		delivery.State = VerificationEmailDelayed
	default:
		delivery.State = VerificationEmailWaiting
	}
	return delivery, nil
}
