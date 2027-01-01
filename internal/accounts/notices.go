package accounts

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"usesesame.app/backend/internal/authkit"
)

const (
	contactCodeDigits   = 6
	contactCodeAttempts = 5
	noticeListLimit     = 100
)

var (
	ErrNotUsernameAccount = errors.New("account signs in by email")
	ErrContactCodeInvalid = errors.New("contact code does not match")
	ErrNoRecoveryEmail    = errors.New("account has no recovery email")
)

type Notice struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Subject   string    `json:"subject"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"createdAt"`
}

type RecoveryEmailNotice func(tx *sql.Tx, updated User, previous string) error

type ContactStore interface {
	ListNotices(ctx context.Context, accountID string) ([]Notice, error)
	LatestSuspensionStatement(ctx context.Context, accountID string) (Notice, bool, error)
	StartRecoveryEmail(ctx context.Context, accountID string, expectedGeneration int64, email string, codeHash []byte, expiresAt time.Time, enqueue func(*sql.Tx) error) error
	ConfirmRecoveryEmail(ctx context.Context, accountID string, expectedGeneration int64, code string, now time.Time, notify RecoveryEmailNotice) (User, error)
	RemoveRecoveryEmail(ctx context.Context, accountID string, expectedGeneration int64, notify RecoveryEmailNotice) (User, error)
	CreatePasswordRecoveryForUsername(ctx context.Context, username string, tokenHash []byte, expiresAt time.Time) (User, bool, error)
}

var _ ContactStore = (*PostgresStore)(nil)

type NoticeWriter interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type NoticeEntry struct {
	AccountID        string
	Kind             string
	Subject          string
	Body             string
	SuspensionReason string
}

func RecordNotice(ctx context.Context, tx NoticeWriter, sealer *authkit.TextSealer, entry NoticeEntry) ([]string, error) {
	textSealer := sealer
	if entry.SuspensionReason != "" {
		textSealer = nil
	}
	accountID := entry.AccountID
	id, err := newNoticeID()
	if err != nil {
		return nil, err
	}
	subject, err := textSealer.Seal(NoticeSubjectText, id, entry.Subject)
	if err != nil {
		return nil, fmt.Errorf("encrypt account notice: %w", err)
	}
	body, err := textSealer.Seal(NoticeBodyText, id, entry.Body)
	if err != nil {
		return nil, fmt.Errorf("encrypt account notice: %w", err)
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_account_notices (id, account_id, kind, subject, body, text_encrypted, suspension_reason, created_at)
		SELECT $6::uuid, id, $2, $3, $4, $7, NULLIF($5, ''), clock_timestamp() FROM sesame_accounts WHERE id = $1
	`, accountID, entry.Kind, subject, body, entry.SuspensionReason, id, textSealer.Encrypts())
	if err != nil {
		return nil, fmt.Errorf("record account notice: %w", err)
	}
	if inserted, _ := result.RowsAffected(); inserted == 0 {
		return nil, ErrNotFound
	}
	return noticeAddresses(ctx, tx, sealer, accountID)
}

func HasNoticeAddress(ctx context.Context, tx *sql.Tx, accountID string) (bool, error) {
	var found bool
	err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM sesame_accounts
			WHERE id = $1 AND email IS NOT NULL AND (username IS NULL OR email_verified_at IS NOT NULL)
		) OR EXISTS (SELECT 1 FROM sesame_mail_mailboxes WHERE account_id = $1)
	`, accountID).Scan(&found)
	return found, err
}

func newNoticeID() (string, error) {
	id, err := newID()
	if err != nil {
		return "", err
	}
	return strings.Join([]string{id[:8], id[8:12], id[12:16], id[16:20], id[20:]}, "-"), nil
}

func noticeAddresses(ctx context.Context, tx NoticeWriter, sealer *authkit.TextSealer, accountID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT email FROM sesame_accounts
		WHERE id = $1 AND email IS NOT NULL AND (username IS NULL OR email_verified_at IS NOT NULL)
		UNION
		SELECT primary_address FROM sesame_mail_mailboxes WHERE account_id = $1
	`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list notice addresses: %w", err)
	}
	defer rows.Close()
	var addresses []string
	for rows.Next() {
		var address string
		if err := rows.Scan(sealer.ReadAddress(&address)); err != nil {
			return nil, fmt.Errorf("scan notice address: %w", err)
		}
		addresses = append(addresses, address)
	}
	return addresses, rows.Err()
}

func (s *PostgresStore) ListNotices(ctx context.Context, accountID string) ([]Notice, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id::text, kind, subject, body, text_encrypted, created_at FROM sesame_account_notices
		WHERE account_id = $1
		ORDER BY created_at DESC, id DESC
		LIMIT $2
	`, accountID, noticeListLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	notices := []Notice{}
	for rows.Next() {
		var notice Notice
		var encrypted bool
		if err := rows.Scan(&notice.ID, &notice.Kind, &notice.Subject, &notice.Body, &encrypted, &notice.CreatedAt); err != nil {
			return nil, err
		}
		if notice.Subject, err = s.text.Open(encrypted, NoticeSubjectText, notice.ID, notice.Subject); err != nil {
			return nil, err
		}
		if notice.Body, err = s.text.Open(encrypted, NoticeBodyText, notice.ID, notice.Body); err != nil {
			return nil, err
		}
		notice.CreatedAt = notice.CreatedAt.UTC()
		notices = append(notices, notice)
	}
	return notices, rows.Err()
}

