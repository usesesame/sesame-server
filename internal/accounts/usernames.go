package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"time"

	"usesesame.app/backend/internal/names"
)

const (
	recoveryCodeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	recoveryCodeLength   = 25
	recoveryCodeGroup    = 5
)

var (
	ErrRecoveryCodeInvalid = errors.New("recovery code does not match")
	ErrUsernameAlreadySet  = errors.New("account already has a username")
)

type NameClaimer interface {
	Claim(ctx context.Context, tx *sql.Tx, raw string, now time.Time) error
}

type UsernameRegistration struct {
	Username              string
	PasswordHash          string
	RecoveryCodeHash      []byte
	InviteHash            []byte
	AllowPublic           bool
	RequireInviteMode     bool
	TermsAcceptedAt       time.Time
	TermsVersion          string
	PrivacyAcknowledgedAt time.Time
	PrivacyVersion        string
	Names                 NameClaimer
	SessionTokenHash      []byte
	SessionExpiresAt      time.Time
	SessionLabel          string
	Now                   time.Time
}

type CodeRecovery struct {
	Username         string
	CodeHash         []byte
	NextCodeHash     []byte
	PasswordHash     string
	SessionTokenHash []byte
	SessionExpiresAt time.Time
	SessionLabel     string
	AuthenticatedAt  time.Time
}

type UsernameChoice struct {
	AccountID          string
	ExpectedGeneration int64
	Username           string
	RecoveryCodeHash   []byte
	Names              NameClaimer
	Now                time.Time
}

type UsernameStore interface {
	FindByUsername(ctx context.Context, username string) (User, string, error)
	RegisterWithUsername(ctx context.Context, input UsernameRegistration) (User, error)
	AccountForRecoveryCode(ctx context.Context, username string, codeHash []byte) (User, error)
	RecoverWithCode(ctx context.Context, input CodeRecovery) (User, error)
	ReplaceRecoveryCode(ctx context.Context, accountID string, expectedGeneration int64, codeHash []byte) error
	HasRecoveryCode(ctx context.Context, accountID string) (bool, error)
	ChooseUsername(ctx context.Context, input UsernameChoice) (User, error)
}

var _ UsernameStore = (*PostgresStore)(nil)

func NewRecoveryCode() (string, []byte, error) {
	raw := make([]byte, recoveryCodeLength)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	code := make([]byte, recoveryCodeLength)
	for i, b := range raw {
		code[i] = recoveryCodeAlphabet[b&31]
	}
	var shown strings.Builder
	for i := 0; i < recoveryCodeLength; i += recoveryCodeGroup {
		if i > 0 {
			shown.WriteByte('-')
		}
		shown.Write(code[i : i+recoveryCodeGroup])
	}
	return shown.String(), hashRecoveryCode(string(code)), nil
}

func HashRecoveryCode(input string) ([]byte, bool) {
	if len(input) > 64 {
		return nil, false
	}
	var code strings.Builder
	for _, r := range strings.ToUpper(input) {
		switch r {
		case ' ', '-':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		if !strings.ContainsRune(recoveryCodeAlphabet, r) {
			return nil, false
		}
		code.WriteRune(r)
	}
	if code.Len() != recoveryCodeLength {
		return nil, false
	}
	return hashRecoveryCode(code.String()), true
}

func hashRecoveryCode(code string) []byte {
	sum := sha256.Sum256([]byte("sesame-recovery-code-v1\x00" + code))
	return sum[:]
}

func (s *PostgresStore) FindByUsername(ctx context.Context, username string) (User, string, error) {
	if username == "" {
		return User{}, "", ErrNotFound
	}
	var user User
	var passwordHash string
	err := s.db.QueryRowContext(ctx, `SELECT id, COALESCE(username, ''), COALESCE(email, ''), password_hash, email_verified_at IS NOT NULL, ready, beta_access, suspended_at IS NOT NULL, security_generation FROM sesame_accounts WHERE username = $1`, username).Scan(&user.ID, &user.Username, &user.Email, &passwordHash, &user.EmailVerified, &user.Ready, &user.BetaAccess, &user.Suspended, &user.SecurityGeneration)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, "", ErrNotFound
	}
	return user, passwordHash, err
}

