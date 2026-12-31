package accounts

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	TokenVerifyEmail     = "verify_email"
	TokenRecoverPassword = "recover_password"
	TokenChangeEmail     = "change_email"
)

type SessionConfirmationStore interface {
	ConfirmSession(context.Context, []byte, time.Time) error
	ConsumeSessionConfirmation(context.Context, []byte, time.Time, time.Duration) (bool, error)
	CredentialSetupRequired(context.Context, string) (bool, error)
}

// Website-account lifecycle and browser-session security; no vault-data methods.
type AccountSecurityStore interface {
	RegisterEligible(context.Context, Registration) (User, error)
	SessionForToken(context.Context, []byte) (User, SessionInfo, error)
	MarkSessionAuthenticated(context.Context, []byte, time.Time) error
	SessionsForAccount(context.Context, string) ([]SessionInfo, error)
	DeleteSessionForAccount(context.Context, string, string) error
	RevokeAllSessions(context.Context, string) error
	ChangePasswordAndRotateSession(context.Context, PasswordRotation) error
	CreateEmailVerification(context.Context, string, []byte, time.Time) error
	VerifyEmail(context.Context, TokenSessionRotation) (User, error)
	CreatePasswordRecovery(context.Context, string, []byte, time.Time) (User, bool, error)
	ResetPasswordAndRotateSession(context.Context, TokenPasswordRotation) (User, error)
	CreateEmailChange(context.Context, string, int64, string, []byte, time.Time) error
	EnrollPassword(context.Context, string, int64, string) error
	CredentialSetupRequired(context.Context, string) (bool, error)
	ConfirmEmailChangeAndRotateSession(context.Context, TokenSessionRotation) (EmailChangeResult, error)
	AccountAccess(context.Context, string) (Access, error)
	SignedDownloads(context.Context, string) ([]DownloadRelease, error)
	CreateOrRefreshDownloadTicket(context.Context, DownloadTicketRequest) (DownloadTicket, error)
	// Reads without consuming, so delivery can be validated before the one-time redemption.
	PeekDownloadTicket(context.Context, string, []byte, time.Time) (DownloadTicket, error)
	MarkDownloadTicketRedeemed(context.Context, string, []byte, time.Time) error
	CreateSupportRequest(context.Context, SupportRequest) (string, error)
	SupportTicketsForAccount(context.Context, string) ([]SupportTicketSummary, error)
	SupportTicketForAccount(context.Context, string, string) (SupportTicketDetail, error)
	MarkSupportRead(context.Context, string, string, string) error
	ReplyToSupportTicket(context.Context, string, string, string) (SupportTicketDetail, error)
	CloseSupportTicket(context.Context, string, string, time.Time) (SupportTicketDetail, error)
	ReopenSupportTicket(context.Context, string, string, time.Time) (SupportTicketDetail, error)
	SupportTicketForAccessToken(context.Context, []byte) (SupportTicketDetail, error)
	ReplyToSupportTicketWithAccessToken(context.Context, []byte, string) (SupportTicketDetail, error)
	AttachSupportTicket(context.Context, string, string) (SupportTicketDetail, error)
}

var _ AccountSecurityStore = (*PostgresStore)(nil)

type Registration struct {
	Email                 string
	PasswordHash          string
	VerificationTokenHash []byte
	VerificationExpiresAt time.Time
	InviteHash            []byte
	AllowPublic           bool
	RequireInviteMode     bool
	TermsAcceptedAt       time.Time
	TermsVersion          string
	PrivacyAcknowledgedAt time.Time
	PrivacyVersion        string
}

type SessionInfo struct {
	ID              string    `json:"id"`
	Label           string    `json:"label"`
	CreatedAt       time.Time `json:"createdAt"`
	LastSeenAt      time.Time `json:"lastSeenAt"`
	AuthenticatedAt time.Time `json:"authenticatedAt"`
	ExpiresAt       time.Time `json:"expiresAt"`
	Current         bool      `json:"current"`

	SecurityGeneration int64 `json:"-"`
}

type PasswordRotation struct {
	AccountID            string
	ExpectedGeneration   int64
	ExpectedPasswordHash string
	PasswordHash         string
	SessionTokenHash     []byte
	SessionExpiresAt     time.Time
	SessionLabel         string
	AuthenticatedAt      time.Time
}

