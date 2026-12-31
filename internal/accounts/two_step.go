package accounts

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"usesesame.app/backend/internal/authkit"
)

const (
	TwoStepCode    = "code"
	TwoStepPasskey = "passkey"

	TokenSecondStep = "second_step"

	TwoStepSetupTTL = 30 * time.Minute

	twoStepKeyInfo        = "sesame-account-two-step-v1"
	twoStepRecentFailures = 5
	twoStepRecentWindow   = 15 * time.Minute
	twoStepDailyFailures  = 30
	twoStepDailyWindow    = 24 * time.Hour
)

var (
	ErrTwoStepCodeWrong     = errors.New("two-step code is wrong or was already used")
	ErrTwoStepUnreadable    = errors.New("two-step secret cannot be read")
	ErrTwoStepAlreadyOn     = errors.New("two-step sign-in is already on")
	ErrTwoStepOff           = errors.New("two-step sign-in is off")
	ErrSecondStepRequired   = errors.New("a two-step code or the recovery code is required")
	ErrRecoveryCodeRequired = errors.New("the recovery code is required")
	ErrPasswordRequired     = errors.New("account has no password")
	ErrPasskeyRequired      = errors.New("account has no passkey")
)

type TwoStepLimitedError struct {
	RetryAfter time.Duration
}

func (e *TwoStepLimitedError) Error() string {
	return "too many wrong two-step codes"
}

type TwoStepSealer struct {
	key []byte
}

func NewTwoStepSealer(deploymentKey []byte) (*TwoStepSealer, error) {
	if len(deploymentKey) != 32 {
		return nil, errors.New("two-step sealer: the deployment key must be 32 bytes")
	}
	key, err := hkdf.Key(sha256.New, deploymentKey, nil, twoStepKeyInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("two-step sealer: %w", err)
	}
	return &TwoStepSealer{key: key}, nil
}

func (s *TwoStepSealer) Seal(accountID, secret string) ([]byte, error) {
	if s == nil {
		return nil, ErrTwoStepUnreadable
	}
	return authkit.Seal(s.key, []byte(secret), []byte(accountID))
}

func (s *TwoStepSealer) open(accountID string, sealed []byte) (string, error) {
	if s == nil {
		return "", ErrTwoStepUnreadable
	}
	secret, err := authkit.Open(s.key, sealed, []byte(accountID))
	if err != nil {
		return "", ErrTwoStepUnreadable
	}
	return string(secret), nil
}

type ProtectionStart struct {
	AccountID          string
	ExpectedGeneration int64
	RecoveryCodeHash   []byte
	SessionTokenHash   []byte
	SessionExpiresAt   time.Time
	SessionLabel       string
	AuthenticatedAt    time.Time
}

type TwoStepStore interface {
	TwoStepMethod(ctx context.Context, accountID string) (string, error)
	BeginTwoStep(ctx context.Context, accountID string, expectedGeneration int64, sealedSecret []byte, now time.Time) error
	ConfirmTwoStep(ctx context.Context, sealer *TwoStepSealer, code string, input ProtectionStart) error
	TurnOffTwoStep(ctx context.Context, accountID string, expectedGeneration int64) error
	RemovePassword(ctx context.Context, input ProtectionStart) error
	UseTwoStepCode(ctx context.Context, sealer *TwoStepSealer, accountID, code string, now time.Time) error
	CreatePendingSignIn(ctx context.Context, accountID string, expectedGeneration int64, tokenHash []byte, expiresAt time.Time) error
	PendingSignIn(ctx context.Context, tokenHash []byte, now time.Time) (string, error)
	FinishPendingSignIn(ctx context.Context, input TokenSessionRotation) (User, error)
	FinishPendingSignInWithRecoveryCode(ctx context.Context, input TokenSessionRotation, codeHash, nextCodeHash []byte) (User, error)
	AccountForPasswordRecovery(ctx context.Context, tokenHash []byte, now time.Time) (string, error)
}

var _ TwoStepStore = (*PostgresStore)(nil)

func (s *PostgresStore) TwoStepMethod(ctx context.Context, accountID string) (string, error) {
	return twoStepMethod(s.db.QueryRowContext(ctx, `SELECT method FROM sesame_account_two_step WHERE account_id = $1 AND confirmed_at IS NOT NULL`, accountID))
}

