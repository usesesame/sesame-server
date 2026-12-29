package admin

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"usesesame.app/backend/internal/maildir"
)

const (
	SendingLimitHourMax = 250
	SendingLimitDayMax  = 2000
	SendingLimitDaysMax = 90
	heldBackPageSize    = 100
	HeldBackPagesMax    = 1000
)

var OutgoingPauseHours = map[int]bool{1: true, 3: true, 12: true, 24: true}

var SendingLimitReasons = map[string]bool{"abuse": true, "account_takeover": true, "person_asked": true}

var (
	ErrUsualLimit       = errors.New("the limit equals the usual limit")
	ErrRaiseReason      = errors.New("a higher limit needs a request from the person")
	ErrRaiseWhilePaused = errors.New("a higher limit cannot be set while sending is paused")
)

type SendingLimitNews struct {
	Limit   maildir.RecipientLimits
	Lowered bool
	Until   time.Time
}

type SendingLimitChange struct {
	Limit      maildir.RecipientLimits
	Days       int
	Reason     string
	Source     string
	HasDetails bool
	StoredOnly bool
	Send       func(tx *sql.Tx, email string, news SendingLimitNews) error
}

type HeldBackPerson struct {
	AccountID    string     `json:"accountId"`
	Username     string     `json:"username,omitempty"`
	Email        string     `json:"email,omitempty"`
	Paused       bool       `json:"paused"`
	PausedReason string     `json:"pausedReason,omitempty"`
	PausedUntil  *time.Time `json:"pausedUntil,omitempty"`
	LimitUntil   *time.Time `json:"limitUntil,omitempty"`
}

func (s *Store) SetSendingLimit(ctx context.Context, actor Account, accountID, ipHash string, mail *maildir.Service, change SendingLimitChange) error {
	if change.Send == nil {
		return ErrNoticeRequired
	}
	detail := map[string]any{"hour": change.Limit.Hour, "day": change.Limit.Day, "reason": change.Reason, "source": change.Source, "hasDetails": change.HasDetails, "statementEmailed": false}
	return s.mutate(ctx, actor, "mail.limit.set", "account", accountID, ipHash, detail, func(tx *sql.Tx) error {
		current, err := lockRestriction(ctx, tx, MeasureMailPause, accountID)
		if err != nil {
			return err
		}
		sending, err := mail.SendingTx(ctx, tx, accountID)
		if err != nil {
			return err
		}
		lowered := change.Limit.Hour < sending.Usual.Hour || change.Limit.Day < sending.Usual.Day
		raised := change.Limit.Hour > sending.Usual.Hour || change.Limit.Day > sending.Usual.Day
		switch {
		case change.Limit == sending.Usual:
			return ErrUsualLimit
		case raised && change.Reason != "person_asked":
			return ErrRaiseReason
		case raised && current.active:
			return ErrRaiseWhilePaused
		}
		var until time.Time
		err = tx.QueryRowContext(ctx, `
			UPDATE sesame_mail_mailboxes
			SET outbound_limit_hour = $2, outbound_limit_day = $3, outbound_limit_set_at = statement_timestamp(),
				outbound_limit_until = statement_timestamp() + make_interval(days => $4), updated_at = statement_timestamp()
			WHERE account_id = $1
			RETURNING outbound_limit_until
		`, accountID, change.Limit.Hour, change.Limit.Day, change.Days).Scan(&until)
		if err != nil {
			return err
		}
		detail["lowered"] = lowered
		detail["usualHour"], detail["usualDay"] = sending.Usual.Hour, sending.Usual.Day
		detail["previousHour"], detail["previousDay"] = sending.Limit.Hour, sending.Limit.Day
		detail["endsAt"] = until.UTC().Format(time.RFC3339)
		news := SendingLimitNews{Limit: change.Limit, Lowered: lowered, Until: until.UTC()}
		return tellPerson(ctx, tx, accountID, detail, change.StoredOnly, func() error { return change.Send(tx, current.email, news) })
	})
}