type TokenPasswordRotation struct {
	TokenHash            []byte
	PasswordHash         string
	SessionTokenHash     []byte
	SessionExpiresAt     time.Time
	SessionLabel         string
	AuthenticatedAt      time.Time
	TwoStepCodeAccepted  bool
	RecoveryCodeHash     []byte
	NextRecoveryCodeHash []byte
}

type TokenSessionRotation struct {
	TokenHash        []byte
	SessionTokenHash []byte
	SessionExpiresAt time.Time
	SessionLabel     string
	AuthenticatedAt  time.Time
	// ConfirmPassword is read only when an email address is verified for the first time. Empty clears the registration password.
	ConfirmPassword string
}

type EmailChangeResult struct {
	User           User
	PreviousEmail  string
	SignInRequired bool
}

var ErrRegistrationClosed = errors.New("registration closed")

func lockInviteMode(ctx context.Context, tx *sql.Tx) error {
	var mode string
	err := tx.QueryRowContext(ctx, `SELECT value FROM sesame_feature_flags WHERE key = 'registration_mode' FOR SHARE`).Scan(&mode)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && mode != "invite") {
		return ErrRegistrationClosed
	}
	return err
}

func (s *PostgresStore) lockRegistrationInvite(ctx context.Context, tx *sql.Tx, hash []byte, email string) (bool, error) {
	var bound sql.NullString
	var available, valid bool
	err := tx.QueryRowContext(ctx, `
		WITH locked AS MATERIALIZED (
			SELECT email, uses, max_uses, expires_at, revoked_at
			FROM sesame_beta_invites WHERE code_hash = $1 FOR UPDATE
		)
		SELECT email, uses < max_uses, revoked_at IS NULL AND expires_at > clock_timestamp()
		FROM locked
	`, hash).Scan(&bound, &available, &valid)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotEligible
	}
	if err != nil {
		return false, err
	}
	if !valid {
		return false, ErrNotEligible
	}
	if bound.Valid {
		invited, err := s.text.OpenAddress(bound.String)
		if err != nil {
			return false, err
		}
		if email == "" || invited != email {
			return false, ErrNotEligible
		}
	}
	return available, nil
}

func consumeInvite(ctx context.Context, tx *sql.Tx, hash []byte) error {
	result, err := tx.ExecContext(ctx, `
		UPDATE sesame_beta_invites SET uses = uses + 1
		WHERE code_hash = $1 AND uses < max_uses AND revoked_at IS NULL
		AND expires_at > clock_timestamp()`, hash)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotEligible
	}
	return err
}

