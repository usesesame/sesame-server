package accounts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"usesesame.app/backend/internal/authkit"
)

var ErrAddressesEncrypted = errors.New("stored email addresses are encrypted")

var addressColumns = []struct{ table, column, rows string }{
	{"sesame_accounts", "email", "TRUE"},
	{"sesame_account_tokens", "payload", "purpose = '" + TokenChangeEmail + "'"},
	{"sesame_beta_eligibility", "email", "TRUE"},
	{"sesame_beta_invites", "email", "TRUE"},
	{"sesame_contact_codes", "email", "TRUE"},
	{"sesame_email_outbox", "to_email", "TRUE"},
	{"sesame_support_requests", "email", "TRUE"},
	{"sesame_support_access_links", "requester_email", "TRUE"},
}

func (s *PostgresStore) CheckAddressesReadable(ctx context.Context) error {
	for _, place := range addressColumns {
		var sealed bool
		err := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT EXISTS (SELECT 1 FROM %s WHERE starts_with(%s, $1))`, place.table, place.column), authkit.SealedAddressPrefix).Scan(&sealed)
		if err != nil {
			return err
		}
		if sealed {
			return ErrAddressesEncrypted
		}
	}
	return nil
}

func (s *PostgresStore) ConvertStoredAddresses(ctx context.Context) (int, error) {
	if s.text == nil {
		return 0, authkit.ErrTextUnreadable
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	total := 0
	for _, place := range addressColumns {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`LOCK TABLE %s IN SHARE ROW EXCLUSIVE MODE`, place.table)); err != nil {
			return 0, err
		}
		stored, wanted, err := s.addressChanges(ctx, tx, place.table, place.column, place.rows)
		if err != nil {
			return 0, fmt.Errorf("read %s.%s: %w", place.table, place.column, err)
		}
		if len(stored) == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
			UPDATE %s AS target SET %s = change.wanted
			FROM unnest($1::text[], $2::text[]) AS change(stored, wanted)
			WHERE target.%s = change.stored AND %s
		`, place.table, place.column, place.column, place.rows), stored, wanted); err != nil {
			return 0, fmt.Errorf("change %s.%s: %w", place.table, place.column, err)
		}
		total += len(stored)
	}
	return total, tx.Commit()
}

func (s *PostgresStore) addressChanges(ctx context.Context, tx *sql.Tx, table, column, condition string) ([]string, []string, error) {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(`SELECT DISTINCT %s FROM %s WHERE %s <> '' AND %s`, column, table, column, condition))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var stored, wanted []string
	ignoresCase := strings.HasPrefix(table, "sesame_support_")
	for rows.Next() {
		var current string
		if err := rows.Scan(&current); err != nil {
			return nil, nil, err
		}
		address, err := s.text.OpenAddress(current)
		if err != nil {
			return nil, nil, err
		}
		if ignoresCase {
			address = strings.ToLower(address)
		}
		if next := s.text.StoredAddress(address); next != current {
			stored, wanted = append(stored, current), append(wanted, next)
		}
	}
	return stored, wanted, rows.Err()
}