func twoStepMethodTx(ctx context.Context, tx *sql.Tx, accountID string) (string, error) {
	return twoStepMethod(tx.QueryRowContext(ctx, `SELECT method FROM sesame_account_two_step WHERE account_id = $1 AND confirmed_at IS NOT NULL`, accountID))
}

func twoStepMethod(row *sql.Row) (string, error) {
	var method string
	err := row.Scan(&method)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return method, err
}

func (s *PostgresStore) BeginTwoStep(ctx context.Context, accountID string, expectedGeneration int64, sealedSecret []byte, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockSecurityGenerationTx(ctx, tx, accountID, expectedGeneration); err != nil {
		return err
	}
	if err := requireTwoStepReadyTx(ctx, tx, accountID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_account_two_step (account_id, method, sealed_secret, started_at)
		VALUES ($1, 'code', $2, $3)
		ON CONFLICT (account_id) DO UPDATE
		SET sealed_secret = EXCLUDED.sealed_secret, started_at = EXCLUDED.started_at, last_used_counter = -1
		WHERE sesame_account_two_step.confirmed_at IS NULL
	`, accountID, sealedSecret, now); err != nil {
		return err
	}
	return tx.Commit()
}

func requireTwoStepReadyTx(ctx context.Context, tx *sql.Tx, accountID string) error {
	var ready, hasPassword bool
	if err := tx.QueryRowContext(ctx, `SELECT ready, password_hash <> '' FROM sesame_accounts WHERE id = $1`, accountID).Scan(&ready, &hasPassword); err != nil {
		return err
	}
	if !ready {
		return ErrEmailUnverified
	}
	method, err := twoStepMethodTx(ctx, tx, accountID)
	if err != nil {
		return err
	}
	if method != "" {
		return ErrTwoStepAlreadyOn
	}
	if !hasPassword {
		return ErrPasswordRequired
	}
	return nil
}

func (s *PostgresStore) ConfirmTwoStep(ctx context.Context, sealer *TwoStepSealer, code string, input ProtectionStart) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockSecurityGenerationTx(ctx, tx, input.AccountID, input.ExpectedGeneration); err != nil {
		return err
	}
	if err := requireTwoStepReadyTx(ctx, tx, input.AccountID); err != nil {
		return err
	}
	var sealed []byte
	err = tx.QueryRowContext(ctx, `
		SELECT sealed_secret FROM sesame_account_two_step
		WHERE account_id = $1 AND confirmed_at IS NULL AND started_at > $2 FOR UPDATE
	`, input.AccountID, input.AuthenticatedAt.Add(-TwoStepSetupTTL)).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTokenExpired
	}
	if err != nil {
		return err
	}
	secret, err := sealer.open(input.AccountID, sealed)
	if err != nil {
		return err
	}
	counter, matched := authkit.VerifyTOTP(secret, code, input.AuthenticatedAt)
	if !matched {
		return ErrTwoStepCodeWrong
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_account_two_step SET confirmed_at = $2, last_used_counter = $3 WHERE account_id = $1`, input.AccountID, input.AuthenticatedAt, counter); err != nil {
		return err
	}
	if err := startProtectionTx(ctx, tx, input); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) RemovePassword(ctx context.Context, input ProtectionStart) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockSecurityGenerationTx(ctx, tx, input.AccountID, input.ExpectedGeneration); err != nil {
		return err
	}
	var ready, hasPasskey bool
	if err := tx.QueryRowContext(ctx, `
		SELECT ready, EXISTS (SELECT 1 FROM sesame_webauthn_credentials WHERE account_id = $1)
		FROM sesame_accounts WHERE id = $1
	`, input.AccountID).Scan(&ready, &hasPasskey); err != nil {
		return err
	}
	if !ready {
		return ErrEmailUnverified
	}
	if !hasPasskey {
		return ErrPasskeyRequired
	}
	method, err := twoStepMethodTx(ctx, tx, input.AccountID)
	if err != nil {
		return err
	}
	if method == TwoStepPasskey {
		return ErrTwoStepAlreadyOn
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_account_two_step WHERE account_id = $1`, input.AccountID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_account_two_step (account_id, method, started_at, confirmed_at) VALUES ($1, 'passkey', $2, $2)
	`, input.AccountID, input.AuthenticatedAt); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_accounts SET password_hash = '' WHERE id = $1`, input.AccountID); err != nil {
		return err
	}
	if err := startProtectionTx(ctx, tx, input); err != nil {
		return err
	}
	return tx.Commit()
}

func startProtectionTx(ctx context.Context, tx *sql.Tx, input ProtectionStart) error {
	if len(input.RecoveryCodeHash) != sha256.Size {
		return errors.New("turning on sign-in protection needs a recovery code")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_accounts SET recovery_code_hash = $2 WHERE id = $1`, input.AccountID, input.RecoveryCodeHash); err != nil {
		return err
	}
	if err := invalidatePendingCapabilitiesTx(ctx, tx, input.AccountID); err != nil {
		return err
	}
	if err := deletePendingAccountTokens(ctx, tx, input.AccountID, TokenRecoverPassword); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_sessions WHERE account_id = $1`, input.AccountID); err != nil {
		return err
	}
	return insertSessionTx(ctx, tx, input.AccountID, input.SessionTokenHash, input.SessionExpiresAt, input.SessionLabel, input.AuthenticatedAt)
}

func (s *PostgresStore) TurnOffTwoStep(ctx context.Context, accountID string, expectedGeneration int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockSecurityGenerationTx(ctx, tx, accountID, expectedGeneration); err != nil {
		return err
	}
	method, err := twoStepMethodTx(ctx, tx, accountID)
	if err != nil {
		return err
	}
	if method != TwoStepCode {
		return ErrTwoStepOff
	}
	if err := endProtectionTx(ctx, tx, accountID, nil); err != nil {
		return err
	}
	return tx.Commit()
}

func endProtectionTx(ctx context.Context, tx *sql.Tx, accountID string, nextCodeHash []byte) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_account_two_step WHERE account_id = $1`, accountID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE sesame_accounts
		SET recovery_code_hash = CASE WHEN username IS NULL THEN NULL ELSE COALESCE($2, recovery_code_hash) END
		WHERE id = $1
	`, accountID, nextCodeHash)
	return err
}

func (s *PostgresStore) UseTwoStepCode(ctx context.Context, sealer *TwoStepSealer, accountID, code string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var method string
	var sealed []byte
	var lastCounter int64
	var recent, daily int
	var recentSince, dailySince sql.NullTime
	err = tx.QueryRowContext(ctx, `
		SELECT method, sealed_secret, last_used_counter, recent_failures, recent_failures_since, daily_failures, daily_failures_since
		FROM sesame_account_two_step WHERE account_id = $1 AND confirmed_at IS NOT NULL FOR UPDATE
	`, accountID).Scan(&method, &sealed, &lastCounter, &recent, &recentSince, &daily, &dailySince)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTwoStepOff
	}
	if err != nil {
		return err
	}
	if method != TwoStepCode {
		return ErrRecoveryCodeRequired
	}
	recent, recentStart := openFailureWindow(recent, recentSince, twoStepRecentWindow, now)
	daily, dailyStart := openFailureWindow(daily, dailySince, twoStepDailyWindow, now)
	if daily >= twoStepDailyFailures {
		return &TwoStepLimitedError{RetryAfter: dailyStart.Add(twoStepDailyWindow).Sub(now)}
	}
	if recent >= twoStepRecentFailures {
		return &TwoStepLimitedError{RetryAfter: recentStart.Add(twoStepRecentWindow).Sub(now)}
	}
	secret, err := sealer.open(accountID, sealed)
	if err != nil {
		return err
	}
	counter, matched := authkit.VerifyTOTP(secret, code, now)
	if !matched || counter <= lastCounter {
		if _, err := tx.ExecContext(ctx, `
			UPDATE sesame_account_two_step
			SET recent_failures = $2, recent_failures_since = $3, daily_failures = $4, daily_failures_since = $5
			WHERE account_id = $1
		`, accountID, recent+1, recentStart, daily+1, dailyStart); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		return ErrTwoStepCodeWrong
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE sesame_account_two_step SET last_used_counter = $2, recent_failures = 0, recent_failures_since = NULL WHERE account_id = $1
	`, accountID, counter); err != nil {
		return err
	}
	return tx.Commit()
}

