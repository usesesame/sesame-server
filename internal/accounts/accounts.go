package accounts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"usesesame.app/backend/internal/authkit"
)

const (
	DesktopConnectionLifetime    = 90 * 24 * time.Hour
	DesktopConnectionRenewBefore = 60 * 24 * time.Hour
)

var (
	ErrEmailTaken                 = errors.New("email already registered")
	ErrNotFound                   = errors.New("account not found")
	ErrNotEligible                = errors.New("account is not eligible for registration")
	ErrRegistrationNotCreated     = errors.New("registration did not create an account")
	ErrTokenExpired               = errors.New("account action token is invalid or expired")
	ErrPasswordIncorrect          = errors.New("password does not match the one chosen at registration")
	ErrRecentAuthRequired         = errors.New("recent authentication is required")
	ErrSupportTicketClosed        = errors.New("support ticket is closed")
	ErrSupportTicketReopenExpired = errors.New("support ticket can no longer be reopened")
	ErrEmailUnverified            = errors.New("account email is not verified")
	ErrSecurityStateChanged       = errors.New("account security state changed")
	ErrPasswordAlreadySet         = errors.New("account already has a password")
	ErrLastSignInMethod           = errors.New("the last way to sign in cannot be removed")
	ErrIdempotencyConflict        = errors.New("idempotency key does not match this request")
	ErrDownloadTicketUsed         = errors.New("download ticket has already been redeemed")
)

type SuspendedError struct {
	AccountID string
}

func (*SuspendedError) Error() string { return "account is suspended" }

type User struct {
	ID            string `json:"id"`
	Username      string `json:"username,omitempty"`
	Email         string `json:"email,omitempty"`
	EmailVerified bool   `json:"emailVerified"`
	Ready         bool   `json:"ready"`
	BetaAccess    bool   `json:"betaAccess"`
	Suspended     bool   `json:"-"`

	SecurityGeneration int64 `json:"-"`
}

func (u User) SignInName() string {
	if u.Username != "" {
		return u.Username
	}
	return u.Email
}

type Store interface {
	Register(context.Context, string, string, []byte, time.Time) (User, error)
	FindByEmail(context.Context, string) (User, string, error)
	FindByID(context.Context, string) (User, string, error)
	CreateSession(context.Context, string, int64, []byte, time.Time, string) error
	UserBySession(context.Context, []byte) (User, error)
	DeleteSession(context.Context, []byte) error
	UpdatePassword(context.Context, string, int64, string) error
	DeleteAccountSessions(context.Context, string) error
	DeleteAccount(ctx context.Context, accountID string, expectedGeneration int64) error
	Ping(context.Context) error
	Close() error
}

type DesktopStore interface {
	CreateDesktopLink(context.Context, string, []byte, time.Time) error
	RedeemDesktopLink(context.Context, []byte, string, []byte, time.Time) (DesktopConnection, error)
	DesktopConnectionForToken(context.Context, []byte) (DesktopConnection, error)
	RevokeDesktopConnection(context.Context, []byte) error
	DesktopConnectionsForAccount(context.Context, string) ([]DesktopConnection, error)
	RevokeDesktopConnectionForAccount(context.Context, string, string) error
}

type RateLimitStore interface {
	ConsumeRateLimit(context.Context, string, int, time.Duration) (bool, time.Duration, error)
}

type MaintenanceStore interface {
	PurgeExpired(context.Context) error
}

type DesktopConnection struct {
	AccountID                   string     `json:"-"`
	DeviceID                    string     `json:"deviceId"`
	DeviceName                  string     `json:"deviceName"`
	ConnectedAt                 time.Time  `json:"connectedAt"`
	ExpiresAt                   time.Time  `json:"expiresAt"`
	AppVersion                  string     `json:"appVersion,omitempty"`
	Platform                    string     `json:"platform,omitempty"`
	Architecture                string     `json:"architecture,omitempty"`
	UpdateChannel               string     `json:"updateChannel,omitempty"`
	LastSeenAt                  time.Time  `json:"lastSeenAt"`
	ProtocolVersion             int        `json:"protocolVersion"`
	BrowserHelperCapable        bool       `json:"browserHelperCapable"`
	BrowserHelperLastObservedAt *time.Time `json:"browserHelperLastObservedAt,omitempty"`
	AccountSuspended            bool       `json:"-"`
}

