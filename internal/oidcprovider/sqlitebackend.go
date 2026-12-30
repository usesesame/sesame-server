package oidcprovider

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"
)

type SQLiteAccountLookup func(context.Context, string) (AccountSnapshot, error)

type SQLiteBackend struct {
	db     *sql.DB
	lookup SQLiteAccountLookup
	mu     sync.Mutex
}

func NewSQLiteBackend(db *sql.DB, lookup SQLiteAccountLookup) (*SQLiteBackend, error) {
	if db == nil || lookup == nil {
		return nil, ErrInvalidConfig
	}
	return &SQLiteBackend{db: db, lookup: lookup}, nil
}

func (b *SQLiteBackend) Init(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, err := b.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS sesame_selfhost_oidc_auth_requests (
			id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 16 AND 128),
			client_id TEXT NOT NULL CHECK (length(client_id) BETWEEN 2 AND 64),
			redirect_uri TEXT NOT NULL CHECK (length(redirect_uri) BETWEEN 1 AND 2048),
			state TEXT NOT NULL CHECK (length(state) BETWEEN 1 AND 512),
			nonce TEXT NOT NULL CHECK (length(nonce) BETWEEN 1 AND 512),
			scopes TEXT NOT NULL CHECK (length(scopes) BETWEEN 1 AND 512),
			code_challenge TEXT NOT NULL CHECK (length(code_challenge) = 43),
			code_challenge_method TEXT NOT NULL CHECK (code_challenge_method = 'S256'),
			account_id TEXT,
			session_id TEXT,
			security_generation INTEGER NOT NULL DEFAULT 0,
			auth_time_ns INTEGER,
			done INTEGER NOT NULL DEFAULT 0,
			code_hash BLOB UNIQUE,
			code_redeemed_ns INTEGER,
			redemption_token TEXT,
			replay_detected INTEGER NOT NULL DEFAULT 0,
			expires_ns INTEGER NOT NULL
		);
		CREATE TABLE IF NOT EXISTS sesame_selfhost_oidc_refresh_tokens (
			id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 16 AND 128),
			family_id TEXT NOT NULL CHECK (length(family_id) BETWEEN 16 AND 128),
			auth_request_id TEXT,
			token_hash BLOB NOT NULL UNIQUE,
			account_id TEXT NOT NULL,
			session_id TEXT,
			client_id TEXT NOT NULL CHECK (length(client_id) BETWEEN 2 AND 64),
			security_generation INTEGER NOT NULL,
			scopes TEXT NOT NULL CHECK (length(scopes) BETWEEN 1 AND 512),
			auth_time_ns INTEGER NOT NULL,
			rotated_ns INTEGER,
			revoked_ns INTEGER,
			expires_ns INTEGER NOT NULL,
			absolute_expires_ns INTEGER NOT NULL
		);
		CREATE TABLE IF NOT EXISTS sesame_selfhost_oidc_access_tokens (
			id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 16 AND 128),
			family_id TEXT NOT NULL CHECK (length(family_id) BETWEEN 16 AND 128),
			auth_request_id TEXT,
			account_id TEXT NOT NULL,
			session_id TEXT,
			client_id TEXT NOT NULL CHECK (length(client_id) BETWEEN 2 AND 64),
			security_generation INTEGER NOT NULL,
			scopes TEXT NOT NULL CHECK (length(scopes) BETWEEN 1 AND 512),
			revoked_ns INTEGER,
			expires_ns INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS sesame_selfhost_oidc_auth_expires_idx ON sesame_selfhost_oidc_auth_requests(expires_ns);
		CREATE INDEX IF NOT EXISTS sesame_selfhost_oidc_auth_account_idx ON sesame_selfhost_oidc_auth_requests(account_id);
		CREATE INDEX IF NOT EXISTS sesame_selfhost_oidc_auth_session_idx ON sesame_selfhost_oidc_auth_requests(session_id);
		CREATE INDEX IF NOT EXISTS sesame_selfhost_oidc_refresh_family_idx ON sesame_selfhost_oidc_refresh_tokens(family_id);
		CREATE INDEX IF NOT EXISTS sesame_selfhost_oidc_refresh_account_idx ON sesame_selfhost_oidc_refresh_tokens(account_id);
		CREATE INDEX IF NOT EXISTS sesame_selfhost_oidc_refresh_auth_idx ON sesame_selfhost_oidc_refresh_tokens(auth_request_id);
		CREATE INDEX IF NOT EXISTS sesame_selfhost_oidc_refresh_expires_idx ON sesame_selfhost_oidc_refresh_tokens(expires_ns);
		CREATE INDEX IF NOT EXISTS sesame_selfhost_oidc_access_family_idx ON sesame_selfhost_oidc_access_tokens(family_id);
		CREATE INDEX IF NOT EXISTS sesame_selfhost_oidc_access_account_idx ON sesame_selfhost_oidc_access_tokens(account_id);
		CREATE INDEX IF NOT EXISTS sesame_selfhost_oidc_access_auth_idx ON sesame_selfhost_oidc_access_tokens(auth_request_id);
		CREATE INDEX IF NOT EXISTS sesame_selfhost_oidc_access_expires_idx ON sesame_selfhost_oidc_access_tokens(expires_ns);
	`)
	return err
}

func (b *SQLiteBackend) PurgeExpired(ctx context.Context, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	nowNS := now.UTC().UnixNano()
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_selfhost_oidc_auth_requests WHERE expires_ns <= ?`, nowNS); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_selfhost_oidc_refresh_tokens WHERE expires_ns <= ? OR absolute_expires_ns <= ?`, nowNS, nowNS); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sesame_selfhost_oidc_access_tokens WHERE expires_ns <= ?`, nowNS); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *SQLiteBackend) Ping(ctx context.Context) error {
	return b.db.PingContext(ctx)
}

