package oidcprovider

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"usesesame.app/backend/internal/authkit"
)

type PostgresBackend struct {
	db   *sql.DB
	text *authkit.TextSealer
}

func NewPostgresBackend(db *sql.DB) *PostgresBackend {
	return &PostgresBackend{db: db}
}

func (b *PostgresBackend) WithTextSealer(sealer *authkit.TextSealer) *PostgresBackend {
	b.text = sealer
	return b
}

func (b *PostgresBackend) Ping(ctx context.Context) error {
	return b.db.PingContext(ctx)
}

func (b *PostgresBackend) CreateAuthRequest(ctx context.Context, record AuthRequestRecord) error {
	_, err := b.db.ExecContext(ctx, `
		INSERT INTO sesame_oidc_auth_requests (
			id, client_id, redirect_uri, state, nonce, scopes,
			code_challenge, code_challenge_method, expires_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, record.ID, record.ClientID, record.RedirectURI, record.State, record.Nonce,
		scopesToString(record.Scopes), record.CodeChallenge, record.CodeChallengeMethod, record.ExpiresAt.UTC())
	return err
}

func (b *PostgresBackend) GetAuthRequestByID(ctx context.Context, id string, now time.Time) (AuthRequestRecord, error) {
	var record AuthRequestRecord
	var scopes string
	var accountID, sessionID, redemptionToken sql.NullString
	var authTime, redeemedAt sql.NullTime
	err := b.db.QueryRowContext(ctx, `
		SELECT id, client_id, redirect_uri, state, nonce, scopes,
		       code_challenge, code_challenge_method, account_id, session_id,
		       security_generation, auth_time, done, code_hash IS NOT NULL, code_redeemed_at,
		       redemption_token, replay_detected, expires_at
		FROM sesame_oidc_auth_requests
		WHERE id = $1 AND expires_at > $2 AND replay_detected = FALSE
	`, id, now.UTC()).Scan(
		&record.ID, &record.ClientID, &record.RedirectURI, &record.State, &record.Nonce, &scopes,
		&record.CodeChallenge, &record.CodeChallengeMethod, &accountID, &sessionID,
		&record.SecurityGeneration, &authTime, &record.Done, &record.CodeIssued, &redeemedAt,
		&redemptionToken, &record.ReplayDetected, &record.ExpiresAt,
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
	if authTime.Valid {
		record.AuthTime = authTime.Time.UTC()
	}
	record.CodeRedeemed = redeemedAt.Valid
	return record, nil
}

func (b *PostgresBackend) ApproveAuthRequest(ctx context.Context, id, accountID, sessionID string, securityGeneration int64, authTime, now time.Time) (AuthRequestRecord, error) {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return AuthRequestRecord{}, err
	}
	defer tx.Rollback()

	if err := assertAccountEligibleTx(ctx, tx, accountID, securityGeneration); err != nil {
		return AuthRequestRecord{}, err
	}
	if sessionID != "" {
		if err := assertSessionLiveTx(ctx, tx, accountID, sessionID, now.UTC()); err != nil {
			return AuthRequestRecord{}, err
		}
	}

	var sessionParam any
	if sessionID != "" {
		sessionParam = sessionID
	}
	var record AuthRequestRecord
	var scopes string
	err = tx.QueryRowContext(ctx, `
		UPDATE sesame_oidc_auth_requests
		SET account_id = $2, session_id = $3, security_generation = $4, auth_time = $5, done = TRUE
		WHERE id = $1 AND done = FALSE AND code_redeemed_at IS NULL AND replay_detected = FALSE AND expires_at > $6
		RETURNING id, client_id, redirect_uri, state, nonce, scopes,
		          code_challenge, code_challenge_method, expires_at
	`, id, accountID, sessionParam, securityGeneration, authTime.UTC(), now.UTC()).Scan(
		&record.ID, &record.ClientID, &record.RedirectURI, &record.State, &record.Nonce, &scopes,
		&record.CodeChallenge, &record.CodeChallengeMethod, &record.ExpiresAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AuthRequestRecord{}, ErrAuthRequestNotFound
	}
	if err != nil {
		return AuthRequestRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return AuthRequestRecord{}, err
	}
	record.Scopes = stringToScopes(scopes)
	record.AccountID = accountID
	record.SessionID = sessionID
	record.SecurityGeneration = securityGeneration
	record.AuthTime = authTime.UTC()
	record.Done = true
	return record, nil
}

func (b *PostgresBackend) VerifyCallbackSession(ctx context.Context, id, accountID, sessionID string, securityGeneration int64, now time.Time) error {
	record, err := b.GetAuthRequestByID(ctx, id, now)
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
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := assertAccountEligibleTx(ctx, tx, accountID, securityGeneration); err != nil {
		return err
	}
	if record.SessionID != "" {
		if err := assertSessionLiveTx(ctx, tx, accountID, record.SessionID, now.UTC()); err != nil {
			return err
		}
	}
	return nil
}

func (b *PostgresBackend) SaveAuthCode(ctx context.Context, id string, codeHash []byte, now time.Time) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var accountID string
	var sessionID sql.NullString
	var securityGeneration int64
	err = tx.QueryRowContext(ctx, `
		UPDATE sesame_oidc_auth_requests
		SET code_hash = $2
		WHERE id = $1 AND done = TRUE AND code_hash IS NULL AND code_redeemed_at IS NULL AND replay_detected = FALSE AND expires_at > $3
		RETURNING account_id, session_id, security_generation
	`, id, codeHash, now.UTC()).Scan(&accountID, &sessionID, &securityGeneration)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAuthRequestNotFound
	}
	if err != nil {
		return err
	}
	if err := assertAccountEligibleTx(ctx, tx, accountID, securityGeneration); err != nil {
		return err
	}
	if sessionID.Valid {
		if err := assertSessionLiveTx(ctx, tx, accountID, sessionID.String, now.UTC()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (b *PostgresBackend) LookupAuthRequestByCode(ctx context.Context, codeHash []byte, redemptionToken string, now time.Time) (AuthRequestRecord, bool, error) {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return AuthRequestRecord{}, false, err
	}
	defer tx.Rollback()

	var record AuthRequestRecord
	var scopes string
	var accountID, sessionID sql.NullString
	var authTime sql.NullTime

	err = tx.QueryRowContext(ctx, `
		UPDATE sesame_oidc_auth_requests
		SET code_redeemed_at = $2, redemption_token = $3
		WHERE code_hash = $1 AND done = TRUE AND code_redeemed_at IS NULL AND replay_detected = FALSE AND expires_at > $2
		RETURNING id, client_id, redirect_uri, state, nonce, scopes,
		          code_challenge, code_challenge_method, account_id, session_id,
		          security_generation, auth_time, done, expires_at
	`, codeHash, now.UTC(), redemptionToken).Scan(
		&record.ID, &record.ClientID, &record.RedirectURI, &record.State, &record.Nonce, &scopes,
		&record.CodeChallenge, &record.CodeChallengeMethod, &accountID, &sessionID,
		&record.SecurityGeneration, &authTime, &record.Done, &record.ExpiresAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		var existingID string
		var redeemedAt sql.NullTime
		checkErr := tx.QueryRowContext(ctx, `
			SELECT id, code_redeemed_at FROM sesame_oidc_auth_requests WHERE code_hash = $1 FOR UPDATE
		`, codeHash).Scan(&existingID, &redeemedAt)
		if checkErr == nil && redeemedAt.Valid {
			if _, err := tx.ExecContext(ctx, `
				UPDATE sesame_oidc_auth_requests SET replay_detected = TRUE, redemption_token = NULL WHERE id = $1
			`, existingID); err != nil {
				return AuthRequestRecord{}, true, err
			}
			if err := revokeByAuthRequestTx(ctx, tx, existingID, now.UTC()); err != nil {
				return AuthRequestRecord{}, true, err
			}
			if err := tx.Commit(); err != nil {
				return AuthRequestRecord{}, true, err
			}
			return AuthRequestRecord{}, true, ErrCodeReplayed
		}
		return AuthRequestRecord{}, false, ErrAuthRequestNotFound
	}
	if err != nil {
		return AuthRequestRecord{}, false, err
	}
	if !accountID.Valid || !authTime.Valid {
		return AuthRequestRecord{}, false, ErrAuthRequestNotFound
	}
	if err := assertAccountEligibleTx(ctx, tx, accountID.String, record.SecurityGeneration); err != nil {
		if commitErr := tx.Commit(); commitErr != nil {
			return AuthRequestRecord{}, false, commitErr
		}
		return AuthRequestRecord{}, false, err
	}
	if sessionID.Valid {
		if err := assertSessionLiveTx(ctx, tx, accountID.String, sessionID.String, now.UTC()); err != nil {
			if commitErr := tx.Commit(); commitErr != nil {
				return AuthRequestRecord{}, false, commitErr
			}
			return AuthRequestRecord{}, false, err
		}
		record.SessionID = sessionID.String
	}
	if err := tx.Commit(); err != nil {
		return AuthRequestRecord{}, false, err
	}
	record.Scopes = stringToScopes(scopes)
	record.AccountID = accountID.String
	record.AuthTime = authTime.Time.UTC()
	record.CodeRedeemed = true
	record.RedemptionToken = redemptionToken
	return record, false, nil
}

func (b *PostgresBackend) RedeemAuthCodeAndIssueTokens(ctx context.Context, authRequestID, redemptionToken string, access AccessTokenRecord, refresh *RefreshTokenRecord, now time.Time) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var accountID string
	var sessionID sql.NullString
	var securityGeneration int64
	err = tx.QueryRowContext(ctx, `
		UPDATE sesame_oidc_auth_requests
		SET redemption_token = NULL
		WHERE id = $1
		  AND done = TRUE
		  AND redemption_token = $2
		  AND replay_detected = FALSE
		  AND expires_at > $3
		RETURNING account_id, session_id, security_generation
	`, authRequestID, redemptionToken, now.UTC()).Scan(&accountID, &sessionID, &securityGeneration)
	if errors.Is(err, sql.ErrNoRows) {
		var replayDetected bool
		checkErr := tx.QueryRowContext(ctx, `SELECT replay_detected FROM sesame_oidc_auth_requests WHERE id = $1`, authRequestID).Scan(&replayDetected)
		if checkErr == nil && replayDetected {
			if revokeErr := revokeByAuthRequestTx(ctx, tx, authRequestID, now.UTC()); revokeErr != nil {
				return revokeErr
			}
			if commitErr := tx.Commit(); commitErr != nil {
				return commitErr
			}
			return ErrCodeReplayed
		}
		return ErrAuthRequestNotFound
	}
	if err != nil {
		return err
	}
	if err := assertAccountEligibleTx(ctx, tx, accountID, securityGeneration); err != nil {
		return err
	}
	var sessionParam any
	if sessionID.Valid {
		if err := assertSessionLiveTx(ctx, tx, accountID, sessionID.String, now.UTC()); err != nil {
			return err
		}
		sessionParam = sessionID.String
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_oidc_access_tokens (
			id, family_id, auth_request_id, account_id, session_id, client_id, security_generation, scopes, expires_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, access.ID, access.FamilyID, authRequestID, accountID, sessionParam, access.ClientID, securityGeneration, scopesToString(access.Scopes), access.ExpiresAt.UTC()); err != nil {
		return err
	}
	if refresh != nil {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sesame_oidc_refresh_tokens (
				id, family_id, auth_request_id, token_hash, account_id, session_id, client_id, security_generation, scopes, auth_time, expires_at, absolute_expires_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		`, refresh.ID, refresh.FamilyID, authRequestID, refresh.TokenHash, accountID, sessionParam, refresh.ClientID, securityGeneration, scopesToString(refresh.Scopes), refresh.AuthTime.UTC(), refresh.ExpiresAt.UTC(), refresh.AbsoluteExpiresAt.UTC()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (b *PostgresBackend) LookupRefreshToken(ctx context.Context, tokenHash []byte, now time.Time) (RefreshTokenRecord, bool, error) {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return RefreshTokenRecord{}, false, err
	}
	defer tx.Rollback()

	var record RefreshTokenRecord
	var scopes string
	var authReqID, sessionID sql.NullString
	var rotatedAt, revokedAt sql.NullTime
	var ready, suspended sql.NullBool
	var accountGen sql.NullInt64

	err = tx.QueryRowContext(ctx, `
		SELECT r.id, r.family_id, r.auth_request_id, r.account_id, r.session_id, r.client_id,
		       r.security_generation, r.scopes, r.auth_time, r.rotated_at, r.revoked_at,
		       r.expires_at, r.absolute_expires_at,
		       a.ready, a.suspended_at IS NOT NULL, a.security_generation
		FROM sesame_oidc_refresh_tokens AS r
		LEFT JOIN sesame_accounts AS a ON a.id = r.account_id
		WHERE r.token_hash = $1
	`, tokenHash).Scan(
		&record.ID, &record.FamilyID, &authReqID, &record.AccountID, &sessionID, &record.ClientID,
		&record.SecurityGeneration, &scopes, &record.AuthTime, &rotatedAt, &revokedAt,
		&record.ExpiresAt, &record.AbsoluteExpiresAt,
		&ready, &suspended, &accountGen,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return RefreshTokenRecord{}, false, ErrInvalidToken
	}
	if err != nil {
		return RefreshTokenRecord{}, false, err
	}
	if rotatedAt.Valid {
		if err := revokeFamilyTx(ctx, tx, record.FamilyID, now.UTC()); err != nil {
			return RefreshTokenRecord{}, true, err
		}
		if err := tx.Commit(); err != nil {
			return RefreshTokenRecord{}, true, err
		}
		return RefreshTokenRecord{}, true, ErrTokenReused
	}
	if revokedAt.Valid || !record.ExpiresAt.After(now.UTC()) || !record.AbsoluteExpiresAt.After(now.UTC()) {
		return RefreshTokenRecord{}, false, ErrInvalidToken
	}
	if !ready.Valid || !ready.Bool || !suspended.Valid || suspended.Bool || !accountGen.Valid || accountGen.Int64 != record.SecurityGeneration {
		return RefreshTokenRecord{}, false, ErrInvalidToken
	}
	if sessionID.Valid {
		if err := assertSessionLiveTx(ctx, tx, record.AccountID, sessionID.String, now.UTC()); err != nil {
			return RefreshTokenRecord{}, false, ErrInvalidToken
		}
		record.SessionID = sessionID.String
	}
	if authReqID.Valid {
		record.AuthRequestID = authReqID.String
	}
	record.Scopes = stringToScopes(scopes)
	record.AuthTime = record.AuthTime.UTC()
	record.AbsoluteExpiresAt = record.AbsoluteExpiresAt.UTC()
	return record, false, nil
}

func (b *PostgresBackend) RotateRefreshTokenAndIssueAccess(ctx context.Context, currentTokenHash []byte, nextRefresh RefreshTokenRecord, access AccessTokenRecord, now time.Time) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var familyID, accountID, clientID string
	var authReqID, sessionID sql.NullString
	var securityGeneration int64
	var authTime, absoluteExpires time.Time
	err = tx.QueryRowContext(ctx, `
		UPDATE sesame_oidc_refresh_tokens
		SET rotated_at = $2
		WHERE token_hash = $1 AND rotated_at IS NULL AND revoked_at IS NULL AND expires_at > $2 AND absolute_expires_at > $2
		RETURNING family_id, auth_request_id, account_id, session_id, client_id, security_generation, auth_time, absolute_expires_at
	`, currentTokenHash, now.UTC()).Scan(&familyID, &authReqID, &accountID, &sessionID, &clientID, &securityGeneration, &authTime, &absoluteExpires)
	if errors.Is(err, sql.ErrNoRows) {
		var existingFamily string
		var alreadyRotated bool
		checkErr := tx.QueryRowContext(ctx, `SELECT family_id, rotated_at IS NOT NULL FROM sesame_oidc_refresh_tokens WHERE token_hash = $1`, currentTokenHash).Scan(&existingFamily, &alreadyRotated)
		if checkErr == nil && alreadyRotated {
			if revokeErr := revokeFamilyTx(ctx, tx, existingFamily, now.UTC()); revokeErr != nil {
				return revokeErr
			}
			if commitErr := tx.Commit(); commitErr != nil {
				return commitErr
			}
			return ErrTokenReused
		}
		return ErrInvalidToken
	}
	if err != nil {
		return err
	}
	if err := assertAccountEligibleTx(ctx, tx, accountID, securityGeneration); err != nil {
		return err
	}
	var sessionParam any
	if sessionID.Valid {
		if err := assertSessionLiveTx(ctx, tx, accountID, sessionID.String, now.UTC()); err != nil {
			return ErrInvalidToken
		}
		sessionParam = sessionID.String
	}
	nextExp := nextRefresh.ExpiresAt.UTC()
	if nextExp.After(absoluteExpires.UTC()) {
		nextExp = absoluteExpires.UTC()
	}
	var authReqParam any
	if authReqID.Valid {
		authReqParam = authReqID.String
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_oidc_refresh_tokens (
			id, family_id, auth_request_id, token_hash, account_id, session_id, client_id, security_generation, scopes, auth_time, expires_at, absolute_expires_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
	`, nextRefresh.ID, familyID, authReqParam, nextRefresh.TokenHash, accountID, sessionParam, clientID, securityGeneration, scopesToString(nextRefresh.Scopes), authTime.UTC(), nextExp, absoluteExpires.UTC()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sesame_oidc_access_tokens (
			id, family_id, auth_request_id, account_id, session_id, client_id, security_generation, scopes, expires_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, access.ID, familyID, authReqParam, accountID, sessionParam, clientID, securityGeneration, scopesToString(access.Scopes), access.ExpiresAt.UTC()); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *PostgresBackend) LookupActiveAccessToken(ctx context.Context, tokenID string, now time.Time) (AccessTokenRecord, AccountSnapshot, error) {
	var token AccessTokenRecord
	var snapshot AccountSnapshot
	var scopes string
	var authReqID, sessionID sql.NullString
	var authTime sql.NullTime
	err := b.db.QueryRowContext(ctx, `
		SELECT t.id, t.family_id, t.auth_request_id, t.account_id, t.session_id, t.client_id,
		       t.security_generation, t.scopes, r.auth_time, t.expires_at,
		       COALESCE(a.username, ''), COALESCE(a.email, ''), a.email_verified_at IS NOT NULL, a.suspended_at IS NOT NULL, a.security_generation
		FROM sesame_oidc_access_tokens AS t
		JOIN sesame_accounts AS a ON a.id = t.account_id
		LEFT JOIN sesame_oidc_auth_requests AS r ON r.id = t.auth_request_id
		WHERE t.id = $1
		  AND t.revoked_at IS NULL
		  AND t.expires_at > $2
		  AND a.suspended_at IS NULL
		  AND a.ready
		  AND a.security_generation = t.security_generation
		  AND (
			t.session_id IS NULL
			OR EXISTS (
				SELECT 1 FROM sesame_sessions AS s
				WHERE s.id = t.session_id AND s.account_id = t.account_id AND s.expires_at > $2
			)
		  )
	`, tokenID, now.UTC()).Scan(
		&token.ID, &token.FamilyID, &authReqID, &token.AccountID, &sessionID, &token.ClientID,
		&token.SecurityGeneration, &scopes, &authTime, &token.ExpiresAt,
		&snapshot.Username, b.text.ReadAddress(&snapshot.Email), &snapshot.EmailVerified, &snapshot.Suspended, &snapshot.SecurityGeneration,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AccessTokenRecord{}, AccountSnapshot{}, ErrInvalidToken
	}
	if err != nil {
		return AccessTokenRecord{}, AccountSnapshot{}, err
	}
	if authReqID.Valid {
		token.AuthRequestID = authReqID.String
	}
	if sessionID.Valid {
		token.SessionID = sessionID.String
	}
	if authTime.Valid {
		token.AuthTime = authTime.Time.UTC()
	}
	token.Scopes = stringToScopes(scopes)
	snapshot.ID = token.AccountID
	products, err := b.activeProducts(ctx, snapshot.ID, now.UTC())
	if err != nil {
		return AccessTokenRecord{}, AccountSnapshot{}, err
	}
	snapshot.ActiveProducts = products
	return token, snapshot, nil
}

func (b *PostgresBackend) SessionHasOpenedClient(ctx context.Context, sessionID, clientID string) (bool, error) {
	var opened bool
	err := b.db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM sesame_oidc_refresh_tokens WHERE session_id = $1 AND client_id = $2)
			OR EXISTS (SELECT 1 FROM sesame_oidc_access_tokens WHERE session_id = $1 AND client_id = $2)
	`, sessionID, clientID).Scan(&opened)
	return opened, err
}

func (b *PostgresBackend) LookupAccountSnapshot(ctx context.Context, accountID string, now time.Time) (AccountSnapshot, error) {
	var snapshot AccountSnapshot
	var ready bool
	err := b.db.QueryRowContext(ctx, `
		SELECT id, COALESCE(username, ''), COALESCE(email, ''), email_verified_at IS NOT NULL, ready, suspended_at IS NOT NULL, security_generation
		FROM sesame_accounts WHERE id = $1
	`, accountID).Scan(&snapshot.ID, &snapshot.Username, b.text.ReadAddress(&snapshot.Email), &snapshot.EmailVerified, &ready, &snapshot.Suspended, &snapshot.SecurityGeneration)
	if errors.Is(err, sql.ErrNoRows) {
		return AccountSnapshot{}, ErrAccountIneligible
	}
	if err != nil {
		return AccountSnapshot{}, err
	}
	if !ready || snapshot.Suspended {
		return snapshot, ErrAccountIneligible
	}
	products, err := b.activeProducts(ctx, snapshot.ID, now.UTC())
	if err != nil {
		return AccountSnapshot{}, err
	}
	snapshot.ActiveProducts = products
	return snapshot, nil
}

func (b *PostgresBackend) activeProducts(ctx context.Context, accountID string, now time.Time) ([]string, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT DISTINCT product FROM sesame_licences
		WHERE account_id = $1
		  AND (
			(status = 'active' AND (expires_at IS NULL OR expires_at > $2))
			OR (status = 'grace_period' AND grace_ends_at IS NOT NULL AND grace_ends_at > $2)
		  )
		ORDER BY product ASC
	`, accountID, now.UTC())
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

func (b *PostgresBackend) RevokeToken(ctx context.Context, clientID, tokenID string, refreshHash []byte, now time.Time) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var familyID string
	switch {
	case len(refreshHash) > 0:
		err = tx.QueryRowContext(ctx, `SELECT family_id FROM sesame_oidc_refresh_tokens WHERE token_hash = $1 AND client_id = $2`, refreshHash, clientID).Scan(&familyID)
	case tokenID != "":
		err = tx.QueryRowContext(ctx, `
			SELECT family_id FROM sesame_oidc_refresh_tokens WHERE id = $1 AND client_id = $2
			UNION ALL
			SELECT family_id FROM sesame_oidc_access_tokens WHERE id = $1 AND client_id = $2
			LIMIT 1
		`, tokenID, clientID).Scan(&familyID)
	default:
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := revokeFamilyTx(ctx, tx, familyID, now.UTC()); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *PostgresBackend) RevokeAccountClientTokens(ctx context.Context, accountID, clientID string, now time.Time) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_oidc_refresh_tokens SET revoked_at = COALESCE(revoked_at, $3) WHERE account_id = $1 AND client_id = $2`, accountID, clientID, now.UTC()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_oidc_access_tokens SET revoked_at = COALESCE(revoked_at, $3) WHERE account_id = $1 AND client_id = $2`, accountID, clientID, now.UTC()); err != nil {
		return err
	}
	return tx.Commit()
}

func assertAccountEligibleTx(ctx context.Context, tx *sql.Tx, accountID string, expectedGeneration int64) error {
	var ready, suspended bool
	var generation int64
	err := tx.QueryRowContext(ctx, `
		SELECT ready, suspended_at IS NOT NULL, security_generation
		FROM sesame_accounts WHERE id = $1 FOR KEY SHARE
	`, accountID).Scan(&ready, &suspended, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAccountIneligible
	}
	if err != nil {
		return err
	}
	if !ready || suspended || generation != expectedGeneration {
		return ErrAccountIneligible
	}
	return nil
}

func assertSessionLiveTx(ctx context.Context, tx *sql.Tx, accountID, sessionID string, now time.Time) error {
	var live bool
	err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM sesame_sessions
			WHERE id = $1 AND account_id = $2 AND expires_at > $3
		)
	`, sessionID, accountID, now).Scan(&live)
	if err != nil {
		return err
	}
	if !live {
		return ErrAccountIneligible
	}
	return nil
}