type DesktopHeartbeat struct {
	AppVersion            string
	Platform              string
	Architecture          string
	UpdateChannel         string
	ProtocolVersion       int
	BrowserHelperCapable  bool
	BrowserHelperObserved bool
}

type DesktopConnectionManager interface {
	RenameDesktopConnection(context.Context, string, string, string) error
	HeartbeatDesktopConnection(context.Context, []byte, DesktopHeartbeat) (DesktopConnection, error)
}

type DesktopUpdateTicketStore interface {
	CreateDesktopUpdateTicket(context.Context, DesktopUpdateTicketRequest) (DesktopUpdateTicket, error)
	RedeemDesktopUpdateTicket(context.Context, string, string, []byte, time.Time) (DesktopUpdateTicket, error)
}

type DesktopUpdateTicketRequest struct {
	AccountID         string
	DeviceID          string
	ReleaseID         string
	ArtifactObjectKey string
	ArtifactSHA256    string
	UpdaterSignature  string
	TokenHash         []byte
	ExpiresAt         time.Time
}

type DesktopUpdateTicket struct {
	ReleaseID         string
	ArtifactObjectKey string
	ArtifactSHA256    string
	UpdaterSignature  string
	ExpiresAt         time.Time
}

func scanDesktopConnection(scan func(...any) error, withSuspended bool, withAccount bool) (DesktopConnection, error) {
	var connection DesktopConnection
	var helperLastObserved sql.NullTime
	values := []any{
		&connection.DeviceID, &connection.DeviceName, &connection.ConnectedAt, &connection.ExpiresAt,
		&connection.AppVersion, &connection.Platform, &connection.Architecture, &connection.UpdateChannel,
		&connection.LastSeenAt, &connection.ProtocolVersion, &connection.BrowserHelperCapable, &helperLastObserved,
	}
	if withSuspended {
		values = append(values, &connection.AccountSuspended)
	}
	if withAccount {
		values = append(values, &connection.AccountID)
	}
	if err := scan(values...); err != nil {
		return DesktopConnection{}, err
	}
	if helperLastObserved.Valid {
		value := helperLastObserved.Time
		connection.BrowserHelperLastObservedAt = &value
	}
	return connection, nil
}

type PostgresStore struct {
	db   *sql.DB
	text *authkit.TextSealer
}

func Open(ctx context.Context, databaseURL string) (*PostgresStore, error) {
	store, err := OpenWithoutMigrate(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	if err := store.Migrate(ctx); err != nil {
		store.Close()
		return nil, err
	}
	return store, nil
}

const (
	servicePoolConnections   = 25
	serviceStatementTimeout  = "60s"
	serviceIdleInTransaction = "60s"
)

func ApplyServiceTimeouts(config *pgx.ConnConfig) {
	if config.RuntimeParams == nil {
		config.RuntimeParams = map[string]string{}
	}
	for name, value := range map[string]string{
		"statement_timeout":                   serviceStatementTimeout,
		"idle_in_transaction_session_timeout": serviceIdleInTransaction,
	} {
		if _, set := config.RuntimeParams[name]; !set {
			config.RuntimeParams[name] = value
		}
	}
}

func OpenWithoutMigrate(ctx context.Context, databaseURL string) (*PostgresStore, error) {
	return openPostgres(ctx, databaseURL, false)
}

func OpenService(ctx context.Context, databaseURL string) (*PostgresStore, error) {
	return openPostgres(ctx, databaseURL, true)
}

func openPostgres(ctx context.Context, databaseURL string, service bool) (*PostgresStore, error) {
	if strings.TrimSpace(databaseURL) == "" {
		return nil, errors.New("database URL is required")
	}
	config, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return nil, errors.New("database URL is invalid")
	}
	if service {
		ApplyServiceTimeouts(config)
	}
	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(servicePoolConnections)
	db.SetMaxIdleConns(servicePoolConnections)
	db.SetConnMaxLifetime(30 * time.Minute)
	store := &PostgresStore{db: db}
	if err := store.Ping(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return store, nil
}

func (s *PostgresStore) Register(ctx context.Context, email, passwordHash string, tokenHash []byte, expiresAt time.Time) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	accountID, err := newID()
	if err != nil {
		return User{}, err
	}
	user := User{ID: accountID, Email: email}
	if _, err = tx.ExecContext(ctx, `INSERT INTO sesame_accounts (id, email, password_hash) VALUES ($1, $2, $3)`, user.ID, s.text.StoredAddress(user.Email), passwordHash); err != nil {
		if isUniqueViolation(err) {
			return User{}, ErrEmailTaken
		}
		return User{}, err
	}
	sessionID, err := newID()
	if err != nil {
		return User{}, err
	}
	now := time.Now().UTC()
	if _, err = tx.ExecContext(ctx, `INSERT INTO sesame_sessions (id, token_hash, account_id, expires_at, label, authenticated_at, last_seen_at) VALUES ($1, $2, $3, $4, 'Browser', $5, date_trunc('day', $5::timestamptz, 'UTC'))`, sessionID, tokenHash, user.ID, expiresAt, now); err != nil {
		return User{}, err
	}
	if err = tx.Commit(); err != nil {
		return User{}, err
	}
	return user, nil
}