func (b *SQLiteBackend) CreateAuthRequest(ctx context.Context, record AuthRequestRecord) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO sesame_selfhost_oidc_auth_requests (
			id, client_id, redirect_uri, state, nonce, scopes,
			code_challenge, code_challenge_method, expires_ns
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, record.ID, record.ClientID, record.RedirectURI, record.State, record.Nonce,
		scopesToString(record.Scopes), record.CodeChallenge, record.CodeChallengeMethod, record.ExpiresAt.UTC().UnixNano())
	return err
}

func (b *SQLiteBackend) GetAuthRequestByID(ctx context.Context, id string, now time.Time) (AuthRequestRecord, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.getAuthRequestByIDLocked(ctx, id, now)
}

func (b *SQLiteBackend) getAuthRequestByIDLocked(ctx context.Context, id string, now time.Time) (AuthRequestRecord, error) {
	var record AuthRequestRecord
	var scopes string
	var accountID, sessionID, redemptionToken sql.NullString
	var authNS, redeemedNS sql.NullInt64
	var done, codeIssued, replayDetected int
	var expiresNS int64
	err := b.db.QueryRowContext(ctx, `
		SELECT id, client_id, redirect_uri, state, nonce, scopes,
		       code_challenge, code_challenge_method, account_id, session_id,
		       security_generation, auth_time_ns, done, code_hash IS NOT NULL, code_redeemed_ns,
		       redemption_token, replay_detected, expires_ns
		FROM sesame_selfhost_oidc_auth_requests
		WHERE id = ? AND expires_ns > ? AND replay_detected = 0
	`, id, now.UTC().UnixNano()).Scan(
		&record.ID, &record.ClientID, &record.RedirectURI, &record.State, &record.Nonce, &scopes,
		&record.CodeChallenge, &record.CodeChallengeMethod, &accountID, &sessionID,
		&record.SecurityGeneration, &authNS, &done, &codeIssued, &redeemedNS,
		&redemptionToken, &replayDetected, &expiresNS,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AuthRequestRecord{}, ErrAuthRequestNotFound
	}
	if err != nil {
		return AuthRequestRecord{}, err
	}
	record.Scopes = stringToScopes(scopes)
	if accountID.Valid {
		record.AccountID = accountID.String
	}
	if sessionID.Valid {
		record.SessionID = sessionID.String
	}
	if redemptionToken.Valid {
		record.RedemptionToken = redemptionToken.String
	}
	if authNS.Valid {
		record.AuthTime = time.Unix(0, authNS.Int64).UTC()
	}
	record.Done = done == 1
	record.CodeIssued = codeIssued == 1
	record.CodeRedeemed = redeemedNS.Valid
	record.ReplayDetected = replayDetected == 1
	record.ExpiresAt = time.Unix(0, expiresNS).UTC()
	return record, nil
}