func (s *PostgresStore) RegisterEligible(ctx context.Context, input Registration) (User, error) {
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

	eligible := input.AllowPublic
	uniform := false
	inviteUsable := false
	if !eligible && len(input.InviteHash) > 0 {
		inviteUsable, err = s.lockRegistrationInvite(ctx, tx, input.InviteHash, input.Email)
		if err != nil {
			return User{}, err
		}
	}
	if !eligible {
		var status string
		err = tx.QueryRowContext(ctx, `SELECT status FROM sesame_beta_eligibility WHERE email = $1 FOR UPDATE`, s.text.StoredAddress(input.Email)).Scan(&status)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return User{}, err
		case status == "registered", status == "revoked":
			uniform = true
		default:
			eligible = status == "eligible"
		}
	}
	inviteUsed := false
	if !eligible && !uniform && inviteUsable {
		eligible = true
		inviteUsed = true
	}
	if uniform || !eligible {
		return User{}, ErrRegistrationNotCreated
	}

	accountID, err := newID()
	if err != nil {
		return User{}, err
	}
	user := User{ID: accountID, Email: input.Email, BetaAccess: true}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO sesame_accounts (
			id, email, password_hash, beta_access,
			terms_accepted_at, terms_version,
			privacy_acknowledged_at, privacy_version
		)
		VALUES ($1, $2, $3, TRUE, $4, $5, $6, $7)
	`, user.ID, s.text.StoredAddress(user.Email), input.PasswordHash,
		input.TermsAcceptedAt, input.TermsVersion,
		input.PrivacyAcknowledgedAt, input.PrivacyVersion)
	if isUniqueViolation(err) {
		return User{}, ErrEmailTaken
	}
	if err != nil {
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_account_tokens (token_hash, account_id, purpose, expires_at)
		VALUES ($1, $2, $3, $4)
	`, input.VerificationTokenHash, user.ID, TokenVerifyEmail, input.VerificationExpiresAt); err != nil {
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_beta_eligibility SET status = 'registered', registered_at = NOW() WHERE email = $1`, s.text.StoredAddress(input.Email)); err != nil {
		return User{}, err
	}
	if inviteUsed {
		if err := consumeInvite(ctx, tx, input.InviteHash); err != nil {
			if errors.Is(err, ErrNotEligible) {
				return User{}, ErrRegistrationNotCreated
			}
			return User{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return user, nil
}

func (s *PostgresStore) SessionForToken(ctx context.Context, tokenHash []byte) (User, SessionInfo, error) {
	var user User
	var session SessionInfo
	err := s.db.QueryRowContext(ctx, `
		UPDATE sesame_sessions AS session
		SET last_seen_at = date_trunc('day', NOW(), 'UTC')
		FROM sesame_accounts AS account
		WHERE session.token_hash = $1 AND session.expires_at > NOW() AND account.id = session.account_id
			AND account.suspended_at IS NULL
		RETURNING account.id, COALESCE(account.username, ''), COALESCE(account.email, ''), account.email_verified_at IS NOT NULL, account.ready, account.beta_access, account.security_generation,
			session.id, session.label, session.created_at, session.last_seen_at, session.authenticated_at, session.expires_at
	`, tokenHash).Scan(&user.ID, &user.Username, s.text.ReadAddress(&user.Email), &user.EmailVerified, &user.Ready, &user.BetaAccess, &session.SecurityGeneration,
		&session.ID, &session.Label, &session.CreatedAt, &session.LastSeenAt, &session.AuthenticatedAt, &session.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, SessionInfo{}, ErrNotFound
	}
	return user, session, err
}

func (s *PostgresStore) MarkSessionAuthenticated(ctx context.Context, tokenHash []byte, authenticatedAt time.Time) error {
	result, err := s.db.ExecContext(ctx, `UPDATE sesame_sessions SET authenticated_at = $2, last_seen_at = date_trunc('day', $2::timestamptz, 'UTC') WHERE token_hash = $1 AND expires_at > $2`, tokenHash, authenticatedAt)
	if err != nil {
		return err
	}
	return affectedOrNotFound(result)
}

func (s *PostgresStore) ConfirmSession(ctx context.Context, tokenHash []byte, confirmedAt time.Time) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE sesame_sessions SET authenticated_at = $2, last_seen_at = date_trunc('day', $2::timestamptz, 'UTC'), confirmed_at = $2
		WHERE token_hash = $1 AND expires_at > $2
	`, tokenHash, confirmedAt)
	if err != nil {
		return err
	}
	return affectedOrNotFound(result)
}

func (s *PostgresStore) ConsumeSessionConfirmation(ctx context.Context, tokenHash []byte, now time.Time, maxAge time.Duration) (bool, error) {
	result, err := s.db.ExecContext(ctx, `
		UPDATE sesame_sessions SET confirmed_at = NULL
		WHERE token_hash = $1 AND expires_at > $2 AND confirmed_at IS NOT NULL AND confirmed_at > $3 AND confirmed_at <= $2
	`, tokenHash, now, now.Add(-maxAge))
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

func (s *PostgresStore) SessionsForAccount(ctx context.Context, accountID string) ([]SessionInfo, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, label, created_at, last_seen_at, authenticated_at, expires_at
		FROM sesame_sessions WHERE account_id = $1 AND expires_at > NOW()
		ORDER BY last_seen_at DESC, created_at DESC
	`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessions := make([]SessionInfo, 0)
	for rows.Next() {
		var session SessionInfo
		if err := rows.Scan(&session.ID, &session.Label, &session.CreatedAt, &session.LastSeenAt, &session.AuthenticatedAt, &session.ExpiresAt); err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}
	return sessions, rows.Err()
}

func (s *PostgresStore) DeleteSessionForAccount(ctx context.Context, accountID, sessionID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `DELETE FROM sesame_sessions WHERE account_id = $1 AND id = $2`, accountID, sessionID)
	if err != nil {
		return err
	}
	if err := affectedOrNotFound(result); err != nil {
		return err
	}
	if err := revokeOIDCForSessionTx(ctx, tx, sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) RevokeAllSessions(ctx context.Context, accountID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := invalidatePendingCapabilitiesTx(ctx, tx, accountID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_sessions WHERE account_id = $1`, accountID); err != nil {
		return err
	}
	if err := deleteDesktopConnectionsTx(ctx, tx, accountID); err != nil {
		return err
	}
	return tx.Commit()
}

