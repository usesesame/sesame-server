package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"usesesame.app/backend/internal/authkit"
)

const sealTextBatch = 200

type encryptedTable struct {
	name         string
	ids, columns []string
}

var encryptedTables = []encryptedTable{
	{"sesame_support_requests", []string{"id"}, []string{"subject", "message"}},
	{"sesame_support_messages", []string{"ticket_id", "id"}, []string{"body"}},
	{"sesame_support_notes", []string{"ticket_id", "id"}, []string{"body"}},
}

func TicketSubjectPlace(ticketID string) string {
	return textPlace("sesame_support_requests", "subject", ticketID)
}

func TicketMessagePlace(ticketID string) string {
	return textPlace("sesame_support_requests", "message", ticketID)
}

func SupportMessagePlace(ticketID, messageID string) string {
	return textPlace("sesame_support_messages", "body", ticketID, messageID)
}

func SupportNotePlace(ticketID, noteID string) string {
	return textPlace("sesame_support_notes", "body", ticketID, noteID)
}

func textPlace(table, column string, ids ...string) string {
	return table + "." + column + "\x00" + strings.Join(ids, "\x00")
}

func (s *PostgresStore) UseTextSealer(sealer *authkit.TextSealer) {
	s.text = sealer
}

func (s *PostgresStore) SealStoredText(ctx context.Context) (int, error) {
	if !s.text.CanSeal(ctx) {
		return 0, nil
	}
	total := 0
	for _, table := range encryptedTables {
		for {
			found, sealed, err := s.sealTextBatch(ctx, table)
			total += sealed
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

func (s *PostgresStore) sealTextBatch(ctx context.Context, table encryptedTable) (found, sealed int, err error) {
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT ARRAY[%s], ARRAY[%s] FROM %s WHERE NOT text_encrypted LIMIT $1`,
		strings.Join(table.ids, ", "), strings.Join(table.columns, ", "), table.name), sealTextBatch)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	var readable []struct{ ids, texts []string }
	for rows.Next() {
		var row struct{ ids, texts []string }
		if err := rows.Scan(&row.ids, &row.texts); err != nil {
			return 0, 0, err
		}
		readable = append(readable, row)
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	for _, row := range readable {
		changed, err := s.sealTextRow(ctx, table, row.ids, row.texts)
		if err != nil {
			return len(readable), sealed, err
		}
		sealed += changed
	}
	return len(readable), sealed, nil
}

func (s *PostgresStore) sealTextRow(ctx context.Context, table encryptedTable, ids, texts []string) (int, error) {
	changes, unchanged, args := "text_encrypted = TRUE", "NOT text_encrypted", []any{ids[len(ids)-1]}
	for index, column := range table.columns {
		sealed, err := s.text.Seal(true, textPlace(table.name, column, ids...), texts[index])
		if err != nil {
			return 0, err
		}
		args = append(args, sealed, texts[index])
		changes += fmt.Sprintf(", %s = $%d", column, len(args)-1)
		unchanged += fmt.Sprintf(" AND %s = $%d", column, len(args))
	}
	result, err := s.db.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET %s WHERE id = $1 AND %s`, table.name, changes, unchanged), args...)
	if err != nil {
		return 0, err
	}
	changed, err := result.RowsAffected()
	return int(changed), err
}

func OpenStoredRow(sealer *authkit.TextSealer, name string, row map[string]json.RawMessage) error {
	unreadable := openRowText(sealer, name, row)
	if unreadable != nil && !errors.Is(unreadable, authkit.ErrTextUnreadable) {
		return unreadable
	}
	for _, place := range addressColumns {
		var stored string
		if place.table != name || json.Unmarshal(row[place.column], &stored) != nil || !strings.HasPrefix(stored, authkit.SealedAddressPrefix) {
			continue
		}
		address, err := sealer.OpenAddress(stored)
		if err != nil {
			delete(row, place.column)
			unreadable = errors.Join(unreadable, fmt.Errorf("%s.%s: %w", name, place.column, err))
		} else if row[place.column], err = json.Marshal(address); err != nil {
			return err
		}
	}
	return unreadable
}

func openRowText(sealer *authkit.TextSealer, name string, row map[string]json.RawMessage) error {
	if string(row["text_encrypted"]) != "true" {
		return nil
	}
	position := slices.IndexFunc(encryptedTables, func(table encryptedTable) bool { return table.name == name })
	if position < 0 {
		return fmt.Errorf("%s has no encrypted text this release knows", name)
	}
	table := encryptedTables[position]
	ids := make([]string, len(table.ids))
	for index, column := range table.ids {
		if err := json.Unmarshal(row[column], &ids[index]); err != nil {
			return fmt.Errorf("read %s.%s: %w", name, column, err)
		}
	}
	var unreadable error
	for _, column := range table.columns {
		var stored string
		if err := json.Unmarshal(row[column], &stored); err != nil {
			return fmt.Errorf("read %s.%s: %w", name, column, err)
		}
		text, err := sealer.Open(true, textPlace(name, column, ids...), stored)
		if err != nil {
			delete(row, column)
			unreadable = errors.Join(unreadable, fmt.Errorf("%s.%s in %s: %w", name, column, ids[len(ids)-1], err))
		} else if row[column], err = json.Marshal(text); err != nil {
			return err
		}
	}
	row["text_encrypted"] = json.RawMessage("false")
	return unreadable
}