func (b *SQLiteBackend) ApproveAuthRequest(ctx context.Context, id, accountID, sessionID string, securityGeneration int64, authTime, now time.Time) (AuthRequestRecord, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	snapshot, err := b.lookup(ctx, accountID)
	if err != nil || !snapshot.EmailVerified || snapshot.Suspended || snapshot.SecurityGeneration != securityGeneration {
		return AuthRequestRecord{}, ErrAccountIneligible
	}
	var sessionParam any
	if sessionID != "" {
		sessionParam = sessionID
	}
	result, err := b.db.ExecContext(ctx, `
		UPDATE sesame_selfhost_oidc_auth_requests
		SET account_id = ?, session_id = ?, security_generation = ?, auth_time_ns = ?, done = 1
		WHERE id = ? AND done = 0 AND code_redeemed_ns IS NULL AND replay_detected = 0 AND expires_ns > ?
	`, accountID, sessionParam, securityGeneration, authTime.UTC().UnixNano(), id, now.UTC().UnixNano())
	if err != nil {
		return AuthRequestRecord{}, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return AuthRequestRecord{}, err
	}
	if rows == 0 {
		return AuthRequestRecord{}, ErrAuthRequestNotFound
	}
	return b.getAuthRequestByIDLocked(ctx, id, now)
}

func (b *SQLiteBackend) VerifyCallbackSession(ctx context.Context, id, accountID, sessionID string, securityGeneration int64, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, err := b.getAuthRequestByIDLocked(ctx, id, now)
	if err != nil {
		return err
	}
	if !record.Done || record.CodeIssued || record.CodeRedeemed || record.ReplayDetected || record.AccountID == "" {
		return ErrAuthRequestNotFound
	}
	if record.AccountID != accountID {
		return ErrAuthRequestOwner
	}
	if record.SessionID != "" && record.SessionID != sessionID {
		return ErrAuthRequestOwner
	}
	if record.SecurityGeneration != securityGeneration {
		return ErrAccountIneligible
	}
	snapshot, err := b.lookup(ctx, accountID)
	if err != nil || !snapshot.EmailVerified || snapshot.Suspended || snapshot.SecurityGeneration != securityGeneration {
		return ErrAccountIneligible
	}
	return nil
}

func (b *SQLiteBackend) SaveAuthCode(ctx context.Context, id string, codeHash []byte, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	nowNS := now.UTC().UnixNano()
	result, err := tx.ExecContext(ctx, `
		UPDATE sesame_selfhost_oidc_auth_requests
		SET code_hash = ?
		WHERE id = ? AND done = 1 AND code_hash IS NULL AND code_redeemed_ns IS NULL AND replay_detected = 0 AND expires_ns > ?
	`, codeHash, id, nowNS)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrAuthRequestNotFound
	}
	var accountID string
	var securityGeneration int64
	if err := tx.QueryRowContext(ctx, `SELECT account_id, security_generation FROM sesame_selfhost_oidc_auth_requests WHERE id = ?`, id).Scan(&accountID, &securityGeneration); err != nil {
		return err
	}
	snapshot, err := b.lookup(ctx, accountID)
	if err != nil || !snapshot.EmailVerified || snapshot.Suspended || snapshot.SecurityGeneration != securityGeneration {
		return ErrAccountIneligible
	}
	return tx.Commit()
}