func invalidatePendingCapabilitiesTx(ctx context.Context, tx *sql.Tx, accountID string) error {
	result, err := tx.ExecContext(ctx, `UPDATE sesame_accounts SET security_generation = security_generation + 1 WHERE id = $1`, accountID)
	if err != nil {
		return err
	}
	if err := affectedOrNotFound(result); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE sesame_desktop_link_codes SET cancelled_at = NOW()
		WHERE account_id = $1 AND used_at IS NULL AND cancelled_at IS NULL
	`, accountID); err != nil {
		return err
	}
	return deletePendingAccountTokens(ctx, tx, accountID, TokenChangeEmail)
}

func lockSecurityGenerationTx(ctx context.Context, tx *sql.Tx, accountID string, expectedGeneration int64) error {
	var generation int64
	err := tx.QueryRowContext(ctx, `SELECT security_generation FROM sesame_accounts WHERE id = $1 FOR NO KEY UPDATE`, accountID).Scan(&generation)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if generation != expectedGeneration {
		return ErrSecurityStateChanged
	}
	return nil
}

func deleteDesktopConnectionsTx(ctx context.Context, tx *sql.Tx, accountID string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM sesame_desktop_connections WHERE account_id = $1`, accountID)
	return err
}

func (s *PostgresStore) ChangePasswordAndRotateSession(ctx context.Context, input PasswordRotation) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockSecurityGenerationTx(ctx, tx, input.AccountID, input.ExpectedGeneration); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE sesame_accounts SET password_hash = $2 WHERE id = $1 AND password_hash = $3`, input.AccountID, input.PasswordHash, input.ExpectedPasswordHash)
	if err != nil {
		return err
	}
	if err := affectedOrNotFound(result); err != nil {
		return err
	}
	if err := invalidatePendingCapabilitiesTx(ctx, tx, input.AccountID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_sessions WHERE account_id = $1`, input.AccountID); err != nil {
		return err
	}
	if err := deleteDesktopConnectionsTx(ctx, tx, input.AccountID); err != nil {
		return err
	}
	if err := insertSessionTx(ctx, tx, input.AccountID, input.SessionTokenHash, input.SessionExpiresAt, input.SessionLabel, input.AuthenticatedAt); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) CreateEmailVerification(ctx context.Context, accountID string, tokenHash []byte, expiresAt time.Time) error {
	return s.replaceAccountToken(ctx, accountID, TokenVerifyEmail, "", tokenHash, expiresAt)
}