func openFailureWindow(failures int, since sql.NullTime, window time.Duration, now time.Time) (int, time.Time) {
	if !since.Valid || !now.Before(since.Time.Add(window)) {
		return 0, now
	}
	return failures, since.Time
}

func (s *PostgresStore) CreatePendingSignIn(ctx context.Context, accountID string, expectedGeneration int64, tokenHash []byte, expiresAt time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockSecurityGenerationTx(ctx, tx, accountID, expectedGeneration); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_account_tokens (token_hash, account_id, purpose, expires_at, security_generation)
		VALUES ($1, $2, $3, $4, $5)
	`, tokenHash, accountID, TokenSecondStep, expiresAt, expectedGeneration); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) PendingSignIn(ctx context.Context, tokenHash []byte, now time.Time) (string, error) {
	return s.accountForToken(ctx, tokenHash, TokenSecondStep, now)
}

func (s *PostgresStore) AccountForPasswordRecovery(ctx context.Context, tokenHash []byte, now time.Time) (string, error) {
	return s.accountForToken(ctx, tokenHash, TokenRecoverPassword, now)
}

func (s *PostgresStore) accountForToken(ctx context.Context, tokenHash []byte, purpose string, now time.Time) (string, error) {
	var accountID string
	err := s.db.QueryRowContext(ctx, `
		SELECT token.account_id FROM sesame_account_tokens AS token
		JOIN sesame_accounts AS account ON account.id = token.account_id
		WHERE token.token_hash = $1 AND token.purpose = $2 AND token.used_at IS NULL AND token.expires_at > $3
			AND (token.purpose <> $4 OR token.security_generation = account.security_generation)
	`, tokenHash, purpose, now, TokenSecondStep).Scan(&accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrTokenExpired
	}
	return accountID, err
}

func (s *PostgresStore) FinishPendingSignIn(ctx context.Context, input TokenSessionRotation) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	user, err := s.consumePendingSignInTx(ctx, tx, input)
	if err != nil {
		return User{}, err
	}
	if err := insertSessionTx(ctx, tx, user.ID, input.SessionTokenHash, input.SessionExpiresAt, input.SessionLabel, input.AuthenticatedAt); err != nil {
		return User{}, err
	}
	return user, tx.Commit()
}

func (s *PostgresStore) FinishPendingSignInWithRecoveryCode(ctx context.Context, input TokenSessionRotation, codeHash, nextCodeHash []byte) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	user, err := s.consumePendingSignInTx(ctx, tx, input)
	if err != nil {
		return User{}, err
	}
	if err := spendRecoveryCodeTx(ctx, tx, user.ID, codeHash, nextCodeHash); err != nil {
		return User{}, err
	}
	if err := invalidatePendingCapabilitiesTx(ctx, tx, user.ID); err != nil {
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_sessions WHERE account_id = $1`, user.ID); err != nil {
		return User{}, err
	}
	if err := insertSessionTx(ctx, tx, user.ID, input.SessionTokenHash, input.SessionExpiresAt, input.SessionLabel, input.AuthenticatedAt); err != nil {
		return User{}, err
	}
	user, err = s.userByIDTx(ctx, tx, user.ID)
	if err != nil {
		return User{}, err
	}
	return user, tx.Commit()
}

