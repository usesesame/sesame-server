package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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

type encryptedTable struct {
	name, only string
	columns    []string
}

var encryptedTables = []encryptedTable{
	{name: "sesame_support_requests", columns: []string{"subject", "message"}},
	{name: "sesame_support_messages", columns: []string{"body"}},
	{name: "sesame_support_notes", columns: []string{"body"}},
	{name: "sesame_account_notices", columns: []string{"subject", "body"}, only: " AND suspension_reason IS NULL"},
}

func (s *PostgresStore) UseTextSealer(sealer *authkit.TextSealer) {
	s.text = sealer
}

func (s *PostgresStore) SealStoredText(ctx context.Context) (int, error) {
	if !s.text.Encrypts() {
		return 0, nil
	}
	total := 0
	for _, table := range encryptedTables {
		for {
			found, err := s.sealTextBatch(ctx, table)
			total += found
			if err != nil {
				return total, fmt.Errorf("encrypt %s: %w", table.name, err)
			}
			if found < sealTextBatch {
				break
			}
		}
	}
	return total, nil
}

func (s *PostgresStore) sealTextBatch(ctx context.Context, table encryptedTable) (int, error) {
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`
		SELECT id::text, ARRAY[%s] FROM %s WHERE NOT text_encrypted%s LIMIT $1`,
		strings.Join(table.columns, ", "), table.name, table.only), sealTextBatch)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type plainRow struct {
		id    string
		texts []string
	}
	var found []plainRow
	for rows.Next() {
		var row plainRow
		if err := rows.Scan(&row.id, &row.texts); err != nil {
			return 0, err
		}
		found = append(found, row)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, row := range found {
		if err := s.sealTextRow(ctx, table, row.id, row.texts); err != nil {
			return 0, err
		}
	}
	return len(found), nil
}

func (s *PostgresStore) sealTextRow(ctx context.Context, table encryptedTable, id string, texts []string) error {
	changes, unchanged, args := "text_encrypted = TRUE", "NOT text_encrypted", []any{id}
	for index, column := range table.columns {
		sealed, err := s.text.Seal(table.name+"."+column, id, texts[index])
		if err != nil {
			return err
		}
		args = append(args, sealed, texts[index])
		changes += fmt.Sprintf(", %s = $%d", column, len(args)-1)
		unchanged += fmt.Sprintf(" AND %s = $%d", column, len(args))
	}
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET %s WHERE id = $1 AND %s`, table.name, changes, unchanged), args...)
	return err
}

func OpenStoredRow(sealer *authkit.TextSealer, table string, row map[string]json.RawMessage) error {
	unreadable := openRowText(sealer, table, row)
	if unreadable != nil && !errors.Is(unreadable, authkit.ErrTextUnreadable) {
		return unreadable
	}
	for _, place := range addressColumns {
		var stored string
		if place.table != table || json.Unmarshal(row[place.column], &stored) != nil {
			continue
		}
		address, err := sealer.OpenAddress(stored)
		if err != nil {
			unreadable = errors.Join(unreadable, fmt.Errorf("open %s.%s in %s: %w", table, place.column, row["id"], err))
			continue
		}
		if row[place.column], err = json.Marshal(address); err != nil {
			return err
		}
	}
	return unreadable
}

func openRowText(sealer *authkit.TextSealer, name string, row map[string]json.RawMessage) error {
	for _, table := range encryptedTables {
		if table.name != name || string(row["text_encrypted"]) != "true" {
			continue
		}
		var id string
		var unreadable error
		if err := json.Unmarshal(row["id"], &id); err != nil {
			return fmt.Errorf("open %s: %w", name, err)
		}
		for _, column := range table.columns {
			if _, exported := row[column]; !exported {
				continue
			}
			var stored string
			if err := json.Unmarshal(row[column], &stored); err != nil {
				return fmt.Errorf("open %s.%s: %w", name, column, err)
			}
			text, err := sealer.Open(true, name+"."+column, id, stored)
			if err != nil {
				unreadable = errors.Join(unreadable, fmt.Errorf("open %s.%s in %s: %w", name, column, id, err))
				continue
			}
			if row[column], err = json.Marshal(text); err != nil {
				return err
			}
		}
		if unreadable != nil {
			return unreadable
		}
		row["text_encrypted"] = json.RawMessage("false")
	}
	return nil
}