func (s *PostgresStore) VerifyEmail(ctx context.Context, input TokenSessionRotation) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	accountID, err := lockAccountForToken(ctx, tx, input.TokenHash, TokenVerifyEmail, input.AuthenticatedAt)
	if err != nil {
		return User{}, err
	}
	if _, _, err := consumeAccountToken(ctx, tx, input.TokenHash, TokenVerifyEmail, input.AuthenticatedAt); err != nil {
		return User{}, err
	}
	var wasVerified, hasUsername, suspended bool
	var registrationHash string
	if err := tx.QueryRowContext(ctx, `SELECT email_verified_at IS NOT NULL, password_hash, username IS NOT NULL, suspended_at IS NOT NULL FROM sesame_accounts WHERE id = $1 FOR NO KEY UPDATE`, accountID).Scan(&wasVerified, &registrationHash, &hasUsername, &suspended); err != nil {
		return User{}, err
	}
	protection, err := twoStepMethodTx(ctx, tx, accountID)
	if err != nil {
		return User{}, err
	}
	if hasUsername || protection != "" {
		return User{}, ErrTokenExpired
	}
	if suspended {
		return User{}, &SuspendedError{AccountID: accountID}
	}
	// The mailbox proves the address, not that its owner chose the password.
	// Only a verifier who also knows the password keeps it; the error rolls the token back.
	keepPassword := false
	if !wasVerified && input.ConfirmPassword != "" {
		if registrationHash == "" {
			if err := DummyVerifyPasswordContext(ctx); err != nil {
				return User{}, err
			}
			return User{}, ErrPasswordIncorrect
		}
		matched, err := VerifyPasswordContext(ctx, registrationHash, input.ConfirmPassword)
		if err != nil {
			return User{}, err
		}
		if !matched {
			return User{}, ErrPasswordIncorrect
		}
		keepPassword = true
	}
	var user User
	err = tx.QueryRowContext(ctx, `
		UPDATE sesame_accounts SET email_verified_at = COALESCE(email_verified_at, NOW())
		WHERE id = $1
		RETURNING id, COALESCE(username, ''), COALESCE(email, ''), TRUE, ready, beta_access
	`, accountID).Scan(&user.ID, &user.Username, s.text.ReadAddress(&user.Email), &user.EmailVerified, &user.Ready, &user.BetaAccess)
	if err != nil {
		return User{}, err
	}
	if !wasVerified {
		if err := invalidatePendingCapabilitiesTx(ctx, tx, accountID); err != nil {
			return User{}, err
		}
	}
	if err := revokePreVerificationCredentials(ctx, tx, accountID, wasVerified); err != nil {
		return User{}, err
	}
	if !wasVerified && !keepPassword {
		if _, err := tx.ExecContext(ctx, `UPDATE sesame_accounts SET password_hash = '' WHERE id = $1`, accountID); err != nil {
			return User{}, err
		}
	}
	if err := insertSessionTx(ctx, tx, accountID, input.SessionTokenHash, input.SessionExpiresAt, input.SessionLabel, input.AuthenticatedAt); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return user, nil
}

func (s *PostgresStore) CreatePasswordRecovery(ctx context.Context, email string, tokenHash []byte, expiresAt time.Time) (User, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, false, err
	}
	defer tx.Rollback()
	var user User
	err = tx.QueryRowContext(ctx, `SELECT id, COALESCE(username, ''), email, email_verified_at IS NOT NULL, ready, beta_access FROM sesame_accounts WHERE email = $1 AND (username IS NULL OR email_verified_at IS NOT NULL) FOR NO KEY UPDATE`, s.text.StoredAddress(email)).
		Scan(&user.ID, &user.Username, s.text.ReadAddress(&user.Email), &user.EmailVerified, &user.Ready, &user.BetaAccess)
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
		return User{Email: email}, false, nil
	}
	return user, true, nil
}

func (s *PostgresStore) ResetPasswordAndRotateSession(ctx context.Context, input TokenPasswordRotation) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	accountID, err := lockAccountForToken(ctx, tx, input.TokenHash, TokenRecoverPassword, input.AuthenticatedAt)
	if err != nil {
		return User{}, err
	}
	if _, _, err := consumeAccountToken(ctx, tx, input.TokenHash, TokenRecoverPassword, input.AuthenticatedAt); err != nil {
		return User{}, err
	}
	var wasVerified, suspended bool
	if err := tx.QueryRowContext(ctx, `SELECT email_verified_at IS NOT NULL, suspended_at IS NOT NULL FROM sesame_accounts WHERE id = $1`, accountID).Scan(&wasVerified, &suspended); err != nil {
		return User{}, err
	}
	if suspended {
		return User{}, &SuspendedError{AccountID: accountID}
	}
	keepPasskeys, err := passSecondStepForResetTx(ctx, tx, accountID, input)
	if err != nil {
		return User{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE sesame_accounts SET password_hash = $2 WHERE id = $1 AND suspended_at IS NULL`, accountID, input.PasswordHash)
	if err != nil {
		return User{}, err
	}
	if err := affectedOrNotFound(result); err != nil {
		return User{}, err
	}
	if err := invalidatePendingCapabilitiesTx(ctx, tx, accountID); err != nil {
		return User{}, err
	}
	if err := revokePreVerificationCredentials(ctx, tx, accountID, wasVerified); err != nil {
		return User{}, err
	}
	if !keepPasskeys {
		if err := deletePasskeysTx(ctx, tx, accountID); err != nil {
			return User{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_desktop_connections WHERE account_id = $1`, accountID); err != nil {
		return User{}, err
	}
	if err := deleteDesktopConnectionsTx(ctx, tx, accountID); err != nil {
		return User{}, err
	}
	if err := insertSessionTx(ctx, tx, accountID, input.SessionTokenHash, input.SessionExpiresAt, input.SessionLabel, input.AuthenticatedAt); err != nil {
		return User{}, err
	}
	user, err := s.userByIDTx(ctx, tx, accountID)
	if err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return user, nil
}

