package accounts

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	SyncProduct = "sync"
	MailProduct = "mail"
)

func (s *PostgresStore) SyncAllowed(ctx context.Context, accountID string) (bool, error) {
	var allowed bool
	err := s.db.QueryRowContext(ctx, `SELECT ready AND suspended_at IS NULL FROM sesame_accounts WHERE id = $1`, accountID).Scan(&allowed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return allowed, err
}

func (s *PostgresStore) ActiveProducts(ctx context.Context, accountID string) ([]string, error) {
	var ready, suspended bool
	err := s.db.QueryRowContext(ctx, `SELECT ready, suspended_at IS NOT NULL FROM sesame_accounts WHERE id = $1`, accountID).Scan(&ready, &suspended)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !ready || suspended {
		return []string{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT product FROM sesame_licences
		WHERE account_id = $1 AND `+liveLicenceCondition("$2")+`
		ORDER BY product ASC
	`, accountID, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	products := []string{}
	for rows.Next() {
		var product string
		if err := rows.Scan(&product); err != nil {
			return nil, err
		}
		products = append(products, product)
	}
	return products, rows.Err()
}