func (s *PostgresStore) FindByEmail(ctx context.Context, email string) (User, string, error) {
	var user User
	var passwordHash string
	if email == "" {
		return User{}, "", ErrNotFound
	}
	err := s.db.QueryRowContext(ctx, `SELECT id, COALESCE(username, ''), COALESCE(email, ''), password_hash, email_verified_at IS NOT NULL, ready, beta_access, suspended_at IS NOT NULL, security_generation FROM sesame_accounts WHERE email = $1 AND username IS NULL`, s.text.StoredAddress(email)).Scan(&user.ID, &user.Username, s.text.ReadAddress(&user.Email), &passwordHash, &user.EmailVerified, &user.Ready, &user.BetaAccess, &user.Suspended, &user.SecurityGeneration)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, "", ErrNotFound
	}
	return user, passwordHash, err
}

func (s *PostgresStore) FindByID(ctx context.Context, accountID string) (User, string, error) {
	var user User
	var passwordHash string
	err := s.db.QueryRowContext(ctx, `SELECT id, COALESCE(username, ''), COALESCE(email, ''), password_hash, email_verified_at IS NOT NULL, ready, beta_access, suspended_at IS NOT NULL, security_generation FROM sesame_accounts WHERE id = $1`, accountID).Scan(&user.ID, &user.Username, s.text.ReadAddress(&user.Email), &passwordHash, &user.EmailVerified, &user.Ready, &user.BetaAccess, &user.Suspended, &user.SecurityGeneration)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, "", ErrNotFound
	}
	return user, passwordHash, err
}

func (s *PostgresStore) CreateSession(ctx context.Context, accountID string, expectedGeneration int64, tokenHash []byte, expiresAt time.Time, label string) error {
	sessionID, err := newID()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO sesame_sessions (id, token_hash, account_id, expires_at, label, authenticated_at, last_seen_at)
		SELECT $1, $2, id, $4, $7, $5, date_trunc('day', $5::timestamptz, 'UTC') FROM sesame_accounts
		WHERE id = $3 AND security_generation = $6 AND suspended_at IS NULL
		FOR SHARE
	`, sessionID, tokenHash, accountID, expiresAt, now, expectedGeneration, sessionLabel(label))
	if err != nil {
		return err
	}
	return affectedOrSecurityStateChanged(result)
}

func (s *PostgresStore) UpdatePassword(ctx context.Context, accountID string, expectedGeneration int64, passwordHash string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE sesame_accounts SET password_hash = $1 WHERE id = $2 AND security_generation = $3`, passwordHash, accountID, expectedGeneration)
	if err != nil {
		return err
	}
	return affectedOrSecurityStateChanged(result)
}

func affectedOrSecurityStateChanged(result sql.Result) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrSecurityStateChanged
	}
	return nil
}