func passSecondStepForResetTx(ctx context.Context, tx *sql.Tx, accountID string, input TokenPasswordRotation) (bool, error) {
	method, err := twoStepMethodTx(ctx, tx, accountID)
	if err != nil {
		return false, err
	}
	if method == "" {
		if len(input.RecoveryCodeHash) != 0 {
			return false, ErrTokenExpired
		}
		return false, nil
	}
	if len(input.RecoveryCodeHash) != 0 {
		return false, spendRecoveryCodeTx(ctx, tx, accountID, input.RecoveryCodeHash, input.NextRecoveryCodeHash)
	}
	if method == TwoStepPasskey {
		return false, ErrRecoveryCodeRequired
	}
	if !input.TwoStepCodeAccepted {
		return false, ErrSecondStepRequired
	}
	return true, nil
}

func deletePasskeysTx(ctx context.Context, tx *sql.Tx, accountID string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM sesame_webauthn_credentials WHERE account_id = $1`, accountID)
	return err
}

func revokePreVerificationCredentials(ctx context.Context, tx *sql.Tx, accountID string, accountWasVerified bool) error {
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_accounts SET security_generation = security_generation + 1 WHERE id = $1`, accountID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_sessions WHERE account_id = $1`, accountID); err != nil {
		return err
	}
	if accountWasVerified {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM sesame_webauthn_credentials
		WHERE account_id = $1 AND created_at < COALESCE((SELECT email_verified_at FROM sesame_accounts WHERE id = $1), NOW())
	`, accountID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM sesame_desktop_connections
		WHERE account_id = $1 AND created_at < COALESCE((SELECT email_verified_at FROM sesame_accounts WHERE id = $1), NOW())
	`, accountID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE sesame_desktop_link_codes SET cancelled_at = NOW()
		WHERE account_id = $1 AND used_at IS NULL AND cancelled_at IS NULL
			AND created_at < COALESCE((SELECT email_verified_at FROM sesame_accounts WHERE id = $1), NOW())
	`, accountID); err != nil {
		return err
	}
	return nil
}