func (s *PostgresStore) RegisterWithUsername(ctx context.Context, input UsernameRegistration) (User, error) {
	if input.Names == nil {
		return User{}, names.ErrUnavailable
	}
	if len(input.RecoveryCodeHash) != sha256.Size {
		return User{}, errors.New("registration needs a recovery code")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	if input.RequireInviteMode {
		if err := lockInviteMode(ctx, tx); err != nil {
			return User{}, err
		}
		input.AllowPublic = false
	}

	inviteUsed := false
	if !input.AllowPublic {
		if len(input.InviteHash) == 0 {
			return User{}, ErrNotEligible
		}
		var inviteEmail sql.NullString
		var exhausted, expired, revoked bool
		err := tx.QueryRowContext(ctx, `
			SELECT email, uses >= max_uses, expires_at <= NOW(), revoked_at IS NOT NULL
			FROM sesame_beta_invites
			WHERE code_hash = $1
			FOR UPDATE
		`, input.InviteHash).Scan(&inviteEmail, &exhausted, &expired, &revoked)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return User{}, ErrNotEligible
		case err != nil:
			return User{}, err
		case inviteEmail.Valid || exhausted || expired || revoked:
			return User{}, ErrNotEligible
		}
		inviteUsed = true
	}
	if err := input.Names.Claim(ctx, tx, input.Username, input.Now); err != nil {
		return User{}, err
	}
	accountID, err := newID()
	if err != nil {
		return User{}, err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO sesame_accounts (
			id, username, password_hash, beta_access, recovery_code_hash,
			terms_accepted_at, terms_version,
			privacy_acknowledged_at, privacy_version
		)
		VALUES ($1, $2, $3, TRUE, $4, $5, $6, $7, $8)
	`, accountID, input.Username, input.PasswordHash, input.RecoveryCodeHash,
		input.TermsAcceptedAt, input.TermsVersion,
		input.PrivacyAcknowledgedAt, input.PrivacyVersion)
	if isUniqueViolation(err) {
		return User{}, names.ErrTaken
	}
	if err != nil {
		return User{}, err
	}
	if err := insertSessionTx(ctx, tx, accountID, input.SessionTokenHash, input.SessionExpiresAt, input.SessionLabel, input.Now); err != nil {
		return User{}, err
	}
	user, err := userByIDTx(ctx, tx, accountID)
	if err != nil {
		return User{}, err
	}
	if inviteUsed {
		if err := consumeInvite(ctx, tx, input.InviteHash); err != nil {
			return User{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return user, nil
}

func (s *PostgresStore) AccountForRecoveryCode(ctx context.Context, username string, codeHash []byte) (User, error) {
	if username == "" || len(codeHash) != sha256.Size {
		return User{}, ErrRecoveryCodeInvalid
	}
	var user User
	err := s.db.QueryRowContext(ctx, `
		SELECT id, COALESCE(username, ''), COALESCE(email, ''), email_verified_at IS NOT NULL, ready, beta_access, suspended_at IS NOT NULL, security_generation
		FROM sesame_accounts WHERE username = $1 AND recovery_code_hash = $2
	`, username, codeHash).Scan(&user.ID, &user.Username, &user.Email, &user.EmailVerified, &user.Ready, &user.BetaAccess, &user.Suspended, &user.SecurityGeneration)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrRecoveryCodeInvalid
	}
	return user, err
}

func (s *PostgresStore) RecoverWithCode(ctx context.Context, input CodeRecovery) (User, error) {
	if input.Username == "" || len(input.CodeHash) != sha256.Size || len(input.NextCodeHash) != sha256.Size {
		return User{}, ErrRecoveryCodeInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	var accountID string
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM sesame_accounts
		WHERE username = $1 AND recovery_code_hash = $2 AND suspended_at IS NULL
		FOR UPDATE
	`, input.Username, input.CodeHash).Scan(&accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrRecoveryCodeInvalid
	}
	if err != nil {
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_accounts SET password_hash = $2, recovery_code_hash = $3 WHERE id = $1`, accountID, input.PasswordHash, input.NextCodeHash); err != nil {
		return User{}, err
	}
	if err := invalidatePendingCapabilitiesTx(ctx, tx, accountID); err != nil {
		return User{}, err
	}
	if err := deletePendingAccountTokens(ctx, tx, accountID, TokenRecoverPassword); err != nil {
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_sessions WHERE account_id = $1`, accountID); err != nil {
		return User{}, err
	}
	if err := deletePasskeysTx(ctx, tx, accountID); err != nil {
		return User{}, err
	}
	if err := deleteDesktopConnectionsTx(ctx, tx, accountID); err != nil {
		return User{}, err
	}
	if err := insertSessionTx(ctx, tx, accountID, input.SessionTokenHash, input.SessionExpiresAt, input.SessionLabel, input.AuthenticatedAt); err != nil {
		return User{}, err
	}
	user, err := userByIDTx(ctx, tx, accountID)
	if err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return user, nil
}