func revokeFamilyTx(ctx context.Context, tx *sql.Tx, familyID string, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `UPDATE sesame_oidc_refresh_tokens SET revoked_at = COALESCE(revoked_at, $2) WHERE family_id = $1`, familyID, now); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE sesame_oidc_access_tokens SET revoked_at = COALESCE(revoked_at, $2) WHERE family_id = $1`, familyID, now)
	return err
}

func revokeByAuthRequestTx(ctx context.Context, tx *sql.Tx, authRequestID string, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE sesame_oidc_refresh_tokens
		SET revoked_at = COALESCE(revoked_at, $2)
		WHERE auth_request_id = $1 OR family_id IN (
			SELECT family_id FROM sesame_oidc_refresh_tokens WHERE auth_request_id = $1
			UNION
			SELECT family_id FROM sesame_oidc_access_tokens WHERE auth_request_id = $1
		)
	`, authRequestID, now); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE sesame_oidc_access_tokens
		SET revoked_at = COALESCE(revoked_at, $2)
		WHERE auth_request_id = $1 OR family_id IN (
			SELECT family_id FROM sesame_oidc_refresh_tokens WHERE auth_request_id = $1
			UNION
			SELECT family_id FROM sesame_oidc_access_tokens WHERE auth_request_id = $1
		)
	`, authRequestID, now)
	return err
}