func (s *PostgresStore) DeleteAccountSessions(ctx context.Context, accountID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		WITH raised AS (UPDATE sesame_accounts SET security_generation = security_generation + 1 WHERE id = $1)
		DELETE FROM sesame_sessions WHERE account_id = $1
	`, accountID); err != nil {
		return err
	}
	if err := RevokeOIDCForAccountTx(ctx, tx, accountID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) DeleteAccount(ctx context.Context, accountID string, expectedGeneration int64) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM sesame_accounts WHERE id = $1 AND security_generation = $2`, accountID, expectedGeneration)
	if err != nil {
		return err
	}
	err = affectedOrNotFound(result)
	if errors.Is(err, ErrNotFound) {
		return ErrSecurityStateChanged
	}
	return err
}

func affectedOrNotFound(result sql.Result) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) UserBySession(ctx context.Context, tokenHash []byte) (User, error) {
	var user User
	err := s.db.QueryRowContext(ctx, `
		SELECT account.id, COALESCE(account.username, ''), COALESCE(account.email, ''), account.email_verified_at IS NOT NULL, account.ready, account.beta_access
		FROM sesame_sessions AS session
		JOIN sesame_accounts AS account ON account.id = session.account_id
		WHERE session.token_hash = $1 AND session.expires_at > NOW() AND account.suspended_at IS NULL
	`, tokenHash).Scan(&user.ID, &user.Username, s.text.ReadAddress(&user.Email), &user.EmailVerified, &user.Ready, &user.BetaAccess)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return user, err
}

func (s *PostgresStore) DeleteSession(ctx context.Context, tokenHash []byte) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var sessionID string
	err = tx.QueryRowContext(ctx, `DELETE FROM sesame_sessions WHERE token_hash = $1 RETURNING id`, tokenHash).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := revokeOIDCForSessionTx(ctx, tx, sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

func revokeOIDCForSessionTx(ctx context.Context, tx *sql.Tx, sessionID string) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE sesame_oidc_auth_requests
		SET replay_detected = TRUE, redemption_token = NULL, expires_at = LEAST(expires_at, NOW())
		WHERE session_id = $1
	`, sessionID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE sesame_oidc_refresh_tokens
		SET revoked_at = COALESCE(revoked_at, NOW())
		WHERE session_id = $1
	`, sessionID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE sesame_oidc_access_tokens
		SET revoked_at = COALESCE(revoked_at, NOW())
		WHERE session_id = $1
	`, sessionID)
	return err
}

func RevokeOIDCForAccountTx(ctx context.Context, tx *sql.Tx, accountID string) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE sesame_oidc_auth_requests
		SET replay_detected = TRUE, redemption_token = NULL, expires_at = LEAST(expires_at, NOW())
		WHERE account_id = $1
	`, accountID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE sesame_oidc_refresh_tokens
		SET revoked_at = COALESCE(revoked_at, NOW())
		WHERE account_id = $1
	`, accountID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE sesame_oidc_access_tokens
		SET revoked_at = COALESCE(revoked_at, NOW())
		WHERE account_id = $1
	`, accountID)
	return err
}

