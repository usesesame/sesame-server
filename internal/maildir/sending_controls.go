package maildir

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type Sending struct {
	Usual  RecipientLimits `json:"usual"`
	Limit  RecipientLimits `json:"limit"`
	Sent   RecipientLimits `json:"sent"`
	EndsAt *time.Time      `json:"endsAt,omitempty"`
}

type OutgoingPause struct {
	StartedAt time.Time `json:"startedAt"`
	EndsAt    time.Time `json:"endsAt"`
}

type sendingRow struct {
	enabled   bool
	resumedAt sql.NullTime
	hour, day sql.NullInt64
	setAt     sql.NullTime
	endsAt    sql.NullTime
}

const sendingColumns = `outbound_enabled, outbound_resumed_at, outbound_limit_hour, outbound_limit_day, outbound_limit_set_at, outbound_limit_until`

func (row *sendingRow) targets() []any {
	return []any{&row.enabled, &row.resumedAt, &row.hour, &row.day, &row.setAt, &row.endsAt}
}

func (row *sendingRow) limit(usual RecipientLimits, now time.Time) (RecipientLimits, *time.Time) {
	if !row.endsAt.Valid || !row.endsAt.Time.After(now) {
		return usual, nil
	}
	own := RecipientLimits{Hour: row.hour.Int64, Day: row.day.Int64}
	if row.resumedAt.Valid && !row.resumedAt.Time.Before(row.setAt.Time) {
		own = RecipientLimits{Hour: min(own.Hour, usual.Hour), Day: min(own.Day, usual.Day)}
	}
	endsAt := row.endsAt.Time.UTC()
	return own, &endsAt
}

func (s *Service) sending(ctx context.Context, q queryRower, mailboxID string, account accountState, row sendingRow, now time.Time) (Sending, error) {
	established := now.Sub(account.CreatedAt) >= establishedAge && (!row.resumedAt.Valid || now.Sub(row.resumedAt.Time) >= establishedAge)
	state := Sending{Usual: s.cfg.SendingLimits.forAccount(account.PaidMail, established)}
	state.Limit, state.EndsAt = row.limit(state.Usual, now)
	if err := q.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(recipient_count) FILTER (WHERE occurred_at > $2), 0)::BIGINT,
			COALESCE(SUM(recipient_count), 0)::BIGINT
		FROM sesame_mail_outbound_events
		WHERE mailbox_id = $1 AND event_type = 'sent' AND occurred_at > $3
	`, mailboxID, now.Add(-time.Hour), now.Add(-24*time.Hour)).Scan(&state.Sent.Hour, &state.Sent.Day); err != nil {
		return Sending{}, fmt.Errorf("sum outbound recipients: %w", err)
	}
	return state, nil
}

func (s *Service) accountSending(ctx context.Context, q queryRower, accountID string) (Sending, error) {
	now := s.now()
	var mailboxID string
	var row sendingRow
	err := q.QueryRowContext(ctx, `SELECT id, `+sendingColumns+` FROM sesame_mail_mailboxes WHERE account_id = $1`, accountID).
		Scan(append([]any{&mailboxID}, row.targets()...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return Sending{}, ErrNotFound
	}
	if err != nil {
		return Sending{}, fmt.Errorf("load sending state: %w", err)
	}
	account, err := s.loadAccountState(ctx, q, accountID, now)
	if err != nil {
		return Sending{}, err
	}
	return s.sending(ctx, q, mailboxID, account, row, now)
}

func (s *Service) Sending(ctx context.Context, accountID string) (Sending, error) {
	return s.accountSending(ctx, s.db, accountID)
}

func (s *Service) SendingTx(ctx context.Context, tx *sql.Tx, accountID string) (Sending, error) {
	return s.accountSending(ctx, tx, accountID)
}

func (s *Service) OutgoingPause(ctx context.Context) (*OutgoingPause, error) {
	return outgoingPause(ctx, s.db, s.now())
}

func outgoingPause(ctx context.Context, q queryRower, now time.Time) (*OutgoingPause, error) {
	var pause OutgoingPause
	err := q.QueryRowContext(ctx, `SELECT started_at, ends_at FROM sesame_mail_outgoing_pause WHERE ends_at > $1`, now).Scan(&pause.StartedAt, &pause.EndsAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load the pause on outgoing mail: %w", err)
	}
	pause.StartedAt, pause.EndsAt = pause.StartedAt.UTC(), pause.EndsAt.UTC()
	return &pause, nil
}
