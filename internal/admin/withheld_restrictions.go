package admin

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	ReasonWithheld        = "reason_withheld"
	WithheldFirstLimit    = 48 * time.Hour
	WithheldExtraLimit    = 30 * 24 * time.Hour
	staffReasonPrefix     = "staff_"
	retiredReason         = "legal_order"
	endedRestrictionLimit = 5 * time.Second
)

type Measure string

const (
	MeasureSuspension Measure = "account_suspend"
	MeasureMailPause  Measure = "mail_outbound_pause"
)

var (
	ErrOwnerOnly           = errors.New("only the owner can set, change, extend or lift this restriction")
	ErrRestrictionEnd      = errors.New("the end of the restriction is out of range")
	ErrRestrictionActive   = errors.New("another restriction is already active")
	ErrNoWithheldToExtend  = errors.New("no restriction without a reason is active")
	ErrNoticeRequired      = errors.New("the person cannot be told about the restriction")
	errRestrictionNotEnded = errors.New("the restriction has not ended")
)

var SuspendReasons = map[string]bool{"abuse": true, "account_takeover": true, "payment_fraud": true, ReasonWithheld: true, "person_asked": true}

var MailOutboundPauseReasons = map[string]bool{"abuse": true, "account_takeover": true, ReasonWithheld: true, "person_asked": true}

type RestrictionTeller func(ctx context.Context, tx *sql.Tx, accountID string, measure Measure) error

type restriction struct {
	active bool
	reason string
	stored string
	until  sql.NullTime
	email  string
}

func (r restriction) withheld() bool {
	return r.active && r.reason == ReasonWithheld
}

type restrictionSQL struct {
	lock       string
	lift       string
	extend     string
	due        string
	liftAction string
	moreAction string
}

var restrictionQueries = map[Measure]restrictionSQL{
	MeasureSuspension: {
		lock: `
			SELECT suspended_at IS NOT NULL, COALESCE(suspended_reason, ''), suspended_until, COALESCE(email, '')
			FROM sesame_accounts WHERE id = $1 FOR UPDATE`,
		lift: `
			UPDATE sesame_accounts
			SET suspended_at = NULL, suspended_reason = NULL, suspended_until = NULL
			WHERE id = $1`,
		extend:     `UPDATE sesame_accounts SET suspended_until = $2 WHERE id = $1`,
		due:        `SELECT id FROM sesame_accounts WHERE suspended_reason = '` + ReasonWithheld + `' AND suspended_until <= $1 ORDER BY suspended_until, id`,
		liftAction: "user.unsuspend",
		moreAction: "user.suspend.extend",
	},
	MeasureMailPause: {
		lock: `
			SELECT NOT m.outbound_enabled, COALESCE(m.outbound_paused_reason, ''), m.outbound_paused_until, COALESCE(a.email, '')
			FROM sesame_mail_mailboxes m
			JOIN sesame_accounts a ON a.id = m.account_id
			WHERE m.account_id = $1 FOR UPDATE OF m`,
		lift: `
			UPDATE sesame_mail_mailboxes
			SET outbound_enabled = TRUE, outbound_paused_reason = NULL, outbound_paused_at = NULL,
				outbound_paused_until = NULL, outbound_resumed_at = NOW(), updated_at = NOW()
			WHERE account_id = $1`,
		extend:     `UPDATE sesame_mail_mailboxes SET outbound_paused_until = $2, updated_at = NOW() WHERE account_id = $1`,
		due:        `SELECT account_id FROM sesame_mail_mailboxes WHERE outbound_paused_reason = '` + staffReasonPrefix + ReasonWithheld + `' AND outbound_paused_until <= $1 ORDER BY outbound_paused_until, account_id`,
		liftAction: "mail.outbound.resume",
		moreAction: "mail.outbound.extend",
	},
}

func lockRestriction(ctx context.Context, tx *sql.Tx, measure Measure, accountID string) (restriction, error) {
	var current restriction
	err := tx.QueryRowContext(ctx, restrictionQueries[measure].lock, accountID).Scan(&current.active, &current.stored, &current.until, &current.email)
	if errors.Is(err, sql.ErrNoRows) {
		return restriction{}, ErrNotFound
	}
	current.reason = strings.TrimPrefix(current.stored, staffReasonPrefix)
	return current, err
}

func checkRestrictionChange(actor Account, current restriction, reason string, notice RestrictionNotice, now time.Time) error {
	if (current.withheld() || reason == ReasonWithheld) && actor.Role != RoleSuper {
		return ErrOwnerOnly
	}
	if reason != ReasonWithheld {
		return nil
	}
	if current.active {
		return ErrRestrictionActive
	}
	if notice.Send == nil {
		return ErrNoticeRequired
	}
	return checkRestrictionEnd(notice.Until, now, WithheldFirstLimit)
}