func (s *PostgresStore) CreateDesktopLink(ctx context.Context, accountID string, codeHash []byte, expiresAt time.Time) error {
	id, err := newID()
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO sesame_desktop_link_codes (id, code_hash, account_id, expires_at, security_generation)
		SELECT $1, $2, id, $4, security_generation FROM sesame_accounts WHERE id = $3
	`, id, codeHash, accountID, expiresAt)
	if err != nil {
		return err
	}
	return affectedOrNotFound(result)
}

func (s *PostgresStore) RedeemDesktopLink(ctx context.Context, codeHash []byte, deviceName string, tokenHash []byte, expiresAt time.Time) (DesktopConnection, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DesktopConnection{}, err
	}
	defer tx.Rollback()
	var candidateAccountID string
	err = tx.QueryRowContext(ctx, `SELECT account_id FROM sesame_desktop_link_codes WHERE code_hash = $1`, codeHash).Scan(&candidateAccountID)
	if errors.Is(err, sql.ErrNoRows) {
		return DesktopConnection{}, ErrNotFound
	}
	if err != nil {
		return DesktopConnection{}, err
	}
	var generation int64
	err = tx.QueryRowContext(ctx, `SELECT security_generation FROM sesame_accounts WHERE id = $1 FOR SHARE`, candidateAccountID).Scan(&generation)
	if errors.Is(err, sql.ErrNoRows) {
		return DesktopConnection{}, ErrNotFound
	}
	if err != nil {
		return DesktopConnection{}, err
	}
	var accountID, linkID string
	err = tx.QueryRowContext(ctx, `
		UPDATE sesame_desktop_link_codes
		SET used_at = NOW()
		WHERE code_hash = $1 AND expires_at > NOW() AND used_at IS NULL AND cancelled_at IS NULL AND security_generation = $2
		RETURNING account_id, id
	`, codeHash, generation).Scan(&accountID, &linkID)
	if errors.Is(err, sql.ErrNoRows) {
		return DesktopConnection{}, ErrNotFound
	}
	if err != nil {
		return DesktopConnection{}, err
	}
	deviceID, err := newID()
	if err != nil {
		return DesktopConnection{}, err
	}
	now := time.Now().UTC()
	connection := DesktopConnection{AccountID: accountID, DeviceID: deviceID, DeviceName: deviceName, ConnectedAt: now, LastSeenAt: now.Truncate(24 * time.Hour), ExpiresAt: expiresAt.UTC(), ProtocolVersion: 1}
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO sesame_desktop_connections (token_hash, account_id, device_id, device_name, expires_at, last_seen_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, tokenHash, accountID, connection.DeviceID, connection.DeviceName, expiresAt, connection.LastSeenAt); err != nil {
		return DesktopConnection{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE sesame_desktop_link_codes SET connected_device_id = $2 WHERE id = $1`, linkID, connection.DeviceID); err != nil {
		return DesktopConnection{}, err
	}
	if err = tx.Commit(); err != nil {
		return DesktopConnection{}, err
	}
	return connection, nil
}

func (s *PostgresStore) DesktopConnectionForToken(ctx context.Context, tokenHash []byte) (DesktopConnection, error) {
	connection, err := scanDesktopConnection(s.db.QueryRowContext(ctx, `
		WITH renewed AS (
			UPDATE sesame_desktop_connections AS renewal
			SET expires_at = NOW() + make_interval(secs => $2)
			FROM sesame_accounts AS owner
			WHERE renewal.token_hash = $1 AND owner.id = renewal.account_id AND owner.suspended_at IS NULL
				AND renewal.expires_at > NOW() AND renewal.expires_at < NOW() + make_interval(secs => $3)
			RETURNING renewal.expires_at
		)
		SELECT connection.device_id, connection.device_name, connection.created_at,
			COALESCE((SELECT expires_at FROM renewed), connection.expires_at),
			connection.app_version, connection.platform, connection.architecture, connection.update_channel,
			connection.last_seen_at, connection.protocol_version, connection.browser_helper_capable, connection.browser_helper_last_observed_at,
			account.suspended_at IS NOT NULL, connection.account_id
		FROM sesame_desktop_connections connection
		JOIN sesame_accounts account ON account.id = connection.account_id
		WHERE connection.token_hash = $1 AND connection.expires_at > NOW()
	`, tokenHash, desktopRenewalSeconds(DesktopConnectionLifetime), desktopRenewalSeconds(DesktopConnectionRenewBefore)).Scan, true, true)
	if errors.Is(err, sql.ErrNoRows) {
		return DesktopConnection{}, ErrNotFound
	}
	return connection, err
}

func desktopRenewalSeconds(duration time.Duration) float64 {
	return duration.Seconds()
}

func (s *PostgresStore) RevokeDesktopConnection(ctx context.Context, tokenHash []byte) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sesame_desktop_connections WHERE token_hash = $1`, tokenHash)
	return err
}

func (s *PostgresStore) DesktopConnectionsForAccount(ctx context.Context, accountID string) ([]DesktopConnection, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT device_id, device_name, created_at, expires_at,
			app_version, platform, architecture, update_channel,
			last_seen_at, protocol_version, browser_helper_capable, browser_helper_last_observed_at
		FROM sesame_desktop_connections
		WHERE account_id = $1 AND expires_at > NOW()
		ORDER BY created_at DESC
	`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	connections := make([]DesktopConnection, 0)
	for rows.Next() {
		connection, err := scanDesktopConnection(rows.Scan, false, false)
		if err != nil {
			return nil, err
		}
		connections = append(connections, connection)
	}
	return connections, rows.Err()
}

