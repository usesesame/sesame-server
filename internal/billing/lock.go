package billing

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
	"time"
)

var unlockAccountStatement = `SELECT pg_advisory_unlock(` + accountLockKey + `)`

type querier interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type AccountLock struct {
	store     *Store
	conn      *sql.Conn
	accountID string
	once      sync.Once
}

func destroyConn(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}

func (s *Store) TryLockAccount(ctx context.Context, accountID string) (*AccountLock, bool, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, false, err
	}
	var acquired bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(`+accountLockKey+`)`, accountID).Scan(&acquired); err != nil {
		destroyConn(conn)
		return nil, false, err
	}
	if !acquired {
		_ = conn.Close()
		return nil, false, nil
	}
	return &AccountLock{store: s, conn: conn, accountID: accountID}, true, nil
}

func (s *Store) LockAccount(ctx context.Context, accountID string, wait time.Duration) (*AccountLock, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, `SELECT set_config('lock_timeout', $1, false)`, fmt.Sprintf("%dms", max(1, wait.Milliseconds()))); err != nil {
		destroyConn(conn)
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(`+accountLockKey+`)`, accountID); err != nil {
		destroyConn(conn)
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, `RESET lock_timeout`); err != nil {
		destroyConn(conn)
		return nil, err
	}
	return &AccountLock{store: s, conn: conn, accountID: accountID}, nil
}

func (l *AccountLock) Release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var released bool
		if err := l.conn.QueryRowContext(ctx, unlockAccountStatement, l.accountID).Scan(&released); err != nil || !released {
			destroyConn(l.conn)
			return
		}
		_ = l.conn.Close()
	})
}

func (l *AccountLock) AccountExists(ctx context.Context) (bool, error) {
	var exists bool
	err := l.conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_accounts WHERE id = $1)`, l.accountID).Scan(&exists)
	return exists, err
}

func (l *AccountLock) AccountEmail(ctx context.Context) (string, error) {
	var email string
	err := l.conn.QueryRowContext(ctx, `SELECT COALESCE(email, '') FROM sesame_accounts WHERE id = $1`, l.accountID).Scan(l.store.text.ReadAddress(&email))
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrAccountNotFound
	}
	return email, err
}

func (l *AccountLock) HasOpenSubscription(ctx context.Context) (bool, error) {
	return hasOpenSubscription(ctx, l.conn, l.accountID, l.store.live)
}

func (l *AccountLock) CustomerID(ctx context.Context, provider string) (string, error) {
	return customerID(ctx, l.conn, provider, l.accountID, l.store.live)
}

func (l *AccountLock) RecordCheckout(ctx context.Context, provider, sessionID string) error {
	return recordCheckout(ctx, l.conn, provider, l.accountID, sessionID)
}

func (l *AccountLock) CheckoutGeneration(ctx context.Context) (int64, error) {
	var generation int64
	err := l.conn.QueryRowContext(ctx, `SELECT COALESCE((SELECT generation FROM sesame_billing_checkout_generations WHERE account_id = $1), 0)`, l.accountID).Scan(&generation)
	return generation, err
}

func (l *AccountLock) ForgetCustomer(ctx context.Context, provider string) error {
	_, err := l.conn.ExecContext(ctx, `DELETE FROM sesame_billing_customers WHERE account_id = $1 AND provider = $2 AND livemode = $3`, l.accountID, provider, l.store.live)
	return err
}

func (l *AccountLock) CancelForAccountDeletion(ctx context.Context, provider Provider) error {
	return cancelForAccountDeletion(ctx, l.conn, provider, l.accountID)
}
