package accounts

import (
	"context"
	"database/sql"
	"time"

	"usesesame.app/backend/internal/support"
)

func purgeSupportHistory(ctx context.Context, db *sql.DB) error {
	now := time.Now().UTC()
	retireBefore := now.Add(-support.RetentionAfter)
	if err := deleteRetiredSupportRequests(ctx, db, retireBefore); err != nil {
		return err
	}
	if err := closeStaleSupportRequests(ctx, db, `status = 'waiting'`, now.Add(-support.AutoCloseAfter), now, support.CloseAutomatically); err != nil {
		return err
	}
	return closeStaleSupportRequests(ctx, db, `status IN ('open', 'in_progress')`, now.Add(-support.StaleOpenCloseAfter), now, support.CloseStaleOpen)
}

func deleteRetiredSupportRequests(ctx context.Context, db *sql.DB, retireBefore time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ids, err := lockedRetiredSupportTicketIDs(ctx, tx, retireBefore)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM sesame_email_outbox
			WHERE support_message_id IN (
				SELECT id FROM sesame_support_messages WHERE ticket_id = $1
			)
		`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_support_requests WHERE id = $1`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func lockedRetiredSupportTicketIDs(ctx context.Context, tx *sql.Tx, retireBefore time.Time) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id
		FROM sesame_support_requests
		WHERE status = 'closed' AND closed_at IS NOT NULL AND GREATEST(closed_at, abuse_released_at) <= $1 AND `+support.NotHeld+`
		ORDER BY id
		FOR UPDATE
	`, retireBefore)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

type systemClose func(context.Context, support.Executor, string, time.Time, time.Time) (sql.Result, error)

func closeStaleSupportRequests(ctx context.Context, db *sql.DB, statuses string, staleBefore, now time.Time, closeTicket systemClose) error {
	ids, err := staleSupportTicketIDs(ctx, db, statuses, staleBefore)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := closeTicket(ctx, tx, id, staleBefore, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func staleSupportTicketIDs(ctx context.Context, db *sql.DB, statuses string, staleBefore time.Time) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT id FROM sesame_support_requests WHERE `+statuses+` AND updated_at <= $1 AND `+support.NotHeld, staleBefore)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *PostgresStore) UrgentReportsWaiting(ctx context.Context) (count, newest int64, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(FLOOR(EXTRACT(EPOCH FROM MAX(created_at))), 0)::bigint
		FROM sesame_support_requests
		WHERE category = 'abuse' AND priority = 'urgent' AND status <> 'closed' AND abuse_decision_outcome IS NULL
	`).Scan(&count, &newest)
	return count, newest, err
}