func (s *PostgresStore) RevokeDesktopConnectionForAccount(ctx context.Context, accountID, deviceID string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM sesame_desktop_connections WHERE account_id = $1 AND device_id = $2`, accountID, deviceID)
	if err != nil {
		return err
	}
	return affectedOrNotFound(result)
}

func (s *PostgresStore) RenameDesktopConnection(ctx context.Context, accountID, deviceID, deviceName string) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE sesame_desktop_connections SET device_name = $3
		WHERE account_id = $1 AND device_id = $2 AND expires_at > NOW()
	`, accountID, deviceID, deviceName)
	if err != nil {
		return err
	}
	return affectedOrNotFound(result)
}

func (s *PostgresStore) HeartbeatDesktopConnection(ctx context.Context, tokenHash []byte, heartbeat DesktopHeartbeat) (DesktopConnection, error) {
	connection, err := scanDesktopConnection(s.db.QueryRowContext(ctx, `
		UPDATE sesame_desktop_connections AS connection
		SET app_version = $2, platform = $3, architecture = $4, update_channel = $5,
			protocol_version = $6, browser_helper_capable = $7,
			browser_helper_last_observed_at = CASE WHEN $8 THEN date_trunc('day', NOW(), 'UTC') ELSE connection.browser_helper_last_observed_at END,
			last_seen_at = date_trunc('day', NOW(), 'UTC'),
			expires_at = CASE
				WHEN connection.expires_at < NOW() + make_interval(secs => $10) AND EXISTS (
					SELECT 1 FROM sesame_accounts AS owner WHERE owner.id = connection.account_id AND owner.suspended_at IS NULL
				) THEN NOW() + make_interval(secs => $9)
				ELSE connection.expires_at
			END
		WHERE connection.token_hash = $1 AND connection.expires_at > NOW()
		RETURNING connection.device_id, connection.device_name, connection.created_at, connection.expires_at,
			connection.app_version, connection.platform, connection.architecture, connection.update_channel,
			connection.last_seen_at, connection.protocol_version, connection.browser_helper_capable, connection.browser_helper_last_observed_at
	`, tokenHash, heartbeat.AppVersion, heartbeat.Platform, heartbeat.Architecture, heartbeat.UpdateChannel,
		heartbeat.ProtocolVersion, heartbeat.BrowserHelperCapable, heartbeat.BrowserHelperObserved,
		desktopRenewalSeconds(DesktopConnectionLifetime), desktopRenewalSeconds(DesktopConnectionRenewBefore)).Scan, false, false)
	if errors.Is(err, sql.ErrNoRows) {
		return DesktopConnection{}, ErrNotFound
	}
	return connection, err
}

