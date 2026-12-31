package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"usesesame.app/backend/internal/authkit"
)

const (
	NoticeSubjectText  = "sesame_account_notices.subject"
	NoticeBodyText     = "sesame_account_notices.body"
	TicketSubjectText  = "sesame_support_requests.subject"
	TicketMessageText  = "sesame_support_requests.message"
	SupportMessageText = "sesame_support_messages.body"
	SupportNoteText    = "sesame_support_notes.body"

	sealTextBatch = 200
)

var sealedColumns = []struct{ name, table, column, owner string }{
	{NoticeSubjectText, "sesame_account_notices", "subject", "account_id"},
	{NoticeBodyText, "sesame_account_notices", "body", "account_id"},
	{TicketSubjectText, "sesame_support_requests", "subject", "id"},
	{TicketMessageText, "sesame_support_requests", "message", "id"},
	{SupportMessageText, "sesame_support_messages", "body", "id"},
	{SupportNoteText, "sesame_support_notes", "body", "id"},
}

func (s *PostgresStore) UseTextSealer(sealer *authkit.TextSealer) {
	s.text = sealer
}

func (s *PostgresStore) SealStoredText(ctx context.Context) (int, error) {
	if s.text == nil {
		return 0, nil
	}
	total := 0
	for _, column := range sealedColumns {
		for {
			found, err := s.sealTextBatch(ctx, column.name, column.table, column.column, column.owner)
			total += found
			if err != nil {
				return total, fmt.Errorf("encrypt %s: %w", column.name, err)
			}
			if found < sealTextBatch {
				break
			}
		}
	}
	return total, nil
}

func (s *PostgresStore) sealTextBatch(ctx context.Context, name, table, column, owner string) (int, error) {
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`
		SELECT id::text, %s, %s FROM %s
		WHERE %s <> '' AND NOT starts_with(%s, $1)
		LIMIT $2`, owner, column, table, column, column), authkit.SealedTextPrefix, sealTextBatch)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type plainText struct{ id, owner, text string }
	var found []plainText
	for rows.Next() {
		var row plainText
		if err := rows.Scan(&row.id, &row.owner, &row.text); err != nil {
			return 0, err
		}
		found = append(found, row)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, row := range found {
		sealed, err := s.text.Seal(name, row.owner, row.text)
		if err != nil {
			return 0, err
		}
		if _, err := s.db.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET %s = $2 WHERE id = $1`, table, column), row.id, sealed); err != nil {
			return 0, err
		}
	}
	return len(found), nil
}

func OpenStoredRow(sealer *authkit.TextSealer, table string, row map[string]json.RawMessage) error {
	for _, column := range sealedColumns {
		if column.table != table {
			continue
		}
		var stored, owner string
		if json.Unmarshal(row[column.column], &stored) != nil || json.Unmarshal(row[column.owner], &owner) != nil {
			continue
		}
		text, err := sealer.Open(column.name, owner, stored)
		if errors.Is(err, authkit.ErrTextUnreadable) {
			continue
		}
		if err != nil {
			return err
		}
		if row[column.column], err = json.Marshal(text); err != nil {
			return err
		}
	}
	for _, place := range addressColumns {
		var stored string
		if place.table != table || json.Unmarshal(row[place.column], &stored) != nil {
			continue
		}
		address, err := sealer.OpenAddress(stored)
		if errors.Is(err, authkit.ErrTextUnreadable) {
			continue
		}
		if err != nil {
			return err
		}
		if row[place.column], err = json.Marshal(address); err != nil {
			return err
		}
	}
	return nil
}