func (s *PostgresStore) CreateEmailChange(ctx context.Context, accountID string, expectedGeneration int64, newEmail string, tokenHash []byte, expiresAt time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockSecurityGenerationTx(ctx, tx, accountID, expectedGeneration); err != nil {
		return err
	}
	var verified bool
	if err := tx.QueryRowContext(ctx, `SELECT email_verified_at IS NOT NULL AND username IS NULL FROM sesame_accounts WHERE id = $1`, accountID).Scan(&verified); err != nil {
		return err
	}
	if !verified {
		return ErrEmailUnverified
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_accounts WHERE email = $1 AND (username IS NULL OR email_verified_at IS NOT NULL) AND id <> $2)`, s.text.StoredAddress(newEmail), accountID).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return ErrEmailTaken
	}
	if err := deletePendingAccountTokens(ctx, tx, accountID, TokenChangeEmail); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_account_tokens (token_hash, account_id, purpose, payload, expires_at, security_generation)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, tokenHash, accountID, TokenChangeEmail, s.text.StoredAddress(newEmail), expiresAt, expectedGeneration); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) ConfirmEmailChangeAndRotateSession(ctx context.Context, input TokenSessionRotation) (EmailChangeResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return EmailChangeResult{}, err
	}
	defer tx.Rollback()
	accountID, err := lockAccountForToken(ctx, tx, input.TokenHash, TokenChangeEmail, input.AuthenticatedAt)
	if err != nil {
		return EmailChangeResult{}, err
	}
	var previousEmail string
	var accountGeneration int64
	var verified bool
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(email, ''), security_generation, email_verified_at IS NOT NULL AND username IS NULL FROM sesame_accounts WHERE id = $1
	`, accountID).Scan(s.text.ReadAddress(&previousEmail), &accountGeneration, &verified); err != nil {
		return EmailChangeResult{}, err
	}
	var tokenGeneration int64
	if err := tx.QueryRowContext(ctx, `
		SELECT security_generation FROM sesame_account_tokens
		WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND expires_at > $3
	`, input.TokenHash, TokenChangeEmail, input.AuthenticatedAt).Scan(&tokenGeneration); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return EmailChangeResult{}, ErrTokenExpired
		}
		return EmailChangeResult{}, err
	}
	if !verified || accountGeneration != tokenGeneration {
		return EmailChangeResult{}, ErrTokenExpired
	}
	_, payload, err := consumeAccountToken(ctx, tx, input.TokenHash, TokenChangeEmail, input.AuthenticatedAt)
	if err != nil {
		return EmailChangeResult{}, err
	}
	newEmail, err := s.text.OpenAddress(payload)
	if err != nil {
		return EmailChangeResult{}, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sesame_accounts SET email = $2, email_verified_at = $3 WHERE id = $1`, accountID, s.text.StoredAddress(newEmail), input.AuthenticatedAt)
	if isUniqueViolation(err) {
		return EmailChangeResult{}, ErrEmailTaken
	}
	if err != nil {
		return EmailChangeResult{}, err
	}
	if err := invalidatePendingCapabilitiesTx(ctx, tx, accountID); err != nil {
		return EmailChangeResult{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_sessions WHERE account_id = $1`, accountID); err != nil {
		return EmailChangeResult{}, err
	}
	if err := deletePendingAccountTokens(ctx, tx, accountID, TokenRecoverPassword); err != nil {
		return EmailChangeResult{}, err
	}
	protection, err := twoStepMethodTx(ctx, tx, accountID)
	if err != nil {
		return EmailChangeResult{}, err
	}
	if protection == "" {
		if err := deletePasskeysTx(ctx, tx, accountID); err != nil {
			return EmailChangeResult{}, err
		}
		if err := insertSessionTx(ctx, tx, accountID, input.SessionTokenHash, input.SessionExpiresAt, input.SessionLabel, input.AuthenticatedAt); err != nil {
			return EmailChangeResult{}, err
		}
	}
	user, err := s.userByIDTx(ctx, tx, accountID)
	if err != nil {
		return EmailChangeResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return EmailChangeResult{}, err
	}
	return EmailChangeResult{User: user, PreviousEmail: previousEmail, SignInRequired: protection != ""}, nil
}