func (s *PostgresStore) ConsumeRateLimit(ctx context.Context, key string, limit int, window time.Duration) (bool, time.Duration, error) {
	if key == "" || limit <= 0 || window <= 0 {
		return false, 0, errors.New("invalid rate limit")
	}
	now := time.Now().UTC()
	cutoff := now.Add(-window)
	var attempts int
	var windowStarted time.Time
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO sesame_rate_limits (key, window_started_at, attempts, updated_at)
		VALUES ($1, $2, 1, $2)
		ON CONFLICT (key) DO UPDATE SET
			window_started_at = CASE WHEN sesame_rate_limits.window_started_at <= $3 THEN $2 ELSE sesame_rate_limits.window_started_at END,
			attempts = CASE WHEN sesame_rate_limits.window_started_at <= $3 THEN 1 ELSE sesame_rate_limits.attempts + 1 END,
			updated_at = $2
		RETURNING attempts, window_started_at
	`, key, now, cutoff).Scan(&attempts, &windowStarted)
	if err != nil {
		return false, 0, err
	}
	retryAfter := window - now.Sub(windowStarted)
	if retryAfter < time.Second {
		retryAfter = time.Second
	}
	return attempts <= limit, retryAfter, nil
}

func (s *PostgresStore) PurgeExpired(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `
		DELETE FROM sesame_sessions WHERE expires_at <= NOW();
		DELETE FROM sesame_desktop_link_codes WHERE created_at <= NOW() - INTERVAL '1 day';
		DELETE FROM sesame_desktop_connections WHERE expires_at <= NOW();
		DELETE FROM sesame_webauthn_sessions WHERE expires_at <= NOW();
		DELETE FROM sesame_account_tokens WHERE expires_at <= NOW() OR used_at IS NOT NULL;
		DELETE FROM sesame_download_tickets WHERE expires_at <= NOW() OR redeemed_at IS NOT NULL;
		DELETE FROM sesame_desktop_update_tickets WHERE expires_at <= NOW();
		DELETE FROM sesame_beta_invites WHERE expires_at <= NOW() OR revoked_at IS NOT NULL;
		DELETE FROM sesame_account_events WHERE expires_at <= NOW() OR created_at <= NOW() - INTERVAL '90 days';
		DELETE FROM sesame_account_notices AS notice
		WHERE notice.created_at <= NOW() - INTERVAL '180 days'
		  AND NOT (notice.kind = 'statement-of-reasons' AND EXISTS (
		    SELECT 1 FROM sesame_accounts AS account WHERE account.id = notice.account_id AND account.suspended_at IS NOT NULL));
		DELETE FROM sesame_contact_codes WHERE expires_at <= NOW();
		DELETE FROM sesame_account_two_step WHERE confirmed_at IS NULL AND started_at <= NOW() - INTERVAL '30 minutes';
		DELETE FROM sesame_rate_limits WHERE updated_at <= NOW() - INTERVAL '1 day';
		DELETE FROM sesame_admin_sessions WHERE expires_at <= NOW();
		DELETE FROM sesame_admin_setup_tokens
		WHERE expires_at <= NOW() OR used_at <= NOW() - INTERVAL '30 minutes'
		   OR admin_id IN (SELECT id FROM sesame_admin_accounts WHERE totp_verified);
		DELETE FROM sesame_support_access_links WHERE expires_at <= NOW() OR revoked_at IS NOT NULL;
		DELETE FROM sesame_oidc_auth_requests WHERE expires_at <= NOW();
		DELETE FROM sesame_oidc_refresh_tokens WHERE expires_at <= NOW() OR absolute_expires_at <= NOW();
		DELETE FROM sesame_oidc_access_tokens WHERE expires_at <= NOW();
		DELETE FROM sesame_mail_custom_domains WHERE status = 'pending_dns' AND expires_at <= NOW();
		DELETE FROM sesame_mail_outbound_events WHERE occurred_at <= NOW() - INTERVAL '30 days';
		DELETE FROM sesame_mail_health_hours WHERE hour <= NOW() - INTERVAL '720 hours';
		DELETE FROM sesame_spent_work_challenges WHERE expires_at <= NOW() - INTERVAL '2 minutes';
	`); err != nil {
		return err
	}
	if _, err := s.PurgeExpiredDiagnosticsReports(ctx, time.Now()); err != nil {
		return err
	}
	if err := keepOnlyTheDayOfLastUse(ctx, s.db); err != nil {
		return err
	}
	return purgeSupportHistory(ctx, s.db)
}

func (s *PostgresStore) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

func (s *PostgresStore) Close() error {
	return s.db.Close()
}

func (s *PostgresStore) DB() *sql.DB {
	return s.db
}

func HashPassword(password string) (string, error) {
	return authkit.HashPassword(password)
}

var ErrPasswordWorkBusy = authkit.ErrPasswordWorkBusy

func HashPasswordContext(ctx context.Context, password string) (string, error) {
	return authkit.HashPasswordContext(ctx, password)
}

func VerifyPasswordContext(ctx context.Context, encoded, password string) (bool, error) {
	return authkit.VerifyPasswordContext(ctx, encoded, password)
}

func DummyVerifyPasswordContext(ctx context.Context) error {
	return authkit.DummyVerifyPasswordContext(ctx)
}

func NeedsRehash(encoded string) bool {
	return authkit.NeedsRehash(encoded)
}

func NewSessionToken() (string, []byte, error) {
	return authkit.NewToken()
}

func HashSessionToken(token string) []byte {
	return authkit.HashToken(token)
}

func newID() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

func isUniqueViolation(err error) bool {
	var postgresError *pgconn.PgError
	return errors.As(err, &postgresError) && postgresError.Code == "23505"
}