func checkRestrictionEnd(until, now time.Time, limit time.Duration) error {
	if !until.After(now) || until.After(now.Add(limit)) {
		return ErrRestrictionEnd
	}
	return nil
}

func restrictionUntil(reason string, notice RestrictionNotice) sql.NullTime {
	return sql.NullTime{Time: notice.Until.UTC(), Valid: reason == ReasonWithheld}
}

func liftRestriction(ctx context.Context, tx *sql.Tx, measure Measure, accountID string, current restriction, detail map[string]any, notice RestrictionNotice) error {
	if err := affected(tx.ExecContext(ctx, restrictionQueries[measure].lift, accountID)); err != nil {
		return err
	}
	if !current.withheld() {
		return nil
	}
	if notice.Send == nil {
		return ErrNoticeRequired
	}
	detail["previous_reason"] = current.stored
	detail["statementEmailed"] = true
	return notice.Send(tx, current.email)
}

func (s *Store) ExtendWithheldRestriction(ctx context.Context, actor Account, accountID string, measure Measure, ipHash string, notice RestrictionNotice) error {
	queries, known := restrictionQueries[measure]
	if !known {
		return ErrNotAllowed
	}
	if actor.Role != RoleSuper {
		return ErrOwnerOnly
	}
	if notice.Send == nil {
		return ErrNoticeRequired
	}
	detail := map[string]any{"reason": ReasonWithheld, "endsAt": notice.Until.UTC().Format(time.RFC3339), "statementEmailed": true}
	return s.mutate(ctx, actor, queries.moreAction, "account", accountID, ipHash, detail, func(tx *sql.Tx) error {
		current, err := lockRestriction(ctx, tx, measure, accountID)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if !current.withheld() || !current.until.Time.After(now) {
			return ErrNoWithheldToExtend
		}
		if !notice.Until.After(current.until.Time) {
			return ErrRestrictionEnd
		}
		if err := checkRestrictionEnd(notice.Until, now, WithheldExtraLimit); err != nil {
			return err
		}
		detail["previousEndsAt"] = current.until.Time.UTC().Format(time.RFC3339)
		if err := affected(tx.ExecContext(ctx, queries.extend, accountID, notice.Until.UTC())); err != nil {
			return err
		}
		return notice.Send(tx, current.email)
	})
}

func LiftEndedRestrictions(ctx context.Context, db *sql.DB, now time.Time, tell RestrictionTeller) (int, int, error) {
	lifted, failed := 0, 0
	var problems []error
	for _, measure := range []Measure{MeasureSuspension, MeasureMailPause} {
		accountIDs, err := endedRestrictions(ctx, db, measure, now)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		for _, accountID := range accountIDs {
			err := liftEndedRestriction(ctx, db, measure, accountID, now, tell)
			switch {
			case err == nil:
				lifted++
			case errors.Is(err, errRestrictionNotEnded), errors.Is(err, ErrNotFound):
			default:
				failed++
				problems = append(problems, err)
			}
		}
	}
	return lifted, failed, errors.Join(problems...)
}

func endedRestrictions(ctx context.Context, db *sql.DB, measure Measure, now time.Time) ([]string, error) {
	listContext, cancel := context.WithTimeout(ctx, endedRestrictionLimit)
	defer cancel()
	rows, err := db.QueryContext(listContext, restrictionQueries[measure].due, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var accountIDs []string
	for rows.Next() {
		var accountID string
		if err := rows.Scan(&accountID); err != nil {
			return nil, err
		}
		accountIDs = append(accountIDs, accountID)
	}
	return accountIDs, rows.Err()
}

func liftEndedRestriction(ctx context.Context, db *sql.DB, measure Measure, accountID string, now time.Time, tell RestrictionTeller) error {
	liftContext, cancel := context.WithTimeout(ctx, endedRestrictionLimit)
	defer cancel()
	tx, err := db.BeginTx(liftContext, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := lockRestriction(liftContext, tx, measure, accountID)
	if err != nil {
		return err
	}
	if !current.withheld() || current.until.Time.After(now) {
		return errRestrictionNotEnded
	}
	queries := restrictionQueries[measure]
	if err := affected(tx.ExecContext(liftContext, queries.lift, accountID)); err != nil {
		return err
	}
	if err := tell(liftContext, tx, accountID, measure); err != nil {
		return err
	}
	detail := map[string]any{"previous_reason": current.stored, "endedOnTime": true, "statementEmailed": true}
	if err := insertAudit(liftContext, tx, Account{}, queries.liftAction, "account", accountID, detail, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func withoutRetiredReasons(detail map[string]any) map[string]any {
	for _, key := range []string{"reason", "previous_reason"} {
		switch detail[key] {
		case retiredReason:
			detail[key] = ReasonWithheld
		case staffReasonPrefix + retiredReason:
			detail[key] = staffReasonPrefix + ReasonWithheld
		}
	}
	return detail
}
