package admin

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
)

const (
	ReasonWithheld        = "reason_withheld"
	WithheldFirstLimit    = 48 * time.Hour
	WithheldExtraLimit    = 30 * 24 * time.Hour
	staffReasonPrefix     = "staff_"
	retiredReason         = "legal_order"
	endedRestrictionLimit = 5 * time.Second
	owedNoticeLimit       = 2 * time.Second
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
	errNoticesLeft         = errors.New("some restriction notices wait for the next pass")
)

var SuspendReasons = map[string]bool{"abuse": true, "account_takeover": true, "payment_fraud": true, ReasonWithheld: true, "person_asked": true}

var MailOutboundPauseReasons = map[string]bool{"abuse": true, "account_takeover": true, ReasonWithheld: true, "person_asked": true}

type RestrictionNews struct {
	Measure Measure
	Ended   bool
	Started time.Time
	Until   time.Time
}

type RestrictionTeller func(ctx context.Context, tx *sql.Tx, accountID string, news RestrictionNews) (emailed bool, err error)

type RestrictionExtension struct {
	Until time.Time
	Send  func(tx *sql.Tx, started time.Time) error
}

type restriction struct {
	active     bool
	reason     string
	stored     string
	started    sql.NullTime
	until      sql.NullTime
	extensions int
	email      string
}

func (r restriction) withheld() bool {
	return r.active && r.reason == ReasonWithheld
}

type restrictionSQL struct {
	lock        string
	lift        string
	extend      string
	due         string
	liftAction  string
	moreAction  string
	startAction string
	endAction   string
}

var restrictionQueries = map[Measure]restrictionSQL{
	MeasureSuspension: {
		lock: `
			SELECT suspended_at IS NOT NULL, COALESCE(suspended_reason, ''), suspended_at, suspended_until, suspension_extensions, COALESCE(email, '')
			FROM sesame_accounts WHERE id = $1 FOR UPDATE`,
		lift: `
			UPDATE sesame_accounts
			SET suspended_at = NULL, suspended_reason = NULL, suspended_until = NULL, suspension_extensions = 0
			WHERE id = $1`,
		extend:      `UPDATE sesame_accounts SET suspended_until = $2, suspension_extensions = suspension_extensions + 1 WHERE id = $1`,
		due:         `SELECT id FROM sesame_accounts WHERE suspended_reason = '` + ReasonWithheld + `' AND suspended_until <= $1 ORDER BY suspended_until, id`,
		liftAction:  "user.unsuspend",
		moreAction:  "user.suspend.extend",
		startAction: "user.suspend.notice",
		endAction:   "user.unsuspend.notice",
	},
	MeasureMailPause: {
		lock: `
			SELECT NOT m.outbound_enabled, COALESCE(m.outbound_paused_reason, ''), m.outbound_paused_at, m.outbound_paused_until, m.outbound_pause_extensions, COALESCE(a.email, '')
			FROM sesame_mail_mailboxes m
			JOIN sesame_accounts a ON a.id = m.account_id
			WHERE m.account_id = $1 FOR UPDATE OF m`,
		lift: `
			UPDATE sesame_mail_mailboxes
			SET outbound_enabled = TRUE, outbound_paused_reason = NULL, outbound_paused_at = NULL,
				outbound_paused_until = NULL, outbound_pause_extensions = 0, outbound_resumed_at = statement_timestamp(), updated_at = statement_timestamp()
			WHERE account_id = $1`,
		extend:      `UPDATE sesame_mail_mailboxes SET outbound_paused_until = $2, outbound_pause_extensions = outbound_pause_extensions + 1, updated_at = NOW() WHERE account_id = $1`,
		due:         `SELECT account_id FROM sesame_mail_mailboxes WHERE outbound_paused_reason = '` + staffReasonPrefix + ReasonWithheld + `' AND outbound_paused_until <= $1 ORDER BY outbound_paused_until, account_id`,
		liftAction:  "mail.outbound.resume",
		moreAction:  "mail.outbound.extend",
		startAction: "mail.outbound.pause.notice",
		endAction:   "mail.outbound.resume.notice",
	},
}