func (s *PostgresStore) consumePendingSignInTx(ctx context.Context, tx *sql.Tx, input TokenSessionRotation) (User, error) {
	accountID, err := lockAccountForToken(ctx, tx, input.TokenHash, TokenSecondStep, input.AuthenticatedAt)
	if err != nil {
		return User{}, err
	}
	user, err := s.userByIDTx(ctx, tx, accountID)
	if err != nil {
		return User{}, err
	}
	var generation int64
	err = tx.QueryRowContext(ctx, `
		UPDATE sesame_account_tokens SET used_at = $3
		WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND expires_at > $3
		RETURNING security_generation
	`, input.TokenHash, TokenSecondStep, input.AuthenticatedAt).Scan(&generation)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && generation != user.SecurityGeneration) {
		return User{}, ErrTokenExpired
	}
	if err != nil {
		return User{}, err
	}
	if user.Suspended {
		return User{}, &SuspendedError{AccountID: accountID}
	}
	return user, nil
}

func spendRecoveryCodeTx(ctx context.Context, tx *sql.Tx, accountID string, codeHash, nextCodeHash []byte) error {
	if len(codeHash) != sha256.Size || len(nextCodeHash) != sha256.Size {
		return ErrRecoveryCodeInvalid
	}
	var matches bool
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(recovery_code_hash = $2, FALSE) FROM sesame_accounts WHERE id = $1`, accountID, codeHash).Scan(&matches); err != nil {
		return err
	}
	if !matches {
		return ErrRecoveryCodeInvalid
	}
	return endProtectionTx(ctx, tx, accountID, nextCodeHash)
}
