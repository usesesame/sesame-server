package admin

import (
	"context"
	"database/sql"
	"errors"
)

var (
	ErrNoticeAlreadySent = errors.New("a notice with this subject was already sent")
	errNoticePreview     = errors.New("the notice is only a preview")
)

var serverCommand = Account{Email: "adminctl"}

type DeliverNotice func(tx *sql.Tx, accountID string, ready bool) error

func (s *Store) NotifyAll(ctx context.Context, subject string, send bool, deliver DeliverNotice) (int, error) {
	detail := map[string]any{}
	count := 0
	err := s.mutate(ctx, serverCommand, "account.notify_all", "notice", subject, "", detail, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('sesame-admin-notify-all'))`); err != nil {
			return err
		}
		var sent bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_admin_audit_log WHERE action = 'account.notify_all' AND target_id = $1)`, subject).Scan(&sent); err != nil {
			return err
		}
		if sent {
			return ErrNoticeAlreadySent
		}
		recipients, err := noticeRecipients(ctx, tx)
		if err != nil {
			return err
		}
		count = len(recipients)
		if !send {
			return errNoticePreview
		}
		for _, recipient := range recipients {
			if err := deliver(tx, recipient.accountID, recipient.ready); err != nil {
				return err
			}
		}
		detail["accounts"] = count
		return nil
	})
	if errors.Is(err, errNoticePreview) {
		return count, nil
	}
	if err != nil {
		return 0, err
	}
	return count, nil
}

type noticeRecipient struct {
	accountID string
	ready     bool
}

func noticeRecipients(ctx context.Context, tx *sql.Tx) ([]noticeRecipient, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, ready FROM sesame_accounts ORDER BY id FOR KEY SHARE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var recipients []noticeRecipient
	for rows.Next() {
		var recipient noticeRecipient
		if err := rows.Scan(&recipient.accountID, &recipient.ready); err != nil {
			return nil, err
		}
		recipients = append(recipients, recipient)
	}
	return recipients, rows.Err()
}