func (s *PostgresStore) EnrollPassword(ctx context.Context, accountID string, expectedGeneration int64, passwordHash string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockSecurityGenerationTx(ctx, tx, accountID, expectedGeneration); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE sesame_accounts SET password_hash = $2
		WHERE id = $1 AND password_hash = '' AND ready AND suspended_at IS NULL
	`, accountID, passwordHash)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected > 0 {
		if err := endProtectionTx(ctx, tx, accountID, nil); err != nil {
			return err
		}
		if err := invalidatePendingCapabilitiesTx(ctx, tx, accountID); err != nil {
			return err
		}
		return tx.Commit()
	}
	var ready bool
	var hasPassword bool
	err = tx.QueryRowContext(ctx, `SELECT ready, password_hash <> '' FROM sesame_accounts WHERE id = $1 AND suspended_at IS NULL`, accountID).Scan(&ready, &hasPassword)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !ready {
		return ErrEmailUnverified
	}
	if hasPassword {
		return ErrPasswordAlreadySet
	}
	return ErrNotFound
}

func (s *PostgresStore) CredentialSetupRequired(ctx context.Context, accountID string) (bool, error) {
	var required bool
	err := s.db.QueryRowContext(ctx, `
		SELECT account.email_verified_at IS NOT NULL AND account.password_hash = ''
			AND NOT EXISTS (SELECT 1 FROM sesame_webauthn_credentials WHERE account_id = account.id)
		FROM sesame_accounts AS account WHERE account.id = $1
	`, accountID).Scan(&required)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return required, err
}

func (s *PostgresStore) replaceAccountToken(ctx context.Context, accountID, purpose, payload string, tokenHash []byte, expiresAt time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := replaceAccountTokenTx(ctx, tx, accountID, purpose, payload, tokenHash, expiresAt); err != nil {
		return err
	}
	return tx.Commit()
}

func replaceAccountTokenTx(ctx context.Context, tx *sql.Tx, accountID, purpose, payload string, tokenHash []byte, expiresAt time.Time) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_account_tokens WHERE account_id = $1 AND purpose = $2 AND used_at IS NULL`, accountID, purpose); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_account_tokens (token_hash, account_id, purpose, payload, expires_at)
		SELECT $1, $2, $3, $4, $5
		WHERE EXISTS (SELECT 1 FROM sesame_accounts WHERE id = $2)
	`, tokenHash, accountID, purpose, payload, expiresAt)
	return err
}

func replaceRecoveryTokenTx(ctx context.Context, tx *sql.Tx, accountID string, found bool, tokenHash []byte, expiresAt time.Time) error {
	if found {
		return replaceAccountTokenTx(ctx, tx, accountID, TokenRecoverPassword, "", tokenHash, expiresAt)
	}
	if err := deletePendingAccountTokens(ctx, tx, accountID, TokenRecoverPassword); err != nil {
		return err
	}
	return CommitLikeAWrite(ctx, tx)
}

func CommitLikeAWrite(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}) error {
	_, err := db.ExecContext(ctx, `SELECT pg_logical_emit_message(true, 'sesame', '')`)
	return err
}

func deletePendingAccountTokens(ctx context.Context, tx *sql.Tx, accountID, purpose string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM sesame_account_tokens WHERE account_id = $1 AND purpose = $2 AND used_at IS NULL`, accountID, purpose)
	return err
}

func lockAccountForToken(ctx context.Context, tx *sql.Tx, tokenHash []byte, purpose string, now time.Time) (string, error) {
	var accountID string
	err := tx.QueryRowContext(ctx, `
		SELECT account_id FROM sesame_account_tokens
		WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND expires_at > $3
	`, tokenHash, purpose, now).Scan(&accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrTokenExpired
	}
	if err != nil {
		return "", err
	}
	var locked string
	err = tx.QueryRowContext(ctx, `SELECT id FROM sesame_accounts WHERE id = $1 FOR NO KEY UPDATE`, accountID).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrTokenExpired
	}
	if err != nil {
		return "", err
	}
	return locked, nil
}

func consumeAccountToken(ctx context.Context, tx *sql.Tx, tokenHash []byte, purpose string, now time.Time) (string, string, error) {
	var accountID, payload string
	err := tx.QueryRowContext(ctx, `
		UPDATE sesame_account_tokens SET used_at = $3
		WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND expires_at > $3
		RETURNING account_id, payload
	`, tokenHash, purpose, now).Scan(&accountID, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrTokenExpired
	}
	return accountID, payload, err
}

func sessionLabel(label string) string {
	if label == "" {
		return "Browser"
	}
	return label
}

func insertSessionTx(ctx context.Context, tx *sql.Tx, accountID string, tokenHash []byte, expiresAt time.Time, label string, authenticatedAt time.Time) error {
	id, err := newID()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO sesame_sessions (id, token_hash, account_id, expires_at, label, authenticated_at, last_seen_at)
		VALUES ($1, $2, $3, $4, $5, $6, date_trunc('day', $6::timestamptz, 'UTC'))
	`, id, tokenHash, accountID, expiresAt, sessionLabel(label), authenticatedAt)
	return err
}

func (s *PostgresStore) userByIDTx(ctx context.Context, tx *sql.Tx, accountID string) (User, error) {
	var user User
	err := tx.QueryRowContext(ctx, `SELECT id, COALESCE(username, ''), COALESCE(email, ''), email_verified_at IS NOT NULL, ready, beta_access, suspended_at IS NOT NULL, security_generation FROM sesame_accounts WHERE id = $1`, accountID).
		Scan(&user.ID, &user.Username, s.text.ReadAddress(&user.Email), &user.EmailVerified, &user.Ready, &user.BetaAccess, &user.Suspended, &user.SecurityGeneration)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return user, err
}