func (s *PostgresStore) LatestSuspensionStatement(ctx context.Context, accountID string) (Notice, bool, error) {
	statement, err := SuspensionStatement(ctx, s.db, accountID)
	if statement == nil {
		return Notice{}, false, err
	}
	return *statement, true, nil
}

func SuspensionStatement(ctx context.Context, db *sql.DB, accountID string) (*Notice, error) {
	var notice Notice
	err := db.QueryRowContext(ctx, `
		SELECT notice.id::text, notice.kind, notice.subject, notice.body, notice.created_at
		FROM sesame_account_notices AS notice
		JOIN sesame_accounts AS account ON account.id = notice.account_id
		WHERE notice.account_id = $1 AND notice.kind = 'statement-of-reasons'
		  AND account.suspended_at IS NOT NULL AND notice.created_at >= account.suspended_at
		  AND notice.suspension_reason = account.suspended_reason
		ORDER BY notice.created_at DESC, notice.id DESC
		LIMIT 1
	`, accountID).Scan(&notice.ID, &notice.Kind, &notice.Subject, &notice.Body, &notice.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	notice.CreatedAt = notice.CreatedAt.UTC()
	return &notice, nil
}

func NewContactCode() (string, error) {
	limit := big.NewInt(1)
	for i := 0; i < contactCodeDigits; i++ {
		limit.Mul(limit, big.NewInt(10))
	}
	value, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", contactCodeDigits, value), nil
}

func HashContactCode(accountID, email, code string) []byte {
	sum := sha256.Sum256([]byte("sesame-contact-code-v1\x00" + accountID + "\x00" + email + "\x00" + code))
	return sum[:]
}

func (s *PostgresStore) StartRecoveryEmail(ctx context.Context, accountID string, expectedGeneration int64, email string, codeHash []byte, expiresAt time.Time, enqueue func(*sql.Tx) error) error {
	if len(codeHash) != sha256.Size {
		return errors.New("a contact code hash has 32 bytes")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockSecurityGenerationTx(ctx, tx, accountID, expectedGeneration); err != nil {
		return err
	}
	if err := requireActiveUsernameTx(ctx, tx, accountID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_contact_codes (account_id, email, code_hash, security_generation, attempts, expires_at)
		VALUES ($1, $2, $3, $4, 0, $5)
		ON CONFLICT (account_id) DO UPDATE
		SET email = EXCLUDED.email, code_hash = EXCLUDED.code_hash, delivery_id = EXCLUDED.delivery_id,
			security_generation = EXCLUDED.security_generation, attempts = 0, expires_at = EXCLUDED.expires_at
	`, accountID, s.text.StoredAddress(email), codeHash, expectedGeneration, expiresAt.UTC()); err != nil {
		return err
	}
	if enqueue == nil {
		return errors.New("a recovery email code requires a queue")
	}
	if err := enqueue(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func requireActiveUsernameTx(ctx context.Context, tx *sql.Tx, accountID string) error {
	var hasUsername, suspended bool
	err := tx.QueryRowContext(ctx, `SELECT username IS NOT NULL, suspended_at IS NOT NULL FROM sesame_accounts WHERE id = $1`, accountID).Scan(&hasUsername, &suspended)
	switch {
	case errors.Is(err, sql.ErrNoRows), err == nil && suspended:
		return ErrNotFound
	case err != nil:
		return err
	case !hasUsername:
		return ErrNotUsernameAccount
	}
	return nil
}

func (s *PostgresStore) ConfirmRecoveryEmail(ctx context.Context, accountID string, expectedGeneration int64, code string, now time.Time, notify RecoveryEmailNotice) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	if err := lockSecurityGenerationTx(ctx, tx, accountID, expectedGeneration); err != nil {
		return User{}, err
	}
	if err := requireActiveUsernameTx(ctx, tx, accountID); err != nil {
		return User{}, err
	}
	var email, previous string
	var codeHash []byte
	var codeGeneration int64
	var attempts int
	var expiresAt time.Time
	var previousVerified bool
	err = tx.QueryRowContext(ctx, `
		SELECT code.email, code.code_hash, code.security_generation, code.attempts, code.expires_at,
			COALESCE(account.email, ''), account.email_verified_at IS NOT NULL
		FROM sesame_contact_codes AS code
		JOIN sesame_accounts AS account ON account.id = code.account_id
		WHERE code.account_id = $1
		FOR UPDATE OF code
	`, accountID).Scan(s.text.ReadAddress(&email), &codeHash, &codeGeneration, &attempts, &expiresAt, s.text.ReadAddress(&previous), &previousVerified)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrContactCodeInvalid
	}
	if err != nil {
		return User{}, err
	}
	if fresh := time.Now(); fresh.After(now) {
		now = fresh
	}
	if codeGeneration != expectedGeneration || !now.Before(expiresAt) || attempts >= contactCodeAttempts {
		return User{}, s.endContactCode(ctx, tx, accountID)
	}
	if !hmac.Equal(HashContactCode(accountID, email, code), codeHash) {
		if attempts+1 >= contactCodeAttempts {
			return User{}, s.endContactCode(ctx, tx, accountID)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sesame_contact_codes SET attempts = attempts + 1 WHERE account_id = $1`, accountID); err != nil {
			return User{}, err
		}
		if err := tx.Commit(); err != nil {
			return User{}, err
		}
		return User{}, ErrContactCodeInvalid
	}
	_, err = tx.ExecContext(ctx, `UPDATE sesame_accounts SET email = $2, email_verified_at = $3 WHERE id = $1`, accountID, s.text.StoredAddress(email), now.UTC())
	if isUniqueViolation(err) {
		return User{}, ErrEmailTaken
	}
	if err != nil {
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_contact_codes WHERE account_id = $1`, accountID); err != nil {
		return User{}, err
	}
	if !previousVerified || previous == email {
		previous = ""
	}
	return s.commitRecoveryEmail(ctx, tx, accountID, previous, notify)
}

func (s *PostgresStore) endContactCode(ctx context.Context, tx *sql.Tx, accountID string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_contact_codes WHERE account_id = $1`, accountID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return ErrContactCodeInvalid
}

func (s *PostgresStore) RemoveRecoveryEmail(ctx context.Context, accountID string, expectedGeneration int64, notify RecoveryEmailNotice) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	if err := lockSecurityGenerationTx(ctx, tx, accountID, expectedGeneration); err != nil {
		return User{}, err
	}
	if err := requireActiveUsernameTx(ctx, tx, accountID); err != nil {
		return User{}, err
	}
	var hasEmail bool
	var previous string
	if err := tx.QueryRowContext(ctx, `
		SELECT email IS NOT NULL, CASE WHEN email_verified_at IS NOT NULL THEN COALESCE(email, '') ELSE '' END
		FROM sesame_accounts WHERE id = $1
	`, accountID).Scan(&hasEmail, s.text.ReadAddress(&previous)); err != nil {
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_contact_codes WHERE account_id = $1`, accountID); err != nil {
		return User{}, err
	}
	if !hasEmail {
		if err := tx.Commit(); err != nil {
			return User{}, err
		}
		return User{}, ErrNoRecoveryEmail
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_accounts SET email = NULL, email_verified_at = NULL WHERE id = $1`, accountID); err != nil {
		return User{}, err
	}
	return s.commitRecoveryEmail(ctx, tx, accountID, previous, notify)
}

func (s *PostgresStore) commitRecoveryEmail(ctx context.Context, tx *sql.Tx, accountID, previous string, notify RecoveryEmailNotice) (User, error) {
	if err := deletePendingAccountTokens(ctx, tx, accountID, TokenRecoverPassword); err != nil {
		return User{}, err
	}
	user, err := s.userByIDTx(ctx, tx, accountID)
	if err != nil {
		return User{}, err
	}
	if notify == nil {
		return User{}, errors.New("a recovery email change requires a notice")
	}
	if err := notify(tx, user, previous); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return user, nil
}

func (s *PostgresStore) CreatePasswordRecoveryForUsername(ctx context.Context, username string, tokenHash []byte, expiresAt time.Time) (User, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, false, err
	}
	defer tx.Rollback()
	var user User
	err = tx.QueryRowContext(ctx, `
		SELECT id, username, email, email_verified_at IS NOT NULL, ready, beta_access FROM sesame_accounts
		WHERE username = $1 AND email IS NOT NULL AND email_verified_at IS NOT NULL
		FOR NO KEY UPDATE
	`, username).Scan(&user.ID, &user.Username, s.text.ReadAddress(&user.Email), &user.EmailVerified, &user.Ready, &user.BetaAccess)
	found := err == nil
	if errors.Is(err, sql.ErrNoRows) {
		if user.ID, err = newID(); err != nil {
			return User{}, false, err
		}
	} else if err != nil {
		return User{}, false, err
	}
	if err := replaceRecoveryTokenTx(ctx, tx, user.ID, found, tokenHash, expiresAt); err != nil {
		return User{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, false, err
	}
	if !found {
		return User{}, false, nil
	}
	return user, true, nil
}