func (b *SQLiteBackend) LookupAuthRequestByCode(ctx context.Context, codeHash []byte, redemptionToken string, now time.Time) (AuthRequestRecord, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return AuthRequestRecord{}, false, err
	}
	defer tx.Rollback()

	nowNS := now.UTC().UnixNano()
	result, err := tx.ExecContext(ctx, `
		UPDATE sesame_selfhost_oidc_auth_requests
		SET code_redeemed_ns = ?, redemption_token = ?
		WHERE code_hash = ? AND done = 1 AND code_redeemed_ns IS NULL AND replay_detected = 0 AND expires_ns > ?
	`, nowNS, redemptionToken, codeHash, nowNS)
	if err != nil {
		return AuthRequestRecord{}, false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return AuthRequestRecord{}, false, err
	}
	if rows == 0 {
		var existingID string
		var redeemedNS sql.NullInt64
		checkErr := tx.QueryRowContext(ctx, `SELECT id, code_redeemed_ns FROM sesame_selfhost_oidc_auth_requests WHERE code_hash = ?`, codeHash).Scan(&existingID, &redeemedNS)
		if checkErr == nil && redeemedNS.Valid {
			if _, err := tx.ExecContext(ctx, `UPDATE sesame_selfhost_oidc_auth_requests SET replay_detected = 1, redemption_token = NULL WHERE id = ?`, existingID); err != nil {
				return AuthRequestRecord{}, true, err
			}
			if err := revokeSQLiteByAuthRequestTx(ctx, tx, existingID, nowNS); err != nil {
				return AuthRequestRecord{}, true, err
			}
			if err := tx.Commit(); err != nil {
				return AuthRequestRecord{}, true, err
			}
			return AuthRequestRecord{}, true, ErrCodeReplayed
		}
		return AuthRequestRecord{}, false, ErrAuthRequestNotFound
	}
	var record AuthRequestRecord
	var scopes string
	var accountID, sessionID sql.NullString
	var authNS sql.NullInt64
	var expiresNS int64
	if err := tx.QueryRowContext(ctx, `
		SELECT id, client_id, redirect_uri, state, nonce, scopes,
		       code_challenge, code_challenge_method, account_id, session_id,
		       security_generation, auth_time_ns, expires_ns
		FROM sesame_selfhost_oidc_auth_requests WHERE code_hash = ?
	`, codeHash).Scan(
		&record.ID, &record.ClientID, &record.RedirectURI, &record.State, &record.Nonce, &scopes,
		&record.CodeChallenge, &record.CodeChallengeMethod, &accountID, &sessionID,
		&record.SecurityGeneration, &authNS, &expiresNS,
	); err != nil {
		return AuthRequestRecord{}, false, err
	}
	if !accountID.Valid || !authNS.Valid {
		return AuthRequestRecord{}, false, ErrAuthRequestNotFound
	}
	snapshot, err := b.lookup(ctx, accountID.String)
	if err != nil || !snapshot.EmailVerified || snapshot.Suspended || snapshot.SecurityGeneration != record.SecurityGeneration {
		if commitErr := tx.Commit(); commitErr != nil {
			return AuthRequestRecord{}, false, commitErr
		}
		return AuthRequestRecord{}, false, ErrAccountIneligible
	}
	if err := tx.Commit(); err != nil {
		return AuthRequestRecord{}, false, err
	}
	record.Scopes = stringToScopes(scopes)
	record.AccountID = accountID.String
	if sessionID.Valid {
		record.SessionID = sessionID.String
	}
	record.AuthTime = time.Unix(0, authNS.Int64).UTC()
	record.Done = true
	record.CodeRedeemed = true
	record.RedemptionToken = redemptionToken
	record.ExpiresAt = time.Unix(0, expiresNS).UTC()
	return record, false, nil
}