func (s *Store) ClearSendingLimit(ctx context.Context, actor Account, accountID, ipHash string, storedOnly bool, send func(tx *sql.Tx, email string) error) error {
	if send == nil {
		return ErrNoticeRequired
	}
	detail := map[string]any{"statementEmailed": false}
	return s.mutate(ctx, actor, "mail.limit.clear", "account", accountID, ipHash, detail, func(tx *sql.Tx) error {
		current, err := lockRestriction(ctx, tx, MeasureMailPause, accountID)
		if err != nil {
			return err
		}
		var hour, day int64
		err = tx.QueryRowContext(ctx, `
			SELECT outbound_limit_hour, outbound_limit_day FROM sesame_mail_mailboxes
			WHERE account_id = $1 AND outbound_limit_until > statement_timestamp()
		`, accountID).Scan(&hour, &day)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		detail["previousHour"], detail["previousDay"] = hour, day
		if err := affected(tx.ExecContext(ctx, `
			UPDATE sesame_mail_mailboxes
			SET outbound_limit_hour = NULL, outbound_limit_day = NULL, outbound_limit_set_at = NULL, outbound_limit_until = NULL, updated_at = NOW()
			WHERE account_id = $1
		`, accountID)); err != nil {
			return err
		}
		return tellPerson(ctx, tx, accountID, detail, storedOnly, func() error { return send(tx, current.email) })
	})
}

func (s *Store) PauseOutgoingMail(ctx context.Context, actor Account, hours int, ipHash string) error {
	detail := map[string]any{"hours": hours}
	return s.mutate(ctx, actor, "mail.outgoing.pause", "mail", "", ipHash, detail, func(tx *sql.Tx) error {
		var started, ends time.Time
		err := tx.QueryRowContext(ctx, `
			INSERT INTO sesame_mail_outgoing_pause AS pause (single, started_at, set_at, ends_at)
			VALUES (TRUE, NOW(), NOW(), NOW() + make_interval(hours => $1))
			ON CONFLICT (single) DO UPDATE SET
				started_at = CASE WHEN pause.ends_at > NOW() THEN LEAST(pause.started_at, NOW()) ELSE NOW() END,
				set_at = NOW(), ends_at = EXCLUDED.ends_at
			RETURNING started_at, ends_at
		`, hours).Scan(&started, &ends)
		if err != nil {
			return err
		}
		detail["startedAt"], detail["endsAt"] = started.UTC().Format(time.RFC3339), ends.UTC().Format(time.RFC3339)
		return nil
	})
}

func (s *Store) ResumeOutgoingMail(ctx context.Context, actor Account, ipHash string) error {
	return s.mutate(ctx, actor, "mail.outgoing.resume", "mail", "", ipHash, map[string]any{}, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `DELETE FROM sesame_mail_outgoing_pause WHERE ends_at > statement_timestamp()`))
	})
}

func (s *Store) PeopleHeldBack(ctx context.Context, actor Account, page int, ipHash string) ([]HeldBackPerson, bool, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id, COALESCE(a.username, ''), COALESCE(a.email, ''), NOT m.outbound_enabled,
			CASE WHEN m.outbound_enabled THEN '' ELSE COALESCE(m.outbound_paused_reason, '') END,
			CASE WHEN m.outbound_paused_reason = $1 THEN m.outbound_paused_until END,
			CASE WHEN m.outbound_limit_until > NOW() THEN m.outbound_limit_until END
		FROM sesame_mail_mailboxes m
		JOIN sesame_accounts a ON a.id = m.account_id
		WHERE NOT m.outbound_enabled OR m.outbound_limit_until > NOW()
		ORDER BY m.outbound_enabled, COALESCE(m.outbound_paused_at, m.outbound_limit_set_at) DESC NULLS LAST, a.id
		LIMIT $2 OFFSET $3
	`, staffReasonPrefix+ReasonWithheld, heldBackPageSize+1, (page-1)*heldBackPageSize)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	people := []HeldBackPerson{}
	for rows.Next() {
		var person HeldBackPerson
		if err := rows.Scan(&person.AccountID, &person.Username, &person.Email, &person.Paused, &person.PausedReason, &person.PausedUntil, &person.LimitUntil); err != nil {
			return nil, false, err
		}
		people = append(people, person)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if err := rows.Close(); err != nil {
		return nil, false, err
	}
	if err := s.recordSearch(ctx, actor, "mail.people.list", "account", map[string]any{"page": page}, ipHash); err != nil {
		return nil, false, err
	}
	if len(people) > heldBackPageSize {
		return people[:heldBackPageSize], true, nil
	}
	return people, false, nil
}