func lockRestriction(ctx context.Context, tx *sql.Tx, measure Measure, accountID string) (restriction, error) {
	var current restriction
	if measure == MeasureMailPause {
		if _, err := tx.ExecContext(ctx, `SELECT id FROM sesame_accounts WHERE id = $1 FOR KEY SHARE`, accountID); err != nil {
			return restriction{}, err
		}
	}
	err := tx.QueryRowContext(ctx, restrictionQueries[measure].lock, accountID).Scan(&current.active, &current.stored, &current.started, &current.until, &current.extensions, &current.email)
	if errors.Is(err, sql.ErrNoRows) {
		return restriction{}, ErrNotFound
	}
	current.reason = strings.TrimPrefix(current.stored, staffReasonPrefix)
	return current, err
}

func (s *Store) lockRestriction(ctx context.Context, tx *sql.Tx, measure Measure, accountID string) (restriction, error) {
	current, err := lockRestriction(ctx, tx, measure, accountID)
	if err != nil {
		return restriction{}, err
	}
	current.email, err = s.text.OpenAddress(current.email)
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

func liftRestriction(ctx context.Context, tx *sql.Tx, measure Measure, accountID string, current restriction, detail map[string]any) error {
	if err := affected(tx.ExecContext(ctx, restrictionQueries[measure].lift, accountID)); err != nil {
		return err
	}
	if !current.withheld() {
		return nil
	}
	detail["previous_reason"] = current.stored
	detail["noticeOwed"] = true
	_, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_owed_end_notices (account_id, measure) VALUES ($1, $2)
		ON CONFLICT (account_id, measure) DO UPDATE SET owed_at = EXCLUDED.owed_at
	`, accountID, measure)
	return err
}

func tellPerson(ctx context.Context, tx *sql.Tx, accountID string, detail map[string]any, storedOnly bool, send func() error) error {
	if err := send(); err != nil {
		return err
	}
	if storedOnly {
		return nil
	}
	emailed, err := accounts.HasNoticeAddress(ctx, tx, accountID)
	detail["statementEmailed"] = emailed
	return err
}

func (s *Store) ExtendWithheldRestriction(ctx context.Context, actor Account, accountID string, measure Measure, ipHash string, extension RestrictionExtension) error {
	queries, known := restrictionQueries[measure]
	if !known {
		return ErrNotAllowed
	}
	if actor.Role != RoleSuper {
		return ErrOwnerOnly
	}
	if extension.Send == nil {
		return ErrNoticeRequired
	}
	detail := map[string]any{"reason": ReasonWithheld, "endsAt": extension.Until.UTC().Format(time.RFC3339)}
	return s.mutate(ctx, actor, queries.moreAction, "account", accountID, ipHash, detail, func(tx *sql.Tx) error {
		current, err := lockRestriction(ctx, tx, measure, accountID)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if !current.withheld() || !current.until.Time.After(now) {
			return ErrNoWithheldToExtend
		}
		if !extension.Until.After(current.until.Time) {
			return ErrRestrictionEnd
		}
		if err := checkRestrictionEnd(extension.Until, now, WithheldExtraLimit); err != nil {
			return err
		}
		detail["previousEndsAt"] = current.until.Time.UTC().Format(time.RFC3339)
		detail["extension"] = current.extensions + 1
		if err := affected(tx.ExecContext(ctx, queries.extend, accountID, extension.Until.UTC())); err != nil {
			return err
		}
		return tellPerson(ctx, tx, accountID, detail, false, func() error { return extension.Send(tx, current.started.Time) })
	})
}

func LiftEndedRestrictions(ctx context.Context, db *sql.DB, now time.Time) (int, int, error) {
	lifted, failed := 0, 0
	var problems []error
	for _, measure := range []Measure{MeasureSuspension, MeasureMailPause} {
		accountIDs, err := endedRestrictions(ctx, db, measure, now)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		for _, accountID := range accountIDs {
			err := liftEndedRestriction(ctx, db, measure, accountID, now)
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

func liftEndedRestriction(ctx context.Context, db *sql.DB, measure Measure, accountID string, now time.Time) error {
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
	detail := map[string]any{"endedOnTime": true}
	if err := liftRestriction(liftContext, tx, measure, accountID, current, detail); err != nil {
		return err
	}
	if err := insertAudit(liftContext, tx, Account{}, restrictionQueries[measure].liftAction, "account", accountID, detail, ""); err != nil {
		return err
	}
	return tx.Commit()
}

type owedNotice struct {
	accountID string
	measure   Measure
	ended     bool
}

func SendOwedNotices(ctx context.Context, db *sql.DB, tell RestrictionTeller) (int, int, error) {
	owed, err := owedNotices(ctx, db)
	if err != nil {
		return 0, 0, err
	}
	sent, failed := 0, 0
	var problems []error
	for _, notice := range owed {
		if ctx.Err() != nil {
			problems = append(problems, errNoticesLeft)
			break
		}
		delivered, err := sendOwedNotice(ctx, db, notice, tell)
		switch {
		case err != nil:
			failed++
			problems = append(problems, err)
		case delivered:
			sent++
		}
	}
	return sent, failed, errors.Join(problems...)
}

func owedNotices(ctx context.Context, db *sql.DB) ([]owedNotice, error) {
	listContext, cancel := context.WithTimeout(ctx, endedRestrictionLimit)
	defer cancel()
	rows, err := db.QueryContext(listContext, `
		SELECT account_id, measure, ended FROM (
			SELECT account_id, measure, FALSE AS ended FROM sesame_owed_start_notices
			UNION ALL
			SELECT account_id, measure, TRUE FROM sesame_owed_end_notices
		) owed ORDER BY random()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var owed []owedNotice
	for rows.Next() {
		var notice owedNotice
		if err := rows.Scan(&notice.accountID, &notice.measure, &notice.ended); err != nil {
			return nil, err
		}
		owed = append(owed, notice)
	}
	return owed, rows.Err()
}

func sendOwedNotice(ctx context.Context, db *sql.DB, owed owedNotice, tell RestrictionTeller) (bool, error) {
	noticeContext, cancel := context.WithTimeout(ctx, owedNoticeLimit)
	defer cancel()
	tx, err := db.BeginTx(noticeContext, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	current, err := lockRestriction(noticeContext, tx, owed.measure, owed.accountID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, err
	}
	take, action := takeStartNotice, restrictionQueries[owed.measure].startAction
	if owed.ended {
		take, action = takeEndNotice, restrictionQueries[owed.measure].endAction
	}
	due, err := take(noticeContext, tx, owed, current)
	if err != nil {
		return false, err
	}
	if !due {
		return false, tx.Commit()
	}
	news := RestrictionNews{Measure: owed.measure, Ended: owed.ended}
	detail := map[string]any{}
	if !owed.ended {
		news.Started, news.Until = current.started.Time, current.until.Time
		detail["endsAt"] = current.until.Time.UTC().Format(time.RFC3339)
	}
	emailed, err := tell(noticeContext, tx, owed.accountID, news)
	if err != nil {
		return false, err
	}
	detail["statementEmailed"] = emailed
	if err := insertAudit(noticeContext, tx, Account{}, action, "account", owed.accountID, detail, ""); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func takeEndNotice(ctx context.Context, tx *sql.Tx, owed owedNotice, current restriction) (bool, error) {
	if current.active {
		return false, nil
	}
	taken, err := tx.ExecContext(ctx, `DELETE FROM sesame_owed_end_notices WHERE account_id = $1 AND measure = $2`, owed.accountID, owed.measure)
	if err != nil {
		return false, err
	}
	count, err := taken.RowsAffected()
	return count == 1, err
}

func takeStartNotice(ctx context.Context, tx *sql.Tx, owed owedNotice, current restriction) (bool, error) {
	if current.withheld() && !current.until.Time.After(time.Now().Add(owedNoticeLimit)) {
		return false, nil
	}
	var started sql.NullTime
	err := tx.QueryRowContext(ctx, `DELETE FROM sesame_owed_start_notices WHERE account_id = $1 AND measure = $2 RETURNING started_at`, owed.accountID, owed.measure).Scan(&started)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	unchanged := started.Valid == current.started.Valid && started.Time.Equal(current.started.Time) && current.extensions == 0
	return current.withheld() && unchanged, nil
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