func (b *SQLiteBackend) RedeemAuthCodeAndIssueTokens(ctx context.Context, authRequestID, redemptionToken string, access AccessTokenRecord, refresh *RefreshTokenRecord, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	nowNS := now.UTC().UnixNano()
	result, err := tx.ExecContext(ctx, `
		UPDATE sesame_selfhost_oidc_auth_requests
		SET redemption_token = NULL
		WHERE id = ? AND done = 1 AND redemption_token = ? AND replay_detected = 0 AND expires_ns > ?
	`, authRequestID, redemptionToken, nowNS)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		var replayDetected int
		if checkErr := tx.QueryRowContext(ctx, `SELECT replay_detected FROM sesame_selfhost_oidc_auth_requests WHERE id = ?`, authRequestID).Scan(&replayDetected); checkErr == nil && replayDetected == 1 {
			if revokeErr := revokeSQLiteByAuthRequestTx(ctx, tx, authRequestID, nowNS); revokeErr != nil {
				return revokeErr
			}
			if commitErr := tx.Commit(); commitErr != nil {
				return commitErr
			}
			return ErrCodeReplayed
		}
		return ErrAuthRequestNotFound
	}
	var accountID string
	var sessionID sql.NullString
	var securityGeneration int64
	if err := tx.QueryRowContext(ctx, `SELECT account_id, session_id, security_generation FROM sesame_selfhost_oidc_auth_requests WHERE id = ?`, authRequestID).Scan(&accountID, &sessionID, &securityGeneration); err != nil {
		return err
	}
	snapshot, err := b.lookup(ctx, accountID)
	if err != nil || !snapshot.EmailVerified || snapshot.Suspended || snapshot.SecurityGeneration != securityGeneration {
		return ErrAccountIneligible
	}
	var sessionParam any
	if sessionID.Valid {
		sessionParam = sessionID.String
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_selfhost_oidc_access_tokens (
			id, family_id, auth_request_id, account_id, session_id, client_id, security_generation, scopes, expires_ns
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, access.ID, access.FamilyID, authRequestID, accountID, sessionParam, access.ClientID, securityGeneration, scopesToString(access.Scopes), access.ExpiresAt.UTC().UnixNano()); err != nil {
		return err
	}
	if refresh != nil {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sesame_selfhost_oidc_refresh_tokens (
				id, family_id, auth_request_id, token_hash, account_id, session_id, client_id, security_generation, scopes, auth_time_ns, expires_ns, absolute_expires_ns
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, refresh.ID, refresh.FamilyID, authRequestID, refresh.TokenHash, accountID, sessionParam, refresh.ClientID, securityGeneration, scopesToString(refresh.Scopes), refresh.AuthTime.UTC().UnixNano(), refresh.ExpiresAt.UTC().UnixNano(), refresh.AbsoluteExpiresAt.UTC().UnixNano()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (b *SQLiteBackend) LookupRefreshToken(ctx context.Context, tokenHash []byte, now time.Time) (RefreshTokenRecord, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return RefreshTokenRecord{}, false, err
	}
	defer tx.Rollback()

	var record RefreshTokenRecord
	var scopes string
	var authReqID, sessionID sql.NullString
	var authNS, expiresNS, absoluteExpiresNS int64
	var rotatedNS, revokedNS sql.NullInt64
	err = tx.QueryRowContext(ctx, `
		SELECT id, family_id, auth_request_id, account_id, session_id, client_id,
		       security_generation, scopes, auth_time_ns, rotated_ns, revoked_ns, expires_ns, absolute_expires_ns
		FROM sesame_selfhost_oidc_refresh_tokens
		WHERE token_hash = ?
	`, tokenHash).Scan(
		&record.ID, &record.FamilyID, &authReqID, &record.AccountID, &sessionID, &record.ClientID,
		&record.SecurityGeneration, &scopes, &authNS, &rotatedNS, &revokedNS, &expiresNS, &absoluteExpiresNS,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return RefreshTokenRecord{}, false, ErrInvalidToken
	}
	if err != nil {
		return RefreshTokenRecord{}, false, err
	}
	nowNS := now.UTC().UnixNano()
	if rotatedNS.Valid {
		if revokeErr := revokeSQLiteFamilyTx(ctx, tx, record.FamilyID, nowNS); revokeErr != nil {
			return RefreshTokenRecord{}, true, revokeErr
		}
		if commitErr := tx.Commit(); commitErr != nil {
			return RefreshTokenRecord{}, true, commitErr
		}
		return RefreshTokenRecord{}, true, ErrTokenReused
	}
	if revokedNS.Valid || expiresNS <= nowNS || absoluteExpiresNS <= nowNS {
		return RefreshTokenRecord{}, false, ErrInvalidToken
	}
	snapshot, err := b.lookup(ctx, record.AccountID)
	if err != nil || !snapshot.EmailVerified || snapshot.Suspended || snapshot.SecurityGeneration != record.SecurityGeneration {
		return RefreshTokenRecord{}, false, ErrInvalidToken
	}
	if authReqID.Valid {
		record.AuthRequestID = authReqID.String
	}
	if sessionID.Valid {
		record.SessionID = sessionID.String
	}
	record.Scopes = stringToScopes(scopes)
	record.AuthTime = time.Unix(0, authNS).UTC()
	record.ExpiresAt = time.Unix(0, expiresNS).UTC()
	record.AbsoluteExpiresAt = time.Unix(0, absoluteExpiresNS).UTC()
	return record, false, nil
}

func (b *SQLiteBackend) RotateRefreshTokenAndIssueAccess(ctx context.Context, currentTokenHash []byte, nextRefresh RefreshTokenRecord, access AccessTokenRecord, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	nowNS := now.UTC().UnixNano()
	result, err := tx.ExecContext(ctx, `
		UPDATE sesame_selfhost_oidc_refresh_tokens
		SET rotated_ns = ?
		WHERE token_hash = ? AND rotated_ns IS NULL AND revoked_ns IS NULL AND expires_ns > ? AND absolute_expires_ns > ?
	`, nowNS, currentTokenHash, nowNS, nowNS)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		var familyID string
		var rotated sql.NullInt64
		if checkErr := tx.QueryRowContext(ctx, `SELECT family_id, rotated_ns FROM sesame_selfhost_oidc_refresh_tokens WHERE token_hash = ?`, currentTokenHash).Scan(&familyID, &rotated); checkErr == nil && rotated.Valid {
			if revokeErr := revokeSQLiteFamilyTx(ctx, tx, familyID, nowNS); revokeErr != nil {
				return revokeErr
			}
			if commitErr := tx.Commit(); commitErr != nil {
				return commitErr
			}
			return ErrTokenReused
		}
		return ErrInvalidToken
	}
	var familyID, accountID, clientID string
	var authReqID, sessionID sql.NullString
	var securityGeneration, authNS, absoluteExpiresNS int64
	if err := tx.QueryRowContext(ctx, `
		SELECT family_id, auth_request_id, account_id, session_id, client_id, security_generation, auth_time_ns, absolute_expires_ns
		FROM sesame_selfhost_oidc_refresh_tokens WHERE token_hash = ?
	`, currentTokenHash).Scan(&familyID, &authReqID, &accountID, &sessionID, &clientID, &securityGeneration, &authNS, &absoluteExpiresNS); err != nil {
		return err
	}
	snapshot, err := b.lookup(ctx, accountID)
	if err != nil || !snapshot.EmailVerified || snapshot.Suspended || snapshot.SecurityGeneration != securityGeneration {
		return ErrAccountIneligible
	}
	nextExpNS := nextRefresh.ExpiresAt.UTC().UnixNano()
	if nextExpNS > absoluteExpiresNS {
		nextExpNS = absoluteExpiresNS
	}
	var authReqParam, sessionParam any
	if authReqID.Valid {
		authReqParam = authReqID.String
	}
	if sessionID.Valid {
		sessionParam = sessionID.String
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_selfhost_oidc_refresh_tokens (
			id, family_id, auth_request_id, token_hash, account_id, session_id, client_id, security_generation, scopes, auth_time_ns, expires_ns, absolute_expires_ns
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, nextRefresh.ID, familyID, authReqParam, nextRefresh.TokenHash, accountID, sessionParam, clientID, securityGeneration, scopesToString(nextRefresh.Scopes), authNS, nextExpNS, absoluteExpiresNS); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_selfhost_oidc_access_tokens (
			id, family_id, auth_request_id, account_id, session_id, client_id, security_generation, scopes, expires_ns
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, access.ID, familyID, authReqParam, accountID, sessionParam, clientID, securityGeneration, scopesToString(access.Scopes), access.ExpiresAt.UTC().UnixNano()); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *SQLiteBackend) LookupActiveAccessToken(ctx context.Context, tokenID string, now time.Time) (AccessTokenRecord, AccountSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var token AccessTokenRecord
	var scopes string
	var authReqID, sessionID sql.NullString
	var authNS sql.NullInt64
	var expiresNS int64
	err := b.db.QueryRowContext(ctx, `
		SELECT t.id, t.family_id, t.auth_request_id, t.account_id, t.session_id, t.client_id, t.security_generation, t.scopes, r.auth_time_ns, t.expires_ns
		FROM sesame_selfhost_oidc_access_tokens AS t
		LEFT JOIN sesame_selfhost_oidc_auth_requests AS r ON r.id = t.auth_request_id
		WHERE t.id = ? AND t.revoked_ns IS NULL AND t.expires_ns > ?
	`, tokenID, now.UTC().UnixNano()).Scan(
		&token.ID, &token.FamilyID, &authReqID, &token.AccountID, &sessionID, &token.ClientID,
		&token.SecurityGeneration, &scopes, &authNS, &expiresNS,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AccessTokenRecord{}, AccountSnapshot{}, ErrInvalidToken
	}
	if err != nil {
		return AccessTokenRecord{}, AccountSnapshot{}, err
	}
	snapshot, err := b.lookup(ctx, token.AccountID)
	if err != nil || !snapshot.EmailVerified || snapshot.Suspended || snapshot.SecurityGeneration != token.SecurityGeneration {
		return AccessTokenRecord{}, AccountSnapshot{}, ErrInvalidToken
	}
	if authReqID.Valid {
		token.AuthRequestID = authReqID.String
	}
	if sessionID.Valid {
		token.SessionID = sessionID.String
	}
	if authNS.Valid {
		token.AuthTime = time.Unix(0, authNS.Int64).UTC()
	}
	token.Scopes = stringToScopes(scopes)
	token.ExpiresAt = time.Unix(0, expiresNS).UTC()
	return token, snapshot, nil
}

func (b *SQLiteBackend) SessionHasOpenedClient(ctx context.Context, sessionID, clientID string) (bool, error) {
	var opened bool
	err := b.db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM sesame_selfhost_oidc_refresh_tokens WHERE session_id = ?1 AND client_id = ?2)
			OR EXISTS (SELECT 1 FROM sesame_selfhost_oidc_access_tokens WHERE session_id = ?1 AND client_id = ?2)
	`, sessionID, clientID).Scan(&opened)
	return opened, err
}

func (b *SQLiteBackend) LookupAccountSnapshot(ctx context.Context, accountID string, _ time.Time) (AccountSnapshot, error) {
	snapshot, err := b.lookup(ctx, accountID)
	if err != nil || !snapshot.EmailVerified || snapshot.Suspended {
		return AccountSnapshot{}, ErrAccountIneligible
	}
	return snapshot, nil
}

func (b *SQLiteBackend) RevokeToken(ctx context.Context, clientID, tokenID string, refreshHash []byte, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var familyID string
	switch {
	case len(refreshHash) > 0:
		err = tx.QueryRowContext(ctx, `SELECT family_id FROM sesame_selfhost_oidc_refresh_tokens WHERE token_hash = ? AND client_id = ?`, refreshHash, clientID).Scan(&familyID)
	case strings.TrimSpace(tokenID) != "":
		err = tx.QueryRowContext(ctx, `
			SELECT family_id FROM sesame_selfhost_oidc_refresh_tokens WHERE id = ? AND client_id = ?
			UNION ALL
			SELECT family_id FROM sesame_selfhost_oidc_access_tokens WHERE id = ? AND client_id = ?
			LIMIT 1
		`, tokenID, clientID, tokenID, clientID).Scan(&familyID)
	default:
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := revokeSQLiteFamilyTx(ctx, tx, familyID, now.UTC().UnixNano()); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *SQLiteBackend) RevokeAccountClientTokens(ctx context.Context, accountID, clientID string, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	nowNS := now.UTC().UnixNano()
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_selfhost_oidc_refresh_tokens SET revoked_ns = COALESCE(revoked_ns, ?) WHERE account_id = ? AND client_id = ?`, nowNS, accountID, clientID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_selfhost_oidc_access_tokens SET revoked_ns = COALESCE(revoked_ns, ?) WHERE account_id = ? AND client_id = ?`, nowNS, accountID, clientID); err != nil {
		return err
	}
	return tx.Commit()
}

func revokeSQLiteFamilyTx(ctx context.Context, tx *sql.Tx, familyID string, nowNS int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_selfhost_oidc_refresh_tokens SET revoked_ns = COALESCE(revoked_ns, ?) WHERE family_id = ?`, nowNS, familyID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE sesame_selfhost_oidc_access_tokens SET revoked_ns = COALESCE(revoked_ns, ?) WHERE family_id = ?`, nowNS, familyID)
	return err
}

func revokeSQLiteByAuthRequestTx(ctx context.Context, tx *sql.Tx, authRequestID string, nowNS int64) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE sesame_selfhost_oidc_refresh_tokens
		SET revoked_ns = COALESCE(revoked_ns, ?)
		WHERE auth_request_id = ? OR family_id IN (
			SELECT family_id FROM sesame_selfhost_oidc_refresh_tokens WHERE auth_request_id = ?
			UNION
			SELECT family_id FROM sesame_selfhost_oidc_access_tokens WHERE auth_request_id = ?
		)
	`, nowNS, authRequestID, authRequestID, authRequestID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE sesame_selfhost_oidc_access_tokens
		SET revoked_ns = COALESCE(revoked_ns, ?)
		WHERE auth_request_id = ? OR family_id IN (
			SELECT family_id FROM sesame_selfhost_oidc_refresh_tokens WHERE auth_request_id = ?
			UNION
			SELECT family_id FROM sesame_selfhost_oidc_access_tokens WHERE auth_request_id = ?
		)
	`, nowNS, authRequestID, authRequestID, authRequestID)
	return err
}