func (s *PostgresStore) ReplaceRecoveryCode(ctx context.Context, accountID string, expectedGeneration int64, codeHash []byte) error {
	if len(codeHash) != sha256.Size {
		return errors.New("a recovery code hash has 32 bytes")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockSecurityGenerationTx(ctx, tx, accountID, expectedGeneration); err != nil {
		return err
	}
	var hasUsername bool
	if err := tx.QueryRowContext(ctx, `SELECT username IS NOT NULL FROM sesame_accounts WHERE id = $1`, accountID).Scan(&hasUsername); err != nil {
		return err
	}
	if !hasUsername {
		return ErrNotUsernameAccount
	}
	result, err := tx.ExecContext(ctx, `UPDATE sesame_accounts SET recovery_code_hash = $2 WHERE id = $1 AND suspended_at IS NULL`, accountID, codeHash)
	if err != nil {
		return err
	}
	if err := affectedOrNotFound(result); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) HasRecoveryCode(ctx context.Context, accountID string) (bool, error) {
	var set bool
	err := s.db.QueryRowContext(ctx, `SELECT recovery_code_hash IS NOT NULL FROM sesame_accounts WHERE id = $1`, accountID).Scan(&set)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return set, err
}

func (s *PostgresStore) ChooseUsername(ctx context.Context, input UsernameChoice) (User, error) {
	if input.Names == nil {
		return User{}, names.ErrUnavailable
	}
	if len(input.RecoveryCodeHash) != sha256.Size {
		return User{}, errors.New("choosing a username needs a recovery code")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	var username sql.NullString
	var verified, suspended bool
	var generation int64
	err = tx.QueryRowContext(ctx, `
		SELECT username, email_verified_at IS NOT NULL, suspended_at IS NOT NULL, security_generation
		FROM sesame_accounts WHERE id = $1 FOR UPDATE
	`, input.AccountID).Scan(&username, &verified, &suspended, &generation)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return User{}, ErrNotFound
	case err != nil:
		return User{}, err
	case suspended:
		return User{}, ErrNotFound
	case generation != input.ExpectedGeneration:
		return User{}, ErrSecurityStateChanged
	case username.Valid:
		return User{}, ErrUsernameAlreadySet
	case !verified:
		return User{}, ErrEmailUnverified
	}
	name := input.Username
	var mailboxName string
	err = tx.QueryRowContext(ctx, `SELECT lower(split_part(primary_address, '@', 1)) FROM sesame_mail_mailboxes WHERE account_id = $1`, input.AccountID).Scan(&mailboxName)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if err := input.Names.Claim(ctx, tx, name, input.Now); err != nil {
			return User{}, err
		}
	case err != nil:
		return User{}, err
	default:
		name = mailboxName
		if err := input.Names.Claim(ctx, tx, name, input.Now); err != nil && !errors.Is(err, names.ErrTaken) {
			return User{}, err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE sesame_accounts SET username = $2, recovery_code_hash = $3 WHERE id = $1`, input.AccountID, name, input.RecoveryCodeHash)
	if isUniqueViolation(err) {
		return User{}, names.ErrTaken
	}
	if err != nil {
		return User{}, err
	}
	user, err := userByIDTx(ctx, tx, input.AccountID)
	if err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return user, nil
}
